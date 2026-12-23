package main

import (
	"strings"
	"testing"

	"scranton-branch-herdr/internal/office"
)

// The update dialog: a free agent restarts now, a busy one when it is free,
// unless told otherwise.
func TestUpdateDialog(t *testing.T) {
	list := []office.StaleAgent{{Name: "jim", Live: true}, {Name: "pam", Live: true, Blockers: []string{"runs tests", "your unsent text: “half”"}}}
	m, _, _ := delivsModel(t, map[string]string{"a.md": "x"})
	m.modal = newText("Apply the sb update", []string{"…"})
	m.modal.tag = "update"
	m.updateLoaded(staleMsg{list: list})
	for _, wh := range [][2]int{{120, 36}, {80, 24}} {
		m.w, m.ht = wh[0], wh[1]
		v := ansiStrip(m.View())
		for _, want := range []string{"restart now", "when it is free", "runs tests", "half", "Leave"} {
			if !strings.Contains(v, want) {
				t.Fatalf("%v: no %q in\n%s", wh, want, v)
			}
		}
		checkFits(t, m, "update")
	}
	hit(m, "down", "l")
	if v := ansiStrip(m.View()); !strings.Contains(v, "leave it") || strings.Contains(v, "when it is free") {
		t.Fatal(v)
	}
	hit(m, "esc")
	if m.modal != nil {
		t.Fatal("esc")
	}
}

func TestUpdateCheckText(t *testing.T) {
	got := updateCheckText([]office.StaleAgent{{Name: "jim", Live: true}, {Name: "pam", Live: true, Blockers: []string{"runs tests"}, Later: true}, {Name: "bob"}})
	for _, w := range []string{"free: restarts now", "runs tests (restarts when free)", "not running"} {
		if !strings.Contains(got, w) {
			t.Fatalf("no %q in %s", w, got)
		}
	}
}
