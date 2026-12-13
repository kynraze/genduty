// Package alert delivers messages to Telegram and Discord.
package alert

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

type Severity int

const (
	Info Severity = iota
	Warning
	Critical
)

func (s Severity) String() string {
	return [...]string{"info", "warning", "critical"}[s]
}

func (s Severity) icon() string {
	return [...]string{"ℹ️", "⚠️", "🚨"}[s]
}

// Message is one notification. Resolved marks the end of an earlier alert.
type Message struct {
	Severity Severity
	Title    string
	Body     string
	Resolved bool
}

// Text renders the message as plain text, the same on every channel.
func (m Message) Text() string {
	head := m.Severity.icon() + " " + m.Title
	if m.Resolved {
		head = "✅ Resolved: " + m.Title
	}
	if m.Body == "" {
		return head
	}
	return head + "\n" + m.Body
}

// Sender delivers a message to one channel.
type Sender interface {
	Name() string
	Send(ctx context.Context, m Message) error
}

var client = &http.Client{Timeout: 15 * time.Second}

func postJSON(ctx context.Context, url string, body any) error {
	buf, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(buf))
	if err != nil {
		return err
	}
	req.Header.Set("content-type", "application/json")
	res, err := client.Do(req)
	if err != nil {
		// The URL holds the bot token or webhook secret: never let it reach the log.
		var ue interface{ Unwrap() error }
		if errors.As(err, &ue) {
			return fmt.Errorf("request failed: %v", ue.Unwrap())
		}
		return errors.New("request failed")
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		msg, _ := io.ReadAll(io.LimitReader(res.Body, 300))
		return fmt.Errorf("HTTP %d: %s", res.StatusCode, strings.TrimSpace(string(msg)))
	}
	return nil
}

// Telegram sends through a bot to one chat.
type Telegram struct {
	Token  string
	ChatID string
}

func (t Telegram) Name() string { return "telegram" }

func (t Telegram) Send(ctx context.Context, m Message) error {
	return postJSON(ctx, "https://api.telegram.org/bot"+t.Token+"/sendMessage", map[string]any{
		"chat_id":                  t.ChatID,
		"text":                     m.Text(),
		"disable_web_page_preview": true,
	})
}

// Discord sends through a channel webhook.
type Discord struct {
	Webhook string
}

func (d Discord) Name() string { return "discord" }

func (d Discord) Send(ctx context.Context, m Message) error {
	text := m.Text()
	if len(text) > 1900 {
		text = text[:1900] + "…"
	}
	return postJSON(ctx, d.Webhook, map[string]any{"content": text})
}
