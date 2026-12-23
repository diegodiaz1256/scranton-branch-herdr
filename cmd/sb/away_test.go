package main

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"scranton-branch-herdr/internal/office"
)

func TestAwayCommandAndDialog(t *testing.T) {
	m, h, _ := delivsModel(t, map[string]string{"a.md": "x"})
	now := time.Now()
	if _, back, err := office.Visited(h, now.Add(-3*time.Hour)); err != nil || back {
		t.Fatal(back, err)
	}
	h.Log(map[string]any{"kind": "msg", "from": "jim", "act": "done", "subject": "Login \x1b[2J fixed", "delivered": []string{"god"}})
	h.Log(map[string]any{"kind": "merged", "agent": "pam", "branch": "sb/pam/work", "base": "main"})

	var b bytes.Buffer
	if err := cmdAway(&b, h, nil, time.Now()); err != nil || !strings.Contains(b.String(), "Finished (1)") || !strings.Contains(b.String(), "merged sb/pam/work into main") || strings.Contains(b.String(), "\x1b") {
		t.Fatal(b.String(), err)
	}
	b.Reset()
	if err := cmdAway(&b, h, []string{"--since", "2d", "--json"}, time.Now()); err != nil || !strings.Contains(b.String(), `"cost_known":false`) {
		t.Fatal(b.String(), err)
	}
	if err := cmdAway(&b, h, []string{"--since", "soon"}, now); err == nil {
		t.Fatal("not a time")
	}
	noon := time.Date(2026, 3, 4, 12, 0, 0, 0, time.Local)
	if at, err := parseSince("18:00", noon); err != nil || at.Day() != 3 {
		t.Fatal(at, err)
	}

	// The first key after the absence says it in short; W shows it all, also
	// once the visit is marked.
	m.dash, m.modal, m.status = true, nil, ""
	if m.visited() != nil {
		t.Fatal("an open dashboard alone is not a visit")
	}
	m.touched = true
	cmd := m.visited()
	m.touched = true
	if cmd == nil || m.visited() != nil {
		t.Fatal("one mark a minute")
	}
	m.Update(cmd())
	if !strings.Contains(m.status, "while you were away") || !strings.Contains(m.status, "1 finished") {
		t.Fatal(m.status)
	}
	m.w, m.ht = 100, 30
	m.Update(m.openAway()())
	if out := checkFits(t, m, "away"); !strings.Contains(out, "Finished (1)") {
		t.Fatal(out)
	}
	// Closed before the log was read: nothing comes back up.
	cmd = m.openAway()
	m.modal = nil
	m.Update(cmd())
	if m.modal != nil {
		t.Fatal("it reopened")
	}
}
