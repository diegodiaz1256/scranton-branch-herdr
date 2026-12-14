package office

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"scranton-branch-herdr/internal/cost"
	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/schedule"
)

// openTestOffice is an office opened in a fake herdr, with god and jim idle.
func openTestOffice(t *testing.T) (*herdr.Client, *fakeHerdr, *hive.Hive) {
	t.Helper()
	t.Setenv("SB_HOME", t.TempDir())
	t.Setenv("SB_HIVE", "")
	t.Setenv("SB_AGENT", "")
	t.Setenv("SB_AUTO_APPROVE_HIRES", "")
	c, f := startFake(t, map[string]string{"god": "idle", "jim": "idle"})
	proj := t.TempDir()
	h, err := hive.CreateOffice(Session(c), "acme", proj)
	if err != nil {
		t.Fatal(err)
	}
	_ = h.EnsureAgent(hive.Role{Name: "god", Kind: "claude", Orchestrator: true, Cwd: proj})
	_ = h.EnsureAgent(hive.Role{Name: "jim", Kind: "claude", Cwd: proj})
	_ = h.UpdateOffice(func(o *hive.Office) { o.Orchestrator, o.Project = "god", proj })
	Activate(c, h)
	return c, f, h
}

// fakeHire makes hires instant: a member and an idle pane.
func fakeHire(t *testing.T, f *fakeHerdr) *[]HireOpts {
	t.Helper()
	var got []HireOpts
	old := hireTemp
	hireTemp = func(_ *herdr.Client, h *hive.Hive, o HireOpts) (*Result, error) {
		if strings.Contains(o.Role, "BOOM") {
			return nil, errors.New("no pane")
		}
		got = append(got, o)
		_ = h.EnsureAgent(hive.Role{Name: o.Name, Role: o.Role, Kind: o.Kind, Cwd: orDefault(o.Cwd, h.AgentDir(o.Name))})
		f.mu.Lock()
		f.status[o.Name] = "working"
		f.mu.Unlock()
		return &Result{Name: o.Name, Status: "idle"}, nil
	}
	t.Cleanup(func() { hireTemp = old })
	return &got
}

func ask(t *testing.T, h *hive.Hive, who, kind string, v any) {
	t.Helper()
	if err := FileRequest(h, who, kind, "x", v); err != nil {
		t.Fatal(err)
	}
}

func subjectsOf(h *hive.Hive, who string) string {
	var s []string
	for _, m := range h.Pending(who) {
		s = append(s, m.Subject)
	}
	return strings.Join(s, " | ")
}

