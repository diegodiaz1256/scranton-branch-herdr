package main

import (
	"fmt"
	"os"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"

	"scranton-branch-herdr/internal/avatar"
	"scranton-branch-herdr/internal/office"
)

// fakeTUI is a model over fakeDash's data (no herdr, no hive).
func fakeTUI(w, h int) *tuiModel {
	v := fakeDash(tabAgents)
	m := newTUIModel(nil, nil, pluginCtx{WorkspaceID: "w1"}, true)
	m.w, m.ht, m.clock = w, h, v.Clock
	m.d = tuiData{Session: "acme", Rows: v.Rows, Now: v.Now, Feed: v.Feed, Threads: v.Threads, Tasks: v.Tasks, Delivs: v.Delivs,
		Costs: map[string]office.CostInfo{"w01": {Today: 1.25, Total: 9}}, Goals: map[string]string{"w01": "ship the \x1b[2J API"},
		Branches: map[string]string{"w01": "sb/w01"}, HumanUnread: 2, Icons: avatar.ASCII, Notes: []manageNote{{When: "11:58", From: "w01", Subject: "done \x1b[2J ✅"}},
		Hires: []office.PendingHire{{HireRequest: office.HireRequest{Name: "pam", Role: "tester \x1b]0;pwn\x07"}, From: "god"}}}
	m.d.Rows[1].Live, m.d.Rows[1].State = true, "working"
	m.memLoaded = true
	return m
}

func tkey(s string) tea.KeyMsg {
	switch s {
	case "enter":
		return tea.KeyMsg{Type: tea.KeyEnter}
	case "esc":
		return tea.KeyMsg{Type: tea.KeyEsc}
	case "tab":
		return tea.KeyMsg{Type: tea.KeyTab}
	case "down":
		return tea.KeyMsg{Type: tea.KeyDown}
	case "up":
		return tea.KeyMsg{Type: tea.KeyUp}
	case "right":
		return tea.KeyMsg{Type: tea.KeyRight}
	case "backspace":
		return tea.KeyMsg{Type: tea.KeyBackspace}
	case "space":
		return tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}}
	}
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}
}

func click(x, y int) tea.MouseMsg {
	return tea.MouseMsg{X: x, Y: y, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress}
}

// zoneAt finds a zone by id in the last frame; its center.
func zoneAt(t *testing.T, m *tuiModel, id string) (int, int) {
	t.Helper()
	for _, z := range m.z.list {
		if z.id == id {
			return z.x + z.w/2, z.y
		}
	}
	t.Fatalf("no zone %q", id)
	return 0, 0
}

// Every view at every size: exactly h lines of exactly w cells, no
// escape sequence from agent text.
func TestTUIViewFits(t *testing.T) {
	for _, sz := range [][2]int{{80, 24}, {200, 50}, {100, 30}, {60, 16}, {40, 10}} {
		for nav := 0; nav < nNav; nav++ {
			for _, sel := range []int{0, 7, 29} {
				m := fakeTUI(sz[0], sz[1])
				m.setNav(nav)
				m.moveSel(sel)
				out := m.View()
				lines := strings.Split(out, "\n")
				if len(lines) != sz[1] {
					t.Fatalf("%v nav %d: %d lines", sz, nav, len(lines))
				}
				for i, l := range lines {
					if w := ansi.StringWidth(l); w != sz[0] {
						t.Fatalf("%v nav %d line %d: %d cells: %q", sz, nav, i, w, ansi.Strip(l))
					}
				}
				for _, bad := range []string{"\x1b[2J", "\x1b]0;", "\x07", "\x1b[38;5;9m"} {
					if strings.Contains(out, bad) {
						t.Fatalf("%v nav %d: agent text leaked %q", sz, nav, bad)
					}
				}
			}
		}
	}
}

