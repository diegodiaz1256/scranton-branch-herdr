package office

import (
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
