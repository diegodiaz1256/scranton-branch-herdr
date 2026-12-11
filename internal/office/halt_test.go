package office

import (
	"os"
	"strings"
	"testing"

	"scranton-branch-herdr/internal/cost"
	"scranton-branch-herdr/internal/hive"
)

// Halting an idle agent marks it HALTED with no stamp (no later hook ends
// a turn); a message from the human lifts the human's halt and is
// delivered; the cost breaker's halt stays.
func TestIdleHaltAndImplicitUnhalt(t *testing.T) {
	h, proj := testHive(t)
	t.Setenv("HERDR_SOCKET_PATH", "/nonexistent/sock") // Halt sees no live agent
	_ = h.EnsureAgent(hive.Role{Name: "jim", Kind: "claude", Cwd: proj})
	msg, err := Halt(h, "jim")
	if err != nil || !strings.Contains(msg, "idle") {
		t.Fatal(msg, err)
	}
	if _, err := os.Lstat(h.HaltPath("jim")); err == nil {
		t.Fatal("an idle halt left a stamp for the next hook")
	}
	if !HumanHalted(h, "jim") {
		t.Fatal("not marked halted")
	}
	cost.Update(h, "jim", func(s *cost.State) { s.Halted, s.Reason = true, "test" })

	_ = SaveSpec(h, &LaunchSpec{Name: "jim", Kind: "claude", Cwd: proj, Pane: "p-jim"})
	c, f := startFake(t, map[string]string{"jim": "idle"})
	res, err := Chat(c, h, "jim", "carry on", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Unhalted || HumanHalted(h, "jim") {
		t.Fatal("the human's message did not lift the human's halt")
	}
	if !res.Delivered || f.count("jim") != 1 {
		t.Fatalf("message not delivered: %+v", res)
	}
	if !Halted(h, "jim") {
		t.Fatal("the breaker's halt was lifted by a message")
	}
}
