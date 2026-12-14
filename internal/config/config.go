// Package config loads and validates genduty's YAML configuration.
package config

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/kynraze/genduty/internal/alert"
	"github.com/kynraze/genduty/internal/chain"
)

type Config struct {
	// Network is a preset name ("clarke"); fields under Contracts override it.
	Network   string        `yaml:"network"`
	Contracts chain.Network `yaml:"contracts"`

	Validators []Validator `yaml:"validators"`
	Alerts     Alerts      `yaml:"alerts"`
	Intervals  Intervals   `yaml:"intervals"`

	// Releases turns the new-release watch on (default true).
	Releases *bool `yaml:"releases"`
	// StateFile keeps the last scanned block and the last seen release across restarts.
	StateFile string `yaml:"state_file"`
	// PrimeGrace is how long into an epoch a validator may stay unprimed before an alert.
	PrimeGrace time.Duration `yaml:"prime_grace"`
	// NodeDownAfter is how many failed /health reads in a row raise "ops endpoint unreachable".
	NodeDownAfter int `yaml:"node_down_after"`
	// NodeWarningAfter is how long a /health condition must stay in "warning"
	// before it alerts (default 30m), so a short spike does not page anyone.
	// Degraded and unavailable alert at once.
	NodeWarningAfter time.Duration `yaml:"node_warning_after"`

	// ContractsPinned is set when the config names contract addresses itself;
	// genduty then never switches them to a newly published deployment.
	ContractsPinned bool `yaml:"-"`
}

type Validator struct {
	Name   string `yaml:"name"`
	Wallet string `yaml:"wallet"`
	// Ops is the node's operations endpoint, e.g. http://127.0.0.1:9153. Optional:
	// without it genduty watches only what the chain shows.
	Ops string `yaml:"ops"`
}

// Channel is what every alert channel shares.
type Channel struct {
	// Enabled turns the channel on or off (yes/no). A channel block without it is on.
	Enabled *bool `yaml:"enabled"`
	// MinSeverity drops lighter messages: info, warning or critical.
	MinSeverity string `yaml:"min_severity"`
	min         alert.Severity
}

// On reports whether the channel is configured and enabled.
func (c *Channel) On() bool { return c != nil && (c.Enabled == nil || *c.Enabled) }

// Min is the lightest severity the channel receives.
func (c *Channel) Min() alert.Severity { return c.min }

type Telegram struct {
	Channel `yaml:",inline"`
	Token   string `yaml:"token"`
	// ChatID is a user, a group, a supergroup (-100…) or a channel (-100… or @name).
	ChatID string `yaml:"chat_id"`
	// ThreadID posts into one topic of a forum group.
	ThreadID int64 `yaml:"thread_id"`
	// Commands answers /status from this chat (default yes). The bot must not be
	// read by any other program: Telegram gives each bot's updates to one reader.
	Commands *bool `yaml:"commands"`
}

// CommandsOn reports whether /status is answered.
func (t *Telegram) CommandsOn() bool { return t.Commands == nil || *t.Commands }

type Discord struct {
	Channel `yaml:",inline"`
	Webhook string `yaml:"webhook"`
}

type PagerDuty struct {
	Channel `yaml:",inline"`
	// RoutingKey is the integration key of an Events API v2 service integration.
	RoutingKey string `yaml:"routing_key"`
}

type Gotify struct {
	Channel `yaml:",inline"`
	URL     string `yaml:"url"`
	// Token is a Gotify application token.
	Token string `yaml:"token"`
}

type Alerts struct {
	Telegram  *Telegram  `yaml:"telegram"`
	Discord   *Discord   `yaml:"discord"`
	PagerDuty *PagerDuty `yaml:"pagerduty"`
	Gotify    *Gotify    `yaml:"gotify"`
	// ReminderSet repeats an alert that is still open after this long (0s = never, unset = 2h).
	ReminderSet *time.Duration `yaml:"reminder"`
	Reminder    time.Duration  `yaml:"-"`
}

type Intervals struct {
	Node    time.Duration `yaml:"node"`
	Chain   time.Duration `yaml:"chain"`
	Release time.Duration `yaml:"release"`
}

var address = regexp.MustCompile(`^0x[0-9a-fA-F]{40}$`)

// expandEnv lets secrets live in the environment: token: ${TELEGRAM_TOKEN}.
func expandEnv(s string) string { return os.ExpandEnv(s) }

