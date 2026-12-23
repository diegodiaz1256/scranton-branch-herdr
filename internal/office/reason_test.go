package office

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"scranton-branch-herdr/internal/cost"
	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
)

func reasonHive(t *testing.T) *hive.Hive {
	t.Helper()
	t.Setenv("SB_HOME", t.TempDir())
	h, err := hive.Open(filepath.Join(t.TempDir(), "hive"))
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"god", "jim", "pam"} {
		if err := h.EnsureAgent(hive.Role{Name: n, Kind: "claude", Orchestrator: n == "god", Cwd: t.TempDir()}); err != nil {
			t.Fatal(err)
		}
	}
	return h
}

func TestStateReason(t *testing.T) {
	h := reasonHive(t)
	now := time.Now()
	want := func(name, status, w string) {
		t.Helper()
		if got := StateReason(h, name, status, now); got != w {
			t.Fatalf("%s %s: %q, want %q", name, status, got, w)
		}
	}
	want("jim", "idle", "")
	want("jim", "working", "")
	want("jim", "blocked", "waiting for you: a question in its pane")
	h.EndTurn("jim", 1, "cd api && go test ./...")
	want("jim", "idle", "waiting for tests")
	want("jim", "working", "")
	h.EndTurn("jim", 2, "npm run dev")
	want("jim", "done", "waiting for npm run dev")
	h.EndTurn("jim", 1, "")
	want("jim", "idle", "waiting for a background job")
	h.EndTurn("jim", 0, "")
	// It asked pam: it waits for her answer; she does not wait for it.
	m := h.Send(map[string]any{"to": "pam", "act": "request", "subject": "review", "body": "x"}, "jim", nil)
	h.Route(map[string]bool{"pam": true, "jim": true})
	want("jim", "idle", "waiting for pam")
	want("pam", "idle", "")
	if err := h.StartMail("pam", m.ID, "the CI run"); err != nil {
		t.Fatal(err)
	}
	want("pam", "idle", "waiting for the CI run")
	h.Send(map[string]any{"to": "human", "act": "request", "subject": "which one?", "body": "x"}, "jim", nil)
	h.Route(map[string]bool{"pam": true, "jim": true})
	want("jim", "idle", "waiting for you")
	until := time.Date(now.Year(), now.Month(), now.Day(), 23, 59, 0, 0, time.Local)
	cost.SetLimited(h, "jim", &cost.Hit{Kind: cost.KindUsage, Reset: until, Text: "x"}, "pane", now)
	want("jim", "idle", "usage limit until 23:59")
}

func TestShellCommands(t *testing.T) {
	ps := []shellProc{
		{10, 1, []string{"/usr/bin/bwrap", "--ro-bind", "/", "/", "claude"}},
		{11, 10, []string{"sh", "-c", "exec claude"}}, // the sandbox's own
		{12, 10, []string{"claude", "--resume", "x"}},
		{20, 12, []string{"/bin/bash", "-c", "-l", "source /tmp/snap.sh && eval 'go test ./... -run '\\''X'\\''' < /dev/null"}},
		{21, 20, []string{"bash", "-c", "inner"}},
		{30, 12, []string{"npm exec @x/server"}},
		{31, 30, []string{"sh", "-c", "server-stdio"}}, // an MCP server
		{40, 12, []string{"/bin/sh", "-c", "/home/u/.local/bin/sb hook --claude"}},
		{50, 12, []string{"zsh", "-c", "npm run dev"}},
		{51, 12, []string{"bash"}},
	}
	got := shellCommands(ps)
	if !reflect.DeepEqual(got, []string{"go test ./... -run 'X'", "npm run dev"}) {
		t.Fatalf("%q", got)
	}
	if JobLabel(got[0]) != "tests" || JobLabel(got[1]) != "npm run dev" || JobLabel("cat latest.txt") == "tests" {
		t.Fatal("labels")
	}
}

func TestRestartBlockersAndWhenFree(t *testing.T) {
	h := reasonHive(t)
	screen := "\x1b[38;5;244m────────────\x1b[0m\r\n> half typed\r\n\x1b[38;5;244m────────────\x1b[0m\r\n"
	c, _ := fakeSock(t, func(method string, _ map[string]any) any {
		if method == "pane.read" {
			return map[string]any{"read": map[string]any{"text": screen}, "text": screen}
		}
		return map[string]any{}
	})
	a := herdr.Agent{PaneID: "p1", Status: "idle"}
	if got := strings.Join(RestartBlockers(c, h, "jim", a), "|"); !strings.Contains(got, "unsent text") || !strings.Contains(got, "half typed") {
		t.Fatalf("%q", got)
	}
	screen = "> \r\n"
	if got := RestartBlockers(c, h, "jim", a); len(got) != 0 {
		t.Fatalf("free, but %q", got)
	}
	h.EndTurn("jim", 1, "")
	if got := RestartBlockers(c, h, "jim", a); len(got) != 1 {
		t.Fatalf("%q", got)
	}
	a.Status = "working"
	if got := RestartBlockers(c, h, "jim", a); len(got) != 1 || got[0] != "it is working" {
		t.Fatalf("%q", got)
	}
	if err := WhenFree(h, "jim", true); err != nil || !reflect.DeepEqual(WhenFreeList(h), []string{"jim"}) {
		t.Fatal(err, WhenFreeList(h))
	}
	// Nobody of that name runs an old sb: the sleeper forgets it and ends.
	done := make(chan bool)
	go func() { RunWhenFree(c, h, 10*time.Millisecond, 5*time.Second); close(done) }()
	select {
	case <-done:
	case <-time.After(4 * time.Second):
		t.Fatal("the sleeper goes on with nobody to wait for")
	}
	if _, err := os.Stat(whenFreePath(h, "jim")); err == nil {
		t.Fatal("still marked")
	}
}
