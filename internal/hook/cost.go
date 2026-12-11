package hook

import (
	"strings"
	"time"

	"scranton-branch-herdr/internal/cost"
	"scranton-branch-herdr/internal/hive"
)

// spend runs the cost ledger and the breaker for one event (internal/cost).
// It never breaks the hook: a crash in it is ignored.
func spend(h *hive.Hive, env Env, event string, p map[string]any) (r cost.HookResult) {
	defer func() { _ = recover() }()
	return cost.Hook(h, env.Agent, event, p, time.Now())
}

// withSpend adds the breaker's note or stop to a hook answer.
func withSpend(event, ctx string, s cost.HookResult) map[string]any {
	out := map[string]any{}
	if s.Block != "" {
		return map[string]any{"decision": "block", "reason": s.Block}
	}
	if s.Context != "" {
		ctx = strings.TrimSpace(ctx + "\n<office-breaker>\n" + s.Context + "\n</office-breaker>")
	}
	if ctx != "" {
		out["hookSpecificOutput"] = map[string]any{"hookEventName": event, "additionalContext": ctx}
	}
	if s.Stop != "" {
		out["continue"] = false
		out["stopReason"] = s.Stop
	}
	return out
}