func liveOf(t *testing.T, c *herdr.Client, h *hive.Hive) map[string]herdr.Agent {
	t.Helper()
	l, err := LiveAgents(c, h)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func (f *fakeHerdr) set(n, s string) { f.mu.Lock(); f.status[n] = s; f.mu.Unlock() }

// The whole life of a temp the orchestrator asks for: the human approves
// it, it gets its job by mail, its done reaches god, and it is archived
// with its mail while its deliverable stays.
func TestTempLife(t *testing.T) {
	c, f, h := openTestOffice(t)
	hired := fakeHire(t, f)
	ask(t, h, "god", tempDir, map[string]any{"objective": "Translate the README", "id": "readme"})
	if got := ProcessTempRequests(c, h, "sb"); len(got) != 0 || len(*hired) != 0 {
		t.Fatal("a temp started without the human")
	}
	ps := PendingHires(h)
	if len(ps) != 1 || ps[0].Name != "worker-readme" || ps[0].Temp == nil {
		t.Fatalf("%+v", ps)
	}
	if _, err := ApproveHire(c, h, "worker-readme", "sb"); err != nil {
		t.Fatal(err)
	}
	p := h.Pending("worker-readme")
	if len(p) != 1 || p[0].From != "god" || p[0].Act != "request" || !strings.Contains(p[0].Body, "Translate the README") {
		t.Fatalf("%+v", p)
	}
	if !strings.Contains(subjectsOf(h, "god"), "[temp started] worker-readme") {
		t.Fatal(subjectsOf(h, "god"))
	}
	_ = os.WriteFile(filepath.Join(h.Root, "research", "es.md"), []byte("hola"), 0o644)
	_, _ = h.WriteOutbox("worker-readme", map[string]any{"act": "done", "in_reply_to": p[0].ID, "subject": "translated", "body": "research/es.md"})
	h.Route(nil)
	if got := SweepTemps(c, h, liveOf(t, c, h), time.Now()); len(got) != 0 {
		t.Fatal("archived in the middle of its turn")
	}
	f.set("worker-readme", "idle")
	if got := SweepTemps(c, h, liveOf(t, c, h), time.Now()); len(got) != 1 {
		t.Fatal("not archived")
	}
	if _, err := h.Role("worker-readme"); err == nil || len(Temps(h)) != 0 {
		t.Fatal("still on the roster")
	}
	if m, _ := filepath.Glob(filepath.Join(h.Root, "archive", "worker-readme-*", "outbox", ".sent", "*.json")); len(m) != 1 {
		t.Fatal("its mail is gone")
	}
	if _, err := os.Stat(filepath.Join(h.Root, "research", "es.md")); err != nil {
		t.Fatal("its deliverable is gone")
	}
	if !strings.Contains(subjectsOf(h, "god"), "translated") || strings.Contains(subjectsOf(h, "god"), "[temp done]") {
		t.Fatal(subjectsOf(h, "god"))
	}
	if n := tempName(h, "", "readme"); n != "worker-readme" {
		t.Fatal(n)
	}
}

// Who may ask: nobody without a quota, never a temp; a worker's temp is its
// own, and even within the quota the human reviews it.
func TestTempQuotaAndReview(t *testing.T) {
	c, f, h := openTestOffice(t)
	fakeHire(t, f)
	ask(t, h, "jim", tempDir, map[string]any{"objective": "x"})
	ProcessTempRequests(c, h, "sb")
	if len(PendingHires(h)) != 0 || !strings.Contains(h.Pending("jim")[0].Body, "has not allowed") {
		t.Fatal("no quota, yet accepted")
	}
	_ = h.UpdateOffice(func(o *hive.Office) { o.TempQuota = map[string]int{"jim": 1}; o.AutoApproveHires = true })
	ask(t, h, "jim", tempDir, map[string]any{"objective": "test it", "id": "t1"})
	ask(t, h, "jim", tempDir, map[string]any{"objective": "more", "id": "t2"})
	ask(t, h, "jim", tempDir, map[string]any{"objective": "away", "cwd": "/etc"})
	if got := ProcessTempRequests(c, h, "sb"); len(got) != 0 {
		t.Fatal("auto-approve is the orchestrator's only")
	}
	ps := PendingHires(h)
	if len(ps) != 1 || ps[0].Name != "worker-jim-t1" {
		t.Fatalf("%+v", ps)
	}
	if _, err := ApproveHire(c, h, ps[0].Name, "sb"); err != nil {
		t.Fatal(err)
	}
	if tm := LoadTemp(h, "worker-jim-t1"); tm == nil || tm.Boss != "jim" || tm.HiredBy != "agent" {
		t.Fatalf("%+v", tm)
	}
	if why := tempProblem(h, "worker-jim-t1"); !strings.Contains(why, "a temp cannot start temps") {
		t.Fatal(why)
	}
	// Its done sent to god by habit still reaches jim.
	_, _ = h.WriteOutbox("worker-jim-t1", map[string]any{"to": "god", "act": "done", "subject": "ok", "body": "fine"})
	h.Route(nil)
	f.set("worker-jim-t1", "idle")
	SweepTemps(c, h, liveOf(t, c, h), time.Now())
	if !strings.Contains(subjectsOf(h, "jim"), "[temp done] worker-jim-t1") {
		t.Fatal(subjectsOf(h, "jim"))
	}
}

// The cap holds when several start at once; the orchestrator's queued ones
// wait for a desk instead of being refused.
func TestTempCap(t *testing.T) {
	c, f, h := openTestOffice(t)
	fakeHire(t, f)
	_ = h.UpdateOffice(func(o *hive.Office) { o.MaxTemps = 2; o.AutoApproveHires = true })
	var wg sync.WaitGroup
	var mu sync.Mutex
	ok := 0
	for range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := StartTemp(c, h, "", TempJob{Objective: "job"}, "human", "", "sb")
			mu.Lock()
			defer mu.Unlock()
			if err == nil {
				ok++
			} else if !errors.Is(err, ErrNoDesk) {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if ok != 2 || len(Temps(h)) != 2 {
		t.Fatal(ok, len(Temps(h)))
	}
	ask(t, h, "god", tempDir, map[string]any{"objective": "later", "id": "later"})
	if got := ProcessTempRequests(c, h, "sb"); len(got) != 0 || strings.Contains(subjectsOf(h, "god"), "refused") {
		t.Fatal(got, subjectsOf(h, "god"))
	}
	if _, err := Fire(c, h, Temps(h)[0].Name); err != nil {
		t.Fatal(err)
	}
	if got := ProcessTempRequests(c, h, "sb"); len(got) != 1 || got[0] != "worker-later" {
		t.Fatal(got)
	}
	if _, err := StartTemp(c, h, "", TempJob{Objective: "BOOM"}, "human", "", "sb"); err == nil {
		t.Fatal("over the cap")
	}
	_, _ = Fire(c, h, "worker-later")
	if _, err := StartTemp(c, h, "", TempJob{Objective: "BOOM"}, "human", "", "sb"); err == nil || len(Temps(h)) != 1 {
		t.Fatal("a failed start kept its desk")
	}
}

// Idle without a done: archived after the limit, counting only time the
// office watched and never while it was held; the boss hears its last words.
func TestTempIdleAndTokenCap(t *testing.T) {
	c, f, h := openTestOffice(t)
	fakeHire(t, f)
	if _, err := StartTemp(c, h, "worker-a", TempJob{Objective: "a", TokenCap: 1000}, "orchestrator", "", "sb"); err != nil {
		t.Fatal(err)
	}
	h.MarkSeen("worker-a", "nudged", h.Pending("worker-a"))
	f.set("worker-a", "idle")
	now := time.Now()
	step := func(d time.Duration) bool {
		now = now.Add(d)
		return len(SweepTemps(c, h, liveOf(t, c, h), now)) > 0
	}
	step(0)
	if step(3 * time.Hour) {
		t.Fatal("the laptop slept: that is not idling")
	}
	_, _ = h.SetOfficePaused(true)
	for range 30 {
		if step(time.Minute) {
			t.Fatal("archived while paused")
		}
	}
	_, _ = h.SetOfficePaused(false)
	cost.Update(h, "worker-a", func(s *cost.State) { s.Day, s.Work = "d1", 700 })
	step(time.Minute)
	cost.Update(h, "worker-a", func(s *cost.State) { s.Day, s.Work = "d2", 150 }) // 850 in two days
	step(time.Minute)
	if !strings.Contains(subjectsOf(h, "worker-a"), "Token budget almost spent") {
		t.Fatal("no warning:", subjectsOf(h, "worker-a"))
	}
	h.MarkSeen("worker-a", "nudged", h.Pending("worker-a"))
	n := 0
	for ; n < 40 && !step(time.Minute); n++ {
	}
	if n < 18 || n > 22 {
		t.Fatal("archived after", n)
	}
	if !strings.Contains(subjectsOf(h, "god"), "[temp archived: idle] worker-a") {
		t.Fatal(subjectsOf(h, "god"))
	}
	_, _ = StartTemp(c, h, "worker-b", TempJob{Objective: "b", TokenCap: 100}, "orchestrator", "", "sb")
	cost.Update(h, "worker-b", func(s *cost.State) { s.Day, s.Work = "d2", 101 })
	if !step(0) || !strings.Contains(subjectsOf(h, "god"), "[temp archived: token cap] worker-b") {
		t.Fatal(subjectsOf(h, "god"))
	}
}

// A temp gets the connectors its parent may use and no others.
func TestTempAccess(t *testing.T) {
	c, f, h := openTestOffice(t)
	fakeHire(t, f)
	_ = SaveConnectors(h, map[string]Connector{"all": {}, "jims": {Agents: []string{"jim"}}, "gods": {Agents: []string{"god"}},
		"ro": {Agents: []string{"jim"}, Access: map[string]string{"jim": AccessRead}}, "open-ro": {Access: map[string]string{"jim": AccessRead}}})
	if _, err := StartTemp(c, h, "worker-a", TempJob{Objective: "a"}, "agent", "jim", "sb"); err != nil {
		t.Fatal(err)
	}
	m, _ := LoadConnectors(h)
	if !m["all"].Allowed("worker-a") || !m["jims"].Allowed("worker-a") || m["gods"].Allowed("worker-a") {
		t.Fatalf("%+v", m)
	}
	if m["ro"].Level("worker-a") != AccessRead || m["open-ro"].Level("worker-a") != AccessRead {
		t.Fatalf("more than its parent: %+v", m)
	}
	_, _ = Fire(c, h, "worker-a")
	if m, _ = LoadConnectors(h); m["jims"].Allowed("worker-a") || !m["jims"].Allowed("jim") {
		t.Fatalf("%+v", m)
	}
}

func TestArchiveRequests(t *testing.T) {
	c, f, h := openTestOffice(t)
	fakeHire(t, f)
	_ = h.UpdateOffice(func(o *hive.Office) { o.AutoApproveHires = true })
	_, _ = StartTemp(c, h, "worker-a", TempJob{Objective: "a"}, "orchestrator", "", "sb")
	ask(t, h, "god", archiveDir, map[string]any{"id": "worker-a"})
	if got := ProcessArchiveRequests(c, h); len(got) != 1 || !hasMail(h, "god", "[temp archived] worker-a") {
		t.Fatal(got, subjectsOf(h, "god"))
	}
	ask(t, h, "god", archiveDir, map[string]any{"id": "jim", "reason": "his work is over"})
	ask(t, h, "god", archiveDir, map[string]any{"id": "god"})
	ask(t, h, "jim", archiveDir, map[string]any{"id": "god"})
	ProcessArchiveRequests(c, h)
	ProcessHires(c, h, "sb") // auto-approve is on: it never covers an archive
	if _, err := h.Role("jim"); err != nil {
		t.Fatal("archived without the human")
	}
	ps := PendingHires(h)
	if len(ps) != 1 || !ps[0].Archive || !strings.Contains(ps[0].Role, "his work is over") || !hasMail(h, "jim", "[archive refused] god") {
		t.Fatalf("%+v %s", ps, subjectsOf(h, "jim"))
	}
	if _, err := EditHire(h, "jim", "x", "", ""); err == nil {
		t.Fatal("edited an archive request")
	}
	if err := RejectHire(h, "jim", ""); err != nil || !hasMail(h, "god", "[archive refused] jim") {
		t.Fatal(err, subjectsOf(h, "god"))
	}
	ask(t, h, "god", archiveDir, map[string]any{"id": "jim"})
	ProcessArchiveRequests(c, h)
	if r, err := ApproveHire(c, h, "jim", "sb"); err != nil || r.Status != "archived" {
		t.Fatal(r, err)
	}
	if _, err := h.Role("jim"); err == nil || !hasMail(h, "god", "[archived] jim") {
		t.Fatal("not archived")
	}
}

// Requests are untrusted files: links are not followed, junk is refused.
func TestRequestFilesAreUntrusted(t *testing.T) {
	c, _, h := openTestOffice(t)
	secret := filepath.Join(t.TempDir(), "s.json")
	_ = os.WriteFile(secret, []byte(`{"objective":"SECRET"}`), 0o600)
	dir := filepath.Join(h.AgentDir("god"), tempDir)
	_ = os.MkdirAll(dir, 0o755)
	_ = os.Symlink(secret, filepath.Join(dir, "a.json"))
	_ = os.WriteFile(filepath.Join(dir, "b.json"), []byte(`{{`), 0o644)
	_ = os.Symlink(t.TempDir(), filepath.Join(h.AgentDir("god"), archiveDir))
	ProcessTempRequests(c, h, "sb")
	ProcessArchiveRequests(c, h)
	if len(PendingHires(h)) != 0 || !hasMail(h, "god", "[temp refused] b.json") {
		t.Fatal(subjectsOf(h, "god"))
	}
}

func addSched(t *testing.T, h *hive.Hive, s Schedule, now time.Time) Schedule {
	t.Helper()
	s.Enabled = true
	s, err := AddSchedule(h, s, "human", now)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// A run missed many times over runs once; router passes racing over it
// send it once; a run never piles up on one still unread.
func TestScheduleRunsOnce(t *testing.T) {
	c, _, h := openTestOffice(t)
	t0 := time.Now()
	s := addSched(t, h, Schedule{Label: "Tests", Body: "run the tests", To: "jim", Rule: schedule.Rule{Every: "10m"}}, t0)
	live := liveOf(t, c, h)
	if got := RunDue(c, h, "", live, t0.Add(9*time.Minute)); got != nil {
		t.Fatal("early:", got)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() { defer wg.Done(); RunDue(c, h, "", live, t0.Add(5*time.Hour)) }()
	}
	wg.Wait()
	p := h.Pending("jim")
	if len(p) != 1 || p[0].From != hive.Scheduler || p[0].Act != "request" || p[0].Subject != "Tests" {
		t.Fatalf("%+v", p)
	}
	if RunDue(c, h, "", live, t0.Add(5*time.Hour+11*time.Minute)); len(h.Pending("jim")) != 1 {
		t.Fatal("piled up on an unread run")
	}
	h.MarkDone("jim", []string{p[0].ID})
	if RunDue(c, h, "", live, t0.Add(5*time.Hour+22*time.Minute)); len(h.Pending("jim")) != 1 {
		t.Fatal("did not go on")
	}
	if _, err := EnableSchedule(h, s.ID, false, "human", t0); err != nil {
		t.Fatal(err)
	}
	// Resumed: the time it was paused is not owed.
	back := t0.Add(40 * time.Hour)
	_, _ = EnableSchedule(h, s.ID, true, "human", back)
	h.MarkDone("jim", []string{h.Pending("jim")[0].ID})
	if RunDue(c, h, "", live, back.Add(time.Minute)); len(h.Pending("jim")) != 0 {
		t.Fatal("ran at once on resume")
	}
}

// Paused, closed or restarted herdr: nothing runs. Resumed: once.
func TestScheduleNeedsAnOpenOffice(t *testing.T) {
	c, _, h := openTestOffice(t)
	t0 := time.Now()
	addSched(t, h, Schedule{Label: "x", Body: "x", To: "jim", Rule: schedule.Rule{Every: "10m"}}, t0)
	later, live := t0.Add(time.Hour), liveOf(t, c, h)
	_, _ = h.SetOfficePaused(true)
	if RunDue(c, h, "", live, later) != nil || clockNeeded(c, h) {
		t.Fatal("ran while paused")
	}
	_, _ = h.SetOfficePaused(false)
	_ = hive.ClearActive(Session(c), h.Name())
	if RunDue(c, h, "", live, later) != nil || clockNeeded(c, h) {
		t.Fatal("ran in a closed office")
	}
	_ = hive.SetActive(Session(c), h.Name(), "another-server")
	if RunDue(c, h, "", live, later) != nil || clockNeeded(c, h) {
		t.Fatal("ran in an office this herdr did not open")
	}
	Activate(c, h)
	if RunDue(c, h, "", live, later) == nil || !clockNeeded(c, h) {
		t.Fatal("did not run after it opened again")
	}
}

func TestOneOff(t *testing.T) {
	c, _, h := openTestOffice(t)
	t0 := time.Now()
	at, far := t0.Add(time.Hour), t0.Add(2*time.Hour)
	a := addSched(t, h, Schedule{Label: "a", Body: "a", To: "jim", Act: "inform", Rule: schedule.Rule{At: &at}}, t0)
	b := addSched(t, h, Schedule{Label: "b", Body: "b", To: "jim", Rule: schedule.Rule{At: &far}}, t0)
	live := liveOf(t, c, h)
	RunDue(c, h, "", live, at.Add(time.Minute))
	RunDue(c, h, "", live, at.Add(2*time.Minute))
	if p := h.Pending("jim"); len(p) != 1 || p[0].Act != "inform" {
		t.Fatalf("%+v", p)
	}
	RunDue(c, h, "", live, far.Add(7*time.Hour))
	if len(h.Pending("jim")) != 1 || !hasMail(h, "human", "Schedule missed: b") {
		t.Fatal(subjectsOf(h, "human"))
	}
	for _, id := range []string{a.ID, b.ID} {
		if _, err := EnableSchedule(h, id, true, "human", far.Add(8*time.Hour)); err == nil {
			t.Fatal(id, "revived")
		}
	}
}

// To a temp: one per run, with no second one while the first works; with no
// desk the orchestrator gets the run; an agent's schedule never hires past
// the human's review.
func TestScheduleToTemp(t *testing.T) {
	c, f, h := openTestOffice(t)
	hired := fakeHire(t, f)
	t0 := time.Now()
	addSched(t, h, Schedule{Label: "nightly", Body: "check", To: "temp:jim", Rule: schedule.Rule{Every: "10m"}}, t0)
	live := liveOf(t, c, h)
	RunDue(c, h, "sb", live, t0.Add(11*time.Minute))
	tm := LoadTemp(h, "worker-nightly")
	if tm == nil || tm.CloneOf != "jim" || tm.Boss != "god" || len(*hired) != 1 {
		t.Fatalf("%+v", tm)
	}
	RunDue(c, h, "sb", live, t0.Add(22*time.Minute))
	if len(*hired) != 1 {
		t.Fatal("a second temp for one schedule")
	}
	_ = h.UpdateOffice(func(o *hive.Office) { o.MaxTemps = 1 })
	addSched(t, h, Schedule{Label: "other", Body: "more", To: "temp", Rule: schedule.Rule{Every: "10m"}}, t0)
	RunDue(c, h, "sb", live, t0.Add(33*time.Minute))
	if m := mailTo(h, "god", "other"); m == nil || !strings.Contains(m.Body, "No temp could be started") {
		t.Fatal(subjectsOf(h, "god"))
	}
	_ = h.UpdateOffice(func(o *hive.Office) { o.MaxTemps = 8 })
	if _, err := AddSchedule(h, Schedule{Label: "sneaky", Body: "x", To: "temp", Enabled: true, Rule: schedule.Rule{Every: "10m"}}, "god", t0); err != nil {
		t.Fatal(err)
	}
	RunDue(c, h, "sb", live, t0.Add(44*time.Minute))
	if LoadTemp(h, "worker-sneaky") != nil || mailTo(h, "god", "sneaky") == nil {
		t.Fatal("an agent's schedule hired a temp without review")
	}
}

func TestScheduleRequests(t *testing.T) {
	_, _, h := openTestOffice(t)
	now := time.Now()
	ask(t, h, "god", scheduleDir, map[string]any{"op": "create", "label": "Nightly", "to": "jim", "body": "go", "weekly": "weekdays 09:00"})
	ask(t, h, "god", scheduleDir, map[string]any{"op": "create", "label": "Fast", "to": "jim", "body": "go", "every": "1m"})
	ask(t, h, "god", scheduleDir, map[string]any{"op": "delete", "id": "heartbeat"})
	ask(t, h, "god", scheduleDir, map[string]any{"op": "update", "id": "ops-standup", "enabled": true, "every": "2h"})
	ask(t, h, "god", scheduleDir, map[string]any{"op": "update", "id": "ops-standup", "body": "mine now"})
	ask(t, h, "jim", scheduleDir, map[string]any{"op": "create", "label": "J", "body": "go", "every": "1h"})
	if n := ProcessScheduleRequests(h, now); n != 2 {
		t.Fatal(n, subjectsOf(h, "god"))
	}
	var ids []string
	for _, s := range Schedules(h) {
		ids = append(ids, s.ID+" "+s.Rule.String())
		if s.ID == "heartbeat" && s.Enabled || s.ID == "ops-standup" && !s.Enabled {
			t.Fatalf("%+v", s)
		}
	}
	if len(ids) != 3 || !strings.Contains(strings.Join(ids, ","), "ops-standup every 2h") {
		t.Fatal(ids)
	}
	if !strings.Contains(subjectsOf(h, "jim"), "[schedule refused]") {
		t.Fatal(subjectsOf(h, "jim"))
	}
}

func TestBuiltInsHoldTheirTongue(t *testing.T) {
	c, _, h := openTestOffice(t)
	t0 := time.Now()
	_, _ = EnableSchedule(h, "ops-standup", true, "human", t0)
	live := liveOf(t, c, h)
	RunDue(c, h, "", live, t0.Add(61*time.Minute))
	if len(h.Pending("god")) != 1 {
		t.Fatal("the first standup")
	}
	h.MarkDone("god", []string{h.Pending("god")[0].ID})
	RunDue(c, h, "", live, t0.Add(122*time.Minute))
	if len(h.Pending("god")) != 0 {
		t.Fatal("a standup over an idle floor")
	}
	_, _ = EnableSchedule(h, "ops-standup", false, "human", t0)
	_, _ = EnableSchedule(h, "heartbeat", true, "human", t0)
	RunDue(c, h, "", live, t0.Add(200*time.Minute))
	m := mailTo(h, "god", "Floor heartbeat")
	if m == nil || !strings.Contains(m.Body, "quiet for") || !strings.Contains(m.Body, "jim (idle)") {
		t.Fatalf("%+v", m)
	}
	h.MarkDone("god", []string{m.ID})
	RunDue(c, h, "", live, t0.Add(203*time.Minute))
	if len(h.Pending("god")) != 0 {
		t.Fatal("no back-off")
	}
	RunDue(c, h, "", live, t0.Add(206*time.Minute))
	if len(h.Pending("god")) != 1 {
		t.Fatal("silent for good")
	}
}

// The clock: one per office, it runs what is due and ends with the office.
func TestClock(t *testing.T) {
	c, _, h := openTestOffice(t)
	now := time.Now()
	addSched(t, h, Schedule{Label: "x", Body: "x", To: "jim", Rule: schedule.Rule{Every: "1m"}}, now)
	live := liveOf(t, c, h)
	passes, ticks := 0, 0
	clk := Clock{Now: func() time.Time { return now }, Sleep: func(d time.Duration) {
		now = now.Add(d)
		if ticks++; ticks == 1 {
			if !ClockRunning(h) {
				t.Error("it does not hold its lock")
			}
			RunClock(c, h, RealClock(), func() { t.Error("a second clock ran") })
		}
		if ticks == 10 {
			now = now.Add(8 * time.Hour) // the laptop slept
		}
		if ticks == 50 {
			_ = hive.ClearActive(Session(c), h.Name())
		}
		if ticks > 60 {
			t.Fatal("it outlived its office")
		}
	}}
	RunClock(c, h, clk, func() {
		passes++
		RunDue(c, h, "", live, now)
		for _, m := range h.Pending("jim") {
			h.MarkDone("jim", []string{m.ID})
		}
	})
	if passes != 4 { // once on waking, then each minute of the 200 s left
		t.Fatal("passes", passes)
	}
	if ClockRunning(h) {
		t.Fatal("the lock stays")
	}
}

// Paused, halted and over budget are three states: each is lifted alone.
func TestPauseHaltAndBreakerAreSeparate(t *testing.T) {
	c, f, h := openTestOffice(t)
	h.Send(map[string]any{"to": "jim", "act": "request", "subject": "work"}, "god", nil)
	_, _ = h.SetOfficePaused(true)
	if _, err := Halt(h, "jim"); err != nil {
		t.Fatal(err)
	}
	cost.Update(h, "jim", func(s *cost.State) { s.Halted = true })
	pass := func() int { _, _ = RouteAndWake(c, h); return f.count("jim") }
	if pass() != 0 {
		t.Fatal("nudged")
	}
	_, _ = h.SetOfficePaused(false)
	if pass() != 0 || !HumanHalted(h, "jim") || !Halted(h, "jim") {
		t.Fatal("resuming the office lifted another state")
	}
	cost.Update(h, "jim", func(s *cost.State) { s.Halted = false })
	if pass() != 0 || !HumanHalted(h, "jim") {
		t.Fatal("the breaker's reset lifted the human's halt")
	}
	_, _ = h.SetOfficePaused(true)
	if _, err := Unhalt(h, "jim"); err != nil {
		t.Fatal(err)
	}
	if !h.OfficePaused() {
		t.Fatal("unhalt resumed the office")
	}
	n := f.count("jim")
	if pass() != n {
		t.Fatal("nudged while paused")
	}
	// What the human types goes through.
	_ = h.QueueChat("jim", "hello jim")
	if pass() != n+1 {
		t.Fatal("the human's chat was held")
	}
	_, _ = h.SetOfficePaused(false)
	if pass() != n+2 {
		t.Fatal("the mail is lost")
	}
}
