package office

import (
	"strings"
	"testing"
)

func TestModeFor(t *testing.T) {
	if m, err := ModeFor("claude", false, true); err != nil || m != SandboxOff {
		t.Fatalf("claude off: %q %v", m, err)
	}
	if _, err := ModeFor("codex", false, true); err == nil || !strings.Contains(err.Error(), "only a Claude Code agent") {
		t.Fatalf("codex off: %v", err)
	}
	if m, err := ModeFor("claude", true, false); err != nil || m != "none" {
		t.Fatalf("unsafe: %q %v", m, err)
	}
}
