package office

import (
	"strings"
	"testing"

	"scranton-branch-herdr/internal/cost"
)

// The top of a "stop" breaker ladder: the router closes the agent's pane
// once, marks it stopped (its supervisor does not start it again) and
// tells the human.
func TestRouterTakesBreakerStop(t *testing.T) {
	c, f, h := openTestOffice(t)
	cost.Update(h, "jim", func(s *cost.State) { s.StopReq, s.Halted, s.Reason = true, true, "token velocity" })
	if _, err := RouteAndWake(c, h); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	calls := strings.Join(f.calls, "\n")
	f.mu.Unlock()
	if !strings.Contains(calls, "pane.close p-jim") || !strings.Contains(calls, "jim stopped by the office breaker") {
		t.Fatalf("calls: %s", calls)
	}
	if cost.LoadState(h, "jim").StopReq {
		t.Fatal("stop request kept")
	}
	if strings.Contains(calls, "pane.close p-god") {
		t.Fatal("god closed")
	}
}
