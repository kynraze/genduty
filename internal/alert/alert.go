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

// ParseSeverity reads "info", "warning" or "critical".
func ParseSeverity(s string) (Severity, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "info":
		return Info, true
	case "warning":
		return Warning, true
	case "critical":
		return Critical, true
	}
	return Info, false
}

// Message is one notification. Resolved marks the end of an earlier alert.
type Message struct {
	// Key names a lasting problem, the same on its alert, reminders and resolution
	// (PagerDuty's dedup key). One-off notices such as a missed duty have none.
	Key      string
	Severity Severity
	Title    string
	Body     string
	Resolved bool
}

// AtLeast passes on only messages of min severity or heavier. A resolution
// carries its alert's severity, so a channel gets both or neither.
type AtLeast struct {
	Sender
	Min Severity
}

func (a AtLeast) Send(ctx context.Context, m Message) error {
	if m.Severity < a.Min {
		return nil
	}
	return a.Sender.Send(ctx, m)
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

// postJSON sends body as JSON. header is optional name, value pairs.
func postJSON(ctx context.Context, url string, body any, header ...string) error {
	buf, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(buf))
	if err != nil {
		return err
	}
	req.Header.Set("content-type", "application/json")
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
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

// Telegram sends through a bot to a user, group or channel. The bot must be a
// member of the group, or an admin allowed to post in the channel.
type Telegram struct {
	Token    string
	ChatID   string
	ThreadID int64  // a forum group's topic; 0 for none
	API      string // Bot API base URL; empty means Telegram's
}

func (t Telegram) api() string {
	if t.API != "" {
		return t.API
	}
	return "https://api.telegram.org"
}

func (t Telegram) Name() string { return "telegram" }

func (t Telegram) Send(ctx context.Context, m Message) error {
	body := map[string]any{
		"chat_id":                  t.ChatID,
		"text":                     m.Text(),
		"disable_web_page_preview": true,
	}
	if t.ThreadID != 0 {
		body["message_thread_id"] = t.ThreadID
	}
	return postJSON(ctx, t.api()+"/bot"+t.Token+"/sendMessage", body)
}

// PagerDuty opens and resolves incidents through the Events API v2. Only messages
// with a Key are sent: a one-off notice would open an incident nothing resolves.
type PagerDuty struct {
	RoutingKey string
	// Endpoint is the events URL; empty means PagerDuty's.
	Endpoint string
}

func (p PagerDuty) Name() string { return "pagerduty" }

func (p PagerDuty) Send(ctx context.Context, m Message) error {
	if m.Key == "" {
		return nil
	}
	url := p.Endpoint
	if url == "" {
		url = "https://events.pagerduty.com/v2/enqueue"
	}
	event := map[string]any{"routing_key": p.RoutingKey, "dedup_key": "genduty/" + m.Key}
	if m.Resolved {
		event["event_action"] = "resolve"
	} else {
		summary := m.Title
		if len(summary) > 1000 {
			summary = summary[:1000]
		}
		event["event_action"] = "trigger"
		event["payload"] = map[string]any{
			"summary":        summary,
			"source":         "genduty",
			"severity":       m.Severity.String(),
			"custom_details": map[string]string{"details": m.Body},
		}
	}
	return postJSON(ctx, url, event)
}

// Gotify pushes to a self-hosted Gotify server with an application token.
type Gotify struct {
	URL   string
	Token string
}

func (g Gotify) Name() string { return "gotify" }

func (g Gotify) Send(ctx context.Context, m Message) error {
	title, priority := m.Severity.icon()+" "+m.Title, [...]int{2, 5, 8}[m.Severity]
	if m.Resolved {
		title, priority = "✅ Resolved: "+m.Title, 2
	}
	// The token goes in a header, not the URL, so proxies and logs never see it.
	return postJSON(ctx, g.URL+"/message", map[string]any{
		"title":    title,
		"message":  m.Body,
		"priority": priority,
	}, "X-Gotify-Key", g.Token)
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
