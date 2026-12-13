package monitor

import (
	"context"
	"fmt"
	"io"
	"sort"
	"time"

	"github.com/kynraze/genduty/internal/chain"
	"github.com/kynraze/genduty/internal/node"
	"github.com/kynraze/genduty/internal/release"
)

// Report runs every check once and prints what it sees, without sending
// alerts or touching the state file. Use it to verify a config.
func (m *Monitor) Report(ctx context.Context, w io.Writer) error {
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
	wallets := make([]string, len(m.cfg.Validators))
	for i, v := range m.cfg.Validators {
		wallets[i] = v.Wallet
	}
	duties, dutyErr := m.chain.Duties(ctx, wallets, from, head)

	for _, v := range m.cfg.Validators {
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
			}
		}
	}
	return nil
}
