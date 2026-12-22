package office

// Why an idle agent with new mail was not woken. The router holds a wake for
// several reasons; each is logged once when it starts and shown in `sb
// status` and the sidebar, so "idle, inbox 1" explains itself.

import (
	"os"
	"path/filepath"
	"strings"

	"scranton-branch-herdr/internal/cost"
	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
)

// Reasons a wake is held.
const (
	HeldDialog  = "dialog"
	HeldHalted  = "halted"
	HeldPaused  = "paused"
	HeldBreaker = "breaker"
	HeldLimit   = "limit"
	HeldBackoff = "backoff"
	HeldDraft   = "draft"
)

var heldText = map[string]string{
	HeldDialog:  "a permission request waits for you",
	HeldHalted:  "you halted it",
	HeldPaused:  "paused",
	HeldBreaker: "the cost breaker halted it",
	HeldLimit:   "its provider's usage limit",
	HeldBackoff: "its last turn failed or it just restarted: soon",
	HeldDraft:   "your unsent text is on its prompt line",
}

func heldPath(h *hive.Hive, name string) string {
	return filepath.Join(launchDir(h), name+".held")
}

// WakeHeld is why name's mail waits although it is idle, or "".
func WakeHeld(h *hive.Hive, name string) string {
	b, _ := os.ReadFile(heldPath(h, name))
	r := strings.TrimSpace(string(b))
	if heldText[r] == "" {
		return ""
	}
	return r
}

// WakeHeldText is WakeHeld in words.
func WakeHeldText(h *hive.Hive, name string) string { return heldText[WakeHeld(h, name)] }

// heldLine is the sidebar's prefix for a held wake; "" for the reasons that
// have a mark of their own there (⚑ dialog, ✎ draft).
func heldLine(reason string) string {
	if reason == "" || reason == HeldDialog || reason == HeldDraft {
		return ""
	}
	return "✉ mail waits: " + heldText[reason] + " · "
}

func clearHeld(h *hive.Hive, name string) { _ = os.Remove(heldPath(h, name)) }

// holdWake records that name's wake is held; a new reason is logged and
// shown at once (line: its sidebar line as just reported).
func holdWake(c *herdr.Client, h *hive.Hive, name, pane, reason, line string, pending int) {
	if WakeHeld(h, name) == reason {
		return
	}
	_ = os.MkdirAll(launchDir(h), 0o755)
	if hive.WriteAtomic(heldPath(h, name), []byte(reason+"\n")) != nil {
		return // from inside a sandbox: the next pass outside records it
	}
	h.Log(map[string]any{"kind": "wake-held", "agent": name, "reason": reason, "pending": pending})
	if p := heldLine(reason); p != "" {
		_ = c.ReportMetadata(pane, map[string]any{"tokens": map[string]any{"sb_line": p + line}})
	}
}

// autoHeld says why HoldAuto held name.
func autoHeld(h *hive.Hive, name string) string {
	switch {
	case h.AutoPaused(name):
		return HeldPaused
	case cost.LoadState(h, name).Halted:
		return HeldBreaker
	}
	return HeldLimit
}
