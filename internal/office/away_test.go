package office

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"scranton-branch-herdr/internal/cost"
)

func TestAway(t *testing.T) {
	h := reasonHive(t)
	now := time.Now()
	cost.Update(h, "jim", func(s *cost.State) { s.TotalUSD = 2 })
	h.Log(map[string]any{"kind": "merged", "agent": "jim", "branch": "old", "base": "main"})
	time.Sleep(2 * time.Millisecond)
	if _, back, err := Visited(h, time.Now()); err != nil || back {
		t.Fatal(back, err)
	}
	last := LoadVisit(h).Last
	cost.Update(h, "jim", func(s *cost.State) { s.TotalUSD = 3.5 })
	cost.Update(h, "pam", func(s *cost.State) { s.TotalUSD = 1 })
	for _, e := range []map[string]any{
		{"kind": "msg", "from": "jim", "act": "done", "subject": "API", "delivered": []string{"god"}},
		{"kind": "msg", "from": "jim", "act": "done", "subject": "lost", "delivered": []string{}},
		{"kind": "msg", "from": "jim", "act": "inform", "subject": "hello", "delivered": []string{"god"}},
		{"kind": "git-push", "agent": "jim", "repo": "team/app", "refs": []string{"refs/heads/sb/jim/x"}, "allowed": true},
		{"kind": "git-push", "agent": "jim", "repo": "team/app", "refs": []string{"refs/heads/main"}, "allowed": false, "why": "main is protected"},
		{"kind": "turn-failed", "agent": "pam", "n": 1},
		{"kind": "turn-failed", "agent": "pam", "n": 2},
		{"kind": "hire-approved", "agent": "dev", "from": "god"},
	} {
		h.Log(e)
	}
	r := Away(h, last, time.Now(), LoadVisit(h).Cost)
	if len(r.Finished) != 1 || r.Finished[0].Text != "API" || len(r.Pushes) != 1 || r.Pushes[0].Text != "pushed sb/jim/x to team/app" || len(r.Blocked) != 2 || len(r.Team) != 1 || r.Partial {
		t.Fatalf("%+v", r)
	}
	if !r.CostKnown || r.CostUSD != 2.5 || r.CostBy["jim"] != 1.5 {
		t.Fatalf("%+v", r.CostBy)
	}
	if s := r.Short(); !strings.Contains(s, "2 blocked · 1 finished · 1 push or merge") || !strings.Contains(s, "2.50") {
		t.Fatal(s)
	}
	// Back after an hour: the absence is kept, also by the next marks.
	if v, back, err := Visited(h, now.Add(2*time.Hour)); err != nil || !back || !v.Since.Equal(last) || v.SinceCost["jim"] != 2 || v.Cost["jim"] != 3.5 {
		t.Fatalf("%+v %v %v", v, back, err)
	}
	if v, back, _ := Visited(h, now.Add(2*time.Hour+time.Minute)); back || !v.Since.Equal(last) {
		t.Fatalf("%+v", v)
	}
}

// Field report: an agent that ended its work without mail, and one that
// waited for a permission, were not in the report.
func TestAwayWithoutMail(t *testing.T) {
	h := reasonHive(t)
	h.EndTurn("jim", 0, "")
	h.EndTurn("pam", 1, "npm test") // it still runs something
	h.EndTurn("god", 0, "")
	at := time.Now()
	old := func(e map[string]any, d time.Duration) {
		e["ts"] = at.Add(-d).UTC().Format(time.RFC3339Nano)
		b, _ := json.Marshal(e)
		f, err := os.OpenFile(h.LogPath(), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = f.Write(append(b, '\n'))
		f.Close()
	}
	old(map[string]any{"kind": "permission-asked", "agent": "pam", "tool": "Bash", "id": "p1"}, 10*time.Minute)
	old(map[string]any{"kind": "permission-asked", "agent": "pam", "tool": "Edit", "id": "p2"}, 5*time.Minute)
	old(map[string]any{"kind": "permission-answered", "agent": "pam", "tool": "Edit", "id": "p2"}, 5*time.Minute-10*time.Second)
	old(map[string]any{"kind": "permission-answered", "agent": "pam", "tool": "Bash", "id": "p1"}, 4*time.Minute)
	r := Away(h, at.Add(-time.Hour), time.Now(), nil)
	if len(r.Finished) != 1 || r.Finished[0].Agent != "jim" {
		t.Fatalf("%+v", r.Finished)
	}
	if len(r.Blocked) != 1 || r.Blocked[0].Text != "waited 6 min for a permission: Bash" {
		t.Fatalf("%+v", r.Blocked)
	}
}
