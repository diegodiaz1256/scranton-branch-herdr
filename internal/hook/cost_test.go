package hook

import (
	"strings"
	"testing"

	"scranton-branch-herdr/internal/cost"
)

// The breaker through the real hook answer (fake Claude payloads): a steer
// is added next to the mail steer, a halt stops the turn (continue:false),
// then every tool call is denied and prompts are blocked until the reset.
func TestHookBreakerAnswers(t *testing.T) {
	f := setup(t, true)
	cost.Notify = nil
	call := map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Bash", "tool_input": map[string]any{"command": "curl -s localhost:8080/health"}}
	for i := 1; i < 8; i++ {
		if r := run(t, f.env, call); r["continue"] != nil || r["hookSpecificOutput"] != nil {
			t.Fatalf("call %d: %v", i, r)
		}
	}
	// The 8th identical call: a steer, together with new mail.
	f.h.Send(map[string]any{"to": "jim", "act": "request", "subject": "status?"}, "god", nil)
	r := run(t, f.env, call)
	hso, _ := r["hookSpecificOutput"].(map[string]any)
	ctx, _ := hso["additionalContext"].(string)
	if !strings.Contains(ctx, "<hive-mail>") || !strings.Contains(ctx, "<office-breaker>") || !strings.Contains(ctx, "same Bash call 8 times") {
		t.Fatalf("steer: %v", r)
	}
	for i := 9; i < 16; i++ {
		run(t, f.env, call)
	}
	r = run(t, f.env, call)
	if r["continue"] != false || !strings.Contains(r["stopReason"].(string), "sb limits reset jim") {
		t.Fatalf("no halt: %v", r)
	}
	if reason := denied(run(t, f.env, map[string]any{"hook_event_name": "PreToolUse", "tool_name": "Read", "tool_input": map[string]any{"file_path": f.proj + "/a"}})); !strings.Contains(reason, "Halted") {
		t.Fatalf("pre not denied: %q", reason)
	}
	if r := run(t, f.env, map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "go"}); r["decision"] != "block" {
		t.Fatalf("prompt not blocked: %v", r)
	}
	// Stop never blocks, halted or not.
	if r := run(t, f.env, map[string]any{"hook_event_name": "Stop"}); len(r) != 0 {
		t.Fatalf("stop: %v", r)
	}
	cost.Reset(f.h, "jim", cost.LoadState(f.h, "jim").HaltedAt)
	if reason := denied(run(t, f.env, map[string]any{"hook_event_name": "PreToolUse", "tool_name": "Read", "tool_input": map[string]any{"file_path": f.proj + "/a"}})); reason != "" {
		t.Fatalf("still denied after reset: %q", reason)
	}
}
