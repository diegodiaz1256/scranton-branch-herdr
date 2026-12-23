package cost

// The breaker (Scranton Branch src/main/breaker.ts), run from the agent's
// own hooks, so it needs no daemon:
//   - caps: the agent's spend today (cost_cap_usd), its work tokens today
//     (token_cap) and the office's spend today (office_cap_usd);
//   - runaway: the same tool call over and over (runaway_repeat), or many
//     tool calls without progress (runaway_tool_calls).
// The ladder is steer first (a note in the running turn, through the hook's
// additionalContext), then halt: the turn is stopped (continue:false), every
// tool call is refused and prompts are blocked until the human lifts it with
// `sb limits reset <agent>`, which also grants a fresh allowance for the day.
// Caps are off unless configured; runaway_repeat defaults to 8 (halt at 16).

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"scranton-branch-herdr/internal/hive"
)

// Verdict is what the breaker says for one agent now.
type Verdict struct {
	Steer string // a note for the running turn ("" none)
	Halt  bool
	Key   string // what tripped (steer dedupe)
	Why   string
}

const defaultRepeat = 8

// Evaluate checks an agent's state against the office's caps. Pure.
func Evaluate(c hive.Caps, s State, now time.Time) Verdict {
	if s.Halted {
		return Verdict{Halt: true, Why: s.Reason, Key: "halted"}
	}
	day := Day(now)
	usd, work, office := 0.0, int64(0), 0.0
	if s.Day == day {
		usd, work, office = s.USD, s.Work, s.OfficeUSD
	}
	if s.LiftDay == day {
		usd, work, office = usd-s.LiftUSD, work-s.LiftWork, office-s.LiftOffice
	}
	warn := float64(c.CapWarnPct)
	if warn <= 0 || warn >= 100 {
		warn = 80
	}
	warn /= 100
	var steer Verdict
	check := func(key string, used, cap float64, what string) *Verdict {
		if cap <= 0 {
			return nil
		}
		if used >= cap {
			return &Verdict{Halt: true, Key: key + ":" + day, Why: what + " reached: " + fmtUsed(key, used) + " of " + fmtUsed(key, cap) + " today"}
		}
		if used >= cap*warn && steer.Steer == "" {
			steer = Verdict{Key: key + "-warn:" + day, Why: fmt.Sprintf("%s at %d%%", what, int(used/cap*100)),
				Steer: fmt.Sprintf("Office budget: you have used %s of your %s (%s today). Finish the current step, reply with what you have (hive_reply) and stop; do not start new work. At 100%% the office halts you.", fmtUsed(key, used), what, fmtUsed(key, cap))}
		}
		return nil
	}
	if v := check("usd", usd, c.CostCapUSD, "daily cost cap"); v != nil {
		return *v
	}
	if v := check("tokens", float64(work), float64(c.TokenCap), "daily token cap"); v != nil {
		return *v
	}
	if v := check("office", office, c.OfficeCapUSD, "office daily cost cap"); v != nil {
		return *v
	}
	if n := c.RunawayRepeat; n >= 0 {
		if n == 0 {
			n = defaultRepeat
		}
		tool, _, _ := strings.Cut(s.RepeatKey, "#")
		switch {
		case s.Repeat >= 2*n:
			return Verdict{Halt: true, Key: "repeat", Why: fmt.Sprintf("runaway: the same %s call %d times in a row", tool, s.Repeat)}
		case s.Repeat >= n && steer.Steer == "":
			steer = Verdict{Key: "repeat:" + s.RepeatKey, Why: fmt.Sprintf("looping: the same %s call %d times", tool, s.Repeat),
				Steer: fmt.Sprintf("Office breaker: you have made the same %s call %d times in a row with the same input. It is not working: stop repeating it. Try a different approach, or reply to whoever asked (hive_reply) saying what blocks you. %d more identical calls and the office halts you.", tool, s.Repeat, 2*n-s.Repeat)}
		}
	}
	if n := c.RunawayToolCalls; n > 0 {
		switch {
		case s.SinceProgress >= 2*n:
			return Verdict{Halt: true, Key: "noprogress", Why: fmt.Sprintf("runaway: %d tool calls without writing a file or sending a message", s.SinceProgress)}
		case s.SinceProgress >= n && steer.Steer == "":
			steer = Verdict{Key: "noprogress", Why: fmt.Sprintf("no progress in %d tool calls", s.SinceProgress),
				Steer: fmt.Sprintf("Office breaker: %d tool calls without writing anything or sending a message. If you are stuck, say so now with hive_reply instead of searching on; the office halts you after %d more.", s.SinceProgress, 2*n-s.SinceProgress)}
		}
	}
	return steer
}

