package office

import (
	"strings"
	"testing"
	"time"

	"scranton-branch-herdr/internal/hive"
)

func (f *fakeHerdr) enters(pane string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if c == "pane.send_keys "+pane {
			n++
		}
	}
	return n
}

// A nudge typed while the CLI was loading: the text stayed on the prompt
// line, the Enter was lost. Its check sends Enter again, a few times at
// most; once it went in (the line is empty, or the agent works) it stops.
func TestNudgeLostEnter(t *testing.T) {
	h, err := hive.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	_ = h.EnsureAgent(hive.Role{Name: "pam", Kind: "claude", Cwd: "/tmp"})
	c, f := startFake(t, map[string]string{"pam": "idle"})
	h.Send(map[string]any{"to": "pam", "act": "inform", "subject": "hello"}, "god", nil)
	if ok, err := wake(c, h, "pam", "p-pam", h.Pending("pam")); !ok || err != nil {
		t.Fatal("no nudge:", ok, err)
	}
	if NudgeCheckDue(h, "pam", time.Now()) || !NudgeCheckDue(h, "pam", time.Now().Add(nudgeCheckAfter)) {
		t.Fatal("the check is not due after its wait")
	}
	f.mu.Lock()
	f.screen["p-pam"] = "❯\u00a0" + f.prompts["pam"][0][:40] + "\n"
	f.mu.Unlock()
	for i := 0; i < nudgeEnters+2; i++ {
		CheckNudge(c, h, "pam", time.Now())
	}
	if n := f.enters("p-pam"); n != nudgeEnters {
		t.Fatal("enters sent:", n)
	}
	if _, ok := readNudgeCheck(h, "pam"); ok {
		t.Fatal("a stuck nudge is checked forever")
	}
	// It went in: nothing sent.
	f.mu.Lock()
	f.calls = nil
	f.screen["p-pam"] = "❯\u00a0\n"
	f.mu.Unlock()
	expectNudge(h, "pam", "p-pam")
	CheckNudge(c, h, "pam", time.Now())
	if _, ok := readNudgeCheck(h, "pam"); !ok {
		t.Fatal("forgotten though a loading CLI may still draw it")
	}
	CheckNudge(c, h, "pam", time.Now().Add(nudgeSettle))
	if f.enters("p-pam") != 0 {
		t.Fatal("Enter on an empty line")
	}
	if _, ok := readNudgeCheck(h, "pam"); ok {
		t.Fatal("a nudge that went in is still checked")
	}
	// The human's own words on the line: not sb's to send.
	f.mu.Lock()
	f.screen["p-pam"] = "❯ half a thought\n"
	f.mu.Unlock()
	expectNudge(h, "pam", "p-pam")
	CheckNudge(c, h, "pam", time.Now())
	if f.enters("p-pam") != 0 || !strings.HasPrefix(h.MailText("pam", h.Pending("pam"), h.Pending("pam")), "[hive mail]") {
		t.Fatal("Enter on the human's draft")
	}
}

// Field report: a nudge typed 9 s after an update stayed unsent for 25
// minutes. The resuming CLI said "unknown" at the first check, then had no
// prompt drawn; the check must outlive both.
func TestNudgeCheckOutlivesAResume(t *testing.T) {
	h, err := hive.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	_ = h.EnsureAgent(hive.Role{Name: "pam", Kind: "claude", Cwd: "/tmp"})
	c, f := startFake(t, map[string]string{"pam": "unknown"})
	set := func(status, screen string) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.status["pam"], f.screen["p-pam"] = status, screen
	}
	at := func(d time.Duration) { CheckNudge(c, h, "pam", time.Now().Add(d)) }
	const nudge = "❯\u00a0[hive mail] 1 new, oldest first: [x] request\n"
	expectNudge(h, "pam", "p-pam")
	at(6 * time.Second)
	set("starting", nudge)
	at(9 * time.Second)
	set("idle", "Resuming…\n")
	at(50 * time.Second)
	if f.enters("p-pam") != 0 {
		t.Fatal("Enter before it is idle with the nudge on its line")
	}
	set("idle", nudge)
	at(53 * time.Second)
	if n := f.enters("p-pam"); n != 1 {
		t.Fatalf("%d enters", n)
	}
	set("working", nudge)
	at(60 * time.Second)
	if _, ok := readNudgeCheck(h, "pam"); ok {
		t.Fatal("it works, and is still checked")
	}
	// Never made out: not for ever. A turn that ended since: it went in.
	set("unknown", "")
	expectNudge(h, "pam", "p-pam")
	at(nudgeForget + time.Second)
	if _, ok := readNudgeCheck(h, "pam"); ok {
		t.Fatal("checked for ever")
	}
	expectNudge(h, "pam", "p-pam")
	h.EndTurn("pam", 0, "")
	at(0)
	if _, ok := readNudgeCheck(h, "pam"); ok {
		t.Fatal("its turn ended, and is still checked")
	}
}

