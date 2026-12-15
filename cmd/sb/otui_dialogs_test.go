package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/transfer"
)

// pressAll sends keys; "text:abc" types it.
func pressAll(m *tuiModel, keys ...string) tea.Cmd {
	var cmd tea.Cmd
	for _, k := range keys {
		switch {
		case strings.HasPrefix(k, "text:"):
			_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k[5:])})
		case k == "ctrl+j":
			_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyCtrlJ})
		default:
			_, cmd = m.Update(tkey(k))
		}
	}
	return cmd
}

// liveTUI is a model over a hive on disk and a herdr that does not answer.
func liveTUI(t *testing.T) *tuiModel {
	t.Helper()
	h := memHive(t)
	m := newTUIModel(&herdr.Client{Socket: filepath.Join(t.TempDir(), "none")}, h, pluginCtx{}, true)
	m.w, m.ht = 120, 40
	return m
}

func wantFrame(t *testing.T, what string, m *tuiModel) string {
	t.Helper()
	out := m.View()
	lines := strings.Split(out, "\n")
	if len(lines) != m.ht {
		t.Fatalf("%s %dx%d: %d lines", what, m.w, m.ht, len(lines))
	}
	for i, l := range lines {
		if w := ansi.StringWidth(l); w != m.w {
			t.Fatalf("%s %dx%d line %d: %d cells: %q", what, m.w, m.ht, i, w, ansi.Strip(l))
		}
	}
	return ansi.Strip(out)
}

// Every dialog, over the view and alone in a popup, fills exactly its
// screen and keeps its buttons in it.
func TestTUIDialogsFit(t *testing.T) {
	long := strings.Repeat("a long 录错误 title 🎉 ", 20)
	open := map[string]func(m *tuiModel){
		"message": func(m *tuiModel) { m.openMessage("w01", strings.Repeat("line\n", 30)) },
		"steer":   func(m *tuiModel) { m.openSteer("w01") },
		"compose": func(m *tuiModel) { m.openCompose("") },
		"hire":    func(m *tuiModel) { m.openHire() },
		"task":    func(m *tuiModel) { m.openTask(nil) },
		"card": func(m *tuiModel) {
			m.openCard(taskCard{ID: "t1", Title: long, Raw: map[string]any{"description": long}})
		},
		"assign": func(m *tuiModel) { m.openAssign(taskCard{ID: "t1", Title: long}) },
		"offices": func(m *tuiModel) {
			m.openOffices(long)
			m.Update(officesMsg{list: []hive.OfficeInfo{{Name: "acme", Project: "/home/u/" + strings.Repeat("deep/", 40)}}, running: []string{"acme"}, active: "acme"})
		},
		"new office": func(m *tuiModel) { m.openNewOffice() },
		"import":     func(m *tuiModel) { m.openImport() },
		"launcher":   func(m *tuiModel) { m.start("launcher", "") },
		"keys":       func(m *tuiModel) { m.start("keys", "") },
		"quick":      func(m *tuiModel) { m.start("quick", "jim") },
		"quick here": func(m *tuiModel) { m.start("quick", "") },
	}
	for name, fn := range open {
		for _, sz := range [][2]int{{200, 50}, {80, 24}, {60, 14}, {40, 10}} {
			for _, solo := range []bool{false, true} {
				m := fakeTUI(sz[0], sz[1])
				m.solo = solo
				fn(m)
				if m.modal == nil {
					t.Fatalf("%s: no dialog", name)
				}
				wantFrame(t, name, m)
				if m.modal.kind == mForm {
					zoneAt(t, m, "m:ok")
					m.modal.err = long
					wantFrame(t, name+" with an error", m)
					zoneAt(t, m, "m:ok")
				}
			}
		}
	}
}

