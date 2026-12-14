// Package monitor runs genduty's checks and turns their findings into alerts.
package monitor

import (
	"context"
	"fmt"
	"log/slog"
	"math/big"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/kynraze/genduty/internal/alert"
	"github.com/kynraze/genduty/internal/chain"
	"github.com/kynraze/genduty/internal/config"
	"github.com/kynraze/genduty/internal/node"
	"github.com/kynraze/genduty/internal/release"
	"github.com/kynraze/genduty/internal/rpc"
)

// finding is a problem that holds right now. Findings are reconciled per scope:
// a new one alerts, one that disappears sends a "resolved" message.
type finding struct {
	key      string
	severity alert.Severity
	title    string
	body     string
}

type incident struct {
	severity alert.Severity
	title    string
	sentAt   time.Time
}

type Monitor struct {
	cfg     *config.Config
	rpc     *rpc.Client
	chain   *chain.Reader
	senders []alert.Sender
	log     *slog.Logger
	now     func() time.Time

	mu          sync.Mutex
	open        map[string]incident
	st          state
	opsFails    map[string]int
	rpcFails    int
	readFails   map[string]int // wallet → failed validator state reads in a row
	nodeVersion map[string]string
	nodeNetwork map[string]string               // wallet → deployment name the node's /health reports
	warnSince   map[string]map[string]time.Time // wallet → condition → first warning read
}

func New(cfg *config.Config, senders []alert.Sender, log *slog.Logger) (*Monitor, error) {
	st, err := loadState(cfg.StateFile)
	if err != nil {
		return nil, fmt.Errorf("state file %s: %w", cfg.StateFile, err)
	}
	client := rpc.New(append([]string{cfg.Contracts.RPC}, cfg.Contracts.RPCBackup...)...)
	return &Monitor{
		cfg: cfg, rpc: client, chain: chain.NewReader(cfg.Contracts, client), senders: senders, log: log, now: time.Now,
		open: map[string]incident{}, st: st, opsFails: map[string]int{}, nodeVersion: map[string]string{},
		warnSince: map[string]map[string]time.Time{}, readFails: map[string]int{}, nodeNetwork: map[string]string{},
	}, nil
}

func (m *Monitor) send(ctx context.Context, msg alert.Message) {
	m.log.Info("alert", "severity", msg.Severity.String(), "resolved", msg.Resolved, "title", msg.Title)
	for _, s := range m.senders {
		if err := s.Send(ctx, msg); err != nil {
			m.log.Error("alert delivery failed", "channel", s.Name(), "err", err)
		}
	}
}

// reconcile alerts on new findings, repeats open ones after the reminder
// interval or when their severity changes, and resolves the ones that are gone.
func (m *Monitor) reconcile(ctx context.Context, scope string, found []finding) {
	m.mu.Lock()
	now := m.now()
	var out []alert.Message
	live := map[string]bool{}
	for _, f := range found {
		key := scope + "/" + f.key
		live[key] = true
		inc, ok := m.open[key]
		remind := m.cfg.Alerts.Reminder > 0 && now.Sub(inc.sentAt) >= m.cfg.Alerts.Reminder
		// A changed title means the facts changed (one more strike, a newer release): say so.
		if !ok || inc.severity != f.severity || inc.title != f.title || remind {
			out = append(out, alert.Message{Key: key, Severity: f.severity, Title: f.title, Body: f.body})
			m.open[key] = incident{severity: f.severity, title: f.title, sentAt: now}
		}
	}
	for key, inc := range m.open {
		if strings.HasPrefix(key, scope+"/") && !live[key] {
			out = append(out, alert.Message{Key: key, Severity: inc.severity, Title: inc.title, Resolved: true})
			delete(m.open, key)
		}
	}
	m.mu.Unlock()
	for _, msg := range out {
		m.send(ctx, msg)
	}
}

func (m *Monitor) saveState() {
	if err := m.st.save(m.cfg.StateFile); err != nil {
		m.log.Error("saving state", "err", err)
	}
}

// ---------- node ----------

func conditionSeverity(state string) alert.Severity {
	if state == "warning" {
		return alert.Warning
	}
	return alert.Critical // degraded, unavailable
}