// After a restart nothing is typed until the prompt is drawn.
func TestWakeWaitsForThePrompt(t *testing.T) {
	h, err := hive.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	_ = h.EnsureAgent(hive.Role{Name: "pam", Kind: "claude", Cwd: "/tmp"})
	c, f := startFake(t, map[string]string{"pam": "idle"})
	h.Send(map[string]any{"to": "pam", "act": "request", "subject": "hello"}, "god", nil)
	Restarted(h, "pam")
	_ = hive.WriteJSONAtomic(turnFailPath(h, "pam"), turnFail{At: time.Now().Add(-restartWait - time.Second), Restart: true})
	if _, err := RouteAndWake(c, h); err != nil {
		t.Fatal(err)
	}
	if f.count("pam") != 0 || !DraftWaiting(h, "pam") || HumanDraft(h, "pam") || WakeHeld(h, "pam") != HeldBackoff || StateReason(h, "pam", "idle", time.Now()) != "" {
		t.Fatalf("typed %d, waits %v, held %q", f.count("pam"), DraftWaiting(h, "pam"), WakeHeld(h, "pam"))
	}
	f.mu.Lock()
	f.screen["p-pam"] = "❯\u00a0\n"
	f.mu.Unlock()
	if _, err := RouteAndWake(c, h); err != nil {
		t.Fatal(err)
	}
	if f.count("pam") != 1 || DraftWaiting(h, "pam") || WakeHeld(h, "pam") != "" {
		t.Fatalf("prompt drawn: typed %d", f.count("pam"))
	}
	if !Starting(h, "pam", time.Now()) || Starting(h, "pam", time.Now().Add(startWait)) {
		t.Fatal("the wait has no end")
	}
}

// sb's own nudge left on the line, with nothing checking it: later mail
// sends it, and nobody calls it the human's.
func TestOwnNudgeIsNoDraft(t *testing.T) {
	h, err := hive.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	_ = h.EnsureAgent(hive.Role{Name: "pam", Kind: "claude", Cwd: "/tmp"})
	c, f := startFake(t, map[string]string{"pam": "idle"})
	f.mu.Lock()
	f.screen["p-pam"] = "❯\u00a0[hive mail] 1 new, oldest first: [x] request\n"
	f.mu.Unlock()
	h.Send(map[string]any{"to": "pam", "act": "request", "subject": "later"}, "god", nil)
	for range 3 {
		if _, err := RouteAndWake(c, h); err != nil {
			t.Fatal(err)
		}
	}
	if n := f.enters("p-pam"); n != 1 || f.count("pam") != 0 {
		t.Fatalf("%d enters, typed %d", n, f.count("pam"))
	}
	if !DraftWaiting(h, "pam") || HumanDraft(h, "pam") || WakeHeld(h, "pam") != "" {
		t.Fatalf("held %q", WakeHeld(h, "pam"))
	}
	a, _ := LiveAgent(c, h, "pam")
	if b := RestartBlockers(c, h, "pam", *a); len(b) != 0 {
		t.Fatalf("%q", b)
	}
	f.mu.Lock()
	line := f.tokens["p-pam"]["sb_line"]
	f.screen["p-pam"] = "❯\u00a0\n"
	f.mu.Unlock()
	if strings.Contains(line, "your text") {
		t.Fatal(line)
	}
	if _, err := RouteAndWake(c, h); err != nil || f.count("pam") != 1 {
		t.Fatalf("the line is free: typed %d (%v)", f.count("pam"), err)
	}
}
