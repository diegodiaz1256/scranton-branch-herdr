package main

import (
	"path/filepath"
	"strings"
	"testing"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/policy"
)

func TestPolicyPillsAndSummary(t *testing.T) {
	t.Setenv("SB_HOME", t.TempDir())
	t.Setenv("SB_AGENT", "")
	h, err := hive.Open(filepath.Join(t.TempDir(), "hive"))
	if err != nil {
		t.Fatal(err)
	}
	if d := loadPolicyData(h); d.On || !strings.Contains(policySummary(d), "off") || d.clearancePill("x") != "" {
		t.Fatalf("no policy: %+v", d)
	}
	for _, a := range []string{"ann", "bob"} {
		_ = h.EnsureAgent(hive.Role{Name: a, Kind: "claude", Cwd: t.TempDir()})
	}
	p, err := policy.Parse([]byte("name: Acme\nlevels:\n  - name: public\n  - name: secret\n    gateway: {required: true}\n    mail_down: signoff\n"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := policy.Save(h, p, "t"); err != nil {
		t.Fatal(err)
	}
	p, _ = policy.Load(h)
	_ = policy.SetClearance(h, p, "ann", "secret", "t")
	d := loadPolicyData(h)
	if !strings.Contains(d.clearancePill("ann"), "◆secret ⛨✗") || d.clearancePill("bob") != "◆public" {
		t.Fatalf("pills %q %q", d.clearancePill("ann"), d.clearancePill("bob"))
	}
	if s := policySummary(d); !strings.Contains(s, "Acme v1") || !strings.Contains(s, "public < secret") {
		t.Fatal(s)
	}
	// a held message shows in the summary
	h.Send(map[string]any{"to": "bob", "act": "inform", "subject": "s", "body": "b"}, "ann", nil)
	if d = loadPolicyData(h); d.Held != 1 || !strings.Contains(policySummary(d), "WAITING FOR YOU") {
		t.Fatalf("held %d", d.Held)
	}
}
