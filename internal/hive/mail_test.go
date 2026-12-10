package hive

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newHive(t *testing.T, agents ...string) *Hive {
	t.Helper()
	h, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range agents {
		if err := h.EnsureAgent(Role{Name: a, Kind: "claude", Cwd: "/tmp"}); err != nil {
			t.Fatal(err)
		}
	}
	return h
}

func writeOut(t *testing.T, h *Hive, from, file string, m map[string]any, mtime time.Time) {
	t.Helper()
	p := filepath.Join(h.AgentDir(from), "outbox", file)
	b, _ := json.Marshal(m)
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(p, mtime, mtime)
}

func TestMintIDMonotonic(t *testing.T) {
	h := newHive(t)
	prev := ""
	for i := 0; i < 200; i++ {
		id := h.MintID()
		if id <= prev || !SafeMsgID.MatchString(id) {
			t.Fatalf("id %q after %q", id, prev)
		}
		prev = id
	}
}

func TestRouteOrderPerSender(t *testing.T) {
	h := newHive(t, "god", "jim", "pam")
	base := time.Now().Add(-time.Minute)
	// File names sort against the write order: mtime decides.
	writeOut(t, h, "jim", "z.json", map[string]any{"to": "pam", "subject": "first"}, base)
	writeOut(t, h, "jim", "a.json", map[string]any{"to": "pam", "subject": "second"}, base.Add(time.Second))
	writeOut(t, h, "jim", "m.json", map[string]any{"to": "pam", "subject": "third"}, base.Add(2*time.Second))
	got := h.Route(nil)
	if len(got) != 1 || got[0] != "pam" {
		t.Fatal(got)
	}
	p := h.Pending("pam")
	if len(p) != 3 || p[0].Subject != "first" || p[1].Subject != "second" || p[2].Subject != "third" {
		t.Fatalf("order: %+v", p)
	}
	if ents, _ := os.ReadDir(filepath.Join(h.AgentDir("jim"), "outbox", ".sent")); len(ents) != 3 {
		t.Fatal("sent archive", len(ents))
	}
}

func TestNormalizeHarnessOwnsIDFromHops(t *testing.T) {
	h := newHive(t, "god", "jim")
	writeOut(t, h, "jim", "x.json", map[string]any{"id": "../../evil", "from": "god", "to": "god", "act": "query", "hops": 99, "subject": "s"}, time.Now())
	h.Route(nil)
	p := h.Pending("god")
	if len(p) != 1 {
		t.Fatal(p)
	}
	m := p[0]
	if m.From != "jim" || m.ID == "../../evil" || m.AgentIDHint != "../../evil" || m.Hops != HopCap || !m.RequiresReply {
		t.Fatalf("%+v", m)
	}
}

func TestHumanGoesToOrchestratorAndUnknownBounces(t *testing.T) {
	h := newHive(t, "boss", "jim")
	_ = h.SetOffice(Office{Orchestrator: "boss"})
	h.Send(map[string]any{"to": "human", "subject": "q"}, "jim", nil)
	h.Send(map[string]any{"to": "nobody", "subject": "lost"}, "jim", nil)
	p := h.Pending("boss")
	if len(p) != 2 || !strings.Contains(p[1].Subject, "undeliverable") || p[1].Hops != 1 {
		t.Fatalf("%+v", p)
	}
}

func TestBroadcastLiveOnlyNotSelf(t *testing.T) {
	h := newHive(t, "god", "jim", "pam", "dwight")
	h.Send(map[string]any{"to": "broadcast", "act": "inform"}, "jim", map[string]bool{"god": true, "jim": true, "pam": true})
	if len(h.Pending("jim")) != 0 || len(h.Pending("pam")) != 1 || len(h.Pending("god")) != 1 || len(h.Pending("dwight")) != 0 {
		t.Fatal("broadcast targets")
	}
}

func TestRepairLiteralLineBreaks(t *testing.T) {
	h := newHive(t, "god", "jim")
	p := filepath.Join(h.AgentDir("jim"), "outbox", "raw.json")
	_ = os.WriteFile(p, []byte("{\"to\":\"god\",\"body\":\"line one\nline two\"}"), 0o644)
	_ = os.WriteFile(filepath.Join(h.AgentDir("jim"), "outbox", "bad.json"), []byte("{nope"), 0o644)
	h.Route(nil)
	got := h.Pending("god")
	if len(got) != 1 || got[0].Body != "line one\nline two" {
		t.Fatalf("%+v", got)
	}
	if _, err := os.Stat(filepath.Join(h.AgentDir("jim"), "outbox", ".sent", "bad-bad.json")); err != nil {
		t.Fatal("malformed file quarantined")
	}
}

func TestNudgeOldestFirstAndRules(t *testing.T) {
	msgs := []Message{{ID: "2026-01-01T00-00-00-000Z-000001", From: "jim", Act: "request", Subject: "do A"}, {ID: "2026-01-01T00-00-00-001Z-000002", From: "jim", Act: "request", Subject: "cancel A"}}
	s := NudgeText("/h/agents/pam", msgs)
	if !IsNudge(s) || strings.Index(s, "do A") > strings.Index(s, "cancel A") || !strings.Contains(s, "later one wins") || !strings.Contains(s, "never reverts") {
		t.Fatal(s)
	}
}

func TestUnseenMarkSeen(t *testing.T) {
	h := newHive(t, "god", "jim")
	h.Send(map[string]any{"to": "jim"}, "god", nil)
	p := h.Pending("jim")
	if len(h.Unseen("jim", "nudged", p)) != 1 {
		t.Fatal("fresh")
	}
	h.MarkSeen("jim", "nudged", p)
	if len(h.Unseen("jim", "nudged", p)) != 0 || len(h.Unseen("jim", "steered", p)) != 1 {
		t.Fatal("kinds are separate")
	}
	if h.MarkDone("jim", []string{"all"}) != 1 || len(h.Pending("jim")) != 0 {
		t.Fatal("done")
	}
}

func TestNoPlaceholderInOtherAgents(t *testing.T) {
	h := newHive(t, "god")
	before, _ := os.ReadDir(h.AgentDir("god"))
	if err := h.EnsureAgent(Role{Name: "jim", Kind: "claude", Cwd: "/tmp"}); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadDir(h.AgentDir("god"))
	if len(before) != len(after) {
		t.Fatal("hiring jim touched god's folder")
	}
}
