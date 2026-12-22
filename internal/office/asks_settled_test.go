package office

import (
	"os"
	"strings"
	"testing"
	"time"

	"scranton-branch-herdr/internal/hive"
)

func bash(cmd string) map[string]any {
	return map[string]any{"tool_name": "Bash", "tool_input": map[string]any{"command": cmd}}
}

func sendJim(h *hive.Hive) {
	h.Send(map[string]any{"to": "jim", "act": "request", "subject": "next"}, "god", nil)
}

// startAsk runs a hook; the test ends only once the hook did.
func startAsk(t *testing.T, h *hive.Hive, p map[string]any) <-chan map[string]any {
	t.Helper()
	got, stop, done := make(chan map[string]any, 1), make(chan os.Signal, 1), make(chan struct{})
	go func() {
		got <- AskPermission(nil, h, "jim", p, stop)
		close(done)
	}()
	t.Cleanup(func() { stop <- os.Interrupt; <-done })
	return got
}

func quickAsks(t *testing.T) {
	t.Helper()
	old := askEvery
	askEvery = 10 * time.Millisecond
	t.Cleanup(func() { askEvery = old })
}

// Answered in the pane while its hook lives on: the turn's end drops the
// request, the hook exits, and new mail wakes the agent. Until then the
// wake is held, logged once, with its reason.
func TestStaleAskDoesNotBlockMail(t *testing.T) {
	c, f, h := openTestOffice(t)
	quickAsks(t)
	got := startAsk(t, h, bash("npm test"))
	waitAsk(t, h)
	sendJim(h)
	for range 3 { // really pending: not woken
		if _, err := RouteAndWake(c, h); err != nil {
			t.Fatal(err)
		}
	}
	if f.count("jim") != 0 || WakeHeld(h, "jim") != HeldDialog || WakeHeldText(h, "jim") == "" {
		t.Fatalf("prompts %d, held %q", f.count("jim"), WakeHeld(h, "jim"))
	}
	if n := strings.Count(logText(h), `"kind":"wake-held"`); n != 1 {
		t.Fatalf("logged %d times", n)
	}
	if n := AsksSettled(h, "pam", "Stop", nil); n != 0 {
		t.Fatal("another agent's turn dropped jim's request")
	}
	if n := AsksSettled(h, "jim", "Stop", map[string]any{}); n != 1 {
		t.Fatalf("dropped %d", n)
	}
	select {
	case d := <-got:
		if d != nil {
			t.Fatalf("the hook decided %v", d)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the hook still waits")
	}
	if _, err := RouteAndWake(c, h); err != nil {
		t.Fatal(err)
	}
	if f.count("jim") != 1 || WakeHeld(h, "jim") != "" {
		t.Fatalf("prompts %d, held %q", f.count("jim"), WakeHeld(h, "jim"))
	}
	if l := logText(h); strings.Count(l, `"kind":"permission-answered"`) != 1 || !strings.Contains(l, `"via":"`+ViaPane+`"`) {
		t.Fatalf("log:\n%s", l)
	}
}

// Two requests, one answered in the pane: only that one goes.
func TestOneOfTwoAsksSettled(t *testing.T) {
	h := queueHive(t)
	for _, cmd := range []string{"npm test", "npm run lint"} {
		startAsk(t, h, bash(cmd))
	}
	for i := 0; i < 300 && len(WaitingAsks(h)) != 2; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if n := AsksSettled(h, "jim", "PostToolUse", bash("ls")); n != 0 {
		t.Fatal("an unrelated call dropped a request")
	}
	if n := AsksSettled(h, "jim", "PostToolUseFailure", bash("npm test")); n != 1 {
		t.Fatalf("dropped %d", n)
	}
	w := WaitingAsks(h)
	if len(w) != 1 || w[0].Input["command"] != "npm run lint" || !InDialog(h, "jim") {
		t.Fatalf("left: %+v", w)
	}
	// Any other notification says nothing; idle at its prompt says it all.
	if AsksSettled(h, "jim", "Notification", map[string]any{"notification_type": "permission_prompt"}) != 0 ||
		AsksSettled(h, "jim", "Notification", map[string]any{"notification_type": "idle_prompt"}) != 1 || InDialog(h, "jim") {
		t.Fatal("notifications")
	}
}

// A background subagent's request outlives the main agent's turn.
func TestSubagentAskOutlivesTurn(t *testing.T) {
	h := queueHive(t)
	p := bash("npm test")
	p["agent_id"] = "sub1"
	startAsk(t, h, p)
	waitAsk(t, h)
	if AsksSettled(h, "jim", "Stop", map[string]any{}) != 0 || !InDialog(h, "jim") {
		t.Fatal("dropped with the main turn")
	}
	if AsksSettled(h, "jim", "PostToolUse", p) != 1 {
		t.Fatal("not dropped by its own call")
	}
}

// The CLI ended only the hook's shell, or nobody ever answers: the hook
// does not stay for ever.
func TestAskHookEnds(t *testing.T) {
	for _, why := range []string{"orphan", "expired"} {
		t.Run(why, func(t *testing.T) {
			h := queueHive(t)
			op, om := askParent, askMax
			t.Cleanup(func() { askParent, askMax = op, om })
			if why == "expired" {
				askMax = 50 * time.Millisecond
			} else {
				n := 0
				askParent = func() int { n++; return min(n, 3) }
			}
			got := startAsk(t, h, bash("x"))
			select {
			case d := <-got:
				if d != nil || len(WaitingAsks(h)) != 0 {
					t.Fatalf("%v, waiting %v", d, WaitingAsks(h))
				}
			case <-time.After(5 * time.Second):
				t.Fatal("the hook still waits")
			}
			if want := map[string]string{"orphan": `"via":"` + ViaPane, "expired": "permission-expired"}[why]; !strings.Contains(logText(h), want) {
				t.Fatalf("log lacks %s", want)
			}
		})
	}
}
