package office

import (
	"strings"
	"testing"
	"time"

	"scranton-branch-herdr/internal/hive"
)

// fakeClock: Sleep moves Now, and runs a hook first (an agent answering
// while sb waits).
func fakeClock(start time.Time, onSleep func(n int)) (Clock, *time.Time) {
	now := start
	n := 0
	return Clock{Now: func() time.Time { return now }, Sleep: func(d time.Duration) {
		n++
		if onSleep != nil {
			onSleep(n)
		}
		now = now.Add(d)
	}}, &now
}

// Closing time: every live agent gets the brief (a worktree agent is told
// its branch); an ACK through hive_reply is filed, delivered to nobody,
// and counted; an agent that never answers is waited for until the
// timeout; then the office closes.
func TestClosingTimeWaitsForACKsThenCloses(t *testing.T) {
	c, f, h := openTestOffice(t)
	start := time.Now()
	r, err := StartClosing(c, h, 30*time.Second, start)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Agents) != 2 || r.Agents["god"] == "" || r.Agents["jim"] == "" {
		t.Fatalf("agents: %+v", r.Agents)
	}
	brief, ok := h.Received("jim", r.Agents["jim"])
	if !ok || brief.From != hive.ClosingTime || !strings.Contains(brief.Body, "memory.md") || !strings.Contains(brief.Body, "hive_reply") {
		t.Fatalf("brief: %+v", brief)
	}
	if f.count("jim") == 0 {
		t.Fatal("idle jim was not woken with the brief")
	}
	if LoadClosing(h) == nil {
		t.Fatal("run not recorded")
	}
	// jim answers on the second poll; god never does.
	clk, now := fakeClock(start, func(n int) {
		if n == 2 {
			if _, err := h.WriteOutbox("jim", map[string]any{"to": hive.ClosingTime, "act": "done", "subject": "done: CLOSING TIME", "body": "ACK: parked the parser change", "in_reply_to": r.Agents["jim"]}); err != nil {
				t.Error(err)
			}
		}
	})
	var lines []string
	missing, err := WaitClosing(c, h, r, clk, 5*time.Second, func(r *ClosingRun) { lines = append(lines, r.Progress()) })
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(missing, ",") != "god" || len(r.Acked) != 1 {
		t.Fatalf("missing %v acked %v", missing, r.Acked)
	}
	if now.Sub(start) < 30*time.Second {
		t.Fatalf("gave up early: %v", now.Sub(start))
	}
	if len(lines) != 2 || !strings.Contains(lines[1], "1/2 saved (waiting: god)") {
		t.Fatalf("progress: %q", lines)
	}
	// The ACK reached nobody's inbox, and jim's brief is filed.
	for _, m := range h.Pending("god") {
		if m.From == "jim" {
			t.Fatalf("ACK delivered to god: %+v", m)
		}
	}
	if len(h.Pending("jim")) != 0 {
		t.Fatalf("jim's brief still pending: %+v", h.Pending("jim"))
	}
}

// GracefulClose: once every agent ACKs, the office closes at once.
func TestGracefulCloseClosesWhenAllACK(t *testing.T) {
	c, f, h := openTestOffice(t)
	start := time.Now()
	clk, now := fakeClock(start, func(n int) {
		r := LoadClosing(h)
		if r == nil || n != 1 {
			return
		}
		for name, id := range r.Agents {
			_, _ = h.WriteOutbox(name, map[string]any{"act": "done", "subject": "CLOSING-TIME-ACK", "body": "ok", "in_reply_to": id})
		}
	})
	msg, err := GracefulClose(c, h, time.Minute, false, clk, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(msg, "2/2 saved") || !strings.Contains(msg, "closed") || strings.Contains(msg, "no ACK") {
		t.Fatalf("msg: %s", msg)
	}
	if now.Sub(start) > 10*time.Second {
		t.Fatalf("waited past the ACKs: %v", now.Sub(start))
	}
	f.mu.Lock()
	calls := strings.Join(f.calls, "\n")
	f.mu.Unlock()
	if !strings.Contains(calls, "pane.close p-jim") || !strings.Contains(calls, "pane.close p-god") {
		t.Fatalf("not closed: %s", calls)
	}
	if LoadClosing(h) != nil {
		t.Fatal("run file kept")
	}
	if IsActive(c, h) {
		t.Fatal("office still open")
	}
}

// An agent whose pane goes away is not waited for; cancelling stops the
// wait and tells who was still at it to go on.
func TestClosingGoneAndCancel(t *testing.T) {
	c, f, h := openTestOffice(t)
	start := time.Now()
	r, err := StartClosing(c, h, time.Hour, start)
	if err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	delete(f.status, "jim")
	f.mu.Unlock()
	clk, _ := fakeClock(start, func(n int) {
		if n == 1 {
			if err := CancelClosing(c, h); err != nil {
				t.Error(err)
			}
		}
	})
	missing, err := WaitClosing(c, h, r, clk, time.Second, nil)
	if err != ErrClosingCancelled || strings.Join(missing, ",") != "god" || strings.Join(r.Gone, ",") != "jim" {
		t.Fatalf("err %v missing %v gone %v", err, missing, r.Gone)
	}
	var told bool
	for _, m := range h.Pending("god") {
		told = told || strings.Contains(m.Subject, "cancelled")
	}
	if !told {
		t.Fatal("god not told of the cancel")
	}
}
