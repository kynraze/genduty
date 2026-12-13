package alert

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// A long poll holds the request open up to pollSeconds, so its client waits longer.
const pollSeconds = 50

var pollClient = &http.Client{Timeout: (pollSeconds + 20) * time.Second}

type tgChat struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
}

type tgMessage struct {
	Chat     tgChat `json:"chat"`
	Text     string `json:"text"`
	ThreadID int64  `json:"message_thread_id"`
}

type tgUpdate struct {
	UpdateID    int64      `json:"update_id"`
	Message     *tgMessage `json:"message"`
	ChannelPost *tgMessage `json:"channel_post"`
}

// call runs one Bot API method. Errors never carry the URL, which holds the token.
func (t Telegram) call(ctx context.Context, client *http.Client, method string, body, out any) error {
	buf, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.api()+"/bot"+t.Token+"/"+method, bytes.NewReader(buf))
	if err != nil {
		return err
	}
	req.Header.Set("content-type", "application/json")
	res, err := client.Do(req)
	if err != nil {
		if u := errors.Unwrap(err); u != nil {
			return fmt.Errorf("telegram %s: %v", method, u)
		}
		return fmt.Errorf("telegram %s failed", method)
	}
	defer res.Body.Close()
	var r struct {
		OK          bool            `json:"ok"`
		Description string          `json:"description"`
		Result      json.RawMessage `json:"result"`
	}
	if err := json.NewDecoder(res.Body).Decode(&r); err != nil {
		return fmt.Errorf("telegram %s: HTTP %d", method, res.StatusCode)
	}
	if !r.OK {
		return fmt.Errorf("telegram %s: %s", method, r.Description)
	}
	if out != nil {
		return json.Unmarshal(r.Result, out)
	}
	return nil
}

// fromConfiguredChat reports whether a message came from the chat genduty
// reports to: by numeric id, or by @username for a public channel or group.
func (t Telegram) fromConfiguredChat(c tgChat) bool {
	want := strings.TrimSpace(t.ChatID)
	if strings.HasPrefix(want, "@") {
		return c.Username != "" && strings.EqualFold(want[1:], c.Username)
	}
	return want == strconv.FormatInt(c.ID, 10)
}

// ParseCommand splits "/status@genduty_bot kynraze" into ("status", "kynraze").
// Text that is not a command gives "".
func ParseCommand(text string) (cmd, args string) {
	text = strings.TrimSpace(text)
	if !strings.HasPrefix(text, "/") {
		return "", ""
	}
	head, rest, _ := strings.Cut(text[1:], " ")
	head, _, _ = strings.Cut(head, "@")
	return strings.ToLower(head), strings.TrimSpace(rest)
}

// Handler answers one command; the returned text is sent back.
type Handler func(ctx context.Context, cmd, args string) string

// Listen long-polls the bot for commands until ctx ends. Only messages from the
// configured chat are answered; everything else is ignored without a reply.
// Commands sent while genduty was down are skipped, not answered late.
func (t Telegram) Listen(ctx context.Context, handle Handler, log *slog.Logger) {
	var offset int64
	var skipped []tgUpdate
	if err := t.call(ctx, pollClient, "getUpdates", map[string]any{"offset": -1, "timeout": 0}, &skipped); err == nil && len(skipped) > 0 {
		offset = skipped[len(skipped)-1].UpdateID + 1
	}
	backoff := 5 * time.Second
	for ctx.Err() == nil {
		var updates []tgUpdate
		err := t.call(ctx, pollClient, "getUpdates", map[string]any{
			"offset":          offset,
			"timeout":         pollSeconds,
			"allowed_updates": []string{"message", "channel_post"},
		}, &updates)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			// "Conflict" means another program reads this bot's updates: give the bot to genduty alone.
			log.Warn("telegram commands", "err", err, "retry_in", backoff)
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
			}
			backoff = min(backoff*2, 5*time.Minute)
			continue
		}
		backoff = 5 * time.Second
		for _, u := range updates {
			offset = u.UpdateID + 1
			msg := u.Message
			if msg == nil {
				msg = u.ChannelPost
			}
			if msg == nil || !t.fromConfiguredChat(msg.Chat) {
				continue
			}
			cmd, args := ParseCommand(msg.Text)
			if cmd == "" {
				continue
			}
			reply := handle(ctx, cmd, args)
			if reply == "" {
				continue
			}
			for _, part := range chunks(reply, 4000) {
				body := map[string]any{"chat_id": msg.Chat.ID, "text": part, "disable_web_page_preview": true}
				if msg.ThreadID != 0 {
					body["message_thread_id"] = msg.ThreadID
				}
				if err := t.call(ctx, client, "sendMessage", body, nil); err != nil {
					log.Error("telegram reply failed", "err", err)
					break
				}
			}
		}
	}
}

// chunks splits text at line breaks into parts under Telegram's message limit.
func chunks(text string, size int) []string {
	var out []string
	for len(text) > size {
		cut := strings.LastIndex(text[:size], "\n")
		if cut <= 0 {
			cut = size
		}
		out = append(out, text[:cut])
		text = strings.TrimLeft(text[cut:], "\n")
	}
	return append(out, text)
}
