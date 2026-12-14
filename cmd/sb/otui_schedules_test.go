package main

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
	"scranton-branch-herdr/internal/schedule"
)

func schedTUI(t *testing.T) (*tuiModel, *hive.Hive, func()) {
	t.Helper()
	h, err := hive.Open(filepath.Join(t.TempDir(), "hive"))
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range []string{"god", "jim"} {
		_ = h.EnsureAgent(hive.Role{Name: a, Kind: "claude", Orchestrator: a == "god", Cwd: "/tmp"})
	}
	m := newTUIModel(nil, h, pluginCtx{}, true)
	m.w, m.ht = 120, 40
	m.d.Rows = []manageRow{{Name: "god", God: true}, {Name: "jim"}}
	load := func() {
		m.d.Schedules, m.d.Temps, m.d.TempMax, m.d.Paused = office.Schedules(h), office.Temps(h), 4, h.OfficePaused()
		m.d.Tasks = loadTasks(h)
		m.clampSel()
		m.View()
	}
	load()
	return m, h, load
}

// The Schedules view: every action by key and by click, on a real hive.
func TestTUISchedules(t *testing.T) {
	m, h, load := schedTUI(t)
	m.Update(tkey("S"))
	if m.nav != navSchedules {
		t.Fatal("S did not open Schedules")
	}
	if out := ansiStrip(m.View()); !strings.Contains(out, "Floor heartbeat") || !strings.Contains(out, "S ◷ Schedules") {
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
	// New: button, bad input is refused in the form, then it is saved.
	press("schbtn:n")
	if m.modal == nil || len(m.modal.fields) != 6 {
		t.Fatal("New did not open the form")
	}
	m.modal.fields[1].in.SetValue("sometimes")
	m.submitModal()
	if m.modal == nil || m.modal.err == "" {
		t.Fatal("a bad interval was accepted")
	}
	m.modal.fields[1].in.SetValue("2h")
	m.modal.fields[2].area.SetValue("run the tests")
	for i, o := range m.modal.fields[3].opts {
		if o == "jim" {
			m.modal.fields[3].opt = i
		}
	}
	runCmd(m, m.submitModal())
	load()
	l := office.Schedules(h)
	if len(l) != 3 || l[0].Body != "run the tests" || l[0].To != "jim" || l[0].Every != "2h" || !l[0].Enabled || l[0].By != "human" {
		t.Fatalf("%+v status %q", l, m.status)
	}
	// Pause by key, resume by button, details by clicking the selected row.
	_, cmd := m.Update(tkey("p"))
	runCmd(m, cmd)
	load()
	if office.Schedules(h)[0].Enabled {
		t.Fatal("p did not pause it")
	}
	press("schbtn:p")
	if !office.Schedules(h)[0].Enabled {
		t.Fatal("the button did not resume it")
	}
	press("sched:0")
	if m.modal == nil || !strings.Contains(strings.Join(m.modal.text, "\n"), "run the tests") {
		t.Fatal("no details")
	}
	m.modal = nil
	// Edit keeps the rest.
	m.Update(tkey("e"))
	if m.modal == nil || m.modal.fields[1].value() != "2h" {
		t.Fatal("no edit form")
	}
	m.modal.fields[0].opt, m.modal.fields[1].in = 1, textField("", "weekdays 09:00", "").in
	runCmd(m, m.submitModal())
	load()
	if s := office.Schedules(h)[0]; s.Cron != "0 9 * * 1-5" || s.Body != "run the tests" {
		t.Fatalf("%+v %s", s, m.status)
	}
	// Remove asks first; a built-in cannot be removed.
	press("schbtn:d")
	runCmd(m, m.submitModal())
	load()
	if len(office.Schedules(h)) != 2 {
		t.Fatal("not removed")
	}
	m.modal = nil
	m.Update(tkey("d"))
	if m.modal != nil || !strings.Contains(m.status, "built in") {
		t.Fatal(m.status)
	}
	// The whole office, from here.
	press("g:P")
	if !h.OfficePaused() || !strings.Contains(ansiStrip(m.View()), "PAUSED") {
		t.Fatal("not paused")
	}
	_, cmd = m.Update(tkey("P"))
	runCmd(m, cmd)
	if h.OfficePaused() {
		t.Fatal("not resumed")
	}
}

// Text from agents never reaches the terminal raw, at any size.
func TestTUISchedulesClean(t *testing.T) {
	for _, sz := range [][2]int{{80, 24}, {200, 50}, {60, 16}, {40, 10}} {
		m := fakeTUI(sz[0], sz[1])
		now := time.Now()
		for range 20 {
			m.d.Schedules = append(m.d.Schedules, office.Schedule{ID: "x", Label: "a\x1b[2Jb", Body: "c\x1b]0;pwn\x07\nd", To: "jim\x1b[2J", By: "god", Enabled: true, Created: now, LastRun: now, LastNote: "\x1b[2J", Rule: schedule.Rule{Every: "2h"}})
		}
		m.d.Temps = []office.Temp{{Name: "worker-a", Boss: "god", Title: "t\x1b[2J"}}
		m.setNav(navSchedules)
		out := m.View()
		if strings.Contains(out, "\x1b[2J") || strings.Contains(out, "\x1b]0;") {
			t.Fatal("raw text")
		}
		if n := len(strings.Split(out, "\n")); n != sz[1] {
			t.Fatal(sz, n)
		}
	}
}

func TestTUITaskReplace(t *testing.T) {
	m, h, load := schedTUI(t)
	_ = hive.WriteNoFollow(h.Root, filepath.Join(h.Root, "tasks.json"), []byte(`[{"id":"T1","title":"API","status":"doing","assignee":"jim"},{"id":"T2","title":"Docs","status":"done"}]`), 0o644)
	load()
	m.Update(tkey("4"))
	m.selectCard("T1")
	m.Update(tkey("R"))
	if m.modal == nil {
		t.Fatal("R opened nothing")
	}
	m.modal.fields[0].area.SetValue("API in Go")
	runCmd(m, m.submitModal())
	load()
	ts, _ := h.Tasks()
	if len(ts) != 3 || ts[0].SupersededBy != "T1-v2" {
		t.Fatalf("%+v %s", ts, m.status)
	}
	m.modal = nil
	m.selectCard("T2")
	m.Update(tkey("R"))
	if m.modal != nil {
		t.Fatal("offered to replace finished work")
	}
}

// Approve all never lets an agent go: archives are approved one by one.
func TestApproveAllSkipsArchives(t *testing.T) {
	m := fakeTUI(100, 30)
	m.d.Hires = []office.PendingHire{{HireRequest: office.HireRequest{Name: "jim"}, Archive: true}}
	if m.approveAll(); m.modal != nil {
		t.Fatal("offered to approve an archive in bulk")
	}
}

// The human can read a temp's whole job before approving it.
func TestTempRequestReads(t *testing.T) {
	m := fakeTUI(100, 30)
	job := strings.Repeat("word ", 100) + "\nTHE-END \x1b[2J"
	m.d.Hires = []office.PendingHire{{HireRequest: office.HireRequest{Name: "worker-a", Role: "TEMP"}, From: "god", Temp: &office.TempJob{Objective: job}}}
	m.setNav(navHires)
	m.Update(tkey("enter"))
	if m.modal == nil || !strings.Contains(strings.Join(m.modal.text, "\n"), "THE-END") || strings.Contains(m.View(), "\x1b[2J") {
		t.Fatal("the whole job is not shown")
	}
}

func TestAutomationTools(t *testing.T) {
	_, h, _ := schedTUI(t)
	names := func(self string, god bool) string { return toolNames(automationTools(nil, h, self, god)) }
	if got := names("jim", false); strings.Contains(got, "temp_request") || strings.Contains(got, "schedule") || !strings.Contains(got, "task_cancel") {
		t.Fatal(got)
	}
	_ = h.UpdateOffice(func(o *hive.Office) { o.TempQuota = map[string]int{"jim": 1} })
	if got := names("jim", false); !strings.Contains(got, "temp_request") || strings.Contains(got, "schedule") {
		t.Fatal(got)
	}
	var sched func(map[string]any) (string, error)
	for _, tool := range automationTools(nil, h, "god", true) {
		if tool.Name == "schedule" {
			sched = tool.Handler
		}
	}
	out, err := sched(map[string]any{"op": "create", "label": "Nightly", "to": "jim", "body": "go", "every": "1m"})
	if err == nil {
		t.Fatal("1 minute accepted:", out)
	}
	if out, err = sched(map[string]any{"op": "create", "label": "Nightly", "to": "jim", "body": "go", "weekly": "daily 18:00"}); err != nil || !strings.Contains(out, "daily at 18:00") {
		t.Fatal(out, err)
	}
	if _, err = sched(map[string]any{"op": "delete", "id": "heartbeat"}); err == nil {
		t.Fatal("a built-in was deleted")
	}
}