func fmtUsed(key string, v float64) string {
	if key == "tokens" {
		return fmt.Sprintf("%d tokens", int64(v))
	}
	return fmt.Sprintf("$%.2f", v)
}

// writeTools change files: progress for the no-progress arm.
var writeTools = map[string]bool{"edit": true, "write": true, "multiedit": true, "notebookedit": true}

// toolKey is the tool plus a hash of its input with every string capped
// (breaker.ts toolKey: a Write carries the whole file).
func toolKey(tool string, input any) string {
	b, _ := json.Marshal(capStrings(input, 0))
	sum := sha256.Sum256(b)
	return tool + "#" + hex.EncodeToString(sum[:8])
}

func capStrings(v any, depth int) any {
	if depth > 8 {
		return nil
	}
	switch x := v.(type) {
	case string:
		if len(x) > 4096 {
			return x[:4096]
		}
		return x
	case map[string]any:
		m := make(map[string]any, len(x))
		for k, e := range x {
			m[k] = capStrings(e, depth+1)
		}
		return m
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = capStrings(e, depth+1)
		}
		return out
	}
	return v
}

// OnTool counts one finished tool call.
func (s *State) OnTool(tool string, input any) {
	k := toolKey(tool, input)
	if k == s.RepeatKey {
		s.Repeat++
	} else {
		s.RepeatKey, s.Repeat = k, 1
	}
	l := strings.ToLower(tool)
	if writeTools[l] || strings.Contains(l, "hive_send") || strings.Contains(l, "hive_reply") || strings.Contains(l, "hive_done") || strings.Contains(l, "hive_start") {
		s.SinceProgress = 0
		if s.Steered == "noprogress" {
			s.Steered = ""
		}
	} else {
		s.SinceProgress++
	}
}

// halt marks the agent halted (toast and log the first time).
func halt(h *hive.Hive, name string, s *State, why string, now time.Time) {
	if s.Halted {
		return
	}
	s.Halted, s.Reason, s.HaltedAt = true, why, now
	h.Log(map[string]any{"kind": "breaker-halt", "agent": name, "reason": why})
	notify(name+" halted by the office breaker", why+". Lift it with: sb limits reset "+name)
}

// HaltText is what the agent (and the human in its pane) reads when halted.
func HaltText(name, why string) string {
	return "Halted by the office breaker (" + why + "). Nothing more runs until the human lifts it with `sb limits reset " + name + "`."
}

// Reset lifts an agent's halt and its counters, and grants a fresh
// allowance for the rest of the day (the caps count from now).
func Reset(h *hive.Hive, name string, now time.Time) State {
	s := Update(h, name, func(s *State) {
		day := Day(now)
		s.Today(day)
		s.Halted, s.Reason, s.HaltedAt = false, "", time.Time{}
		s.Repeat, s.RepeatKey, s.SinceProgress, s.Steered = 0, "", 0, ""
		s.LiftDay, s.LiftUSD, s.LiftWork, s.LiftOffice = day, s.USD, s.Work, s.OfficeUSD
		s.Limited = nil
		s.Errors, s.Signal, s.Level, s.LevelAt, s.StopReq, s.LastProgress = nil, "", 0, time.Time{}, false, now
	})
	h.Log(map[string]any{"kind": "breaker-reset", "agent": name})
	return s
}

