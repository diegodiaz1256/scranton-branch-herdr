package main

import (
	"os"
	"strings"
	"testing"
	"time"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

// Alt+N: approvals and questions first, then crashes, then mail for the
// human, then idle agents with unread mail; again from that agent: the next.
func TestNextAgentThatNeedsMe(t *testing.T) {
	h := memHive(t)
	for _, n := range []string{"god", "amy", "bob", "cat", "dan", "eve"} {
		if err := h.EnsureAgent(hive.Role{Name: n, Kind: "claude"}); err != nil {
			t.Fatal(err)
		}
	}
	_ = h.UpdateOffice(func(o *hive.Office) { o.Orchestrator = "god" })
	live := map[string]herdr.Agent{"god": {Status: "working"}, "amy": {Status: "idle"}, "bob": {Status: "blocked"}, "dan": {Status: "idle"}, "eve": {Status: "working"}}
	h.Send(map[string]any{"to": "amy", "act": "request", "subject": "x"}, "god", nil) // amy: idle with mail
	h.Send(map[string]any{"to": "human", "act": "inform", "subject": "look at this"}, "dan", nil)
	office.MarkCrashed(h, "cat", 4)
	asks := []office.PermAskReq{{ID: "perm-1", Agent: "eve", Tool: "Bash", At: time.Now(), Pid: os.Getpid()}}
	list := rankNeedy(h, live, asks)
	var got []string
	for _, n := range list {
		got = append(got, n.name)
	}
	if strings.Join(got, ",") != "bob,eve,cat,dan,amy" && strings.Join(got, ",") != "eve,bob,cat,dan,amy" {
		t.Fatalf("order: %v", got)
	}
	first, _ := pickNext(list, "")
	if first.name != list[0].name {
		t.Fatal(first)
	}
	if n, _ := pickNext(list, "amy"); n.name != list[0].name { // round
		t.Fatalf("after the last: %s", n.name)
	}
	if n, _ := pickNext(list, "cat"); n.name != "dan" || !strings.Contains(n.why, "look at this") {
		t.Fatalf("after cat: %+v", n)
	}
	if _, ok := pickNext(nil, ""); ok {
		t.Fatal("empty list picks")
	}
}

// The jump popup lists every agent (more than nine), fuzzy filtered.
func TestJumpPopup(t *testing.T) {
	m := fakeTUI(100, 30)
	m.h = memHive(t)
	for i := 0; i < 12; i++ {
		_ = m.h.EnsureAgent(hive.Role{Name: "agent" + itoa(i), Role: "worker", Kind: "claude"})
	}
	_ = m.h.EnsureAgent(hive.Role{Name: "scranton", Display: "Michael Scott", Kind: "claude"})
	m.c = &herdr.Client{Socket: t.TempDir() + "/none"}
	m.openJump()
	if m.modal == nil || len(m.modal.items) != len(m.h.Members()) || len(m.modal.items) < 13 {
		t.Fatal("not every agent is listed")
	}
	m.modal.filter.SetValue("mscott")
	if s := m.modal.shown(); len(s) == 0 || !strings.Contains(s[0].title, "Michael Scott") {
		t.Fatalf("fuzzy: %v", s)
	}
	m.modal.filter.SetValue("agent11")
	if s := m.modal.shown(); len(s) == 0 || !strings.Contains(s[0].title, "agent11") {
		t.Fatalf("by id: %v", s)
	}
}

// A secret that cannot be read: a yellow line in the pane, a toast, both
// naming the variables (never a value).
func TestSecretWarning(t *testing.T) {
	if p, _, _ := secretWarning("jim", nil); p != "" {
		t.Fatal("warning without variables")
	}
	p, title, body := secretWarning("jim", []string{"OPENAI_API_KEY", "GH_TOKEN"})
	if !strings.Contains(p, "GH_TOKEN, OPENAI_API_KEY") || !strings.Contains(p, "\x1b[33m") || !strings.Contains(title, "jim") || !strings.Contains(body, "GH_TOKEN") {
		t.Fatalf("%q %q %q", p, title, body)
	}
}
