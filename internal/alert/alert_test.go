package alert

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

type capture struct {
	bodies  []map[string]any
	headers []http.Header
}

func (c *capture) server(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b map[string]any
		if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
			t.Error(err)
		}
		c.bodies = append(c.bodies, b)
		c.headers = append(c.headers, r.Header)
		w.WriteHeader(http.StatusAccepted)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestPagerDuty(t *testing.T) {
	var c capture
	pd := PagerDuty{RoutingKey: "rk", Endpoint: c.server(t).URL}
	ctx := context.Background()
	if err := pd.Send(ctx, Message{Severity: Critical, Title: "one-off"}); err != nil || len(c.bodies) != 0 {
		t.Fatalf("keyless message sent: %v %v", err, c.bodies)
	}
	pd.Send(ctx, Message{Key: "chain:0x1/banned", Severity: Critical, Title: "banned", Body: "until epoch 6"})
	pd.Send(ctx, Message{Key: "chain:0x1/banned", Severity: Critical, Title: "banned", Resolved: true})
	if len(c.bodies) != 2 {
		t.Fatalf("got %d events", len(c.bodies))
	}
	trig, res := c.bodies[0], c.bodies[1]
	if trig["event_action"] != "trigger" || trig["dedup_key"] != "genduty/chain:0x1/banned" || trig["routing_key"] != "rk" ||
		trig["payload"].(map[string]any)["severity"] != "critical" {
		t.Fatalf("trigger %v", trig)
	}
	if res["event_action"] != "resolve" || res["dedup_key"] != trig["dedup_key"] || res["payload"] != nil {
		t.Fatalf("resolve %v", res)
	}
}

func TestGotify(t *testing.T) {
	var c capture
	g := Gotify{URL: c.server(t).URL, Token: "secret"}
	g.Send(context.Background(), Message{Severity: Warning, Title: "strikes", Body: "2 of 3"})
	if len(c.bodies) != 1 || c.headers[0].Get("X-Gotify-Key") != "secret" || c.bodies[0]["priority"] != float64(5) || c.bodies[0]["message"] != "2 of 3" {
		t.Fatalf("gotify %v %v", c.bodies, c.headers)
	}
}

type count struct{ n int }

func (c *count) Name() string                        { return "count" }
func (c *count) Send(context.Context, Message) error { c.n++; return nil }

func TestAtLeast(t *testing.T) {
	c := &count{}
	s := AtLeast{Sender: c, Min: Warning}
	for _, sev := range []Severity{Info, Warning, Critical} {
		s.Send(context.Background(), Message{Severity: sev})
	}
	if c.n != 2 {
		t.Fatalf("passed %d, want 2", c.n)
	}
}
