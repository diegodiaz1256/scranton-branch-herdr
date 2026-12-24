package main

import (
	"strings"
	"testing"
	"time"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
)

// Reading the inbox makes mail seen; hive_start, and an answer that leaves
// the request open, make it in progress; the roster shows it.
func TestMailStatesOverMCP(t *testing.T) {
	h, err := hive.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range []string{"god", "jim"} {
		_ = h.EnsureAgent(hive.Role{Name: a, Kind: "claude", Cwd: "/tmp"})
	}
	c := &herdr.Client{Socket: t.TempDir() + "/none.sock"}
	call := func(name string, args map[string]any) (string, error) {
		t.Helper()
		for _, tl := range mcpServer(c, h, "jim").Tools {
			if tl.Name == name {
				return tl.Handler(args)
			}
		}
		t.Fatalf("no tool %s", name)
		return "", nil
	}
	a := h.Send(map[string]any{"to": "jim", "act": "request", "subject": "one"}, "god", nil)
	b := h.Send(map[string]any{"to": "jim", "act": "request", "subject": "two"}, "god", nil)
	state := func(want string) {
		t.Helper()
		if got := h.CountMail("jim", h.Pending("jim")).Detail(); got != want {
			t.Fatalf("%q, want %q", got, want)
		}
	}
	state("2 new")
	_, _ = call("hive_inbox", nil)
	state("2 seen")
	if _, err := call("hive_start", map[string]any{"id": a.ID, "waiting_for": "the test run"}); err != nil {
		t.Fatal(err)
	}
	state("1 seen, 1 in progress, waiting for: the test run")
	if s := rosterText(c, h); !strings.Contains(s, "inbox=2 (1 seen, 1 in progress, waiting for: the test run)") {
		t.Fatal(s)
	}
	if _, err := call("hive_reply", map[string]any{"in_reply_to": b.ID, "act": "agree", "body": "on it"}); err != nil {
		t.Fatal(err)
	}
	state("2 in progress, waiting for: the test run")
	if _, err := call("hive_start", map[string]any{"id": "nope"}); err == nil {
		t.Fatal("started an unknown message")
	}
	_, _ = call("hive_reply", map[string]any{"in_reply_to": a.ID, "body": "ok"})
	state("1 in progress")
	h.Send(map[string]any{"to": "jim", "act": "inform", "subject": "fyi"}, "god", nil)
	_, _ = call("hive_inbox", nil)
	state("1 in progress; 1 notice")
	if s := rosterText(c, h); !strings.Contains(s, "inbox=1 (1 in progress; 1 notice)") {
		t.Fatal(s)
	}
	if h.FileRead("jim", time.Time{}, time.Now()) != 1 {
		t.Fatal("hive_inbox did not mark it read")
	}
	state("1 in progress")
}

// hive_inbox takes as read only what surely reaches the model.
func TestReadWhole(t *testing.T) {
	small, big := hive.Message{ID: "a", Body: "x"}, hive.Message{ID: "b", Body: strings.Repeat("x", inboxWhole)}
	if n := len(readWhole([]hive.Message{small, small})); n != 2 {
		t.Fatal(n)
	}
	if n := len(readWhole([]hive.Message{small, big, small})); n != 1 {
		t.Fatal(n)
	}
}
