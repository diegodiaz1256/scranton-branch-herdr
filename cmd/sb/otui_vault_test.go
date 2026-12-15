package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"scranton-branch-herdr/internal/connect"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

const tuiSecret = "sk-tui-SECRET-424242"

// noLeak fails when a value is on screen or in the status line.
func noLeak(t *testing.T, m *tuiModel, values ...string) {
	t.Helper()
	view := m.View()
	for _, v := range values {
		if strings.Contains(view, v) || strings.Contains(m.status, v) {
			t.Fatalf("a value is shown (%q): status %q\n%s", v, m.status, view)
		}
	}
}

// press sends a key and runs what it returns (one level).
func press(m *tuiModel, k string) {
	_, cmd := m.Update(tkey(k))
	runConnCmd(m, cmd)
}

// clickZone clicks the zone with that id in the last frame.
func clickZone(t *testing.T, m *tuiModel, id string) {
	t.Helper()
	m.View()
	for _, z := range m.z.list {
		if z.id == id {
			runConnCmd(m, m.click(id, false))
			return
		}
	}
	t.Fatalf("no zone %q", id)
}

// selectRow selects the row of the current section whose line has s.
func selectRow(t *testing.T, m *tuiModel, s string) {
	t.Helper()
	for i, r := range m.vaultRows() {
		if strings.Contains(ansiStrip(m.vaultLine(r)), s) {
			m.sel[navSecrets] = i
			return
		}
	}
	t.Fatalf("no row %q in section %d", s, m.sv.tab)
}