// HookResult is what the spend layer adds to one hook answer.
type HookResult struct {
	Deny    string // PreToolUse: refuse the call
	Context string // a note for the running turn
	Stop    string // stop the turn (continue:false) with this reason
	Block   string // UserPromptSubmit: block the prompt
}

// Hook runs the spend layer for one hook event (Claude Code's names) of agent name.
// It never fails the hook: a ledger it cannot read is skipped.
func Hook(h *hive.Hive, name, event string, p map[string]any, now time.Time) HookResult {
	var r HookResult
	if !hive.NameRe.MatchString(name) {
		return r
	}
	str := func(k string) string { s, _ := p[k].(string); return s }
	noteSession(h, name, str("transcript_path"), str("session_id"))
	switch event {
	case "PreToolUse":
		if s := LoadState(h, name); s.Halted {
			r.Deny = HaltText(name, s.Reason)
		}
		return r
	case "UserPromptSubmit":
		s := LoadState(h, name)
		if s.Halted {
			r.Block = HaltText(name, s.Reason)
			return r
		}
		// A prompt went in: a conversation is progress, and the agent
		// runs again, so a limit no longer holds it.
		Update(h, name, func(s *State) { s.SinceProgress, s.Limited, s.LastProgress = 0, nil, now })
		return r
	case "SessionStart":
		if tp := str("transcript_path"); tp != "" {
			Update(h, name, func(s *State) { s.Transcript = tp })
		}
		return r
	case "PostToolUse", "Stop", "SubagentStop", "StopFailure":
	default:
		return r
	}
	caps := h.Office().Caps
	var v Verdict
	Update(h, name, func(s *State) {
		if event == "PostToolUse" {
			tool := str("tool_name")
			s.OnTool(tool, p["tool_input"])
			if s.SinceProgress == 0 {
				s.LastProgress = now
			}
		}
		if event == "StopFailure" {
			s.NoteError(now) // the turn ended on an API error
		}
		tp := str("transcript_path")
		if event == "SubagentStop" {
			if at := str("agent_transcript_path"); at != "" {
				_ = ingestOther(h, name, at, now)
			}
		}
		if event != "PostToolUse" || now.Sub(s.LastIngest) >= IngestEvery || (tp != "" && tp != s.Transcript) {
			_ = ingest(h, name, tp, s, now)
			if event == "Stop" {
				ingestSiblings(h, name, tp, str("session_id"), s, now)
			}
		}
		if s.Limited != nil && event == "PostToolUse" {
			s.Limited = nil // a tool ran: the agent is not stopped by a limit
		}
		v = Evaluate(caps, *s, now)
		if !v.Halt && v.Steer == "" {
			v = signalStep(h, name, caps, s, str("cwd"), now)
		}
		if v.Halt {
			halt(h, name, s, v.Why, now)
			v.Why = s.Reason
			return
		}
		if v.Steer != "" && v.Key != s.Steered {
			s.Steered = v.Key
			h.Log(map[string]any{"kind": "breaker-steer", "agent": name, "reason": v.Why})
		} else {
			v.Steer = ""
		}
	})
	if v.Halt {
		if event == "PostToolUse" {
			r.Stop = HaltText(name, v.Why)
		}
		return r
	}
	if v.Steer != "" && LoadState(h, name).Steered != v.Key {
		return r // the state cannot be written from here (see Sweep): the note would come with every call
	}
	r.Context = v.Steer
	return r
}

// ingestOther adds a subagent's transcript to the agent's ledger.
func ingestOther(h *hive.Hive, name, path string, now time.Time) error {
	var tmp State
	return ingest(h, name, path, &tmp, now)
}
