package office

import (
	"fmt"
	"os"
	"path/filepath"

	"scranton-branch-herdr/internal/hive"
)

// The human's halt (Halt, `sb halt`, h in Office: manage) and the cost
// breaker's halt (Halted, `sb limits reset`) are separate: neither clears
// the other.

func haltSeenPath(h *hive.Hive, name string) string {
	return filepath.Join(h.AgentDir(name), ".halt-seen")
}

// HumanHalted: the human halted name and has not unhalted it yet. The halt
// waits for the agent's next hook, or the agent already acted on it (or,
// for an engine without sb's hook, was interrupted).
func HumanHalted(h *hive.Hive, name string) bool {
	if !hive.NameRe.MatchString(name) {
		return false
	}
	if _, err := os.Lstat(h.HaltPath(name)); err == nil {
		return true
	}
	_, err := os.Lstat(haltSeenPath(h, name))
	return err == nil
}

// Unhalt lifts the human's halt: a halt the agent has not reached yet is
// cancelled, and the router wakes it for its mail again. It does not lift
// the cost breaker's halt (`sb limits reset` does).
func Unhalt(h *hive.Hive, name string) (string, error) {
	if !hive.NameRe.MatchString(name) {
		return "", errNotAgent(name)
	}
	if _, err := h.Role(name); err != nil {
		return "", errNotAgent(name)
	}
	if !HumanHalted(h, name) {
		return name + " is not halted by you", nil
	}
	// The stamp first: with the seen mark gone, a stamp left behind would
	// halt it again.
	if err := os.Remove(h.HaltPath(name)); err != nil && !os.IsNotExist(err) {
		return "", err
	}
	if err := os.Remove(haltSeenPath(h, name)); err != nil && !os.IsNotExist(err) {
		return "", err
	}
	h.Log(map[string]any{"kind": "unhalt", "agent": name, "by": "human"})
	msg := name + " unhalted: it takes work again"
	if Halted(h, name) {
		msg += " (the cost breaker still holds it: sb limits reset " + name + ")"
	}
	return msg, nil
}

func errNotAgent(name string) error { return fmt.Errorf("%s is not a hive agent", name) }