func (m *Monitor) checkNode(ctx context.Context, v config.Validator) {
	if v.Ops == "" {
		return
	}
	h, err := node.FetchHealth(ctx, v.Ops)
	m.mu.Lock()
	if err != nil {
		m.opsFails[v.Wallet]++
	} else {
		m.opsFails[v.Wallet] = 0
		m.nodeVersion[v.Wallet] = h.NodeVersion
		m.nodeNetwork[v.Wallet] = h.Network
	}
	fails := m.opsFails[v.Wallet]
	m.mu.Unlock()

	if err != nil {
		m.log.Warn("health read failed", "validator", v.Name, "err", err)
		if fails >= m.cfg.NodeDownAfter {
			m.reconcile(ctx, "ops:"+v.Wallet, []finding{{
				key: "unreachable", severity: alert.Critical,
				title: fmt.Sprintf("%s: node ops endpoint unreachable", v.Name),
				body:  fmt.Sprintf("%d reads of %s/health failed in a row. Last error: %v", fails, v.Ops, err),
			}})
		}
		return // keep the node's last known conditions open rather than resolving them blind
	}
	m.reconcile(ctx, "ops:"+v.Wallet, nil)

	var found []finding
	names := make([]string, 0, len(h.Conditions))
	for name := range h.Conditions {
		names = append(names, name)
	}
	sort.Strings(names)
	now := m.now()
	m.mu.Lock()
	since := m.warnSince[v.Wallet]
	held := map[string]time.Time{}
	m.warnSince[v.Wallet] = held
	m.mu.Unlock()
	for _, name := range names {
		c := h.Conditions[name]
		if !node.Alerting(c.State) {
			continue
		}
		// A warning has to last before it alerts: the node's checks flap on short
		// spikes (a burst of disk writes from any service on the partition).
		if c.State == "warning" {
			start, ok := since[name]
			if !ok {
				start = now
			}
			held[name] = start
			if now.Sub(start) < m.cfg.NodeWarningAfter {
				continue
			}
		}
		var body []string
		// Reason, impact and action are the node's own words; genduty adds the
		// node's numbers and, for the disk, what the check actually measures.
		for _, l := range [][2]string{{"Reason", c.Reason}, {"Impact", c.Impact}, {"Action", c.Action}} {
			if l[1] != "" {
				body = append(body, l[0]+": "+l[1])
			}
		}
		if d := c.DetailText(); d != "" {
			body = append(body, d)
		}
		if name == "node.disk" {
			body = append(body, "Note: the node checks the free space of the disk partition its data directory is on, and how fast that space shrinks. Every service on that partition counts, and a short burst of writes can trigger this, so check df -h again a while later and find what is growing (du -xh / | sort -h | tail) before deleting node data.")
		}
		found = append(found, finding{
			key: name, severity: conditionSeverity(c.State),
			title: fmt.Sprintf("%s: %s is %s", v.Name, name, c.State),
			body:  strings.Join(body, "\n"),
		})
	}
	if h.ValidatorAddress != "" && !strings.EqualFold(h.ValidatorAddress, v.Wallet) {
		found = append(found, finding{
			key: "address", severity: alert.Warning,
			title: fmt.Sprintf("%s: node reports a different validator", v.Name),
			body:  fmt.Sprintf("Config wallet %s, node reports %s. Check the ops URL.", v.Wallet, h.ValidatorAddress),
		})
	}
	m.reconcile(ctx, "node:"+v.Wallet, found)
}

// ---------- chain ----------

func gen(wei *big.Int) string {
	if wei == nil {
		return "?"
	}
	f, _ := new(big.Rat).SetFrac(wei, big.NewInt(1e18)).Float64()
	return grouped(fmt.Sprintf("%.2f", f)) + " GEN"
}

