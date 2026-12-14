package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"scranton-branch-herdr/internal/connect"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

// connTUI is a model over a real (temporary) office with connectors.
func connTUI(t *testing.T) (*tuiModel, *hive.Hive) {
	t.Helper()
	t.Setenv("SB_HOME", t.TempDir())
	// Never start a real gateway process from a test.
	old := office.GatewayStarter
	office.GatewayStarter = nil
	t.Cleanup(func() { office.GatewayStarter = old })
	h, err := hive.Open(filepath.Join(t.TempDir(), "hive"))
	if err != nil {
		t.Fatal(err)
	}
	_ = h.EnsureAgent(hive.Role{Name: "jim", Kind: "claude"})
	_ = h.EnsureAgent(hive.Role{Name: "pam", Kind: "claude"})
	m := newTUIModel(nil, h, pluginCtx{}, true)
	m.w, m.ht = 160, 40
	reloadConns(m)
	m.setNav(navConns)
	return m, h
}

func reloadConns(m *tuiModel) {
	m.d.Conns, _ = office.LoadConnectors(m.h)
	m.d.ConnStates = loadConnStates(m.h, m.d.Conns)
}

// runCmd runs a command's message through Update (one level).
func runConnCmd(m *tuiModel, cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	if msg := cmd(); msg != nil {
		if _, ok := msg.(tea.BatchMsg); !ok {
			m.Update(msg)
		}
	}
	reloadConns(m)
}

// Add from the catalog with a secret, see it as "needs secret" or ready
// (never its value), grant it to one agent, edit it keeping the secret,
// test and remove it: by keys and by clicks.
func TestTUIConnectors(t *testing.T) {
	m, h := connTUI(t)
	out := m.View()
	if !strings.Contains(out, "No connectors yet") || !strings.Contains(out, "Catalog · ") {
		t.Fatal("empty view")
	}
	// The catalog, by its tab.
	x, y := zoneAt(t, m, "ctab:cat")
	m.Update(click(x, y))
	if !m.connCat || !strings.Contains(m.View(), "github-api") {
		t.Fatal("catalog tab")
	}
	gi := 0
	for i, p := range connect.Catalog {
		if p.ID == "github" {
			gi = i
		}
	}
	m.sel[navConns] = gi
	m.Update(tkey("enter"))
	if m.modal == nil || m.modal.kind != mForm || !strings.Contains(m.modal.title, "GitHub") {
		t.Fatalf("preset form: %+v", m.modal)
	}
	if m.modal.fields[1].in.EchoMode == 0 {
		t.Fatal("the token box echoes")
	}
	const tok = "github_pat_SECRETSECRET123"
	m.modal.fields[1].in.SetValue(tok)
	m.modal.fields[2].in.SetValue("jim")
	runConnCmd(m, m.submitModal())
	c, ok := m.d.Conns["github"]
	if !ok || c.Env["GITHUB_PERSONAL_ACCESS_TOKEN"] != tok || c.Agents[0] != "jim" || m.connCat {
		t.Fatalf("added: %+v (%s)", c, m.status)
	}
	view := m.View()
	if strings.Contains(view, tok) || !strings.Contains(view, "ready") || !strings.Contains(view, "through the office's MCP gateway") {
		t.Fatalf("installed view:\n%s", view)
	}
	// jim's MCP config bridges to the gateway, pam has nothing.
	if b, _ := os.ReadFile(filepath.Join(h.AgentDir("jim"), "mcp.json")); !strings.Contains(string(b), "connector-exec") || strings.Contains(string(b), tok) {
		t.Fatalf("jim mcp.json: %s", b)
	}
	if b, _ := os.ReadFile(filepath.Join(h.AgentDir("pam"), "mcp.json")); strings.Contains(string(b), "sb-github") {
		t.Fatal("pam got it")
	}
	// Grants: everyone.
	x, y = zoneAt(t, m, "cbtn:g")
	m.Update(click(x, y))
	if m.modal == nil || !strings.Contains(m.modal.title, "Grants") {
		t.Fatal("grants button")
	}
	if c.Level("jim") != "read" {
		t.Fatal("added read-only")
	}
	m.modal.fields[0].opt = 1 // everyone: read-only
	for i, f := range m.modal.fields {
		if f.label == "jim" {
			m.modal.fields[i].opt = 2
		}
	}
	runConnCmd(m, m.submitModal())
	if c := m.d.Conns["github"]; len(c.Agents) != 0 || c.Level("pam") != "read" || c.Level("jim") != "readwrite" {
		t.Fatalf("%+v", c)
	}
	m.Update(tkey("g")) // unchanged: saves the same
	runConnCmd(m, m.submitModal())
	if c := m.d.Conns["github"]; len(c.Agents) != 0 || c.Level("pam") != "read" || c.Level("jim") != "readwrite" {
		t.Fatalf("%+v", c)
	}
	// Edit: the secret box starts empty; leaving it keeps the token.
	m.Update(tkey("e"))
	if m.modal == nil || m.modal.kind != mForm {
		t.Fatal("edit form")
	}
	for _, f := range m.modal.fields {
		if f.in.Value() == tok {
			t.Fatal("edit shows the secret")
		}
	}
	runConnCmd(m, m.submitModal())
	if m.d.Conns["github"].Env["GITHUB_PERSONAL_ACCESS_TOKEN"] != tok {
		t.Fatal("edit lost the secret")
	}
	// A missing env reference makes it "needs secret".
	m.Update(tkey("e"))
	for i, f := range m.modal.fields {
		if f.label == "GITHUB_PERSONAL_ACCESS_TOKEN" {
			m.modal.fields[i].in.SetValue("env:SB_NOT_SET_ANYWHERE")
		}
	}
	runConnCmd(m, m.submitModal())
	if st := m.d.ConnStates["github"]; st.state != "needs secret" {
		t.Fatalf("state %+v", st)
	}
	// Test reports it, then remove.
	runConnCmd(m, m.viewKeyCmd("t"))
	if !strings.Contains(m.status, "FAILED") {
		t.Fatal(m.status)
	}
	m.Update(tkey("d"))
	if m.modal == nil || m.modal.kind != mConfirm {
		t.Fatal("remove confirm")
	}
	runConnCmd(m, m.submitModal())
	if _, ok := m.d.Conns["github"]; ok {
		t.Fatal("not removed")
	}
}