// A message box takes line breaks; Enter sends; a stray click outside does
// not throw away what was typed.
func TestTUIMessageBox(t *testing.T) {
	m := fakeTUI(120, 40)
	m.openMessage("w01", "")
	pressAll(m, "text:first", "ctrl+j", "text:second")
	if got := m.modal.values()[0]; got != "first\nsecond" {
		t.Fatalf("%q", got)
	}
	m.View()
	m.Update(click(0, 0))
	if m.modal == nil {
		t.Fatal("a click outside lost the text")
	}
	if cmd := pressAll(m, "enter"); cmd == nil || m.modal != nil {
		t.Fatal("Enter did not send")
	}
	m.openMessage("w01", "")
	pressAll(m, "enter")
	if m.modal == nil || m.modal.err == "" {
		t.Fatal("an empty message was accepted")
	}
}

// A popup with one dialog: Esc closes it, what fails comes back with the
// text, what works ends the program.
func TestTUISolo(t *testing.T) {
	quits := func(cmd tea.Cmd) bool {
		if cmd == nil {
			return false
		}
		_, ok := cmd().(tea.QuitMsg)
		return ok
	}
	m := fakeTUI(100, 12)
	m.solo, m.mode = true, "send"
	m.start("send", "god")
	if out := wantFrame(t, "solo", m); !strings.Contains(out, "Message god") || strings.Contains(out, "SCRANTON") {
		t.Fatalf("not the dialog alone:\n%s", out)
	}
	pressAll(m, "text:go", "enter")
	if !m.busy {
		t.Fatal("the popup does not wait for the outcome")
	}
	wantFrame(t, "busy", m)
	if _, cmd := m.Update(failed("message not sent: no pane")); quits(cmd) || m.modal == nil || m.modal.values()[0] != "go" || m.modal.err == "" {
		t.Fatal("a failure lost the text")
	}
	pressAll(m, "enter")
	if _, cmd := m.Update(statusMsg{text: "sent", reload: true}); !quits(cmd) {
		t.Fatal("still open after it worked")
	}
	m = fakeTUI(100, 12)
	m.solo = true
	m.start("steer", "w01")
	m.started = time.Now()
	if pressAll(m, "esc"); m.modal == nil {
		t.Fatal("a stray Esc at the start closed the popup")
	}
	m.started = time.Time{}
	if !quits(pressAll(m, "esc")) {
		t.Fatal("Esc does not close the popup")
	}
	// The launcher hands over the action it picked.
	m = fakeTUI(100, 30)
	m.solo = true
	m.start("launcher", "")
	pressAll(m, "text:stop-all", "enter")
	if m.after != "stop-all" {
		t.Fatalf("after %q", m.after)
	}
}

// Opening a conversation reads it: the counter goes down at once and the
// mail is filed. Looking at the list does not.
func TestTUIReadLowersUnread(t *testing.T) {
	m := liveTUI(t)
	m.h.Send(map[string]any{"to": "human", "act": "inform", "subject": "ready", "body": "**done**\nsee it"}, "jim", nil)
	m.h.Send(map[string]any{"to": "human", "act": "query", "subject": "which one?"}, "jim", nil)
	m.h.Route(nil)
	m.Update(dataMsg{d: m.ld.load("")})
	if m.d.HumanUnread != 2 {
		t.Fatalf("unread %d", m.d.HumanUnread)
	}
	pressAll(m, "3")
	wantFrame(t, "conversations", m)
	if m.d.HumanUnread != 2 {
		t.Fatal("the list marked them read")
	}
	for left := 1; left >= 0; left-- {
		cmd := pressAll(m, "i")
		if cmd == nil || m.d.HumanUnread != left || !m.convOpen {
			t.Fatalf("unread %d, want %d", m.d.HumanUnread, left)
		}
		cmd()
		if n := len(m.h.Pending("human")); n != left {
			t.Fatalf("on disk %d, want %d", n, left)
		}
	}
	if out := wantFrame(t, "read", m); strings.Contains(out, " unread ─") || !strings.Contains(out, "✉ 0 for you") {
		t.Fatal(out)
	}
}

