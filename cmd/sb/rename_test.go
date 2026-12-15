package main

import (
	"path/filepath"
	"strings"
	"testing"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

// r in the picker renames the selected office: a form with the rules of
// a new office; a running office asks to be closed first; "default" says
// why it cannot. The outcome is a report, and the view follows the office
// it shows to its new folder.
func TestRenameOfficeDialog(t *testing.T) {
	t.Setenv("SB_HOME", t.TempDir())
	m := liveTUI(t)
	m.solo = false
	if _, err := hive.CreateOffice(office.Session(m.c), "taken", ""); err != nil {
		t.Fatal(err)
	}
	m.showOffices("")
	m.Update(officesMsg{list: []hive.OfficeInfo{{Name: "acme"}, {Name: "beta"}, {Name: hive.DefaultOffice}}, running: []string{"acme"}, active: "acme"})
	if out := wantFrame(t, "offices", m); !strings.Contains(out, "Rename") {
		t.Fatalf("no Rename button:\n%s", out)
	}

	m.off.sel = 2
	if pressAll(m, "r"); m.modal == nil || m.modal.tag != "offices" || !strings.Contains(m.modal.err, "default") {
		t.Fatalf("default: %+v", m.modal)
	}

	m.off.sel = 1
	pressAll(m, "r")
	if m.modal == nil || m.modal.tag != "rename-office" || m.modal.fields[0].in.Value() != "beta" {
		t.Fatalf("no rename form: %+v", m.modal)
	}
	wantFrame(t, "rename form", m)
	for v, want := range map[string]string{"Bad Name": "lowercase", "beta": "has that name", "taken": "already", "default": "before offices"} {
		m.modal.fields[0].in.SetValue(v)
		if m.submitModal(); m.modal == nil || !strings.Contains(m.modal.err, want) {
			t.Fatalf("%q: want %q, got %+v", v, want, m.modal)
		}
	}
	m.modal.fields[0].in.SetValue("gamma")
	if cmd := m.submitModal(); cmd == nil || m.modal != nil || !strings.HasPrefix(m.status, "renaming beta to gamma") {
		t.Fatalf("a good name: status %q, modal %+v", m.status, m.modal)
	}
	if pressAll(m, "esc"); m.modal != nil {
		t.Fatal("stray dialog")
	}

	// A running office: close it first, after a question.
	m.showOffices("")
	m.off.sel = 0
	pressAll(m, "r")
	m.modal.fields[0].in.SetValue("delta")
	m.submitModal()
	if m.modal == nil || m.modal.tag != "rename-running" || m.modal.ok != "Close and rename" {
		t.Fatalf("running: %+v", m.modal)
	}
	if out := wantFrame(t, "close and rename", m); !strings.Contains(out, "acme is open") {
		t.Fatalf("no question:\n%s", out)
	}
	if pressAll(m, "esc"); m.modal == nil || m.modal.tag != "offices" {
		t.Fatal("Esc does not go back to the picker")
	}

	// The outcome; the shown office follows to its new folder.
	old := m.h.Root
	moved := filepath.Join(t.TempDir(), "offices", "gamma", "hive")
	m.Update(renamedMsg{from: "beta", to: "gamma", oldRoot: old, root: moved, lines: []string{"office beta is now gamma", "warning: workspace w1: gone"}})
	out := wantFrame(t, "renamed", m)
	if m.modal == nil || !strings.HasPrefix(m.modal.title, "Renamed beta") || !strings.Contains(out, "workspace w1: gone") || m.h.Root != moved {
		t.Fatalf("report %+v, root %s:\n%s", m.modal, m.h.Root, out)
	}
	m.Update(renamedMsg{from: "beta", to: "gamma", err: "office beta: the office is running"})
	if m.modal == nil || m.modal.tag != "offices" || !strings.Contains(m.modal.err, "running") || !m.bad {
		t.Fatalf("failure: %+v", m.modal)
	}
}

// sb office rename, with herdr not running: the office moves, and its
// usage is checked.
func TestOfficeRenameCommand(t *testing.T) {
	t.Setenv("SB_HOME", t.TempDir())
	c := &herdr.Client{Socket: filepath.Join(t.TempDir(), "none")}
	s := office.Session(c)
	if _, err := hive.CreateOffice(s, "acme", ""); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{nil, {"acme"}, {"acme", "b", "c"}} {
		if err := cmdOfficeRename(c, args); err == nil || !strings.Contains(err.Error(), "usage") {
			t.Fatalf("%v: %v", args, err)
		}
	}
	if err := cmdOfficeRename(c, []string{"default", "x"}); err == nil {
		t.Fatal("default renamed")
	}
	text, err := renameOffice(c, "acme", "beta", false)
	if err != nil || !strings.HasPrefix(text, "office acme is now beta") {
		t.Fatalf("%q %v", text, err)
	}
	if hive.OfficeExists(s, "acme") || !hive.OfficeExists(s, "beta") {
		t.Fatal("not moved")
	}
	if err := cmdOfficeRename(c, []string{"--close", "beta", "gamma"}); err != nil || !hive.OfficeExists(s, "gamma") {
		t.Fatalf("--close first: %v", err)
	}
}
