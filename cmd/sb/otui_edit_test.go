package main

import (
	"path/filepath"
	"strings"
	"testing"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/office"
)

func agentsTUI(t *testing.T) *tuiModel {
	m, h := connTUI(t)
	m.c = &herdr.Client{Socket: filepath.Join(t.TempDir(), "none")}
	m.setNav(navAgents)
	m.d.Rows = manageRows(m.c, h)
	return m
}

func TestTUIEditAgent(t *testing.T) {
	m := agentsTUI(t)
	if !strings.Contains(m.View(), "Edit") {
		t.Fatal("no Edit button")
	}
	name := m.selRow().Name
	m.Update(tkey("e"))
	if m.modal == nil || !strings.Contains(m.modal.title, "Edit "+name) {
		t.Fatal("e opens nothing")
	}
	form := m.modal
	// The models are a list: Enter opens it, typing filters, Enter picks.
	for i := range form.fields {
		if form.fields[i].label == fModel {
			form.focusField(i)
		}
	}
	m.Update(tkey("enter"))
	if m.modal == form || m.modal.kind != mMenu || !strings.Contains(m.View(), "Opus") {
		t.Fatal("Enter does not list the models")
	}
	pressAll(m, "Sonnet 5.5")
	m.Update(tkey("enter"))
	if m.modal != form || form.val(fModel) != "claude-sonnet-5-5" {
		t.Fatalf("picked %q", form.val(fModel))
	}
	// Another engine has other models, and no Claude permissions.
	form.named(fEngine).pick("codex")
	form.named(fEngine).onChange(form)
	if form.val(fModel) != "" || form.named(fPerm).na == "" || !strings.Contains(strings.Join(form.named(fModel).opts, " "), "gpt") {
		t.Fatal("the model list did not follow the engine")
	}
	form.named(fEngine).pick("claude")
	form.named(fEngine).onChange(form)
	form.named("Role").in.SetValue("night watch")
	form.named(fModel).pick("my-own-model")
	form.named("Instructions").area.SetValue("be brief\nno emojis")
	runConnCmd(m, m.submitModal())
	e, err := office.CurrentEdit(m.h, name)
	if strings.Contains(m.status, "sandbox") {
		t.Skip("no sandbox here: " + m.status)
	}
	if err != nil || e.Role != "night watch" || e.Model != "my-own-model" || e.Instructions != "be brief\nno emojis" {
		t.Fatalf("%+v %v %s", e, err, m.status)
	}
	m.tab = tabPrompt
	if v := m.View(); !strings.Contains(v, "Prompt") {
		t.Fatal("no Prompt tab")
	}
	if p := strings.Join(m.promptLines(name, 200), "\n"); !strings.Contains(p, "no emojis") {
		t.Fatal("the prompt misses the instructions")
	}
	m.Update(tkey("E"))
	if m.modal == nil || m.modal.kind != mMenu {
		t.Fatal("E does not ask which agent")
	}
}

func TestTUISetup(t *testing.T) {
	m := agentsTUI(t)
	m.Update(tkey(","))
	if m.nav != navSetup {
		t.Fatal(", does not open Setup")
	}
	m.Update(machineMsg{[]setupItem{{name: "Search by meaning", value: "not installed", state: "optional", cmd: "pipx install mempalace", help: "why"}}})
	if v := m.View(); !strings.Contains(v, "House rules") || !strings.Contains(v, "Search by meaning") {
		t.Fatal(v)
	}
	m.sel[navSetup] = len(m.setupItems()) - 1
	if !strings.Contains(m.View(), "pipx install mempalace") {
		t.Fatal("the command is not shown")
	}
	m.Update(tkey("enter"))
	if m.modal == nil || m.modal.kind != mConfirm {
		t.Fatal("it runs without asking")
	}
	m.modal = nil
	m.openSettings()
	m.modal.fields[3].in.SetValue("abc")
	m.submitModal()
	if m.modal == nil || m.modal.err == "" {
		t.Fatal("a bad cap was taken")
	}
	m.modal.fields[3].in.SetValue("2,5")
	m.modal.fields[1].in.SetValue("/no/such/dir")
	m.submitModal()
	if m.modal == nil || !strings.Contains(m.modal.err, "not a folder") {
		t.Fatal("a missing project folder was taken")
	}
	m.modal.fields[1].in.SetValue("")
	m.modal.fields[2].on = true
	m.modal.onOK(m, m.modal.values())
	_ = m.h
}

func TestCleanScreen(t *testing.T) {
	got := strings.Join(cleanScreen("\x1b[31mred\x1b]0;evil\x07 x\x1b[2J\x1b[H\nstill\x1b[0m\u202e ok\u009b5n\n\n"), "|")
	if want := "\x1b[31mred x|\x1b[31mstill\x1b[0m ok5n"; got != want {
		t.Fatalf("%q", got)
	}
}

func TestTUIWall(t *testing.T) {
	m := agentsTUI(t)
	for i := range m.d.Rows {
		m.d.Rows[i].Live = true
	}
	m.d.Live = map[string][]string{"jim": {"hello from jim"}, "pam": {"hello from pam"}}
	m.Update(tkey("w"))
	for _, s := range [][2]int{{160, 40}, {70, 29}, {91, 19}, {40, 10}} {
		m.w, m.ht = s[0], s[1]
		ls := strings.Split(m.View(), "\n")
		if len(ls) != s[1] {
			t.Fatalf("%v: %d lines", s, len(ls))
		}
		for _, l := range ls {
			if vw(l) != s[0] {
				t.Fatalf("%v: a line of %d", s, vw(l))
			}
		}
		if s[0] > 60 && !(strings.Contains(m.View(), "hello from jim") && strings.Contains(m.View(), "hello from pam")) {
			t.Fatalf("%v: not both screens", s)
		}
	}
	m.w, m.ht = 160, 40
	m.Update(tkey("z"))
	if m.wall || !m.zoom || !strings.Contains(m.View(), "hello from") {
		t.Fatal("z does not show it alone")
	}
}
