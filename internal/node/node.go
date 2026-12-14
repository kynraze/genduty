// Package node reads a GenLayer node's operations endpoint (default port 9153).
package node

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Condition is one entry of /health's conditions object. Every condition is
// always present; Reason, Impact and Action are set only when it is not healthy.
type Condition struct {
	State               string `json:"state"`
	ConsecutiveFailures int    `json:"consecutive_failures"`
	Since               string `json:"since"`
	Reason              string `json:"reason"`
	Impact              string `json:"impact"`
	Action              string `json:"action"`
	// Details holds the condition's typed facts (free space, hours to full, …),
	// whatever fields the node's catalog allows for it.
	Details map[string]any `json:"details"`
}

// DetailFacts renders Details as "label: value", sorted by key. Byte counts
// (keys ending in _bytes) read as GiB, as df -h shows them; _percent gets a %;
// other numbers keep up to two decimals. The node may send numbers as strings.
func (c Condition) DetailFacts() []string {
	keys := make([]string, 0, len(c.Details))
	for k := range c.Details {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		label := k
		val := ""
		var n float64
		var isNum bool
		switch v := c.Details[k].(type) {
		case float64:
			n, isNum = v, true
		case string:
			f, err := strconv.ParseFloat(v, 64)
			n, isNum, val = f, err == nil, v
		default:
			b, _ := json.Marshal(v)
			val = string(b)
		}
		switch {
		case isNum && strings.HasSuffix(k, "_bytes"):
			label, val = strings.TrimSuffix(k, "_bytes"), strconv.FormatFloat(n/(1<<30), 'f', 1, 64)+" GiB"
		case isNum && strings.HasSuffix(k, "_percent"):
			label, val = strings.TrimSuffix(k, "_percent"), strconv.FormatFloat(math.Round(n*10)/10, 'f', -1, 64)+"%"
		case isNum:
			val = strconv.FormatFloat(math.Round(n*100)/100, 'f', -1, 64)
		}
		out = append(out, strings.ReplaceAll(label, "_", " ")+": "+val)
	}
	return out
}

// DetailText is DetailFacts one per line, for alert bodies.
func (c Condition) DetailText() string { return strings.Join(c.DetailFacts(), "\n") }

// Health is GET /health. The endpoint answers 503 only when status is
// "unavailable" (the node is deadlocked); every other state answers 200.
type Health struct {
	Status           string               `json:"status"`
	Network          string               `json:"network"`
	NodeVersion      string               `json:"node_version"`
	ProtocolVersion  string               `json:"protocol_version"`
	GenVMVersion     string               `json:"genvm_version"`
	ValidatorAddress string               `json:"validator_address"`
	Moniker          string               `json:"validator_moniker"`
	Conditions       map[string]Condition `json:"conditions"`
}

// Alerting reports whether the node itself would alert on this state.
// "unknown" and "suspect" (one failure) are not alerted by the node either.
func Alerting(state string) bool {
	switch state {
	case "warning", "degraded", "unavailable":
		return true
	}
	return false
}

var client = &http.Client{Timeout: 10 * time.Second}

// FetchHealth reads base + "/health". A 503 still carries a body and is returned as Health.
func FetchHealth(ctx context.Context, base string) (Health, error) {
	var h Health
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(base, "/")+"/health", nil)
	if err != nil {
		return h, err
	}
	res, err := client.Do(req)
	if err != nil {
		return h, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK && res.StatusCode != http.StatusServiceUnavailable {
		return h, fmt.Errorf("health: HTTP %d", res.StatusCode)
	}
	if err := json.NewDecoder(res.Body).Decode(&h); err != nil {
		return h, fmt.Errorf("health: %w", err)
	}
	if h.Status == "" {
		return h, fmt.Errorf("health: answer has no status")
	}
	return h, nil
}
