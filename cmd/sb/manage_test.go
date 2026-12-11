package main

import (
	"strings"
	"testing"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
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

// HALTED (the human's), the breaker and a usage limit show in STATE; the
// COST column carries the spend; the help lists h and t.
func TestRenderManageHaltAndCost(t *testing.T) {
	rows := []manageRow{
		{Name: "jim", State: "idle", Live: true, HumanHalted: true, Cost: "$0.42"},
		{Name: "pam", State: "idle", Live: true, CostState: "halted", Cost: "$3.10 halted"},
		{Name: "kev", State: "idle", Live: true, CostState: "limited", Cost: "limited→15:00"},
		{Name: "dwi", State: "working", Live: true, HumanHalted: true},
		{Name: "ang", State: "offline", HumanHalted: true},
	}
	out := renderManage("sbtest", nil, rows, nil, 0, 0, 160, 30, "")
	for _, want := range []string{"COST", "HALTED", "$0.42", "breaker", "$3.10 halted", "limited", "limited→15:00", "h halt/unhalt", "t steer"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q", want)
		}
	}
	for r, want := range map[int]string{0: "HALTED", 1: "breaker", 2: "limited", 3: "working", 4: "offline"} {
		if got := rowState(rows[r]); got != want {
			t.Fatalf("row %d: %q, want %q", r, got, want)
		}
	}
	if strings.Contains(renderManage("s", nil, rows, nil, 0, 0, 60, 20, ""), "COST") {
		t.Fatal("narrow view must drop COST")
	}
}

// h toggles the human's halt and leaves the breaker's alone.
func TestToggleHalt(t *testing.T) {
	h, err := hive.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	_ = h.EnsureAgent(hive.Role{Name: "jim", Kind: "claude", Cwd: "/tmp"})
	msg := toggleHalt(nil, h, manageRow{Name: "jim"})
	if !office.HumanHalted(h, "jim") || !strings.Contains(msg, "halts") {
		t.Fatalf("halt: %q", msg)
	}
	msg = toggleHalt(nil, h, manageRow{Name: "jim", HumanHalted: true})
	if office.HumanHalted(h, "jim") || !strings.Contains(msg, "unhalted") {
		t.Fatalf("unhalt: %q", msg)
	}
}
