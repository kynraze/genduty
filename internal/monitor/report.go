package monitor

import (
	"context"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/kynraze/genduty/internal/alert"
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
		return fmt.Errorf("chain RPC: %w", err)
	}
	latest, relErr := release.Latest(ctx)
	rel := latest
	if relErr != nil {
		rel = "unknown"
	}
	fmt.Fprintf(w, "📡 GenLayer %s · block %s · latest node %s\n", m.chain.Network().Name, grouped(strconv.FormatUint(head, 10)), rel)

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
				open = append(open, []string{"🔵", "🟡", "🔴"}[sevRank(inc.severity)]+" "+inc.title)
				break
			}
		}
	}
	m.mu.Unlock()
	sort.Strings(open)
	if len(open) > 0 {
		fmt.Fprintf(w, "\n🚨 Open alerts (%d)\n", len(open))
		for _, o := range open {
			fmt.Fprintln(w, o)
		}
	}

	for _, v := range picked {
		var b strings.Builder
		worst := 0 // 0 ok, 1 warning, 2 critical: picks the validator's dot
		bump := func(n int) {
			if n > worst {
				worst = n
			}
		}
		line := func(format string, a ...any) { fmt.Fprintf(&b, format+"\n", a...) }

		s, err := m.chain.Status(ctx, v.Wallet)
		if err != nil {
			bump(2)
			line("⛔ Chain read failed: %v", err)
		} else {
			started := ""
			if !s.EpochStart.IsZero() {
				started = " · started " + strings.TrimSuffix(time.Since(s.EpochStart).Round(time.Minute).String(), "0s") + " ago"
			}
			line("🗓 Epoch %d%s", s.Epoch, started)
			var flags []string
			switch {
			case s.BannedUntil > 0 && s.BannedUntil >= s.Epoch:
				flags = append(flags, fmt.Sprintf("⛔ Banned until epoch %d", s.BannedUntil))
			case s.Quarantined:
				flags = append(flags, "⛔ Quarantined")
			}
			flags = append(flags, mark(s.Primed(), "Primed", fmt.Sprintf("Not primed (last %d)", s.PrimedEpoch)), mark(s.Selectable, "Selectable", "Not selectable"))
			line("%s", strings.Join(flags, " · "))
			line("💰 %s self · %s delegated · min %s", gen(s.SelfStake), gen(s.Delegated), gen(s.MinStake))
			line("⚡ Strikes %d/%d", s.Strikes, s.StrikesMax)
			for _, f := range m.statusFindings(v, s) {
				bump(sevRank(f.severity))
			}
		}

		if dutyErr != nil {
			line("🗳 Duties: read failed: %v", dutyErr)
		} else {
			count := map[string]int{}
			for _, d := range duties {
				if d.Wallet == v.Wallet {
					count[d.Kind]++
				}
			}
			missed := count[chain.Replaced] + count[chain.LeaderIdle]
			if missed > 0 {
				bump(1)
			}
			line("🗳 Last %s blocks: %d votes · %d leader picks · %s", grouped(strconv.FormatUint(head-from, 10)),
				count[chain.Committed], count[chain.Activated],
				mark(missed == 0, "nothing missed", fmt.Sprintf("%d votes, %d leader turns missed", count[chain.Replaced], count[chain.LeaderIdle])))
		}

		var h node.Health
		if v.Ops != "" {
			h, err = node.FetchHealth(ctx, v.Ops)
		}
		switch {
		case v.Ops == "":
			line("🖥 Node: no ops URL (chain checks only)")
		case err != nil:
			bump(2)
			line("🖥 Node: ⛔ unreachable: %v", err)
		default:
			line("🖥 Node %s · GenVM %s", h.NodeVersion, h.GenVMVersion)
			if relErr == nil && release.Compare(h.NodeVersion, latest) < 0 {
				bump(1)
				line("⬆️ Behind the latest release %s", latest)
			}
			names := make([]string, 0, len(h.Conditions))
			for n := range h.Conditions {
				names = append(names, n)
			}
			sort.Strings(names)
			for _, n := range names {
				c := h.Conditions[n]
				if c.State == "healthy" {
					continue
				}
				icon := "❔"
				switch c.State {
				case "warning":
					icon = "⚠️"
					bump(1)
				case "degraded", "unavailable":
					icon = "⛔"
					bump(2)
				}
				reason := ""
				if c.Reason != "" {
					reason = " (" + c.Reason + ")"
				}
				line("%s %s: %s%s", icon, n, c.State, reason)
				if f := c.DetailFacts(); len(f) > 0 {
					line("   %s", strings.Join(f, " · "))
				}
			}
		}

		fmt.Fprintf(w, "\n%s %s\n%s\n%s", []string{"🟢", "🟡", "🔴"}[worst], v.Name, v.Wallet, b.String())
	}
	return nil
}

func mark(ok bool, yes, no string) string {
	if ok {
		return "✅ " + yes
	}
	return "❌ " + no
}

func sevRank(s alert.Severity) int {
	switch s {
	case alert.Critical:
		return 2
	case alert.Warning:
		return 1
	}
	return 0
}

// grouped puts thousands separators into the integer part of a decimal string.
func grouped(s string) string {
	frac := ""
	if i := strings.IndexByte(s, '.'); i >= 0 {
		s, frac = s[:i], s[i:]
	}
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s + frac
}
