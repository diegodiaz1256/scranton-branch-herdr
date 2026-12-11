package office

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"syscall"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
)

// HookKinds: engines whose lifecycle hooks sb installs (the halt and the
// human's notes reach them through the hook).
var HookKinds = map[string]bool{"claude": true, "codex": true, "gemini": true}

// Halt stops an agent's current turn (Office: manage, h). An engine with
// sb's hook ends the turn at its next hook (continue:false); any other is
// interrupted by its supervisor (Ctrl-C to the CLI). The agent stays up.
func Halt(h *hive.Hive, name string) (string, error) {
	r, err := h.Role(name)
	if err != nil {
		return "", fmt.Errorf("%s is not a hive agent", name)
	}
	// Idle (or offline): nothing to stop. It is marked HALTED (no mail
	// wakes it) without a stamp, so no later hook, such as the one for the
	// human's own next message, ends a turn that never was halted.
	if a, _ := LiveAgent(herdr.New(), h, name); a == nil || a.Status == "idle" || a.Status == "done" {
		if err := h.MarkHalted(name); err != nil {
			return "", err
		}
		h.Log(map[string]any{"kind": "halt", "agent": name, "by": "human", "idle": true})
		return name + " is halted (it was idle): no mail wakes it until you message it or unhalt it", nil
	}
	if err := h.Halt(name); err != nil {
		return "", err
	}
	h.Log(map[string]any{"kind": "halt", "agent": name, "by": "human"})
	if HookKinds[r.Kind] {
		return name + " halts at its next step", nil
	}
	if err := signalSupervisor(h, name, syscall.SIGINT); err != nil {
		return "", err
	}
	return name + " interrupted (Ctrl-C)", nil
}

func signalSupervisor(h *hive.Hive, name string, sig syscall.Signal) error {
	if !SupervisorAlive(h, name) {
		return fmt.Errorf("%s has no running supervisor", name)
	}
	b, err := os.ReadFile(PidPath(h, name))
	if err != nil {
		return err
	}
	pid, err := strconv.Atoi(strings.Fields(string(b))[0])
	if err != nil {
		return err
	}
	return syscall.Kill(pid, sig)
}

// Steer gives a working agent a note from the human, mid-turn (Office:
// manage, t). A hook engine gets it as added context at its next step,
// before its mail; an idle agent (or one without sb's hook) gets it as
// its next prompt (the chat queue). At most hive.MaxSteers wait.
func Steer(c *herdr.Client, h *hive.Hive, name, text string) (string, error) {
	r, err := h.Role(name)
	if err != nil {
		return "", fmt.Errorf("%s is not a hive agent", name)
	}
	a, _ := LiveAgent(c, h, name)
	busy := a != nil && a.Status != "idle" && a.Status != "done"
	if busy && HookKinds[r.Kind] {
		if _, err := h.AddSteer(name, text); err != nil {
			if errors.Is(err, hive.ErrTooManySteers) {
				return "", fmt.Errorf("%s has not taken the %d waiting notes yet", name, hive.MaxSteers)
			}
			return "", err
		}
		h.Log(map[string]any{"kind": "human-steer", "agent": name})
		return "note queued: " + name + " gets it at its next step", nil
	}
	res, err := Chat(c, h, name, "[note from the human] "+text, nil)
	if err != nil {
		return "", err
	}
	if res.Delivered {
		return "note sent to " + name, nil
	}
	return "note queued: " + name + " gets it when it is idle", nil
}
