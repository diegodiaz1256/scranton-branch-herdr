package office

import (
	"strings"
	"testing"
	"time"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/hook"
)

// forgetHive: jim (idle) was shown a request in the middle of a turn, and
// the turn ended; pam works.
func forgetHive(t *testing.T) (*hive.Hive, *herdr.Client, *fakeHerdr, hive.Message) {
	t.Helper()
	t.Setenv("SB_STALL_SECS", "60")
	h, err := hive.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range []string{"god", "jim", "pam"} {
		_ = h.EnsureAgent(hive.Role{Name: a, Kind: "claude", Cwd: "/tmp"})
	}
	m := h.Send(map[string]any{"to": "jim", "act": "request", "subject": "fix the build"}, "god", nil)
	if s := h.CountMail("jim", h.Pending("jim")).String(); s != "1 new" {
		t.Fatalf("before: %q", s)
	}
	if !strings.Contains(hook.Steer(h, "jim", "PostToolUse"), m.ID) {
		t.Fatal("not shown")
	}
	h.EndTurn("jim", 0, "")
	c, f := startFake(t, map[string]string{"god": "idle", "jim": "idle", "pam": "working"})
	return h, c, f, m
}

// Field report: mail shown mid-turn, the turn ends on "Next: <it>", another
// agent works: nothing ever woke it.
func TestForgottenMailWakesOnce(t *testing.T) {
	h, c, f, m := forgetHive(t)
	if s := h.CountMail("jim", h.Pending("jim")).String(); s != "1 seen" {
		t.Fatalf("shown: %q", s)
	}
	live, _ := LiveAgents(c, h)
	if !ForgottenMail(h, live) {
		t.Fatal("the router would not start the check")
	}
	now := time.Now()
	if n, next := StallCheck(c, h, now.Add(10*time.Second)); len(n) != 0 || next <= 0 || next > time.Minute {
		t.Fatalf("too early: %v %v", n, next)
	}
	if n, _ := StallCheck(c, h, now.Add(61*time.Second)); strings.Join(n, ",") != "jim" || !strings.Contains(f.prompts["jim"][0], m.ID) {
		t.Fatalf("not woken: %v %v", n, f.prompts)
	}
	for i := 2; i < 200; i += 20 {
		StallCheck(c, h, now.Add(time.Duration(i)*time.Minute))
	}
	// god waits for jim, who is idle: it owns nothing, and is left alone.
	if f.count("jim") != 1 || f.count("god") != 0 || ForgottenMail(h, live) {
		t.Fatalf("again: jim %d god %d", f.count("jim"), f.count("god"))
	}
}

// Started, answered in part, held by a job or a note, or waiting for an
// agent that works: not forgotten.
func TestMailInProgressIsNotWoken(t *testing.T) {
	late := func() time.Time { return time.Now().Add(10 * time.Minute) }
	quiet := func(t *testing.T, c *herdr.Client, h *hive.Hive) {
		t.Helper()
		if n, _ := StallCheck(c, h, late()); len(n) != 0 {
			t.Fatalf("woken: %v", n)
		}
	}
	t.Run("started", func(t *testing.T) {
		h, c, _, m := forgetHive(t)
		if err := h.StartMail("jim", m.ID, ""); err != nil {
			t.Fatal(err)
		}
		quiet(t, c, h)
	})
	t.Run("background job", func(t *testing.T) {
		h, c, f, _ := forgetHive(t)
		h.EndTurn("jim", 1, "")
		quiet(t, c, h)
		f.mu.Lock()
		f.status["pam"] = "idle" // the whole floor idle: jim's job still runs
		f.mu.Unlock()
		if n, next := StallCheck(c, h, late()); len(n) != 0 || next <= 0 || next > hive.HoldMax {
			t.Fatalf("%v %v", n, next)
		}
		// A job that never ends does not hide the mail for good.
		if n, _ := StallCheck(c, h, late().Add(hive.HoldMax)); strings.Join(n, ",") != "jim" {
			t.Fatalf("after the hold: %v", n)
		}
	})
	t.Run("waiting for", func(t *testing.T) {
		h, c, f, m := forgetHive(t)
		_ = h.StartMail("jim", m.ID, "the test\x1b run")
		f.mu.Lock()
		f.status["pam"] = "idle"
		f.mu.Unlock()
		quiet(t, c, h)
		if s := h.CountMail("jim", h.Pending("jim")).Detail(); !strings.HasPrefix(s, "1 in progress, waiting for: the test") || strings.Contains(s, "\x1b") {
			t.Fatalf("%q", s)
		}
	})
	t.Run("delegated", func(t *testing.T) {
		h, c, f, _ := forgetHive(t)
		r := h.Send(map[string]any{"to": "pam", "act": "request", "subject": "part of it"}, "jim", nil)
		quiet(t, c, h)
		h.MarkDone("pam", []string{r.ID})
		_, _ = h.WriteOutbox("pam", map[string]any{"act": "refuse", "subject": "no", "in_reply_to": r.ID})
		h.Route(nil)
		h.MarkShown("jim", h.Pending("jim"))
		if n, _ := StallCheck(c, h, late()); strings.Join(n, ",") != "jim" || f.count("jim") != 1 {
			t.Fatalf("pam answered, jim still waits: %v", n)
		}
	})
}

// The sidebar tells the states apart; the count's token stays as it was.
func TestMailStateTokens(t *testing.T) {
	h, c, f, m := forgetHive(t)
	_ = h.StartMail("jim", m.ID, "")
	h.Send(map[string]any{"to": "jim", "act": "query", "subject": "when?"}, "pam", nil)
	f.mu.Lock()
	f.status["jim"] = "working"
	f.mu.Unlock()
	if _, err := RouteAndWake(c, h); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if tok := f.tokens["p-jim"]; tok["sb_mail"] != "✉ 1 new, 1 in progress" || tok["sb_inbox"] != "✉2" {
		t.Fatalf("%v", tok)
	}
}
