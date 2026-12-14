// Package chain reads a GenLayer validator's on-chain state and duty events
// from the public chain RPC. Nothing here needs access to the validator's node.
package chain

import (
	"context"
	"encoding/json"
	"fmt"
	"math/big"
	"strings"
	"sync"
	"time"

	"github.com/kynraze/genduty/internal/abi"
	"github.com/kynraze/genduty/internal/rpc"
)

// Network holds the RPC and the protocol contracts genduty reads.
type Network struct {
	Name string `yaml:"name"`
	RPC  string `yaml:"rpc"`
	// RPCBackup is tried in order when RPC fails or rate-limits.
	RPCBackup     []string `yaml:"rpc_backup"`
	Staking       string   `yaml:"staking"`
	ConsensusMain string   `yaml:"consensus_main"`
	Idleness      string   `yaml:"idleness"`
}

// Presets are the deployments genduty knows. Addresses come from
// genlayerlabs/genlayer-networks (clarke/README.md).
var Presets = map[string]Network{
	"clarke": {
		Name:          "clarke",
		RPC:           "https://rpc.testnet-chain.genlayer.com",
		Staking:       "0x711d111510Af2Bb35c3929b709677a1E9f8ffce2",
		ConsensusMain: "0xa44222E0beDaB12329557499ae6E555b1c9D02ee",
		Idleness:      "0x86e53f1775BdC173468D4fA2d87154dbbB0889F2",
	},
}

// Status is a validator's standing in the current epoch.
type Status struct {
	Epoch      uint64
	EpochStart time.Time // zero when the contract did not answer
	// BannedUntil is the epoch a ban lasts to; zero when not banned.
	BannedUntil uint64
	PrimedEpoch uint64
	SelfStake   *big.Int // wei
	Delegated   *big.Int // wei
	MinStake    *big.Int // wei
	Selectable  bool
	Quarantined bool
	Strikes     uint64
	StrikesMax  uint64
}

// Primed reports whether the validator is primed for the open epoch.
func (s Status) Primed() bool { return s.PrimedEpoch >= s.Epoch }

type Reader struct {
	mu  sync.Mutex
	net Network
	rpc *rpc.Client
}

func NewReader(net Network, client *rpc.Client) *Reader { return &Reader{net: net, rpc: client} }

// Network is the deployment the reader reads now.
func (r *Reader) Network() Network {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.net
}

// SetNetwork points the reader at another deployment, e.g. after an upgrade.
func (r *Reader) SetNetwork(n Network) {
	r.mu.Lock()
	r.net = n
	r.mu.Unlock()
}

func ethCallResult(r rpc.Result) (string, error) {
	if r.Err != nil {
		return "", r.Err
	}
	var s string
	if err := json.Unmarshal(r.Raw, &s); err != nil {
		return "", err
	}
	return s, nil
}

func word(data string, i int) ([]byte, error) {
	w, err := abi.Words(data)
	if err != nil {
		return nil, err
	}
	if len(w) <= i {
		return nil, fmt.Errorf("short return data")
	}
	return w[i], nil
}

func allZero(words [][]byte) bool {
	for _, w := range words {
		for _, b := range w {
			if b != 0 {
				return false
			}
		}
	}
	return true
}

func hasAddress(list []string, addr string) bool {
	for _, a := range list {
		if strings.EqualFold(a, addr) {
			return true
		}
	}
	return false
}