// The Secrets view: Setup's row and V go there; secrets are added, edited,
// given a new value, limited to agents, tested, renamed and removed; no
// value is ever on screen.
func TestTUISecretsView(t *testing.T) {
	m, h := connTUI(t)
	_ = office.SetSecret(h, "STRIPE_KEY", tuiSecret, nil, "")
	_ = office.SetRunner(h, office.Runner{Name: "deploy", Command: "./deploy.sh", Secrets: []string{"STRIPE_KEY"}})
	r, _ := office.RunnerByName(h, "deploy")
	_, _ = office.FileRunnerAsk(h, office.RunnerAsk{Kind: "run", Agent: "jim", Runner: r, Fingerprint: "fp"})
	// Setup's row jumps to the view.
	m.setNav(navSetup)
	if !strings.Contains(vaultSummary(h), "1 WAITING") {
		t.Fatal(vaultSummary(h))
	}
	for i, it := range m.setupItems() {
		if it.name == "Secrets & runners" {
			m.sel[navSetup] = i
		}
	}
	cmd, _ := m.setupKey("enter")
	runConnCmd(m, cmd)
	if m.nav != navSecrets || m.modal != nil {
		t.Fatalf("setup row: nav %d", m.nav)
	}
	if b, alert := m.navBadge(navSecrets); b != "1" || !alert {
		t.Fatalf("badge %q %v", b, alert)
	}
	m.setNav(navAgents)
	press(m, "V")
	if m.nav != navSecrets || viewNav["secrets"] != navSecrets || navKey(navSecrets) != "V" {
		t.Fatal("V, SB_VIEW=secrets")
	}
	view := m.View()
	for _, want := range []string{"Secrets · 1", "Runners · 1", "Requests · 1", "Grants · 0", "STRIPE_KEY", "1 runner"} {
		if !strings.Contains(view, want) {
			t.Fatalf("missing %q:\n%s", want, view)
		}
	}
	noLeak(t, m, tuiSecret)

	// Add: the value box is masked.
	press(m, "n")
	if f := m.modal.named("Value"); f == nil || f.in.EchoMode == 0 {
		t.Fatal("the value box echoes")
	}
	m.modal.named("Name").in.SetValue("DB_URL")
	m.modal.named("Value").in.SetValue("postgres://u:pw@db/x")
	runConnCmd(m, m.submitModal())
	if office.SecretValue(h, "DB_URL") != "postgres://u:pw@db/x" || m.modal != nil {
		t.Fatalf("added: %s", m.status)
	}
	noLeak(t, m, tuiSecret, "pw@db")

	// Who: ticked agents.
	selectRow(t, m, "STRIPE_KEY")
	press(m, "w")
	m.modal.named("Every agent").on = false
	m.modal.named("pam").on = true
	runConnCmd(m, m.submitModal())
	if v, _ := office.SecretByName(h, "STRIPE_KEY"); len(v.Agents) != 1 || v.Agents[0] != "pam" || office.SecretValue(h, "STRIPE_KEY") != tuiSecret {
		t.Fatalf("who: %+v %s", v, m.status)
	}
	// Edit: the note, the value untouched; the form never holds it.
	selectRow(t, m, "STRIPE_KEY")
	press(m, "e")
	if m.modal.named("Value") != nil {
		t.Fatal("edit has a value box")
	}
	m.modal.named("Note").in.SetValue("live key")
	runConnCmd(m, m.submitModal())
	if v, _ := office.SecretByName(h, "STRIPE_KEY"); v.Note != "live key" || office.SecretValue(h, "STRIPE_KEY") != tuiSecret {
		t.Fatalf("edit: %+v", v)
	}
	// New value: masked, empty refused.
	selectRow(t, m, "STRIPE_KEY")
	press(m, "r")
	if m.modal.named("Value").in.EchoMode == 0 || m.modal.named("Value").value() != "" {
		t.Fatal("rotate box")
	}
	runConnCmd(m, m.submitModal())
	if m.modal == nil || m.modal.err == "" {
		t.Fatal("an empty new value was taken")
	}
	m.modal.named("Value").in.SetValue(tuiSecret + "-v2")
	runConnCmd(m, m.submitModal())
	if office.SecretValue(h, "STRIPE_KEY") != tuiSecret+"-v2" {
		t.Fatal("rotated")
	}
	noLeak(t, m, tuiSecret)
	// Test: ok and a length, never the value.
	selectRow(t, m, "STRIPE_KEY")
	press(m, "t")
	if !strings.Contains(m.status, "characters") {
		t.Fatalf("test: %s", m.status)
	}
	noLeak(t, m, tuiSecret)
	// Copy: the name only.
	var copied string
	old := copyText
	copyText = func(s string) { copied = s }
	t.Cleanup(func() { copyText = old })
	press(m, "y")
	if copied != "STRIPE_KEY" {
		t.Fatalf("copied %q", copied)
	}
	// Used by.
	press(m, "u")
	if txt := strings.Join(m.modal.text, "\n"); !strings.Contains(txt, "deploy") || !strings.Contains(txt, "pam") || strings.Contains(txt, tuiSecret) {
		t.Fatalf("used by: %s", txt)
	}
	m.modal = nil
	// Rename: the runner follows.
	press(m, "R")
	m.modal.named("Name").in.SetValue("STRIPE_TOKEN")
	runConnCmd(m, m.submitModal())
	if r, _ := office.RunnerByName(h, "deploy"); r.Secrets[0] != "STRIPE_TOKEN" || office.SecretValue(h, "STRIPE_TOKEN") != tuiSecret+"-v2" {
		t.Fatalf("rename: %+v %s", r, m.status)
	}
	// Search.
	press(m, "/")
	for _, c := range "db_" {
		m.Update(tkey(string(c)))
	}
	if rows := m.vaultRows(); len(rows) != 1 || rows[0].sec.Name != "DB_URL" {
		t.Fatalf("search: %d rows", len(rows))
	}
	press(m, "esc")
	if len(m.vaultRows()) != 2 {
		t.Fatal("Esc clears the search")
	}
	// Remove.
	selectRow(t, m, "DB_URL")
	press(m, "d")
	runConnCmd(m, m.submitModal())
	if _, ok := office.SecretByName(h, "DB_URL"); ok {
		t.Fatal("not removed")
	}
	noLeak(t, m, tuiSecret, "pw@db")
}

