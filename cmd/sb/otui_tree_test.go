package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"scranton-branch-herdr/internal/hive"
)

// v in Changes: the branch tree, with each agent and its state on the branch
// it has checked out; the selection and Enter work as in the list.
func TestTUIBranchTree(t *testing.T) {
	h, proj, _ := changesHive(t)
	gitC(t, proj, "checkout", "-q", "-b", "feature/login")
	_ = os.WriteFile(filepath.Join(proj, "a.txt"), []byte("one\nLOGIN\nthree\n"), 0o644)
	gitC(t, proj, "commit", "-q", "-am", "login page")
	gitC(t, proj, "branch", "old")
	gitC(t, proj, "checkout", "-q", "-b", "css")
	_ = os.WriteFile(filepath.Join(proj, "c.css"), []byte("x\n"), 0o644)
	gitC(t, proj, "add", "-A")
	gitC(t, proj, "commit", "-q", "-m", "colors")
	gitC(t, proj, "branch", "landed", "main")
	_ = h.UpdateOffice(func(o *hive.Office) { o.Project = proj })
	_ = h.EnsureAgent(hive.Role{Name: "ann", Kind: "claude", Cwd: proj})
	mrAt.Store(time.Now().Unix()) // no forge is asked here
	defer mrAt.Store(0)
	m := newTUIModel(nil, h, pluginCtx{}, true)
	m.Update(tkey("C"))
	m.w, m.ht = 160, 40
	m.ld.changes.Store(true)
	m.ld.loadChanges(&m.d)
	m.d.Rows = []manageRow{{Name: "ann", State: "working"}, {Name: "jim", State: "idle"}, {Name: "god", State: "offline"}}
	for i, s := range m.d.Rev.Changes {
		if s.Branch == "css" {
			m.sel[navChanges] = i
		}
	}
	m.Update(tkey("v"))
	if out := checkFits(t, m, "tree not read"); !strings.Contains(out, "reading the branches") {
		t.Fatalf("before the first read:\n%s", out)
	}
	m.ld.tree.Store(true)
	m.ld.loadChanges(&m.d) // at once, not after changesEvery
	for _, sz := range [][2]int{{60, 20}, {80, 24}, {100, 30}, {160, 40}} {
		m.w, m.ht = sz[0], sz[1]
		out := checkFits(t, m, "tree")
		if !strings.Contains(out, "● ann working") {
			t.Fatalf("%v: no agent:\n%s", sz, out)
		}
	}
	out := checkFits(t, m, "tree")
	for _, want := range []string{"branch tree", "├─ feature/login", "─ css", "● jim idle", "login page", "Not shown: 1 already merged: landed"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q", want)
		}
	}
	for i, s := range m.changeRows() {
		if s.Branch == "css" {
			m.sel[navChanges] = i
		}
	}
	m.Update(tkey("enter"))
	if out := checkFits(t, m, "files"); m.ch.level != chFiles || !strings.Contains(out, "c.css") {
		t.Fatalf("files:\n%s", out)
	}
	m.Update(tkey("esc"))
	m.Update(tkey("v"))
	if s := m.selChange(); m.ch.tree || s == nil || s.Branch != "css" {
		t.Fatalf("back in the list: %+v", s)
	}
	if t.Failed() {
		t.Fatalf("\n%s", out)
	}
}
