package office

import (
	"strings"
	"testing"

	"scranton-branch-herdr/internal/cost"
)

// The human's halt toggles with Unhalt and never touches the cost
// breaker's halt (and the other way round).
func TestHumanHaltSeparateFromBreaker(t *testing.T) {
	h := limitsHive(t)
	if HumanHalted(h, "jim") {
		t.Fatal("not halted yet")
	}
	if _, err := Halt(h, "jim"); err != nil {
		t.Fatal(err)
	}
	if !HumanHalted(h, "jim") {
		t.Fatal("halt not seen")
	}
	// jim is not running (idle): the halt is shown, with no stamp for a hook.
	if h.TakeHalt("jim") || !HumanHalted(h, "jim") {
		t.Fatal("an idle halt must show, with nothing for a hook to take")
	}
	cost.Update(h, "jim", func(s *cost.State) { s.Halted, s.Reason = true, "cap" })
	msg, err := Unhalt(h, "jim")
	if err != nil {
		t.Fatal(err)
	}
	if HumanHalted(h, "jim") || h.TakeHalt("jim") {
		t.Fatal("unhalt left a halt behind")
	}
	if !Halted(h, "jim") || !strings.Contains(msg, "breaker") {
		t.Fatalf("unhalt cleared or hid the breaker: %q", msg)
	}
	// A pending (not yet acted on) halt is cancelled by Unhalt.
	_, _ = Halt(h, "jim")
	_, _ = Unhalt(h, "jim")
	if h.TakeHalt("jim") {
		t.Fatal("cancelled halt still fires")
	}
	// Lifting the breaker leaves the human's halt.
	_, _ = Halt(h, "jim")
	cost.Update(h, "jim", func(s *cost.State) { s.Halted = false })
	if !HumanHalted(h, "jim") {
		t.Fatal("breaker reset cleared the human's halt")
	}
	if _, err := Unhalt(h, "nobody"); err == nil {
		t.Fatal("unknown agent")
	}
}
