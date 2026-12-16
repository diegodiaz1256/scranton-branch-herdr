package main

import (
	"path/filepath"
	"strings"
	"testing"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/policy"
)

func intakeOffice(t *testing.T) *hive.Hive {
	t.Helper()
	t.Setenv("SB_HOME", t.TempDir())
	t.Setenv("SB_AGENT", "")
	h, err := hive.Open(filepath.Join(t.TempDir(), "hive"))
	if err != nil {
		t.Fatal(err)
	}
	_ = h.SetOffice(hive.Office{Orchestrator: "god"})
	for _, a := range []string{"god", "ann"} {
		_ = h.EnsureAgent(hive.Role{Name: a, Kind: "claude", Cwd: t.TempDir()})
	}
	return h
}

func TestPolicyIntakeCLI(t *testing.T) {
	h := intakeOffice(t)
	// No policy: intake says so.
	if err := policyIntake(h, []string{"add", "from", "human"}); err == nil || !strings.Contains(err.Error(), "sb policy init") {
		t.Fatalf("no policy: %v", err)
	}
	p, _ := policy.Parse([]byte("name: A\nlevels:\n  - name: public\n  - name: secret\n    gateway: {required: true}\n"))
	if _, err := policy.Save(h, p, "t"); err != nil {
		t.Fatal(err)
	}
	if err := policyIntake(h, []string{"add", "from", "connector", "when", "label>=secret"}); err != nil {
		t.Fatal(err)
	}
	if err := policyIntake(h, []string{"add", "from=human", "to=god", "when=detected"}); err != nil {
		t.Fatal(err)
	}
	if err := policyIntake(h, []string{"add", "from", "bogus"}); err == nil {
		t.Fatal("bad rule accepted")
	}
	p, _ = policy.Load(h)
	if len(p.Intake) != 2 || p.Intake[0].String() != "from connector to any when label>=secret" {
		t.Fatalf("%+v", p.Intake)
	}
	if err := policyIntake(h, []string{"rm", "1"}); err != nil {
		t.Fatal(err)
	}
	p, _ = policy.Load(h)
	if len(p.Intake) != 1 || p.Intake[0].From != "human" {
		t.Fatalf("%+v", p.Intake)
	}
	if err := policyIntake(h, []string{"rm", "5"}); err == nil {
		t.Fatal("rm out of range")
	}
	// An agent's environment cannot reach it.
	t.Setenv("SB_AGENT", "god")
	if err := cmdPolicy([]string{"intake", "add", "from", "human"}); err != policy.ErrAgent {
		t.Fatalf("agent: %v", err)
	}
	if err := cmdPolicy([]string{"explain", "x"}); err != policy.ErrAgent {
		t.Fatalf("agent explain: %v", err)
	}
}

func TestPolicyExplainOutput(t *testing.T) {
	h := intakeOffice(t)
	p, _ := policy.Parse([]byte("name: A\nlevels:\n  - name: public\n  - name: secret\n    mail_down: redact\n    gateway: {required: true, actions: {email: pseudonymize}}\nintake:\n  - {from: human, when: detected}\n"))
	if _, err := policy.Save(h, p, "t"); err != nil {
		t.Fatal(err)
	}
	p, _ = policy.Load(h)
	_ = policy.SetClearance(h, p, "god", "secret", "t")
	x, err := policy.Explain(h, p, "write to ana@corp.es", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	out := renderExplain(x, "")
	for _, want := range []string{"email", `"ana@corp.es"`, "level secret: gateway required", "«EMAIL_1»", "mail_down=redact", "holds: yes"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}
