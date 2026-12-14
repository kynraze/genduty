package monitor

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kynraze/genduty/internal/alert"
	"github.com/kynraze/genduty/internal/chain"
	"github.com/kynraze/genduty/internal/config"
	"github.com/kynraze/genduty/internal/rpc"
)

type recorder struct{ got []alert.Message }

func (r *recorder) Name() string { return "test" }
func (r *recorder) Send(_ context.Context, m alert.Message) error {
	r.got = append(r.got, m)
	return nil
}

func newTest(t *testing.T) (*Monitor, *recorder, *time.Time) {
	t.Helper()
	cfg := &config.Config{StateFile: t.TempDir() + "/state.json", PrimeGrace: time.Hour}
	cfg.Alerts.Reminder = time.Hour
	rec := &recorder{}
	m, err := New(cfg, []alert.Sender{rec}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_800_000_000, 0)
	m.now = func() time.Time { return now }
	return m, rec, &now
}

func TestReconcile(t *testing.T) {
	m, rec, now := newTest(t)
	ctx := context.Background()
	f := finding{key: "x", severity: alert.Warning, title: "x is wrong"}

	m.reconcile(ctx, "s", []finding{f})
	m.reconcile(ctx, "s", []finding{f})
	if len(rec.got) != 1 {
		t.Fatalf("repeat finding sent %d messages, want 1", len(rec.got))
	}
	f.severity = alert.Critical
	m.reconcile(ctx, "s", []finding{f})
	if len(rec.got) != 2 || rec.got[1].Severity != alert.Critical {
		t.Fatalf("severity change not re-sent: %+v", rec.got)
	}
	f.title = "x is worse"
	m.reconcile(ctx, "s", []finding{f})
	if len(rec.got) != 3 || rec.got[2].Title != "x is worse" {
		t.Fatalf("title change not re-sent: %+v", rec.got)
	}
	rec.got = rec.got[:2]
	*now = now.Add(2 * time.Hour)
	m.reconcile(ctx, "s", []finding{f})
	if len(rec.got) != 3 {
		t.Fatalf("reminder not sent")
	}
	m.reconcile(ctx, "other", nil) // another scope must not resolve it
	if len(rec.got) != 3 {
		t.Fatalf("other scope resolved s/x")
	}
	m.reconcile(ctx, "s", nil)
	if len(rec.got) != 4 || !rec.got[3].Resolved {
		t.Fatalf("not resolved: %+v", rec.got)
	}
}

func TestNodeWarningMustHold(t *testing.T) {
	m, rec, now := newTest(t)
	m.cfg.NodeWarningAfter = 30 * time.Minute
	state := "warning"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, `{"status":"ok","conditions":{"node.disk":{"state":%q}}}`, state)
	}))
	defer srv.Close()
	v := config.Validator{Name: "v", Wallet: "0x1", Ops: srv.URL}
	ctx := context.Background()
	step := func(d time.Duration) { *now = now.Add(d); m.checkNode(ctx, v) }

	step(0)
	step(20 * time.Minute)
	state = "ok" // the spike ends: the clock restarts
	step(time.Minute)
	state = "warning"
	step(time.Minute)
	step(25 * time.Minute)
	if len(rec.got) != 0 {
		t.Fatalf("short warnings alerted: %+v", rec.got)
	}
	step(5 * time.Minute)
	if len(rec.got) != 1 || rec.got[0].Resolved {
		t.Fatalf("warning held 30m did not alert: %+v", rec.got)
	}
	state = "degraded"
	step(time.Minute)
	if len(rec.got) != 2 || rec.got[1].Severity != alert.Critical {
		t.Fatalf("degraded not sent at once: %+v", rec.got)
	}
}

// A chain whose RPC answers but whose staking contract is gone (moved by an
// upgrade) must raise an alert, not leave the on-chain checks silently blind.
func TestUnreadableStateAlerts(t *testing.T) {
	m, rec, _ := newTest(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var batch []map[string]any
		body, _ := io.ReadAll(r.Body)
		if json.Unmarshal(body, &batch) == nil {
			out := make([]map[string]any, len(batch))
			for i, q := range batch {
				out[i] = map[string]any{"jsonrpc": "2.0", "id": q["id"], "result": "0x"}
			}
			json.NewEncoder(w).Encode(out)
			return
		}
		var q map[string]any
		json.Unmarshal(body, &q)
		res := any("0x")
		switch q["method"] {
		case "eth_blockNumber":
			res = "0x10"
		case "eth_getLogs":
			res = []any{}
		}
		json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": q["id"], "result": res})
	}))
	defer srv.Close()
	m.cfg.Contracts = chain.Presets["clarke"]
	m.cfg.Contracts.RPC = srv.URL
	m.rpc = rpc.New(srv.URL)
	m.chain = chain.NewReader(m.cfg.Contracts, m.rpc)
	m.cfg.Validators = []config.Validator{{Name: "v", Wallet: "0x6d9e60f4851d0cE94F68aC2e3e5daB22b9c43b91"}}

	ctx := context.Background()
	m.checkChain(ctx)
	m.checkChain(ctx)
	if len(rec.got) != 0 {
		t.Fatalf("alerted before 3 failed reads: %+v", rec.got)
	}
	m.checkChain(ctx)
	if len(rec.got) != 1 || rec.got[0].Severity != alert.Critical || !strings.Contains(rec.got[0].Title, "unreadable") {
		t.Fatalf("no unreadable-state alert: %+v", rec.got)
	}
}

