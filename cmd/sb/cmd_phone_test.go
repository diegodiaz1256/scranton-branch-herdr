package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/office"
)

func TestSplitWheel(t *testing.T) {
	for _, x := range []struct {
		in, text string
		wheel    int
	}{
		{"hola\r", "hola\r", 0},
		{"a\x1b[<64;3;4Mb\x1b[<64;3;4M", "ab", -2},
		{"\x1b[<65;3;4M\x1b[<0;1;1M\x1b[<0;1;1m", "", 1},
		{"\x1b[A\x1b[<x", "\x1b[A\x1b[<x", 0},
	} {
		if s, w := splitWheel(x.in); s != x.text || w != x.wheel {
			t.Errorf("%q: %q %d", x.in, s, w)
		}
	}
}

func TestDesk(t *testing.T) {
	_, h := connTUI(t)
	deskOut, _ = os.Create(filepath.Join(t.TempDir(), "out"))
	defer func() { deskOut = os.Stdout }()
	m := newDesk(&herdr.Client{Socket: filepath.Join(t.TempDir(), "none")}, h)
	m.Update(tea.WindowSizeMsg{Width: 44, Height: 30})
	if m.setData(tuiData{}); m.status().State != "idle" || !strings.Contains(m.View(), "Nothing waits") {
		t.Fatal(m.View())
	}
	h.Send(map[string]any{"to": "human", "act": "query", "subject": "Which color?", "body": "Red or blue?\n\n1. red\n2. blue"}, "jim", nil)
	h.Route(nil)
	p := office.PendingHire{From: "god"}
	p.Name, p.Role = "dwight", "security"
	d := m.ld.load("")
	d.Hires = []office.PendingHire{p}
	m.setData(d)
	if len(m.items) != 2 || m.status().State != "blocked" {
		t.Fatalf("%+v", m.items)
	}
	for _, l := range strings.Split(m.View(), "\n") {
		if vw(l) != 44 {
			t.Fatalf("a line of %d: %q", vw(l), l)
		}
	}
	// A tap opens the hire; its buttons are there; nothing is approved yet.
	y := -1
	for l, a := range m.z {
		if a == "open:0" {
			y = l
		}
	}
	m.Update(tea.MouseMsg{Y: y, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	if m.open == nil || m.open.kind != "hire" || !strings.Contains(m.View(), "Approve") {
		t.Fatal(m.View())
	}
	m.Update(tkey("enter")) // an empty line goes back
	if m.open != nil {
		t.Fatal("still open")
	}
	// A message: a digit is an answer there, not a button.
	m.typed("2")
	if m.open == nil || m.open.kind != "mail" || !strings.Contains(m.View(), "Red or blue?") {
		t.Fatal(m.View())
	}
	cmd := m.typed("2")
	if cmd == nil {
		t.Fatal("no reply")
	}
	if r := cmd().(deskDone); r.bad || !strings.Contains(r.note, "jim") {
		t.Fatalf("%+v", r)
	}
	if ms := h.Pending("jim"); len(ms) != 1 || ms[0].Body != "2" || ms[0].From != "human" {
		t.Fatalf("%+v", ms)
	}
}
