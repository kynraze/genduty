package release

import "testing"

func TestHighest(t *testing.T) {
	got := Highest([]string{
		"genlayer-node/bin/amd64/v0.5.9/",
		"genlayer-node/bin/amd64/v0.6.1/",
		"genlayer-node/bin/amd64/v0.6.0/",
		"genlayer-node/bin/amd64/v0.10.0-rc1/",
		"genlayer-node/bin/amd64/latest/",
	})
	if got != "v0.6.1" {
		t.Fatalf("Highest = %q", got)
	}
}

func TestCompare(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"v0.6.1", "v0.6.1", 0},
		{"v0.6.1", "v0.6.2", -1},
		{"v0.10.0", "v0.9.9", 1},
		{"v0.6.1-rc2", "v0.6.1", 0},
	}
	for _, c := range cases {
		if got := Compare(c.a, c.b); got != c.want {
			t.Errorf("Compare(%s, %s) = %d, want %d", c.a, c.b, got, c.want)
		}
	}
}

func TestLead(t *testing.T) {
	md := "# Changelog\n\n## v0.6.2\n\nUpgrade now: fixes a stuck sync loop.\nSecond line.\n\n### Fixes\n- x\n\n## v0.6.1\n\nOlder.\n"
	if got := Lead(md, "v0.6.2"); got != "Upgrade now: fixes a stuck sync loop.\nSecond line." {
		t.Fatalf("Lead = %q", got)
	}
	if got := Lead(md, "v0.7.0"); got != "" {
		t.Fatalf("missing version gave %q", got)
	}
}