func TestFollowDeployment(t *testing.T) {
	m, rec, _ := newTest(t)
	repo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/index.json":
			io.WriteString(w, `{"deployments":[
				{"name":"next","book":"next/b.json","network":"orbit","set":"deployment_next"},
				{"name":"clarke-2","book":"clarke-2/b.json","network":"orbit","set":"deployment_clarke_2"},
				{"name":"clarke","book":"clarke/b.json","network":"orbit","set":"deployment_clarke"}]}`)
		case "/clarke-2/b.json":
			io.WriteString(w, `{"orbit":{"deployment_clarke_2":{"Staking":"0x1","ConsensusMain":"0x2","Idleness":"0x3"}}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer repo.Close()
	old := chain.NetworksRepo
	chain.NetworksRepo = repo.URL + "/"
	defer func() { chain.NetworksRepo = old }()

	m.chain = chain.NewReader(chain.Presets["clarke"], nil)
	m.cfg.Validators = []config.Validator{{Name: "v", Wallet: "0xw"}}
	ctx := context.Background()

	m.followDeployment(ctx) // first run: remembers "next" as seen, says nothing
	if len(rec.got) != 0 || m.st.Deployment != "next" {
		t.Fatalf("first run: %+v, seen %q", rec.got, m.st.Deployment)
	}
	m.nodeNetwork["0xw"] = "clarke-2" // the node moved to a new deployment
	m.followDeployment(ctx)
	if n := m.chain.Network(); n.Name != "clarke-2" || n.Staking != "0x1" || n.RPC != chain.Presets["clarke"].RPC {
		t.Fatalf("did not follow the node: %+v", n)
	}
	if len(rec.got) != 1 || !strings.Contains(rec.got[0].Title, "clarke-2") {
		t.Fatalf("switch not announced: %+v", rec.got)
	}
	m.followDeployment(ctx)
	if len(rec.got) != 1 {
		t.Fatalf("repeat run sent more: %+v", rec.got)
	}

	m.cfg.ContractsPinned = true
	m.nodeNetwork["0xw"] = "clarke"
	m.followDeployment(ctx)
	if m.chain.Network().Name != "clarke-2" {
		t.Fatal("pinned contracts were replaced")
	}
}

func TestStatusFindings(t *testing.T) {
	m, _, now := newTest(t)
	v := config.Validator{Name: "v", Wallet: "0x1"}
	healthy := chain.Status{Epoch: 10, PrimedEpoch: 10, Selectable: true, StrikesMax: 3, EpochStart: now.Add(-3 * time.Hour),
		SelfStake: big.NewInt(1), Delegated: big.NewInt(0), MinStake: big.NewInt(1)}
	if got := m.statusFindings(v, healthy); len(got) != 0 {
		t.Fatalf("healthy validator raised %+v", got)
	}

	s := healthy
	s.Strikes = 2
	got := m.statusFindings(v, s)
	if len(got) != 1 || got[0].severity != alert.Critical {
		t.Fatalf("2 of 3 strikes: %+v", got)
	}

	s = healthy
	s.PrimedEpoch = 9
	if got := m.statusFindings(v, s); len(got) != 1 || got[0].key != "unprimed" {
		t.Fatalf("unprimed: %+v", got)
	}
	s.EpochStart = now.Add(-10 * time.Minute) // inside the grace period
	if got := m.statusFindings(v, s); len(got) != 0 {
		t.Fatalf("unprimed inside grace: %+v", got)
	}

	s = healthy
	s.BannedUntil, s.Selectable = 11, false
	got = m.statusFindings(v, s)
	if len(got) != 1 || got[0].key != "banned" {
		t.Fatalf("banned should not also report unselectable: %+v", got)
	}
	s.BannedUntil = 9 // a past ban is over
	s.Selectable = true
	if got := m.statusFindings(v, s); len(got) != 0 {
		t.Fatalf("expired ban raised %+v", got)
	}
}
