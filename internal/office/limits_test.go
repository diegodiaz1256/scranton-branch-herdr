package office

import (
	"strings"
	"testing"
	"time"

	"scranton-branch-herdr/internal/cost"
	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
)

func limitsHive(t *testing.T) *hive.Hive {
	t.Helper()
	h, err := hive.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range []string{"god", "jim"} {
		_ = h.EnsureAgent(hive.Role{Name: a, Kind: "claude", Cwd: "/tmp"})
	}
	cost.Notify = nil
	return h
}

func stubPane(t *testing.T, text *string) {
	t.Helper()
	old := paneTail
	paneTail = func(_ *herdr.Client, pane string, _ int) (string, error) {
		if pane == "p-jim" {
			return *text, nil
		}
		return "", nil
	}
	t.Cleanup(func() { paneTail = old })
}

func (f *fakeHerdr) toasts() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, c := range f.calls {
		if strings.HasPrefix(c, "notification.show ") {
			out = append(out, c)
		}
	}
	return out
}

// Fake pane text: jim's screen shows Claude's usage-limit stop. The router
// does not nudge him (the mail stays unread, not "nudged"), toasts the
// reset time, shows it in the sidebar token; once the reset time passed
// and the notice left the screen, the next pass lifts it and nudges.
func TestLimitedAgentIsNotNudgedUntilReset(t *testing.T) {
	h := limitsHive(t)
	screen := "  ⎿  You've hit your session limit · resets 3pm\n\n> \n"
	stubPane(t, &screen)
	c, f := startFake(t, map[string]string{"god": "idle", "jim": "idle"})
	h.Send(map[string]any{"to": "jim", "act": "request", "subject": "fix the build"}, "god", nil)

	rep, err := RouteAndWake(c, h)
	if err != nil {
		t.Fatal(err)
	}
	if f.count("jim") != 0 || len(rep.Woken) != 0 || strings.Join(rep.Waiting, ",") != "jim" {
		t.Fatalf("limited agent nudged: prompts %d rep %+v", f.count("jim"), rep)
	}
	s := cost.LoadState(h, "jim")
	if !s.LimitedAt(time.Now()) || s.Limited.Source != "pane" || s.Limited.Until.Local().Hour() != 15 {
		t.Fatalf("state %+v", s.Limited)
	}
	if ts := f.toasts(); len(ts) != 0 {
		// The toast goes through cost.Notify (nil here); none from the router.
		t.Fatalf("unexpected toasts %v", ts)
	}
	if tok := SidebarTokens(h, "jim", time.Now()); tok["sb_limit"] != "limited→15:00" {
		t.Fatalf("token %v", tok)
	}
	if mc := ManageCost(h, time.Now())["jim"]; mc.State != "limited" || !strings.Contains(mc.Cell, "limited→15:00") {
		t.Fatalf("manage %+v", mc)
	}
	// Still limited: another pass, still nothing.
	RouteAndWake(c, h)
	if f.count("jim") != 0 {
		t.Fatal("nudged while limited")
	}
	// The reset time passes and the notice is gone.
	cost.Update(h, "jim", func(s *cost.State) { s.Limited.Until = time.Now().Add(-time.Minute) })
	screen = "> \n"
	RecheckLimits(c, h, time.Now())
	if cost.LoadState(h, "jim").Limited != nil {
		t.Fatal("limit not lifted")
	}
	if ts := f.toasts(); len(ts) != 1 || !strings.Contains(ts[0], "usage limit over") {
		t.Fatalf("resume toast %v", ts)
	}
	RouteAndWake(c, h)
	if f.count("jim") != 1 || !strings.Contains(f.prompts["jim"][0], "inbox") {
		t.Fatalf("not nudged after the reset: %v", f.prompts["jim"])
	}
}

