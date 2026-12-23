package main

import (
	"bytes"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"scranton-branch-herdr/internal/office"
)

func waitItems(now time.Time) []office.WaitItem {
	return []office.WaitItem{
		{Office: "acme", Kind: office.WaitPermission, ID: "p1", Agent: "jim", What: "Bash: npm test", Why: "check the fix", At: now.Add(-12 * time.Minute), Always: true},
		{Office: "beta", Kind: office.WaitGit, ID: "g1", Agent: "pam", What: "git (read) on git.example.com team/app", At: now.Add(-3 * time.Minute), Always: true},
		{Office: "beta", Kind: office.WaitHire, ID: "kev", Agent: "god", What: "hire kev (tester)", At: now.Add(-time.Minute)}}
}

// The popup lists every office's, with agent, command, reason and time, at
// every size; the header's badge says the same from any view.
func TestApprovalsPopup(t *testing.T) {
	for _, sz := range [][2]int{{120, 40}, {80, 24}, {60, 18}, {110, 14}} {
		m := fakeTUI(sz[0], sz[1])
		l := waitItems(m.clock)
		m.d.Waiting = l
		if out := checkFits(t, m, "badge"); !strings.Contains(strings.SplitN(out, "\n", 2)[0], "3 approvals, oldest 12 min") {
			t.Fatalf("%v: no badge:\n%s", sz, strings.SplitN(out, "\n", 2)[0])
		}
		m.solo = true
		m.openWaiting()
		m.Update(waitMsg(l))
		out := checkFits(t, m, "popup")
		for _, s := range []string{"jim", "acme", "12 min", "npm test", "why: check the fix", "Allow once", "Always allow", "Deny"} {
			if !strings.Contains(out, s) {
				t.Fatalf("%v: no %q:\n%s", sz, s, out)
			}
		}
		m.Update(tkey("down"))
		m.Update(tkey("down"))
		if out = checkFits(t, m, "popup"); !strings.Contains(out, "hire kev") || !strings.Contains(out, "Reject") || strings.Contains(out, "Always allow") {
			t.Fatalf("%v:\n%s", sz, out)
		}
	}
}

// The selection is the item: when the one selected goes away, a key typed
// for it does not answer the one that took its place.
func TestApprovalsPopupKeepsItsItem(t *testing.T) {
	m := fakeTUI(100, 30)
	m.solo = true
	l := waitItems(m.clock)
	m.openWaiting()
	m.Update(waitMsg(l))
	m.Update(tkey("down")) // pam's
	m.Update(waitMsg(l[1:]))
	if m.wv.sel != l[1].Key() {
		t.Fatalf("selected %q", m.wv.sel)
	}
	m.Update(waitMsg(l[2:])) // pam's was answered elsewhere
	if _, cmd := m.Update(tkey("l")); cmd != nil || len(m.wv.busy) != 0 {
		t.Fatal("the key answered the next one")
	}
	m.wv.moved = time.Time{}
	m.Update(tkey("d"))
	if m.modal == nil || !strings.HasPrefix(m.modal.title, "Reject: hire kev") {
		t.Fatalf("%+v", m.modal)
	}
	m.Update(tkey("esc"))
	if !m.waitingOpen() {
		t.Fatal("Esc did not go back to the list")
	}
	// The last one answered: the popup closes.
	m.wv.busy["x"] = true
	m.Update(waitDoneMsg{key: "x", text: "done"})
	if _, cmd := m.Update(waitMsg(nil)); cmd == nil {
		t.Fatal("still open")
	} else if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatal("not a quit")
	}
}

func TestNotifyCommand(t *testing.T) {
	t.Setenv("SB_HOME", t.TempDir())
	now := time.Date(2026, 5, 4, 19, 0, 0, 0, time.Local)
	run := func(args ...string) string {
		t.Helper()
		var b bytes.Buffer
		if err := cmdNotify(&b, args, now); err != nil {
			t.Fatal(args, err)
		}
		return b.String()
	}
	if s := run(); !strings.Contains(s, "after 2, 5, 15 min, then every 15") || !strings.Contains(s, "mail:    quiet") {
		t.Fatal(s)
	}
	run("remind", "1,10")
	run("desktop", "on")
	run("set", "mail", "off")
	if s := run("dnd", "18:00"); !strings.Contains(s, "after 1, 10 min") || !strings.Contains(s, "desktop: on") || !strings.Contains(s, "mail:    off") || !strings.Contains(s, "until May 5 18:00") {
		t.Fatal(s)
	}
	if s := run("dnd", "off"); !strings.Contains(s, "dnd:     off") {
		t.Fatal(s)
	}
	for _, bad := range [][]string{{"remind", "x"}, {"dnd", "soon"}, {"set", "mail", "loud"}, {"nope"}} {
		if cmdNotify(&bytes.Buffer{}, bad, now) == nil {
			t.Fatal(bad)
		}
	}
}
