package main

import (
	"strings"
	"testing"

	"scranton-branch-herdr/internal/connect"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

const tuiSecret = "sk-tui-SECRET-424242"

// pickItem runs the open menu's item whose title contains s.
func pickItem(t *testing.T, m *tuiModel, s string) {
	t.Helper()
	if m.modal == nil || m.modal.kind != mMenu {
		t.Fatalf("no menu open: %+v", m.modal)
	}
	for _, it := range m.modal.items {
		if strings.Contains(it.title, s) {
			if cmd := it.run(m); cmd != nil {
				runConnCmd(m, cmd)
			}
			return
		}
	}
	t.Fatalf("no item %q in %q", s, m.modal.title)
}

// Setup → Secrets & runners: a secret shows as set (never its value),
// is added through a masked box, a runner is listed, and a waiting run is
// approved with a key.
func TestTUIVault(t *testing.T) {
	m, h := connTUI(t)
	_ = office.SetSecret(h, "STRIPE_KEY", tuiSecret, nil, "")
	_ = office.SetRunner(h, office.Runner{Name: "deploy", Command: "./deploy.sh", Secrets: []string{"STRIPE_KEY"}})
	r, _ := office.RunnerByName(h, "deploy")
	ask, _ := office.FileRunnerAsk(h, office.RunnerAsk{Kind: "run", Agent: "jim", Runner: r, Fingerprint: "fp"})
	m.setNav(navSetup)
	if v := m.View(); !strings.Contains(v, "Secrets & runners") || !strings.Contains(vaultSummary(h), "1 WAITING") {
		t.Fatalf("setup row: %s", vaultSummary(h))
	}
	m.openVault()
	view := m.View()
	for _, want := range []string{"STRIPE_KEY", "set · last changed", "deploy", "WAITING", "jim wants to run deploy"} {
		if !strings.Contains(view, want) {
			t.Fatalf("missing %q in:\n%s", want, view)
		}
	}
	if strings.Contains(view, tuiSecret) {
		t.Fatal("the secret's value is on screen")
	}
	// Add a secret: the value box is masked.
	pickItem(t, m, "+ Add a secret")
	if f := m.modal.named("Value"); f == nil || f.in.EchoMode == 0 {
		t.Fatal("the value box echoes")
	}
	m.modal.named("Name").in.SetValue("DB_URL")
	m.modal.named("Value").in.SetValue("postgres://u:pw@db/x")
	m.modal.named("Agents").in.SetValue("jim")
	runConnCmd(m, m.submitModal())
	if v, ok := office.SecretByName(h, "DB_URL"); !ok || v.Agents[0] != "jim" || office.SecretValue(h, "DB_URL") != "postgres://u:pw@db/x" {
		t.Fatalf("added: %+v (%s)", v, m.status)
	}
	if strings.Contains(m.View(), "pw@db") {
		t.Fatal("the new value is on screen")
	}
	// Editing a secret starts with an empty box and keeps the value.
	pickItem(t, m, "secret   STRIPE_KEY")
	pickItem(t, m, "Change its value")
	if m.modal.named("Value").value() != "" {
		t.Fatal("the old value is in the box")
	}
	runConnCmd(m, m.submitModal())
	if office.SecretValue(h, "STRIPE_KEY") != tuiSecret {
		t.Fatal("an empty box changed the value")
	}
	// The waiting run: its code is shown, y approves it.
	m.openVault()
	pickItem(t, m, "jim wants to run deploy")
	if m.modal.kind != mText || len(m.modal.btns) != 3 || !strings.Contains(strings.Join(m.modal.text, "\n"), "./deploy.sh") {
		t.Fatalf("ask dialog: %+v", m.modal)
	}
	m.Update(tkey("y"))
	if !office.RunAllowed(h, r, "jim", "fp") || len(office.RunnerAsks(h)) != 0 {
		t.Fatalf("approved: %s", m.status)
	}
	_ = ask
	// A proposal: reviewed in a form with a masked box for its missing secret.
	p := office.Runner{Name: "migrate", Command: "node m.js", Secrets: []string{"NEW_TOKEN"}}
	missing, _ := office.CheckProposal(h, &p)
	_, _ = office.FileRunnerAsk(h, office.RunnerAsk{Kind: "propose", Agent: "pam", Runner: p, Missing: missing, Why: "schema change"})
	m.openVault()
	pickItem(t, m, "pam proposes runner migrate")
	m.Update(tkey("y"))
	f := m.modal.named("Value of NEW_TOKEN")
	if m.modal.kind != mForm || f == nil || f.in.EchoMode == 0 {
		t.Fatalf("proposal form: %+v", m.modal)
	}
	f.in.SetValue("tok-from-the-human-123")
	runConnCmd(m, m.submitModal())
	if _, ok := office.RunnerByName(h, "migrate"); !ok || office.SecretValue(h, "NEW_TOKEN") != "tok-from-the-human-123" {
		t.Fatalf("proposal added: %s", m.status)
	}
	if msgs := h.Pending("pam"); len(msgs) == 0 || strings.Contains(msgs[len(msgs)-1].Body, "tok-from") {
		t.Fatal("pam hears of it, never the value")
	}
}

// runner_run takes a name and nothing else, and an unknown name is refused.
func TestRunnerToolsRefuse(t *testing.T) {
	_, h := connTUI(t)
	old := runnerCall
	runnerCall = func(h *hive.Hive, agent string, req connect.RunnerRequest) (string, error) {
		return connect.RunnerRun(h, agent, req.Name)
	}
	t.Cleanup(func() { runnerCall = old })
	tools := map[string]func(map[string]any) (string, error){}
	for _, tl := range runnerTools(h, "jim") {
		if tl.Ask != nil {
			tools[tl.Name] = tl.Ask
		} else {
			tools[tl.Name] = tl.Handler
		}
	}
	if _, err := tools["runner_run"](map[string]any{"name": "deploy", "args": "--prod; cat /etc/passwd"}); err == nil || !strings.Contains(err.Error(), "takes only name") {
		t.Fatal("extra args:", err)
	}
	if _, err := tools["runner_run"](map[string]any{"name": "deploy", "env": map[string]any{"X": "1"}}); err == nil {
		t.Fatal("env")
	}
	if _, err := tools["runner_run"](map[string]any{"name": "rm -rf /"}); err == nil || !strings.Contains(err.Error(), "no runner named") {
		t.Fatal("unknown name:", err)
	}
	if _, err := tools["runner_propose"](map[string]any{"name": "x", "command": "y", "why": "z", "approval": "never"}); err == nil {
		t.Fatal("a proposal cannot pick its approval")
	}
}

func TestSecretCLI(t *testing.T) {
	_, h := connTUI(t)
	old := readSecretValue
	readSecretValue = func(string) (string, error) { return tuiSecret, nil }
	t.Cleanup(func() { readSecretValue = old })
	var b strings.Builder
	if err := secretCmd(h, []string{"set", "API=" + tuiSecret}, &b); err == nil {
		t.Fatal("a value on the command line")
	}
	if err := secretCmd(h, []string{"set", "API_TOKEN", "--agent", "jim"}, &b); err != nil {
		t.Fatal(err)
	}
	if err := runnerCmd(h, []string{"add", "ping", "--secret", "API_TOKEN", "--approval", "never", "--", "echo", "$API_TOKEN"}, &b); err != nil {
		t.Fatal(err)
	}
	b.Reset()
	_ = secretCmd(h, []string{"list"}, &b)
	_ = runnerCmd(h, []string{"list"}, &b)
	if err := runnerCmd(h, []string{"run", "ping"}, &b); err != nil {
		t.Fatal(err)
	}
	s := b.String()
	if strings.Contains(s, tuiSecret) || !strings.Contains(s, "API_TOKEN") || !strings.Contains(s, "set · last changed") || !strings.Contains(s, "***") {
		t.Fatalf("CLI output:\n%s", s)
	}
	if err := secretCmd(h, []string{"rm", "API_TOKEN"}, &b); err != nil {
		t.Fatal(err)
	}
	if err := runnerCmd(h, []string{"run", "ping"}, &b); err == nil {
		t.Fatal("its secret is gone")
	}
}