// Load reads, defaults and validates a config file.
func Load(path string) (*Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var c Config
	dec := yaml.NewDecoder(strings.NewReader(string(raw)))
	dec.KnownFields(true)
	if err := dec.Decode(&c); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if err := c.finish(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &c, nil
}

func (c *Config) finish() error {
	if c.Network == "" {
		c.Network = "clarke"
	}
	preset, ok := chain.Presets[c.Network]
	if !ok && c.Contracts.Staking == "" {
		return fmt.Errorf("unknown network %q: use a preset (clarke) or set contracts", c.Network)
	}
	o := c.Contracts
	c.ContractsPinned = o.Staking != "" || o.ConsensusMain != "" || o.Idleness != ""
	if o.RPC != "" {
		preset.RPC = o.RPC
	}
	preset.RPCBackup = o.RPCBackup
	if o.Staking != "" {
		preset.Staking = o.Staking
	}
	if o.ConsensusMain != "" {
		preset.ConsensusMain = o.ConsensusMain
	}
	if o.Idleness != "" {
		preset.Idleness = o.Idleness
	}
	preset.Name = c.Network
	c.Contracts = preset

	var errs []error
	if c.Contracts.RPC == "" {
		errs = append(errs, errors.New("contracts.rpc is empty"))
	}
	for name, a := range map[string]string{"staking": c.Contracts.Staking, "consensus_main": c.Contracts.ConsensusMain, "idleness": c.Contracts.Idleness} {
		if !address.MatchString(a) {
			errs = append(errs, fmt.Errorf("contracts.%s: %q is not an address", name, a))
		}
	}
	if len(c.Validators) == 0 {
		errs = append(errs, errors.New("validators: list at least one"))
	}
	seen := map[string]bool{}
	for i := range c.Validators {
		v := &c.Validators[i]
		v.Wallet = strings.ToLower(strings.TrimSpace(v.Wallet))
		if !address.MatchString(v.Wallet) {
			errs = append(errs, fmt.Errorf("validators[%d].wallet: %q is not an address", i, v.Wallet))
		}
		if seen[v.Wallet] {
			errs = append(errs, fmt.Errorf("validators[%d]: wallet listed twice", i))
		}
		seen[v.Wallet] = true
		v.Ops = strings.TrimRight(expandEnv(v.Ops), "/")
	}

	a := &c.Alerts
	severity := func(ch *Channel, name string, def alert.Severity) {
		ch.min = def
		if ch.MinSeverity != "" {
			s, ok := alert.ParseSeverity(ch.MinSeverity)
			if !ok {
				errs = append(errs, fmt.Errorf("alerts.%s.min_severity: %q is not info, warning or critical", name, ch.MinSeverity))
			}
			ch.min = s
		}
	}
	if t := a.Telegram; t != nil && t.On() {
		severity(&t.Channel, "telegram", alert.Info)
		t.Token, t.ChatID = expandEnv(t.Token), expandEnv(t.ChatID)
		if t.Token == "" || t.ChatID == "" {
			errs = append(errs, errors.New("alerts.telegram needs token and chat_id"))
		}
	}
	if d := a.Discord; d != nil && d.On() {
		severity(&d.Channel, "discord", alert.Info)
		d.Webhook = expandEnv(d.Webhook)
		if !strings.HasPrefix(d.Webhook, "https://") {
			errs = append(errs, errors.New("alerts.discord.webhook must be an https URL"))
		}
	}
	if p := a.PagerDuty; p != nil && p.On() {
		// Paging is for what needs someone now: critical by default.
		severity(&p.Channel, "pagerduty", alert.Critical)
		p.RoutingKey = expandEnv(p.RoutingKey)
		if p.RoutingKey == "" {
			errs = append(errs, errors.New("alerts.pagerduty needs routing_key"))
		}
	}
	if g := a.Gotify; g != nil && g.On() {
		severity(&g.Channel, "gotify", alert.Info)
		g.URL, g.Token = strings.TrimRight(expandEnv(g.URL), "/"), expandEnv(g.Token)
		if !strings.HasPrefix(g.URL, "https://") && !strings.HasPrefix(g.URL, "http://") {
			errs = append(errs, errors.New("alerts.gotify.url must be an http(s) URL"))
		}
		if g.Token == "" {
			errs = append(errs, errors.New("alerts.gotify needs token"))
		}
	}
	a.Reminder = 2 * time.Hour
	if a.ReminderSet != nil {
		a.Reminder = *a.ReminderSet
	}

	def := func(d *time.Duration, v, floor time.Duration, name string) {
		if *d == 0 {
			*d = v
		}
		if *d < floor {
			errs = append(errs, fmt.Errorf("intervals.%s: at least %s", name, floor))
		}
	}
	def(&c.Intervals.Node, 30*time.Second, 5*time.Second, "node")
	def(&c.Intervals.Chain, time.Minute, 15*time.Second, "chain")
	def(&c.Intervals.Release, time.Hour, 10*time.Minute, "release")
	if c.Releases == nil {
		on := true
		c.Releases = &on
	}
	if c.StateFile == "" {
		c.StateFile = "genduty-state.json"
	}
	if c.PrimeGrace == 0 {
		c.PrimeGrace = time.Hour
	}
	if c.NodeDownAfter == 0 {
		c.NodeDownAfter = 3
	}
	if c.NodeWarningAfter == 0 {
		c.NodeWarningAfter = 30 * time.Minute
	}
	return errors.Join(errs...)
}