// Runners: run now (masked output), switch off, approval, secrets, rename,
// duplicate, history; Requests: approve; Grants: revoke. Clicks too.
func TestTUISecretsRunners(t *testing.T) {
	m, h := connTUI(t)
	_ = office.SetSecret(h, "TOK", tuiSecret, nil, "")
	_ = office.SetSecret(h, "OTHER", tuiSecret+"-2", nil, "")
	_ = office.SetRunner(h, office.Runner{Name: "leak", Command: `echo "tok=$TOK"`, Secrets: []string{"TOK"}, Approval: office.ApproveNever})
	m.setNav(navSecrets)
	clickZone(t, m, "vtab:1")
	if m.sv.tab != vtRunners || !strings.Contains(m.View(), "leak") {
		t.Fatal("the Runners section by click")
	}
	press(m, "r")
	if m.modal == nil || !strings.Contains(strings.Join(m.modal.text, "\n"), "tok=***") {
		t.Fatalf("run now: %+v %s", m.modal, m.status)
	}
	noLeak(t, m, tuiSecret)
	m.modal = nil
	m.refreshVault()
	press(m, "p")
	if r, _ := office.RunnerByName(h, "leak"); !r.Disabled {
		t.Fatal("switched off")
	}
	if !strings.Contains(m.View(), "Switch on") {
		t.Fatal("the button follows")
	}
	press(m, "r")
	if !strings.Contains(m.status, "switched it off") {
		t.Fatalf("an off runner ran: %s", m.status)
	}
	press(m, "p")
	// Approval cycles never → on-change → always; never asks first.
	press(m, "m")
	if r, _ := office.RunnerByName(h, "leak"); r.Approval != office.ApproveOnChange {
		t.Fatal("cycle", r.Approval)
	}
	press(m, "m")
	press(m, "m")
	if m.modal == nil || m.modal.kind != mConfirm {
		t.Fatal("never needs a confirm")
	}
	runConnCmd(m, m.submitModal())
	if r, _ := office.RunnerByName(h, "leak"); r.Approval != office.ApproveNever {
		t.Fatal("never", r.Approval)
	}
	// Secrets picker.
	press(m, "s")
	m.modal.named("OTHER").on = true
	runConnCmd(m, m.submitModal())
	if r, _ := office.RunnerByName(h, "leak"); len(r.Secrets) != 2 {
		t.Fatalf("secrets: %+v", r)
	}
	// Duplicate and rename.
	press(m, "C")
	runConnCmd(m, m.submitModal())
	if _, ok := office.RunnerByName(h, "leak-copy"); !ok {
		t.Fatalf("duplicate: %s", m.status)
	}
	selectRow(t, m, "leak-copy")
	press(m, "R")
	m.modal.named("Name").in.SetValue("other")
	runConnCmd(m, m.submitModal())
	if _, ok := office.RunnerByName(h, "other"); !ok {
		t.Fatalf("rename: %s", m.status)
	}
	selectRow(t, m, "leak")
	press(m, "h")
	if !strings.Contains(strings.Join(m.modal.text, "\n"), "human ran leak") {
		t.Fatalf("history: %v", m.modal.text)
	}
	m.modal = nil
	// Lock every runner.
	press(m, "L")
	if !office.RunnersLocked(h) || !strings.Contains(m.View(), "Every runner is locked") {
		t.Fatal("lock")
	}
	press(m, "L")
	if office.RunnersLocked(h) {
		t.Fatal("unlock")
	}

	// Requests: a run waits; its diff, and a always approves it.
	_ = office.SetRunner(h, office.Runner{Name: "deploy", Command: "./deploy.sh", Secrets: []string{"TOK"}})
	r, _ := office.RunnerByName(h, "deploy")
	_, _ = office.FileRunnerAsk(h, office.RunnerAsk{Kind: "run", Agent: "jim", Runner: r, Fingerprint: "fp"})
	m.setVaultTab(vtRequests)
	m.refreshVault()
	selectRow(t, m, "jim wants to run deploy")
	if v := m.View(); !strings.Contains(v, "First time") {
		t.Fatalf("the ask's detail:\n%s", v)
	}
	press(m, "a")
	if !office.RunAllowed(h, r, "jim", "other-fp") || len(office.RunnerAsks(h)) != 0 {
		t.Fatalf("always: %s", m.status)
	}
	// A proposal: reviewed in a form with a masked box for its missing secret.
	p := office.Runner{Name: "migrate", Command: "node m.js", Secrets: []string{"NEW_TOKEN"}}
	missing, _ := office.CheckProposal(h, &p)
	_, _ = office.FileRunnerAsk(h, office.RunnerAsk{Kind: "propose", Agent: "pam", Runner: p, Missing: missing, Why: "schema change"})
	m.refreshVault()
	selectRow(t, m, "pam proposes runner migrate")
	press(m, "y")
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
	if !strings.Contains(m.View(), "you added runner migrate") {
		t.Fatal("history in Requests")
	}

	// Grants: listed, revoked by a button click.
	m.setVaultTab(vtGrants)
	m.refreshVault()
	if v := m.View(); !strings.Contains(v, "jim") || !strings.Contains(v, "always") {
		t.Fatalf("grants:\n%s", v)
	}
	clickZone(t, m, "vbtn:d")
	if len(office.Grants(h)) != 0 {
		t.Fatalf("revoke: %s", m.status)
	}
	noLeak(t, m, tuiSecret, "tok-from-the-human-123")
}