func (m *Monitor) statusFindings(v config.Validator, s chain.Status) []finding {
	var out []finding
	banned := s.BannedUntil > 0 && s.BannedUntil >= s.Epoch
	if banned {
		out = append(out, finding{key: "banned", severity: alert.Critical,
			title: fmt.Sprintf("%s: banned until epoch %d", v.Name, s.BannedUntil),
			body:  fmt.Sprintf("Current epoch %d. A banned validator is not selected for transactions.", s.Epoch)})
	}
	if s.Quarantined {
		out = append(out, finding{key: "quarantined", severity: alert.Critical,
			title: fmt.Sprintf("%s: quarantined", v.Name),
			body:  "The validator is on the staking contract's quarantine list."})
	}
	if s.Strikes > 0 {
		sev := alert.Warning
		if s.StrikesMax > 0 && s.Strikes+1 >= s.StrikesMax {
			sev = alert.Critical
		}
		limit := ""
		if s.StrikesMax > 0 {
			limit = fmt.Sprintf(" of %d", s.StrikesMax)
		}
		out = append(out, finding{key: "strikes", severity: sev,
			title: fmt.Sprintf("%s: %d%s idleness strikes in epoch %d", v.Name, s.Strikes, limit, s.Epoch),
			body:  "Reaching the limit bans the validator for this epoch and the next."})
	}
	if !s.Primed() && !s.EpochStart.IsZero() && m.now().Sub(s.EpochStart) > m.cfg.PrimeGrace {
		out = append(out, finding{key: "unprimed", severity: alert.Warning,
			title: fmt.Sprintf("%s: not primed for epoch %d", v.Name, s.Epoch),
			body:  fmt.Sprintf("Last primed epoch %d; epoch %d started %s ago. Run: genlayer staking validator-prime", s.PrimedEpoch, s.Epoch, m.now().Sub(s.EpochStart).Round(time.Minute))})
	}
	if !s.Selectable && !banned && !s.Quarantined {
		out = append(out, finding{key: "unselectable", severity: alert.Warning,
			title: fmt.Sprintf("%s: not in the selectable set", v.Name),
			body:  fmt.Sprintf("Self stake %s, delegated %s, minimum %s, primed epoch %d of %d.", gen(s.SelfStake), gen(s.Delegated), gen(s.MinStake), s.PrimedEpoch, s.Epoch)})
	}
	return out
}

func (m *Monitor) checkChain(ctx context.Context) {
	head, err := m.rpc.BlockNumber(ctx)
	if err != nil {
		m.rpcFailed(ctx, err)
		return
	}
	for _, v := range m.cfg.Validators {
		s, err := m.chain.Status(ctx, v.Wallet)
		m.mu.Lock()
		if err != nil {
			m.readFails[v.Wallet]++
		} else {
			m.readFails[v.Wallet] = 0
		}
		fails := m.readFails[v.Wallet]
		m.mu.Unlock()
		if err != nil {
			// Keep this validator's open findings: an unread state is not a resolved one.
			m.log.Warn("validator state read failed", "validator", v.Name, "err", err)
			// The RPC answered the head read, so a state read that keeps failing
			// points at the contracts: moved by an upgrade, or a changed interface.
			if fails >= 3 {
				m.reconcile(ctx, "read:"+v.Wallet, []finding{{key: "status", severity: alert.Critical,
					title: fmt.Sprintf("%s: validator state unreadable", v.Name),
					body: fmt.Sprintf("%d reads in a row failed while the RPC itself answers, so the on-chain checks for this validator are blind (watching deployment %s). "+
						"genduty follows the deployment your node reports in /health once it is published in genlayer-networks; until then, or with contracts: set in the config, set the new addresses there and restart. Last error: %v", fails, m.chain.Network().Name, err)}})
			}
			continue
		}
		m.reconcile(ctx, "read:"+v.Wallet, nil)
		m.reconcile(ctx, "chain:"+v.Wallet, m.statusFindings(v, s))
	}
	if err := m.scanDuties(ctx, head); err != nil {
		m.rpcFailed(ctx, err)
		return
	}
	m.mu.Lock()
	m.rpcFails = 0
	m.mu.Unlock()
	m.reconcile(ctx, "rpc", nil)
}

func (m *Monitor) rpcFailed(ctx context.Context, err error) {
	m.mu.Lock()
	m.rpcFails++
	fails := m.rpcFails
	m.mu.Unlock()
	m.log.Warn("chain read failed", "err", err)
	if fails >= 3 {
		m.reconcile(ctx, "rpc", []finding{{key: "down", severity: alert.Warning,
			title: "Chain RPC failing",
			body:  fmt.Sprintf("%d chain reads in a row failed at %s. Last error: %v", fails, m.cfg.Contracts.RPC, err)}})
	}
}

