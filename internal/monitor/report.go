package monitor

import (
	"context"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"github.com/kynraze/genduty/internal/chain"
	"github.com/kynraze/genduty/internal/config"
	"github.com/kynraze/genduty/internal/node"
	"github.com/kynraze/genduty/internal/release"
)

// Command answers a chat command. Unknown commands get no answer: a group may
// hold other bots whose commands are not genduty's.
func (m *Monitor) Command(ctx context.Context, cmd, args string) string {
	switch cmd {
	case "status":
		ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
		defer cancel()
		var b strings.Builder
		if err := m.Report(ctx, &b, args); err != nil {
			return "status failed: " + err.Error()
		}
		return b.String()
	case "help", "start":
		names := make([]string, len(m.cfg.Validators))
		for i, v := range m.cfg.Validators {
			names[i] = v.Name
		}
		return "genduty commands:\n/status: every validator\n/status <name>: one validator\n\nWatching: " + strings.Join(names, ", ")
	}
	return ""
}

// Report runs every check once and prints what it sees, without sending
// alerts or touching the state file. Use it to verify a config. only limits it
// to one validator, by name or wallet; empty means all.
func (m *Monitor) Report(ctx context.Context, w io.Writer, only string) error {
	var picked []config.Validator
	for _, v := range m.cfg.Validators {
		if only == "" || strings.EqualFold(v.Name, only) || strings.EqualFold(v.Wallet, only) {
			picked = append(picked, v)
		}
	}
	if len(picked) == 0 {
		names := make([]string, len(m.cfg.Validators))
		for i, v := range m.cfg.Validators {
			names[i] = v.Name
		}
		return fmt.Errorf("no validator %q; watching: %s", only, strings.Join(names, ", "))
	}
	head, err := m.rpc.BlockNumber(ctx)
	if err != nil {
		return fmt.Errorf("chain RPC %s: %w", m.cfg.Contracts.RPC, err)
	}
	fmt.Fprintf(w, "network %s · rpc %s · head %d\n", m.cfg.Contracts.Name, m.cfg.Contracts.RPC, head)
	latest, relErr := release.Latest(ctx)
	if relErr != nil {
		fmt.Fprintf(w, "latest release: unknown (%v)\n", relErr)
	} else {
		fmt.Fprintf(w, "latest release: %s\n", latest)
	}

	const window = 20000
	from := uint64(0)
	if head > window {
		from = head - window
	}
	wallets := make([]string, len(picked))
	for i, v := range picked {
		wallets[i] = v.Wallet
	}
	duties, dutyErr := m.chain.Duties(ctx, wallets, from, head)

	// Alerts open right now (empty in -once mode, where nothing has run yet).
	m.mu.Lock()
	var open []string
	for key, inc := range m.open {
		for _, v := range picked {
			if strings.Contains(key, v.Wallet) || !strings.Contains(key, "0x") {
				open = append(open, fmt.Sprintf("[%s] %s", inc.severity, inc.title))
				break
			}
		}
	}
	m.mu.Unlock()
	sort.Strings(open)
	if len(open) > 0 {
		fmt.Fprintf(w, "open alerts: %d\n", len(open))
		for _, o := range open {
			fmt.Fprintln(w, "  ! "+o)
		}
	}

	for _, v := range picked {
		fmt.Fprintf(w, "\n%s (%s)\n", v.Name, v.Wallet)
		s, err := m.chain.Status(ctx, v.Wallet)
		if err != nil {
			fmt.Fprintf(w, "  chain: error: %v\n", err)
		} else {
			started := "?"
			if !s.EpochStart.IsZero() {
				started = time.Since(s.EpochStart).Round(time.Minute).String() + " ago"
			}
			fmt.Fprintf(w, "  epoch %d (started %s) · primed %d · selectable %v · quarantined %v · banned until %d\n",
				s.Epoch, started, s.PrimedEpoch, s.Selectable, s.Quarantined, s.BannedUntil)
			fmt.Fprintf(w, "  stake self %s · delegated %s · minimum %s · strikes %d of %d\n",
				gen(s.SelfStake), gen(s.Delegated), gen(s.MinStake), s.Strikes, s.StrikesMax)
			for _, f := range m.statusFindings(v, s) {
				fmt.Fprintf(w, "  ! [%s] %s\n", f.severity, f.title)
			}
		}

		if dutyErr != nil {
			fmt.Fprintf(w, "  duties: error: %v\n", dutyErr)
		} else {
			count := map[string]int{}
			for _, d := range duties {
				if d.Wallet == v.Wallet {
					count[d.Kind]++
				}
			}
			fmt.Fprintf(w, "  last %d blocks: %d committed · %d revealed · %d leader picks · %d votes missed · %d leader turns missed\n",
				head-from, count[chain.Committed], count[chain.Revealed], count[chain.Activated], count[chain.Replaced], count[chain.LeaderIdle])
		}

		if v.Ops == "" {
			fmt.Fprintln(w, "  node: no ops URL configured (chain checks only)")
			continue
		}
		h, err := node.FetchHealth(ctx, v.Ops)
		if err != nil {
			fmt.Fprintf(w, "  node: error: %v\n", err)
			continue
		}
		fmt.Fprintf(w, "  node %s · status %s · network %s · genvm %s\n", h.NodeVersion, h.Status, h.Network, h.GenVMVersion)
		if relErr == nil && release.Compare(h.NodeVersion, latest) < 0 {
			fmt.Fprintf(w, "  ! node is behind the latest release %s\n", latest)
		}
		names := make([]string, 0, len(h.Conditions))
		for n := range h.Conditions {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range names {
			if c := h.Conditions[n]; c.State != "healthy" {
				fmt.Fprintf(w, "  · %s: %s %s\n", n, c.State, c.Reason)
				if d := c.DetailText(); d != "" {
					fmt.Fprintln(w, "    "+strings.ReplaceAll(d, "\n", "\n    "))
				}
			}
		}
	}
	return nil
}