// Import a .env file, export the metadata: values never on screen or in
// the export.
func TestTUISecretsImportExport(t *testing.T) {
	m, h := connTUI(t)
	m.setNav(navSecrets)
	dir := t.TempDir()
	env := filepath.Join(dir, ".env")
	_ = os.WriteFile(env, []byte("API_KEY="+tuiSecret+"\nDB=op://V/I/f\n"), 0o600)
	press(m, "I")
	m.modal.named("File").in.SetValue(env)
	runConnCmd(m, m.submitModal())
	if office.SecretValue(h, "API_KEY") != tuiSecret || m.modal == nil || !strings.Contains(strings.Join(m.modal.text, "\n"), "API_KEY") {
		t.Fatalf("import: %s", m.status)
	}
	noLeak(t, m, tuiSecret)
	m.modal = nil
	press(m, "X")
	out := filepath.Join(dir, "meta.json")
	m.modal.named("File").in.SetValue(out)
	runConnCmd(m, m.submitModal())
	b, err := os.ReadFile(out)
	if err != nil || strings.Contains(string(b), tuiSecret) || !strings.Contains(string(b), "API_KEY") {
		t.Fatalf("export: %v %s", err, b)
	}
	press(m, "F")
	if !strings.Contains(strings.Join(m.modal.text, "\n"), office.SecretsDir(h)) {
		t.Fatal("the folder")
	}
	m.modal = nil
	// openVault (older callers) lands on the view.
	m.setNav(navAgents)
	m.openVault()
	if m.nav != navSecrets {
		t.Fatal("openVault")
	}
	// The quick menu opens it.
	found := false
	for _, it := range m.quickMenu("") {
		found = found || strings.Contains(it.title, "Open Secrets")
	}
	if !found {
		t.Fatal("quick menu")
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
	if err := secretCmd(h, []string{"test", "API_TOKEN"}, &b); err != nil {
		t.Fatal(err)
	}
	if err := runnerCmd(h, []string{"off", "ping"}, &b); err != nil || runnerCmd(h, []string{"run", "ping"}, &b) == nil {
		t.Fatal("off", err)
	}
	_ = runnerCmd(h, []string{"on", "ping"}, &b)
	_ = runnerCmd(h, []string{"grants"}, &b)
	s := b.String()
	if strings.Contains(s, tuiSecret) || !strings.Contains(s, "API_TOKEN") || !strings.Contains(s, "set · last changed") || !strings.Contains(s, "***") || !strings.Contains(s, "characters") {
		t.Fatalf("CLI output:\n%s", s)
	}
	if err := secretCmd(h, []string{"rename", "API_TOKEN", "API_KEY"}, &b); err != nil {
		t.Fatal(err)
	}
	if err := secretCmd(h, []string{"rm", "API_KEY"}, &b); err != nil {
		t.Fatal(err)
	}
	if err := runnerCmd(h, []string{"run", "ping"}, &b); err == nil {
		t.Fatal("its secret is gone")
	}
}
