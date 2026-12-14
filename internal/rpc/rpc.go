// Package rpc is a minimal Ethereum JSON-RPC client for the GenLayer chain.
package rpc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Client talks to a JSON-RPC endpoint, falling over to the backups in order when
// one fails or rate-limits. Every request tries the first URL again, so the
// primary is back in use as soon as it answers. A rate-limited answer on every
// URL is retried a few times with a growing pause.
type Client struct {
	urls []string
	http *http.Client
}

func New(urls ...string) *Client {
	return &Client{urls: urls, http: &http.Client{Timeout: 20 * time.Second}}
}

type request struct {
	JSONRPC string `json:"jsonrpc"`
	ID      int    `json:"id"`
	Method  string `json:"method"`
	Params  []any  `json:"params"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type response struct {
	ID     int             `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  *rpcError       `json:"error"`
}

var errRateLimited = errors.New("rate limited")

const retries = 3

func isRateLimit(e *rpcError) bool {
	return e != nil && strings.Contains(strings.ToLower(e.Message), "rate limit")
}

func (c *Client) post(ctx context.Context, body any, out any) error {
	buf, err := json.Marshal(body)
	if err != nil {
		return err
	}
	for _, u := range c.urls {
		if err = c.postTo(ctx, u, buf, out); err == nil || ctx.Err() != nil {
			return err
		}
	}
	return err
}

func (c *Client) postTo(ctx context.Context, url string, buf []byte, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(buf))
	if err != nil {
		return err
	}
	req.Header.Set("content-type", "application/json")
	res, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusTooManyRequests {
		return errRateLimited
	}
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("rpc: HTTP %d", res.StatusCode)
	}
	return json.NewDecoder(res.Body).Decode(out)
}

func wait(ctx context.Context, attempt int) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(time.Duration(attempt+1) * 800 * time.Millisecond):
		return nil
	}
}

// Call runs one method and decodes its result into out.
func (c *Client) Call(ctx context.Context, out any, method string, params ...any) error {
	if params == nil {
		params = []any{}
	}
	for attempt := 0; ; attempt++ {
		var r response
		err := c.post(ctx, request{"2.0", 1, method, params}, &r)
		limited := errors.Is(err, errRateLimited) || (err == nil && isRateLimit(r.Error))
		if limited && attempt < retries {
			if err := wait(ctx, attempt); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return fmt.Errorf("rpc %s: %w", method, err)
		}
		if r.Error != nil {
			return fmt.Errorf("rpc %s: %s", method, r.Error.Message)
		}
		return json.Unmarshal(r.Result, out)
	}
}

// Req is one call in a batch.
type Req struct {
	Method string
	Params []any
}

// Result is one batch answer: the raw result or the error for that item alone.
type Result struct {
	Raw json.RawMessage
	Err error
}

// Batch sends several calls in one HTTP request; answers keep the order of reqs.
// Items that were rate-limited are retried on their own.
func (c *Client) Batch(ctx context.Context, reqs []Req) ([]Result, error) {
	out := make([]Result, len(reqs))
	pending := make([]int, len(reqs))
	for i := range pending {
		pending[i] = i
	}
	for attempt := 0; len(pending) > 0; attempt++ {
		body := make([]request, len(pending))
		for k, i := range pending {
			p := reqs[i].Params
			if p == nil {
				p = []any{}
			}
			body[k] = request{"2.0", i, reqs[i].Method, p}
		}
		var answers []response
		err := c.post(ctx, body, &answers)
		if errors.Is(err, errRateLimited) && attempt < retries {
			if err := wait(ctx, attempt); err != nil {
				return nil, err
			}
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("rpc batch: %w", err)
		}
		var limited []int
		for _, a := range answers {
			if a.ID < 0 || a.ID >= len(reqs) {
				continue
			}
			switch {
			case isRateLimit(a.Error) && attempt < retries:
				limited = append(limited, a.ID)
			case a.Error != nil:
				out[a.ID] = Result{Err: fmt.Errorf("rpc %s: %s", reqs[a.ID].Method, a.Error.Message)}
			default:
				out[a.ID] = Result{Raw: a.Result}
			}
		}
		for _, i := range pending {
			if out[i].Raw == nil && out[i].Err == nil && !contains(limited, i) {
				out[i] = Result{Err: fmt.Errorf("rpc %s: no answer in batch", reqs[i].Method)}
			}
		}
		pending = limited
		if len(pending) > 0 {
			if err := wait(ctx, attempt); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

func contains(s []int, v int) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

// EthCall is a read-only contract call at the latest block.
func EthCall(to, data string) Req {
	return Req{"eth_call", []any{map[string]string{"to": to, "data": data}, "latest"}}
}

// Hex parses a 0x quantity.
func Hex(s string) (uint64, error) { return strconv.ParseUint(strings.TrimPrefix(s, "0x"), 16, 64) }

func HexOf(n uint64) string { return "0x" + strconv.FormatUint(n, 16) }

// BlockNumber returns the head height.
func (c *Client) BlockNumber(ctx context.Context) (uint64, error) {
	var s string
	if err := c.Call(ctx, &s, "eth_blockNumber"); err != nil {
		return 0, err
	}
	return Hex(s)
}

// Log is one event log entry.
type Log struct {
	Address     string   `json:"address"`
	Topics      []string `json:"topics"`
	Data        string   `json:"data"`
	BlockNumber string   `json:"blockNumber"`
	TxHash      string   `json:"transactionHash"`
}

// Logs returns logs from one contract between two heights (inclusive).
// topics follows eth_getLogs: each position is nil (any) or a list of alternatives.
func (c *Client) Logs(ctx context.Context, address string, from, to uint64, topics [][]string) ([]Log, error) {
	t := make([]any, len(topics))
	for i, alts := range topics {
		if alts != nil {
			t[i] = alts
		}
	}
	var logs []Log
	err := c.Call(ctx, &logs, "eth_getLogs", map[string]any{
		"address":   address,
		"fromBlock": HexOf(from),
		"toBlock":   HexOf(to),
		"topics":    t,
	})
	return logs, err
}