// scanDuties reports missed duties since the last scanned block. The first run
// starts at the head: genduty does not replay history it was not running for.
func (m *Monitor) scanDuties(ctx context.Context, head uint64) error {
	m.mu.Lock()
	from := m.st.LastBlock + 1
	m.mu.Unlock()
	if from == 1 || from > head+1 {
		from = head
	}
	if from > head {
		return nil
	}
	wallets := make([]string, len(m.cfg.Validators))
	names := map[string]string{}
	for i, v := range m.cfg.Validators {
		wallets[i] = v.Wallet
		names[v.Wallet] = v.Name
	}
	duties, err := m.chain.Duties(ctx, wallets, from, head)
	if err != nil {
		return err
	}
	type tally struct {
		committed, replaced, leaderIdle int
		txs                             []string
	}
	per := map[string]*tally{}
	for _, d := range duties {
		t := per[d.Wallet]
		if t == nil {
			t = &tally{}
			per[d.Wallet] = t
		}
		switch d.Kind {
		case chain.Committed:
			t.committed++
		case chain.Replaced:
			t.replaced++
			t.txs = append(t.txs, d.TxID)
		case chain.LeaderIdle:
			t.leaderIdle++
			t.txs = append(t.txs, d.TxID)
		}
	}
	for _, w := range wallets {
		t := per[w]
		if t == nil {
			continue
		}
		m.log.Debug("duties", "validator", names[w], "committed", t.committed, "replaced", t.replaced, "leader_idle", t.leaderIdle, "from", from, "to", head)
		if t.replaced+t.leaderIdle == 0 {
			continue
		}
		var parts []string
		if t.replaced > 0 {
			parts = append(parts, fmt.Sprintf("%d vote(s) missed and handed to another validator", t.replaced))
		}
		if t.leaderIdle > 0 {
			parts = append(parts, fmt.Sprintf("%d leader turn(s) missed", t.leaderIdle))
		}
		if len(t.txs) > 5 {
			t.txs = append(t.txs[:5], "…")
		}
		m.send(ctx, alert.Message{Severity: alert.Warning,
			Title: fmt.Sprintf("%s: missed duty", names[w]),
			Body:  fmt.Sprintf("%s in blocks %d–%d (%d commits in the same span).\nTransactions: %s", strings.Join(parts, ", "), from, head, t.committed, strings.Join(t.txs, ", "))})
	}
	m.mu.Lock()
	m.st.LastBlock = head
	m.mu.Unlock()
	m.saveState()
	return nil
}

// ---------- releases ----------

func (m *Monitor) checkRelease(ctx context.Context) {
	latest, err := release.Latest(ctx)
	if err != nil {
		m.log.Warn("release check failed", "err", err)
		return
	}
	m.mu.Lock()
	known := m.st.Release
	m.mu.Unlock()
	switch {
	case known == "":
		m.log.Info("release baseline", "version", latest)
	case release.Compare(latest, known) > 0:
		body := fmt.Sprintf("Previous release %s.", known)
		if notes := release.Notes(ctx, latest); notes != "" {
			body += "\n\n" + notes
		}
		body += "\n\nChangelog: https://docs.genlayer.com/validators/changelog"
		m.send(ctx, alert.Message{Severity: alert.Info, Title: "GenLayer node " + latest + " released", Body: body})
	}
	if known != latest {
		m.mu.Lock()
		m.st.Release = latest
		m.mu.Unlock()
		m.saveState()
	}

	for _, v := range m.cfg.Validators {
		m.mu.Lock()
		running := m.nodeVersion[v.Wallet]
		m.mu.Unlock()
		var found []finding
		if running != "" && release.Compare(running, latest) < 0 {
			found = append(found, finding{key: "behind", severity: alert.Warning,
				title: fmt.Sprintf("%s: node %s is behind the latest release %s", v.Name, running, latest),
				body:  "Read the changelog before upgrading: some releases need a fresh database and a new stake."})
		}
		if running != "" {
			m.reconcile(ctx, "version:"+v.Wallet, found)
		}
	}
}

// ---------- deployments ----------

