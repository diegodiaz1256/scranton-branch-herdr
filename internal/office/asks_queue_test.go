package office

import (
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/mcp"
)

func queueHive(t *testing.T) *hive.Hive {
	t.Helper()
	t.Setenv("SB_HOME", t.TempDir())
	h, _ := testHive(t)
	if err := h.UpdateOffice(func(o *hive.Office) { o.Orchestrator = "god" }); err != nil {
		t.Fatal(err)
	}
	old := askEvery
	askEvery = 10 * time.Millisecond
	t.Cleanup(func() { askEvery = old })
	return h
}

func askPayload() map[string]any {
	return map[string]any{"tool_name": "Bash", "tool_input": map[string]any{"command": "npm test"}}
}

// waitAsk: the one request the hook filed.
func waitAsk(t *testing.T, h *hive.Hive) PermAskReq {
	t.Helper()
	for i := 0; i < 300; i++ {
		if w := WaitingAsks(h); len(w) == 1 {
			return w[0]
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("no request filed")
	return PermAskReq{}
}

// By default the question goes to the human's queue, never to god; the
// dashboard's answer is the hook's decision, and a second answer is refused.
func TestPermissionGoesToHumanQueue(t *testing.T) {
	h := queueHive(t)
	got := make(chan map[string]any, 1)
	go func() { got <- AskPermission(nil, h, "jim", askPayload(), make(chan os.Signal)) }()
	r := waitAsk(t, h)
	if n := len(h.Pending("god")); n != 0 {
		t.Fatalf("god was mailed (%d)", n)
	}
	if InDialog(h, "god") {
		t.Fatal("god counts as in a dialog")
	}
	if _, err := AnswerAsk(h, r.ID, true, false, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := AnswerAskVia(h, r.ID, false, false, "", "phone"); err != ErrAskOver {
		t.Fatalf("second answer: %v", err)
	}
	select {
	case d := <-got:
		if d["behavior"] != "allow" {
			t.Fatalf("decision %v", d)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the hook did not decide")
	}
	b, _ := os.ReadFile(h.LogPath())
	if !strings.Contains(string(b), `"via":"dashboard"`) {
		t.Fatalf("log lacks where it was answered:\n%s", b)
	}
}

// Answered in the worker's pane (the CLI ends the hook): the request leaves
// the queue, a late answer elsewhere is refused, and the log says where.
func TestPermissionAnsweredInPane(t *testing.T) {
	h := queueHive(t)
	stop := make(chan os.Signal, 1)
	got := make(chan map[string]any, 1)
	go func() { got <- AskPermission(nil, h, "jim", askPayload(), stop) }()
	r := waitAsk(t, h)
	stop <- syscall.SIGTERM
	if d := <-got; d != nil {
		t.Fatalf("decision %v", d)
	}
	if len(WaitingAsks(h)) != 0 {
		t.Fatal("still in the queue")
	}
	if _, err := AnswerAsk(h, r.ID, true, false, ""); err != ErrAskOver {
		t.Fatalf("late answer: %v", err)
	}
	b, _ := os.ReadFile(h.LogPath())
	if !strings.Contains(string(b), `"via":"its own pane"`) {
		t.Fatalf("log:\n%s", b)
	}
}

// With approvals = orchestrator god's dialog is withdrawn when the human
// answers first in the dashboard; it never files a second answer.
func TestOrchestratorDialogWithdrawn(t *testing.T) {
	h := queueHive(t)
	r := fileAsk(t, h, "perm-9", os.Getpid())
	out := make(chan string, 1)
	withdrawn := false
	go func() {
		s, _ := HumanPermission(h, r.ID, func(_ string, _ map[string]any, done <-chan struct{}) (string, map[string]any, error) {
			select {
			case <-done:
				withdrawn = true
				return "", nil, mcp.ErrWithdrawn
			case <-time.After(5 * time.Second):
				return "accept", map[string]any{"answer": "Deny"}, nil
			}
		})
		out <- s
	}()
	time.Sleep(50 * time.Millisecond)
	if _, err := AnswerAsk(h, r.ID, true, false, ""); err != nil {
		t.Fatal(err)
	}
	s := <-out
	if !withdrawn || !strings.Contains(s, "already answered") || !strings.Contains(s, "dashboard") {
		t.Fatalf("%v %q", withdrawn, s)
	}
	if a, _ := askAnswerOf(h, r.ID); !a.Allow || a.Via != ViaDashboard {
		t.Fatalf("answer %+v", a)
	}
}
