package hive

import (
	"testing"
	"time"
)

// Real-Claude E2E: alice reported a finished change to bob only, and god
// waited forever. Routing, not the prompt, now decides where a reply goes.
func TestReplyGoesToSenderAndCompletionReachesGod(t *testing.T) {
	h := newHive(t, "god", "alice", "bob")
	req := h.Send(map[string]any{"to": "alice", "act": "request", "subject": "fold accents"}, "bob", nil)
	// The model addresses its answer to the wrong agent (god's request was
	// another one): it still reaches bob, god gets the done, god is kept.
	writeOut(t, h, "alice", "a.json", map[string]any{"to": "god", "act": "done", "subject": "folded", "in_reply_to": req.ID}, time.Now())
	h.Route(nil)
	if p := h.Pending("bob"); len(p) != 1 || p[0].Subject != "folded" || p[0].To != "bob" {
		t.Fatalf("bob: %+v", p)
	}
	if p := h.Pending("god"); len(p) != 1 || p[0].Subject != "folded" {
		t.Fatalf("god: %+v", p)
	}
	// Right recipient, worker to worker: god is cc'd on the completion.
	req2 := h.Send(map[string]any{"to": "alice", "act": "request", "subject": "again"}, "bob", nil)
	writeOut(t, h, "alice", "b.json", map[string]any{"to": "bob", "act": "done", "subject": "again done", "in_reply_to": req2.ID}, time.Now())
	h.Route(nil)
	if len(h.Pending("bob")) != 2 || len(h.Pending("god")) != 2 {
		t.Fatalf("bob %d god %d", len(h.Pending("bob")), len(h.Pending("god")))
	}
	// A query between workers is not a completion: no copy for god.
	req3 := h.Send(map[string]any{"to": "alice", "act": "request", "subject": "q"}, "bob", nil)
	writeOut(t, h, "alice", "c.json", map[string]any{"act": "query", "subject": "which file?", "in_reply_to": req3.ID}, time.Now())
	h.Route(nil)
	if len(h.Pending("bob")) != 3 || len(h.Pending("god")) != 2 {
		t.Fatalf("query: bob %d god %d", len(h.Pending("bob")), len(h.Pending("god")))
	}
}

// God answering the human closes the human's request; nothing loops back.
func TestFloorOpenRequests(t *testing.T) {
	h := newHive(t, "god", "alice")
	goal := h.Send(map[string]any{"to": "god", "act": "request", "subject": "goal"}, "human", nil)
	step := h.Send(map[string]any{"to": "alice", "act": "request", "subject": "step"}, "god", nil)
	f := h.ReadFloor()
	if len(f.Open) != 2 || f.Open[0].Owner != "god" || f.Open[1].Owner != "alice" {
		t.Fatalf("open: %+v", f.Open)
	}
	writeOut(t, h, "alice", "a.json", map[string]any{"act": "done", "subject": "ok", "in_reply_to": step.ID}, time.Now())
	h.Route(nil)
	if f = h.ReadFloor(); len(f.Open) != 1 || f.Open[0].ID != goal.ID || f.LastSent["alice"].Subject != "ok" {
		t.Fatalf("after step: %+v", f)
	}
	writeOut(t, h, "god", "g.json", map[string]any{"act": "done", "subject": "goal met", "in_reply_to": goal.ID}, time.Now())
	h.Route(nil)
	if f = h.ReadFloor(); len(f.Open) != 0 {
		t.Fatalf("after goal: %+v", f.Open)
	}
	if f.LastActivity.IsZero() {
		t.Fatal("no activity")
	}
}

// Real-Claude E2E: bob answered alice's "done" with another "done". An
// answer to an answer is filed, never delivered.
func TestAnswerToAnswerNotDelivered(t *testing.T) {
	h := newHive(t, "god", "alice", "bob")
	done := h.Send(map[string]any{"to": "bob", "act": "done", "subject": "applied"}, "alice", nil)
	writeOut(t, h, "bob", "b.json", map[string]any{"act": "done", "subject": "thanks", "in_reply_to": done.ID}, time.Now())
	h.Route(nil)
	if len(h.Pending("alice")) != 0 || len(h.Pending("god")) != 0 || len(h.Pending("bob")) != 0 {
		t.Fatalf("delivered: alice %d god %d bob %d", len(h.Pending("alice")), len(h.Pending("god")), len(h.Pending("bob")))
	}
	// A question about an answer still goes through.
	d2 := h.Send(map[string]any{"to": "bob", "act": "done", "subject": "applied 2"}, "alice", nil)
	writeOut(t, h, "bob", "c.json", map[string]any{"act": "query", "subject": "which test?", "in_reply_to": d2.ID}, time.Now())
	h.Route(nil)
	if len(h.Pending("alice")) != 1 {
		t.Fatal("query to an answer dropped")
	}
}
