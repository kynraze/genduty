package alert

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestParseCommand(t *testing.T) {
	for in, want := range map[string][2]string{
		"/status":                      {"status", ""},
		"/status@genduty_bot":          {"status", ""},
		"/Status@genduty_bot kynraze ": {"status", "kynraze"},
		"/status kynraze":              {"status", "kynraze"},
		"status":                       {"", ""},
		"":                             {"", ""},
	} {
		if cmd, args := ParseCommand(in); cmd != want[0] || args != want[1] {
			t.Errorf("ParseCommand(%q) = %q, %q", in, cmd, args)
		}
	}
}

func TestFromConfiguredChat(t *testing.T) {
	if !(Telegram{ChatID: "-1001234"}).fromConfiguredChat(tgChat{ID: -1001234}) {
		t.Error("numeric id not matched")
	}
	if (Telegram{ChatID: "-1001234"}).fromConfiguredChat(tgChat{ID: 42}) {
		t.Error("another chat matched")
	}
	if !(Telegram{ChatID: "@KynrazeAlerts"}).fromConfiguredChat(tgChat{ID: -100, Username: "kynrazealerts"}) {
		t.Error("@username not matched")
	}
	if (Telegram{ChatID: "@kynrazealerts"}).fromConfiguredChat(tgChat{ID: -100}) {
		t.Error("chat without a username matched @name")
	}
}

func TestChunks(t *testing.T) {
	text := strings.Repeat("line of text\n", 1000)
	parts := chunks(text, 4000)
	if n := strings.Count(strings.Join(parts, "\n"), "line of text"); len(parts) < 4 || n != 1000 {
		t.Fatalf("%d parts keep %d of 1000 lines", len(parts), n)
	}
	for _, p := range parts {
		if len(p) > 4000 {
			t.Fatalf("part of %d bytes", len(p))
		}
	}
}

// A fake Bot API: one old update (skipped), then a /status from the configured
// chat and one from a stranger, then nothing until the test ends.
func TestListen(t *testing.T) {
	var mu sync.Mutex
	var sent []map[string]any
	polls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		defer mu.Unlock()
		switch {
		case strings.HasSuffix(r.URL.Path, "/sendMessage"):
			sent = append(sent, body)
			io.WriteString(w, `{"ok":true,"result":{}}`)
		case body["offset"] == float64(-1):
			io.WriteString(w, `{"ok":true,"result":[{"update_id":10,"message":{"chat":{"id":-100},"text":"/status old"}}]}`)
		case polls == 0:
			polls++
			if body["offset"] != float64(11) {
				t.Errorf("first poll offset %v, want 11", body["offset"])
			}
			io.WriteString(w, `{"ok":true,"result":[
				{"update_id":11,"message":{"chat":{"id":-100},"text":"/status@genduty_bot kynraze","message_thread_id":7}},
				{"update_id":12,"message":{"chat":{"id":555},"text":"/status"}},
				{"update_id":13,"message":{"chat":{"id":-100},"text":"/other"}}]}`)
		default:
			polls++
			io.WriteString(w, `{"ok":true,"result":[]}`)
		}
	}))
	defer srv.Close()

	var got []string
	handle := func(_ context.Context, cmd, args string) string {
		got = append(got, cmd+":"+args)
		if cmd != "status" {
			return ""
		}
		return "report for " + args
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	Telegram{Token: "t", ChatID: "-100", API: srv.URL}.Listen(ctx, handle, slog.New(slog.NewTextHandler(io.Discard, nil)))

	mu.Lock()
	defer mu.Unlock()
	if strings.Join(got, ",") != "status:kynraze,other:" {
		t.Fatalf("handled %v (old update or stranger answered?)", got)
	}
	if len(sent) != 1 || sent[0]["text"] != "report for kynraze" || sent[0]["chat_id"] != float64(-100) || sent[0]["message_thread_id"] != float64(7) {
		t.Fatalf("sent %v", sent)
	}
}