// followDeployment keeps the contract addresses on the deployment the nodes
// run. GenLayer publishes every deployment (Bradbury phases, Clarke, …) in
// genlayer-networks; a node reports its deployment's name in /health. When a
// node moves to another published deployment, genduty reads that one's
// contracts. A newly published deployment no node runs yet is announced once.
// Addresses set in the config are never replaced.
func (m *Monitor) followDeployment(ctx context.Context) {
	if m.cfg.ContractsPinned {
		return
	}
	deps, err := chain.Deployments(ctx)
	if err != nil || len(deps) == 0 {
		m.log.Warn("deployment index read failed", "err", err)
		return
	}
	cur := m.chain.Network()
	want := cur.Name
	m.mu.Lock()
	for _, v := range m.cfg.Validators {
		if n := m.nodeNetwork[v.Wallet]; n != "" {
			want = n
			break
		}
	}
	announced := m.st.Deployment
	m.mu.Unlock()

	for _, d := range deps {
		if d.Name != want {
			continue
		}
		next, err := chain.Contracts(ctx, d, cur)
		if err != nil {
			m.log.Warn("deployment book read failed", "deployment", d.Name, "err", err)
			break
		}
		if next.Name != cur.Name || next.Staking != cur.Staking || next.ConsensusMain != cur.ConsensusMain || next.Idleness != cur.Idleness {
			m.chain.SetNetwork(next)
			m.log.Info("contracts switched", "deployment", d.Name)
			m.send(ctx, alert.Message{Severity: alert.Info, Title: "Now watching GenLayer deployment " + d.Name,
				Body: fmt.Sprintf("The node runs %s, so genduty reads its contracts (from genlayer-networks):\nStaking %s\nConsensusMain %s\nIdleness %s\nPreviously: %s.",
					d.Name, next.Staking, next.ConsensusMain, next.Idleness, cur.Name)})
		}
		break
	}

	newest := deps[0].Name
	if newest != announced {
		if announced != "" && newest != want {
			m.send(ctx, alert.Message{Severity: alert.Info, Title: "New GenLayer deployment published: " + newest,
				Body: fmt.Sprintf("genduty keeps watching %s, the deployment your node reports, and switches once the node runs %s.", want, newest)})
		}
		m.mu.Lock()
		m.st.Deployment = newest
		m.mu.Unlock()
		m.saveState()
	}
}

// findDeployment switches to the newest published deployment if the wallet is
// a validator there, and reports whether it is. Older deployments (the
// Bradbury phases, Asimov) are never tried: they are retired, and a wallet
// found only there must not be watched on dead contracts.
func (m *Monitor) findDeployment(ctx context.Context, wallet string) bool {
	deps, err := chain.Deployments(ctx)
	if err != nil || len(deps) == 0 {
		return false
	}
	cur := m.chain.Network()
	next, err := chain.Contracts(ctx, deps[0], cur)
	if err != nil {
		return false
	}
	m.chain.SetNetwork(next)
	if _, err := m.chain.Status(ctx, wallet); err != nil {
		m.chain.SetNetwork(cur)
		return false
	}
	m.log.Info("contracts from published deployment", "deployment", deps[0].Name)
	return true
}

// Validate reads every configured wallet once, so a typo fails at start
// instead of surfacing later as a vague alert. A validator without a name in
// the config takes the moniker it set on chain, else the start of its wallet.
func (m *Monitor) Validate(ctx context.Context) error {
	for i := range m.cfg.Validators {
		v := &m.cfg.Validators[i]
		if _, err := m.chain.Status(ctx, v.Wallet); err != nil {
			// The built-in addresses may be out of date: try the published
			// deployments, newest first, before calling the wallet wrong.
			if m.cfg.ContractsPinned || !m.findDeployment(ctx, v.Wallet) {
				return fmt.Errorf("validator %s: %w", v.Wallet, err)
			}
		}
		if v.Name == "" {
			if name, err := m.chain.Moniker(ctx, v.Wallet); err == nil && name != "" {
				v.Name = name
			} else {
				v.Name = v.Wallet[:10]
			}
		}
	}
	return nil
}

// ---------- loops ----------

func every(ctx context.Context, d time.Duration, f func(context.Context)) {
	t := time.NewTicker(d)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			f(ctx)
		}
	}
}

// Run starts every check loop and blocks until ctx ends.
func (m *Monitor) Run(ctx context.Context) {
	nodes := func(ctx context.Context) {
		for _, v := range m.cfg.Validators {
			m.checkNode(ctx, v)
		}
	}
	// The node pass goes first so the release check already knows which versions run.
	nodes(ctx)
	var wg sync.WaitGroup
	start := func(d time.Duration, f func(context.Context)) {
		wg.Add(1)
		go func() { defer wg.Done(); f(ctx); every(ctx, d, f) }()
	}
	wg.Add(1)
	go func() { defer wg.Done(); every(ctx, m.cfg.Intervals.Node, nodes) }()
	start(m.cfg.Intervals.Release, m.followDeployment)
	start(m.cfg.Intervals.Chain, m.checkChain)
	if *m.cfg.Releases {
		start(m.cfg.Intervals.Release, m.checkRelease)
	}
	wg.Wait()
}