func TestTUIAgentsContent(t *testing.T) {
	m := fakeTUI(200, 50)
	m.sel[navAgents] = 1
	out := ansi.Strip(m.View())
	for _, want := range []string{"SCRANTON BRANCH", "Office acme", "Agents", "Conversations", "Hires", "Cost / Limits", "▸ Bash go test",
		"Said", "全部通过", "Focus", "Halt", "Fire", "1 hire request(s) waiting", "✉ 2 for you", "$1.25"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in\n%s", want, out)
		}
	}
	if os.Getenv("SB_TUI_DUMP") != "" {
		fmt.Println(out)
		m2 := fakeTUI(80, 24)
		m2.sel[navAgents] = 1
		fmt.Println(ansi.Strip(m2.View()))
	}
}

// Keys move the selection, switch views and open dialogs.
func TestTUIKeys(t *testing.T) {
	m := fakeTUI(120, 40)
	m.Update(tkey("down"))
	m.Update(tkey("j"))
	if m.sel[navAgents] != 2 {
		t.Fatalf("sel %d", m.sel[navAgents])
	}
	m.Update(tkey("3"))
	if m.nav != navConvs {
		t.Fatalf("nav %d", m.nav)
	}
	m.Update(tkey("tab"))
	if m.nav != navTasks {
		t.Fatalf("tab: nav %d", m.nav)
	}
	m.Update(tkey("right"))
	if m.taskCol != 1 {
		t.Fatalf("col %d", m.taskCol)
	}
	m.Update(tkey("1"))
	m.Update(tkey("m"))
	if m.modal == nil || m.modal.kind != mForm || !strings.Contains(m.modal.title, "Message") {
		t.Fatalf("m: no message form")
	}
	m.Update(tkey("esc"))
	if m.modal != nil {
		t.Fatal("esc keeps the dialog")
	}
	m.Update(tkey("f"))
	if m.modal == nil || m.modal.kind != mConfirm {
		t.Fatal("f: no confirm")
	}
	m.Update(tkey("n"))
	if m.modal != nil {
		t.Fatal("n keeps the confirm")
	}
	// The hire form: Tab moves, the engine select cycles, the toggle flips.
	m.Update(tkey("a"))
	if m.modal == nil || len(m.modal.fields) != 10 {
		t.Fatal("a: no hire form")
	}
	for _, r := range "jim" {
		m.Update(tkey(string(r)))
	}
	if m.modal.fields[0].value() != "jim" {
		t.Fatalf("name %q", m.modal.fields[0].value())
	}
	m.Update(tkey("tab"))
	m.Update(tkey("tab"))
	m.Update(tkey("tab"))
	m.Update(tkey("right"))
	if m.modal.fields[3].value() != "codex" {
		t.Fatalf("engine %q", m.modal.fields[3].value())
	}
	for i := 0; i < 4; i++ {
		m.Update(tkey("tab"))
	}
	m.Update(tkey("space"))
	if m.modal.fields[7].value() != "y" {
		t.Fatal("worktree toggle")
	}
	// The palette filters fuzzily.
	m.Update(tkey("esc"))
	m.Update(tkey(":"))
	for _, r := range "stop every" {
		m.Update(tkey(string(r)))
	}
	if items := m.modal.shown(); len(items) != 1 || items[0].key != "x" {
		t.Fatalf("palette: %v", items)
	}
	m.Update(tkey("enter"))
	if m.modal == nil || m.modal.kind != mConfirm {
		t.Fatal("palette: stop all confirm")
	}
}