// New data never moves the selection to another conversation, and a reply
// goes where its box was opened.
func TestTUISelectionFollows(t *testing.T) {
	m := fakeTUI(160, 40)
	m.setNav(navConvs)
	m.sel[navConvs] = 1
	id := m.d.Threads[1].ID
	pressAll(m, "r", "text:yes")
	d := m.d
	d.Threads = append([]thread{{ID: "new", Subject: "just in"}}, d.Threads...)
	m.Update(dataMsg{d: d})
	if t2 := m.selThread(); t2.ID != id || m.replyTo != id {
		t.Fatalf("selected %q, reply to %q, want %q", t2.ID, m.replyTo, id)
	}
}

// The human's changes to the board reach tasks.json and the agents.
func TestTUITaskActions(t *testing.T) {
	m := liveTUI(t)
	file := filepath.Join(m.h.Root, "tasks.json")
	if err := os.WriteFile(file, []byte(`[{"id":"t1","title":"API","status":"doing","owner":"jim","extra":7},{"id":"t2","title":"Page","status":"todo"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	load := func() { m.ld.stale.Store(true); m.Update(dataMsg{d: m.ld.load("")}) }
	done := func(cmd tea.Cmd) {
		t.Helper()
		msg := cmd()
		if s, ok := msg.(statusMsg); !ok || s.fail {
			t.Fatalf("%+v", msg)
		}
		m.Update(msg)
		load()
	}
	load()
	pressAll(m, "4")
	if c := m.selCard(); c == nil || c.ID != "t2" {
		t.Fatalf("first card %+v", c)
	}
	done(pressAll(m, ">"))
	if c := m.selCard(); c == nil || c.ID != "t2" || c.Status != "doing" {
		t.Fatalf("after the move %+v", c)
	}
	pressAll(m, "n", "text:Docs")
	done(m.submitModal())
	if c := m.selCard(); c == nil || c.Title != "Docs" || c.Status != "doing" {
		t.Fatalf("new card %+v", c)
	}
	// Assign: the field the card already has (owner), and jim is told.
	m.selectCard("t1")
	m.openAssign(*m.selCard())
	m.modal.msel = 0 // nobody
	done(pressAll(m, "enter"))
	b, _ := os.ReadFile(file)
	if s := string(b); strings.Contains(s, "assignee") || strings.Contains(s, `"jim"`) || !strings.Contains(s, `"extra"`) {
		t.Fatalf("%s", s)
	}
	if len(m.h.Pending("jim")) == 0 {
		t.Fatal("jim was not told")
	}
	// Cancel asks first; a drag drops a card on a column.
	m.selectCard("t1")
	if pressAll(m, "d"); m.modal == nil || m.modal.kind != mConfirm {
		t.Fatal("cancel did not ask")
	}
	done(pressAll(m, "y"))
	if c := m.selCard(); c.ID != "t1" || c.Status != "cancelled" {
		t.Fatalf("%+v", c)
	}
	wantFrame(t, "board", m)
	x, y := zoneAt(t, m, "card:3:0")
	m.Update(click(x, y))
	x, y = zoneAt(t, m, "scroll:col:0")
	_, cmd := m.Update(tea.MouseMsg{X: x, Y: y, Button: tea.MouseButtonLeft, Action: tea.MouseActionRelease})
	if cmd == nil {
		t.Fatal("the drop did nothing")
	}
	done(cmd)
	if c := m.selCard(); c.ID != "t1" || c.Status != "todo" {
		t.Fatalf("after the drop %+v", c)
	}
}

// The office picker: the running one is marked, opening another asks whether
// it keeps running, a bad folder or name stays in the form.
func TestTUIOffices(t *testing.T) {
	m := liveTUI(t)
	pressAll(m, "O")
	m.Update(officesMsg{list: []hive.OfficeInfo{{Name: "acme", Project: "/w/acme", Agents: 3}, {Name: "beta", Project: "/w/beta"}}, running: []string{"acme"}, active: "acme"})
	out := wantFrame(t, "picker", m)
	for _, want := range []string{"● running", "closed", "/w/beta", "never", "New office", "Import", "Export"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in\n%s", want, out)
		}
	}
	pressAll(m, "down", "enter")
	if m.modal == nil || m.modal.tag != "switch-office" {
		t.Fatal("it did not ask about acme")
	}
	if pressAll(m, "esc"); m.modal == nil || m.modal.tag != "offices" {
		t.Fatal("Esc does not go back to the picker")
	}
	pressAll(m, "n")
	m.modal.fields[0].in.SetValue("Bad Name")
	if m.submitModal(); m.modal.err == "" || m.modal.focus != 0 {
		t.Fatal("a bad name was accepted")
	}
	m.modal.fields[0].in.SetValue("gamma")
	m.modal.fields[1].in.SetValue("~/not here")
	if m.submitModal(); !strings.Contains(m.modal.err, "not a folder") || m.modal.focus != 1 {
		t.Fatalf("a bad folder was accepted: %q", m.modal.err)
	}
	// An export never overwrites a file.
	m.openExport("acme")
	f := filepath.Join(t.TempDir(), "a"+transfer.Ext)
	_ = os.WriteFile(f, nil, 0o600)
	m.modal.fields[0].in.SetValue(f)
	if m.submitModal(); m.modal == nil || !strings.Contains(m.modal.err, "exists") {
		t.Fatal("it would overwrite a file")
	}
}

// With no office or nobody in it, the view says the next step, and no key
// or click reaches for an office that is not there.
func TestTUIFirstRun(t *testing.T) {
	m := newTUIModel(nil, nil, pluginCtx{}, true)
	for _, sz := range [][2]int{{80, 24}, {200, 50}, {40, 10}} {
		m.w, m.ht = sz[0], sz[1]
		if out := wantFrame(t, "welcome", m); !strings.Contains(out, "Create an office") {
			t.Fatal(out)
		}
	}
	m.w, m.ht = 120, 30
	wantFrame(t, "welcome", m)
	for _, z := range append([]zone{}, m.z.list...) {
		m.Update(click(z.x, z.y))
		m.modal = nil
		m.View()
	}
	for _, k := range strings.Split("amthrifxsNYcoO:1234567890ey/ ", "") {
		m.Update(tkey(k))
		m.modal = nil
	}
	m = liveTUI(t)
	m.Update(dataMsg{d: tuiData{Session: "acme"}})
	if out := wantFrame(t, "empty", m); !strings.Contains(out, "Start the orchestrator") {
		t.Fatal(out)
	}
}

func TestMarkdown(t *testing.T) {
	src := "# Plan\n\nSome **bold** and `code` text that is long enough to wrap at thirty.\n\n- one\n  - two\n1. first\n- [x] ok\n\n```go\nx := 1 // **raw**\n```\n\n| a | b |\n|---|---|\n| 1 | 2 |\n\n> said \x1b[2J\n"
	ls := mdLines(src, 30)
	for _, l := range ls {
		if ansi.StringWidth(l) > 30 {
			t.Fatalf("too wide: %q", l)
		}
	}
	out := ansi.Strip(strings.Join(ls, "\n"))
	for _, want := range []string{"Plan\n━", "Some bold and code", "• one", "◦ two", "☑ ok", "x := 1 // **raw**", "│"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in\n%s", want, out)
		}
	}
	if strings.Contains(strings.Join(ls, "\n"), "\x1b[2J") || strings.Contains(out, "**bold") {
		t.Fatal(out)
	}
	if got := ansi.Strip(strings.Join(mdMail("a\nb", 20), "|")); got != "a|b" {
		t.Fatalf("%q", got)
	}
}