// Status reads the validator's state in two batched round trips.
func (r *Reader) Status(ctx context.Context, wallet string) (Status, error) {
	n := r.Network()
	view, err := abi.Call("validatorView(address)", wallet)
	if err != nil {
		return Status{}, err
	}
	first, err := r.rpc.Batch(ctx, []rpc.Req{
		rpc.EthCall(n.Staking, abi.MustCall("epoch()")),
		rpc.EthCall(n.Staking, view),
		rpc.EthCall(n.Staking, abi.MustCall("selectableValidators()")),
		rpc.EthCall(n.Staking, abi.MustCall("getValidatorQuarantineList()")),
		rpc.EthCall(n.Staking, abi.MustCall("validatorMinStake()")),
		rpc.EthCall(n.Staking, abi.MustCall("epochOdd()")),
		rpc.EthCall(n.Staking, abi.MustCall("epochEven()")),
		rpc.EthCall(n.Idleness, abi.MustCall("strikesMax()")),
	})
	if err != nil {
		return Status{}, err
	}
	data := make([]string, len(first))
	for i, res := range first {
		if data[i], err = ethCallResult(res); err != nil && i < 5 {
			return Status{}, fmt.Errorf("staking read %d: %w", i, err)
		}
	}

	var s Status
	w, err := word(data[0], 0)
	if err != nil {
		return s, fmt.Errorf("epoch: %w", err)
	}
	if s.Epoch, err = abi.Uint64(w); err != nil {
		return s, err
	}
	// validatorView: (eBanned, ePrimed, vStake, vShares, dStake, dShares, vDeposit, vWithdrawal, hasUnclaimedRewards)
	vw, err := abi.Words(data[1])
	if err != nil || len(vw) < 9 {
		return s, fmt.Errorf("validatorView: unexpected answer (is %s a validator wallet?)", wallet)
	}
	// An address that never joined reads as all zeros rather than failing.
	if allZero(vw) {
		return s, fmt.Errorf("%s is not a validator wallet on %s (it has no stake and was never primed)", wallet, n.Name)
	}
	if s.BannedUntil, err = abi.Uint64(vw[0]); err != nil {
		return s, err
	}
	if s.PrimedEpoch, err = abi.Uint64(vw[1]); err != nil {
		return s, err
	}
	s.SelfStake, s.Delegated = abi.Uint(vw[2]), abi.Uint(vw[4])
	selectable, err := abi.AddressArray(data[2])
	if err != nil {
		return s, fmt.Errorf("selectableValidators: %w", err)
	}
	s.Selectable = hasAddress(selectable, wallet)
	quarantined, err := abi.AddressArray(data[3])
	if err != nil {
		return s, fmt.Errorf("getValidatorQuarantineList: %w", err)
	}
	s.Quarantined = hasAddress(quarantined, wallet)
	if w, err = word(data[4], 0); err != nil {
		return s, fmt.Errorf("validatorMinStake: %w", err)
	}
	s.MinStake = abi.Uint(w)
	// The open epoch's record sits in one of two slots by parity; its first field is the start time.
	slot := data[5]
	if s.Epoch%2 == 0 {
		slot = data[6]
	}
	if w, err := word(slot, 0); err == nil {
		if t, err := abi.Uint64(w); err == nil && t > 0 {
			s.EpochStart = time.Unix(int64(t), 0)
		}
	}
	if w, err := word(data[7], 0); err == nil {
		s.StrikesMax, _ = abi.Uint64(w)
	}

	strikes, err := abi.Call("strikesPerEpoch(address,uint256)", wallet, s.Epoch)
	if err != nil {
		return s, err
	}
	var out string
	if err := r.rpc.Call(ctx, &out, "eth_call", map[string]string{"to": n.Idleness, "data": strikes}, "latest"); err != nil {
		return s, fmt.Errorf("strikesPerEpoch: %w", err)
	}
	if w, err := word(out, 0); err == nil {
		s.Strikes, _ = abi.Uint64(w)
	}
	return s, nil
}

// Moniker is the name the validator set on chain (its wallet's getIdentity), or "".
func (r *Reader) Moniker(ctx context.Context, wallet string) (string, error) {
	var out string
	err := r.rpc.Call(ctx, &out, "eth_call", map[string]string{"to": wallet, "data": abi.MustCall("getIdentity()")}, "latest")
	if err != nil {
		return "", err
	}
	name, err := abi.TupleString(out, 0)
	return strings.TrimSpace(name), err
}

// Duty kinds found in ConsensusMain's events.
const (
	Committed  = "committed"   // VoteCommitted: the validator committed its vote
	Revealed   = "revealed"    // VoteRevealed: the validator revealed its vote
	Replaced   = "replaced"    // ValidatorReplaced: the validator was idle and replaced (a missed vote)
	LeaderIdle = "leader_idle" // LeaderIdlenessProcessed: the validator was leader and did not act
	Activated  = "activated"   // TransactionActivated: the validator was picked as leader
)

var dutyTopics = map[string]string{
	abi.Topic("VoteCommitted(bytes32,address,bool)"):                Committed,
	abi.Topic("VoteRevealed(bytes32,address,uint8,bool,uint8)"):     Revealed,
	abi.Topic("ValidatorReplaced(bytes32,address,address,uint256)"): Replaced,
	abi.Topic("LeaderIdlenessProcessed(bytes32,address,address)"):   LeaderIdle,
	abi.Topic("TransactionActivated(bytes32,address)"):              Activated,
}

// Duty is one event naming a watched validator.
type Duty struct {
	Kind   string
	Wallet string // lower-case
	TxID   string // the GenLayer transaction id (topic1)
	Block  uint64
}

// maxRange bounds one eth_getLogs call.
const maxRange = 5000

// Duties returns the duty events naming any of wallets in blocks [from, to].
// In all five events the validator is the indexed second topic.
func (r *Reader) Duties(ctx context.Context, wallets []string, from, to uint64) ([]Duty, error) {
	topics := make([]string, 0, len(dutyTopics))
	for t := range dutyTopics {
		topics = append(topics, t)
	}
	who := make([]string, len(wallets))
	for i, w := range wallets {
		who[i] = abi.AddressTopic(w)
	}
	var out []Duty
	for start := from; start <= to; start += maxRange {
		end := min(start+maxRange-1, to)
		logs, err := r.rpc.Logs(ctx, r.Network().ConsensusMain, start, end, [][]string{topics, nil, who})
		if err != nil {
			return nil, err
		}
		for _, l := range logs {
			if len(l.Topics) < 3 {
				continue
			}
			kind, ok := dutyTopics[strings.ToLower(l.Topics[0])]
			if !ok {
				continue
			}
			block, _ := rpc.Hex(l.BlockNumber)
			out = append(out, Duty{Kind: kind, Wallet: "0x" + strings.ToLower(l.Topics[2][26:]), TxID: l.Topics[1], Block: block})
		}
	}
	return out, nil
}