// Clicks: the sidebar, a row, the detail's buttons, a hire's buttons, a
// card; a click outside a dialog closes it; the wheel scrolls.
func TestTUIMouse(t *testing.T) {
	m := fakeTUI(200, 50)
	m.View()
	x, y := zoneAt(t, m, "agent:4")
	m.Update(click(x, y))
	if m.sel[navAgents] != 4 {
		t.Fatalf("row click: sel %d", m.sel[navAgents])
	}
	m.View()
	x, y = zoneAt(t, m, "btn:m")
	m.Update(click(x, y))
	if m.modal == nil || !strings.Contains(m.modal.title, "w04") {
		t.Fatalf("button click: %+v", m.modal)
	}
	m.View()
	m.Update(click(0, 0))
	if m.modal != nil {
		t.Fatal("a click outside keeps the dialog")
	}
	m.View()
	x, y = zoneAt(t, m, "nav:5")
	m.Update(click(x, y))
	if m.nav != navHires {
		t.Fatalf("nav click: %d", m.nav)
	}
	m.View()
	x, y = zoneAt(t, m, "hbtn:e:0")
	m.Update(click(x, y))
	if m.modal == nil || !strings.Contains(m.modal.title, "Edit hire") {
		t.Fatal("hire edit button")
	}
	m.View()
	x, y = zoneAt(t, m, "m:cancel")
	m.Update(click(x, y))
	if m.modal != nil {
		t.Fatal("cancel button")
	}
	m.Update(tkey("4"))
	m.View()
	x, y = zoneAt(t, m, "card:2:1")
	m.Update(click(x, y))
	if m.taskCol != 2 || m.taskRow[2] != 1 {
		t.Fatalf("card click: %d %d", m.taskCol, m.taskRow[2])
	}
	m.View()
	m.Update(click(x, y))
	m.Update(tea.MouseMsg{X: x, Y: y, Button: tea.MouseButtonLeft, Action: tea.MouseActionRelease})
	if m.modal == nil || m.modal.kind != mText {
		t.Fatal("second click opens the card")
	}
	m.Update(tkey("esc"))
	m.Update(tkey("1"))
	m.View()
	m.Update(tea.MouseMsg{X: 60, Y: 10, Button: tea.MouseButtonWheelDown, Action: tea.MouseActionPress})
	if m.sel[navAgents] != 5 {
		t.Fatalf("wheel: sel %d", m.sel[navAgents])
	}
	// Right click: the agent's menu.
	m.View()
	x, y = zoneAt(t, m, "agent:2")
	m.Update(tea.MouseMsg{X: x, Y: y, Button: tea.MouseButtonRight, Action: tea.MouseActionPress})
	if m.modal == nil || m.modal.kind != mMenu || m.sel[navAgents] != 2 {
		t.Fatal("right click: no menu")
	}
	m.View()
	x, y = zoneAt(t, m, "m:item:1")
	m.Update(click(x, y))
	if m.modal == nil || !strings.Contains(m.modal.title, "Message w02") {
		t.Fatalf("menu item: %+v", m.modal)
	}
}

// The hire-review popup ignores keys at first and closes once no request
// waits.
func TestTUIHiresMode(t *testing.T) {
	m := fakeTUI(100, 30)
	m.hiresMode = true
	m.started = m.clock
	m.Update(tkey("q"))
	d := m.d
	d.Hires = nil
	_, cmd := m.Update(dataMsg{d: d})
	if cmd == nil {
		t.Fatal("no quit once the queue is empty")
	}
}

// A dialog covers only its box: the view left and right of it stays put.
func TestTUIModalOverlay(t *testing.T) {
	lipgloss.SetColorProfile(termenv.TrueColor)
	defer lipgloss.SetColorProfile(termenv.Ascii)
	for _, w := range []int{120, 175, 200} {
		m := fakeTUI(w, 40)
		m.d.Icons = avatar.Nerd
		m.sel[navAgents] = 1
		bg := strings.Split(m.View(), "\n")
		m.Update(tkey("a"))
		fg := strings.Split(m.View(), "\n")
		var box zone
		for _, z := range m.z.list {
			if z.id == "m:box" {
				box = z
			}
		}
		for y := box.y; y < box.y+box.h; y++ {
			l, r := ansi.Strip(ansi.Cut(bg[y], 0, box.x)), ansi.Strip(ansi.Cut(bg[y], box.x+box.w, w))
			if got := ansi.Strip(ansi.Cut(fg[y], 0, box.x)); strings.TrimRight(got, " ") != strings.TrimRight(l, " ") { // half a wide char: a space
				t.Fatalf("w %d line %d left:\n%q\n%q", w, y, l, got)
			}
			if got := ansi.Strip(ansi.Cut(fg[y], box.x+box.w, w)); strings.TrimLeft(got, " ") != strings.TrimLeft(r, " ") && !(strings.HasPrefix(got, " ") && strings.HasSuffix(r, got[1:]) && len([]rune(got)) == len([]rune(r))) {
				t.Fatalf("w %d line %d right:\n%q\n%q", w, y, r, got)
			}
		}
	}
}
