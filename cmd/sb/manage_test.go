package main

import (
	"strings"
	"testing"
)

// Agent-written text (role, task, note subjects) must never carry escape
// sequences into the human's terminal, and god is listed first.
func TestRenderManageSanitizes(t *testing.T) {
	rows := []manageRow{
		{Name: "god", Role: "orchestrator", Engine: "claude/haiku", State: "idle", God: true, Live: true},
		{Name: "alice", Role: "impl\x1b]0;pwned\x07", Engine: "claude", State: "offline", Task: "fix \x1b[2Jbug", Unread: 2, Queued: 1, Sandbox: "bwrap"},
	}
	notes := []manageNote{{When: "12:10", From: "god", Subject: "done\x1b[31m red"}}
	out := renderManage("sbtest", nil, rows, notes, 1, 1, 120, 20, "ready")
	for _, bad := range []string{"\x1b]0;", "\x07", "\x1b[2J", "\x1b[31m red"} {
		if strings.Contains(out, bad) {
			t.Fatalf("unsanitized %q in output", bad)
		}
	}
	for _, want := range []string{"god ★", "alice", "2+1q", "offline", "Latest for you", "q/Esc close"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q", want)
		}
	}
	if strings.Index(out, "god ★") > strings.Index(out, "alice") {
		t.Fatal("god must be first")
	}
}

func TestPad(t *testing.T) {
	if got := pad("abcdef", 4); got != "abc…" {
		t.Fatalf("pad cut: %q", got)
	}
	if got := pad("ab", 4); got != "ab  " {
		t.Fatalf("pad fill: %q", got)
	}
}
