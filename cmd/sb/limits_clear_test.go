package main

import (
	"strings"
	"testing"
	"time"

	"scranton-branch-herdr/internal/cost"
	"scranton-branch-herdr/internal/hive"
)

// No test looks at the real ~/.claude.json, ~/.codex or ~/.gemini.
func init() {
	cost.AccountPath = func(string) string { return "" }
}

// sb limits clear: one agent, a provider's agents, or all; bad arguments
// are refused.
func TestLimitsClearArgs(t *testing.T) {
	h, err := hive.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cost.Notify = nil
	_ = h.EnsureAgent(hive.Role{Name: "jim", Kind: "claude", Cwd: "/tmp"})
	_ = h.EnsureAgent(hive.Role{Name: "pam", Kind: "codex", Cwd: "/tmp"})
	now := time.Now()
	limit := func() {
		for _, n := range []string{"jim", "pam"} {
			cost.SetLimited(h, n, &cost.Hit{Kind: cost.KindUsage, Reset: now.Add(time.Hour), Text: "limit"}, "pane", now)
		}
	}
	limited := func(n string) bool { return cost.LoadState(h, n).Limited != nil }
	limit()
	if msg, err := clearLimits(nil, h, []string{"jim"}, now); err != nil || !strings.HasPrefix(msg, "1 ") || limited("jim") || !limited("pam") {
		t.Fatalf("one agent: %q %v", msg, err)
	}
	limit()
	if msg, err := clearLimits(nil, h, []string{"--provider", "codex"}, now); err != nil || !strings.Contains(msg, "codex") || !limited("jim") || limited("pam") {
		t.Fatalf("provider: %q %v", msg, err)
	}
	limit()
	if msg, err := clearLimits(nil, h, nil, now); err != nil || !strings.HasPrefix(msg, "2 ") || limited("jim") || limited("pam") {
		t.Fatalf("all: %q %v", msg, err)
	}
	for _, bad := range [][]string{{"nobody"}, {"--provider", "foo"}, {"--x"}} {
		if _, err := clearLimits(nil, h, bad, now); err == nil {
			t.Fatalf("%v accepted", bad)
		}
	}
}