func (m *tuiModel) viewKeyCmd(k string) tea.Cmd { cmd, _ := m.viewKey(k); return cmd }

// The CLI: add from a preset (missing values prompted), list masks, grant
// and revoke, REST with methods.
func TestConnectorsCLI(t *testing.T) {
	_, h := connTUI(t)
	asked := []string{}
	old := promptField
	promptField = func(f connect.Field) (string, error) { asked = append(asked, f.Key); return "xoxb-SECRET-999", nil }
	defer func() { promptField = old }()
	var b strings.Builder
	if err := connectorsCmd(h, []string{"add", "slack", "--preset", "slack", "--set", "SLACK_TEAM_ID=T01", "--agent", "jim"}, &b); err != nil {
		t.Fatal(err)
	}
	if len(asked) != 1 || asked[0] != "SLACK_BOT_TOKEN" {
		t.Fatal(asked)
	}
	if err := connectorsCmd(h, []string{"add", "jira", "--preset", "jira", "--no-prompt"}, &b); err == nil {
		t.Fatal("no-prompt with a missing secret")
	}
	if err := connectorsCmd(h, []string{"add", "api", "--rest", "https://api.example.com/v1", "--token", "op://Dev/api/key", "--method", "post"}, &b); err != nil {
		t.Fatal(err)
	}
	if err := connectorsCmd(h, []string{"revoke", "api", "pam"}, &b); err != nil {
		t.Fatal(err)
	}
	m, _ := office.LoadConnectors(h)
	if m["api"].Methods[0] != "POST" || strings.Join(m["api"].Agents, ",") != "jim" {
		t.Fatalf("%+v", m["api"])
	}
	b.Reset()
	_ = connectorsCmd(h, []string{"list"}, &b)
	_ = connectorsCmd(h, []string{"show", "slack"}, &b)
	if s := b.String(); strings.Contains(s, "xoxb-SECRET") || !strings.Contains(s, "•••• (set)") || !strings.Contains(s, "slack") {
		t.Fatal(s)
	}
	b.Reset()
	_ = connectorsCmd(h, []string{"catalog"}, &b)
	if !strings.Contains(b.String(), "GITHUB_PERSONAL_ACCESS_TOKEN*") {
		t.Fatal(b.String())
	}
}
