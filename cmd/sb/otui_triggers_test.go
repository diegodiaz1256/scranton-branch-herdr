package main

import (
	"strings"
	"testing"
	"time"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/trigger"
)

// The Triggers section of the Schedules view: v switches to it, the form
// adds a trigger (its URL shown once), p switches it off, t fires it, d
// removes it; the token never shows in the view itself.
func TestTUITriggers(t *testing.T) {
	t.Setenv("SB_HOME", t.TempDir()) // the secrets folder: never the user's
	m, h, load := schedTUI(t)
	m.Update(tkey("S"))
	m.Update(tkey("v"))
	if out := ansiStrip(m.View()); !strings.Contains(out, "Triggers · 0") || !strings.Contains(out, "No triggers yet") {
		t.Fatalf("%s", out)
	}
	press := func(id string) {
		t.Helper()
		m.View()
		x, y := zoneAt(t, m, id)
		_, cmd := m.Update(click(x, y))
		runCmd(m, cmd)
		load()
	}
	press("schbtn:n")
	if m.modal == nil || len(m.modal.fields) != 7 {
		t.Fatal("New did not open the form")
	}
	m.modal.fields[1].opt = 1 // jim
	runCmd(m, m.submitModal())
	tr := trigger.Load(h).Triggers
	if len(tr) != 1 || tr[0].Kind != trigger.KindWebhook || tr[0].To != "jim" {
		t.Fatalf("added: %+v", tr)
	}
	if m.modal == nil || !strings.Contains(strings.Join(m.modal.text, "\n"), tr[0].Token) {
		t.Fatal("the new URL was not shown")
	}
	m.modal = nil
	out := ansiStrip(m.View())
	if !strings.Contains(out, "Triggers · 1") || !strings.Contains(out, tr[0].ID) || strings.Contains(out, tr[0].Token) {
		t.Fatalf("list: %s", out)
	}
	press("schbtn:t")
	runCmd(m, m.submitModal())
	if len(h.Pending("jim")) != 1 || h.Pending("jim")[0].From != hive.Trigger {
		t.Fatalf("test fire: %+v", h.Pending("jim"))
	}
	m.trig.at = time.Time{}
	if out := ansiStrip(m.View()); !strings.Contains(out, "ok "+tr[0].ID) {
		t.Fatalf("history: %s", out)
	}
	press("schbtn:p")
	if g, _ := trigger.Get(h, tr[0].ID); g.Enabled {
		t.Fatal("p did not switch it off")
	}
	press("schbtn:d")
	runCmd(m, m.submitModal())
	if len(trigger.Load(h).Triggers) != 0 {
		t.Fatal("not removed")
	}
	press("schbtn:v")
	if m.trig.on {
		t.Fatal("v did not go back to the schedules")
	}
}
