package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/kynraze/genduty/internal/alert"
)

func load(t *testing.T, body string) (*Config, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return Load(path)
}

const validators = `
validators:
  - name: v
    wallet: "0x6d9e60f4851d0cE94F68aC2e3e5daB22b9c43b91"
`

func TestChannels(t *testing.T) {
	t.Setenv("GD_TOKEN", "123:abc")
	c, err := load(t, validators+`
alerts:
  reminder: 0s
  telegram:
    enabled: yes
    token: ${GD_TOKEN}
    chat_id: "-1001234567890"
    thread_id: 7
  discord:
    enabled: no
    webhook: not-a-url
  pagerduty:
    routing_key: abc
  gotify:
    enabled: yes
    url: https://push.example.org/
    token: tok
    min_severity: warning
`)
	if err != nil {
		t.Fatal(err)
	}
	a := c.Alerts
	if !a.Telegram.On() || a.Telegram.Token != "123:abc" || a.Telegram.ThreadID != 7 || a.Telegram.Min() != alert.Info {
		t.Fatalf("telegram %+v", a.Telegram)
	}
	if a.Discord.On() {
		t.Fatal("enabled: no left discord on (and its bad webhook must not be checked)")
	}
	if !a.PagerDuty.On() || a.PagerDuty.Min() != alert.Critical {
		t.Fatalf("pagerduty without enabled should be on, critical by default: %+v", a.PagerDuty)
	}
	if a.Gotify.URL != "https://push.example.org" || a.Gotify.Min() != alert.Warning {
		t.Fatalf("gotify %+v", a.Gotify)
	}
	if a.Reminder != 0 {
		t.Fatalf("reminder 0s should turn reminders off, got %s", a.Reminder)
	}
}

func TestDefaultsAndErrors(t *testing.T) {
	c, err := load(t, validators)
	if err != nil {
		t.Fatal(err)
	}
	if c.Alerts.Reminder != 2*time.Hour || c.Contracts.Staking == "" || c.Intervals.Chain != time.Minute {
		t.Fatalf("defaults %+v", c)
	}
	for name, body := range map[string]string{
		"bad severity":  validators + "alerts:\n  telegram:\n    token: x\n    chat_id: y\n    min_severity: loud\n",
		"missing key":   validators + "alerts:\n  pagerduty:\n    enabled: yes\n",
		"gotify no url": validators + "alerts:\n  gotify:\n    token: t\n",
		"unknown field": validators + "alerts:\n  slack:\n    webhook: x\n",
		"bad wallet":    "validators:\n  - wallet: 0x12\n",
		"no validators": "network: clarke\n",
	} {
		if _, err := load(t, body); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
