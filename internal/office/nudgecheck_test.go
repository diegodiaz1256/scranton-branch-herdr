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
		CheckNudge(c, h, "pam")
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
	CheckNudge(c, h, "pam")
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
	CheckNudge(c, h, "pam")
	if f.enters("p-pam") != 0 || !strings.HasPrefix(h.MailText("pam", h.Pending("pam"), h.Pending("pam")), "[hive mail]") {
		t.Fatal("Enter on the human's draft")
	}
}