// A limit notice with no time: a guessed wait (limit_wait_secs), re-armed
// while the notice stays on screen.
func TestLimitWithoutResetTime(t *testing.T) {
	h := limitsHive(t)
	_ = h.UpdateOffice(func(o *hive.Office) { o.LimitWaitSecs = 300 })
	screen := "API Error: 429 {\"type\":\"error\",\"error\":{\"type\":\"rate_limit_error\"}}\n> "
	stubPane(t, &screen)
	c, _ := startFake(t, map[string]string{"jim": "idle"})
	now := time.Now()
	if !HoldAuto(c, h, "jim", herdr.Agent{Name: "jim", PaneID: "p-jim"}, now) {
		t.Fatal("not held")
	}
	s := cost.LoadState(h, "jim")
	if s.Limited.Kind != cost.KindRate || !s.Limited.Guessed || s.Limited.Until.Sub(now) != 300*time.Second {
		t.Fatalf("%+v", s.Limited)
	}
	later := now.Add(301 * time.Second)
	if !HoldAuto(c, h, "jim", herdr.Agent{Name: "jim", PaneID: "p-jim"}, later) {
		t.Fatal("notice still there but not held again")
	}
	if u := cost.LoadState(h, "jim").Limited.Until; !u.Equal(later.Add(300 * time.Second)) {
		t.Fatalf("re-armed until %v", u)
	}
	// herdr still says working right after the stop: not "running again".
	routeTokens(h, "jim", herdr.Agent{Name: "jim", Status: "working"}, later.Add(time.Second))
	if cost.LoadState(h, "jim").Limited == nil {
		t.Fatal("a stale working state lifted the limit")
	}
	// Seen working later: the limit is over.
	routeTokens(h, "jim", herdr.Agent{Name: "jim", Status: "working"}, later.Add(time.Minute))
	if cost.LoadState(h, "jim").Limited != nil {
		t.Fatal("working agent still limited")
	}
}

// The stall check does not ping a limited or halted agent.
func TestStallSkipsPausedAgents(t *testing.T) {
	t.Setenv("SB_STALL_SECS", "60")
	h := limitsHive(t)
	step := h.Send(map[string]any{"to": "jim", "act": "request", "subject": "apply the change"}, "god", nil)
	h.MarkDone("jim", []string{step.ID})
	c, f := startFake(t, map[string]string{"jim": "idle"})
	cost.SetLimited(h, "jim", &cost.Hit{Kind: cost.KindUsage, Text: "limit"}, "pane", time.Now())
	if n, _ := StallCheck(c, h, time.Now().Add(2*time.Minute)); len(n) != 0 || f.count("jim") != 0 {
		t.Fatalf("limited agent pinged: %v", n)
	}
	cost.ClearLimited(h, "jim", "test")
	cost.Update(h, "jim", func(s *cost.State) { s.Halted, s.Reason = true, "test" })
	if n, _ := StallCheck(c, h, time.Now().Add(4*time.Minute)); len(n) != 0 {
		t.Fatalf("halted agent pinged: %v", n)
	}
	cost.Reset(h, "jim", time.Now())
	if n, _ := StallCheck(c, h, time.Now().Add(6*time.Minute)); strings.Join(n, ",") != "jim" {
		t.Fatalf("not pinged after reset: %v", n)
	}
}

// A halted agent gets neither nudges nor the human's chat (it waits).
func TestHaltedAgentGetsNoChatOrNudge(t *testing.T) {
	h := limitsHive(t)
	empty := ""
	stubPane(t, &empty)
	c, f := startFake(t, map[string]string{"jim": "idle"})
	cost.Update(h, "jim", func(s *cost.State) { s.Halted, s.Reason = true, "daily cost cap reached" })
	h.QueueChat("jim", "hello")
	h.Send(map[string]any{"to": "jim", "act": "request", "subject": "x"}, "god", nil)
	RouteAndWake(c, h)
	if f.count("jim") != 0 || h.ChatQueued("jim") != 1 {
		t.Fatalf("halted agent driven: %d prompts, %d queued", f.count("jim"), h.ChatQueued("jim"))
	}
	if mc := ManageCost(h, time.Now())["jim"]; mc.State != "halted" || mc.Cell != "halted" {
		t.Fatalf("manage %+v", mc)
	}
}
