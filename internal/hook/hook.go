// Package hook is `sb hook <provider>`: the lifecycle hook a CLI runs for
// every event (Scranton Branch's cth-hook shim plus hooks.ts, without the
// HTTP server in between). It runs locally, decides locally, and never
// waits on a daemon:
//
//   - PreToolUse: the tool guard (toolGuard.ts) from the agent's guard.json,
//     fail closed when the policy cannot be read; a shell without an OS
//     sandbox is refused; writes into another agent's folder are refused.
//   - PostToolUse / UserPromptSubmit / SessionStart: unread hive mail is
//     steered into the running turn as additionalContext (never typed into
//     a busy pane), each message once, oldest first.
//   - Stop: never blocks (an unread inbox must not force a continuation);
//     it routes the agent's outbox right away when it may.
package hook

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"scranton-branch-herdr/internal/guard"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/policy"
)

// Env is what the hook reads from its environment (set on the agent's pane).
type Env struct {
	Agent string // SB_AGENT
	Hive  string // SB_HIVE
	Home  string
}

// FromOS reads Env from the process environment.
func FromOS() Env {
	home, _ := os.UserHomeDir()
	return Env{Agent: os.Getenv("SB_AGENT"), Hive: os.Getenv("SB_HIVE"), Home: home}
}

// GuardFile mirrors office.GuardFile.
type GuardFile struct {
	Policy    guard.Policy `json:"policy"`
	Sandboxed bool         `json:"sandboxed"`
	Sandbox   string       `json:"sandbox"`
	AgentsDir string       `json:"agentsDir"`
	Self      string       `json:"self"`
	// The hive root and the only places in it this agent may write: the
	// guard's roots may include a temp folder that also holds the hive.
	HiveRoot     string   `json:"hiveRoot,omitempty"`
	HiveWritable []string `json:"hiveWritable,omitempty"`
}

// Start is when this process started; Budget is how long PreToolUse may take
// from then. A CLI treats a hook that outlives its own timeout as "allow",
// so the guard decides (or denies) well inside it: the settings give the
// hook 30s, the guard 10s.
var (
	Start  = time.Now()
	Budget = 10 * time.Second
)

// MaxPayload is the largest hook payload read. A larger one is refused at
// once (deterministic: never retried, never truncated into "no event").
const MaxPayload = 8 << 20

// Shell tools across CLIs (toolGuard.ts SHELL_TOOLS + hookOffline.ts).
var shellTools = map[string]bool{"bash": true, "powershell": true, "shell": true, "run_shell_command": true, "exec_command": true,
	"local_shell": true, "run_command": true, "run_terminal_cmd": true, "execute_command": true}

// Router is called on Stop (and after a send) to route mail when this
// process may; nil in tests.
var Router func(h *hive.Hive)

// Checkpoint is called at the end of each turn (Stop): it snapshots an
// agent's worktree (office.CheckpointTurn); nil in tests.
var Checkpoint func(h *hive.Hive, agent string)

// TurnEnd is called when a turn ends, failed (StopFailure: an API error)
// or not (office.TurnEnded); nil in tests.
var TurnEnd func(h *hive.Hive, agent string, failed bool)

// Settled is called on the events that can show a permission request is over
// (office.AsksSettled) and returns how many it dropped; nil in tests.
var Settled func(h *hive.Hive, agent, event string, p map[string]any) int

// Run handles one hook event: payload in, JSON answer out.
func Run(provider string, env Env, in io.Reader, out io.Writer) (err error) {
	raw, _ := io.ReadAll(io.LimitReader(in, MaxPayload+1))
	var p map[string]any
	perr := json.Unmarshal(raw, &p)
	if p == nil {
		p = map[string]any{}
	}
	event, _ := p["hook_event_name"].(string)
	if len(raw) > MaxPayload || perr != nil {
		// An unreadable payload must not fall through to "allow": when it
		// may be a tool call, refuse it (a retry would fail the same way).
		if env.Agent != "" && env.Hive != "" && (event == "PreToolUse" || strings.Contains(string(raw[:min(len(raw), 4096)]), `"PreToolUse"`)) {
			return writeJSON(out, deny("Refused: this tool call is too large or malformed for the office guard to check (limit 8 MiB). Split it into smaller calls; do not resend it unchanged."))
		}
		return writeJSON(out, map[string]any{})
	}
	defer func() {
		// The guard must never fail open on a crash.
		if r := recover(); r != nil {
			if event == "PreToolUse" {
				err = writeJSON(out, deny("The office could not check this call (its guard hit an error). Try again in a moment; if it keeps happening, tell the human."))
			}
		}
	}()
	// A session outside the hive (no SB_AGENT) is left alone.
	if env.Agent == "" || env.Hive == "" {
		return writeJSON(out, map[string]any{})
	}
	h := &hive.Hive{Root: env.Hive}
	// Gemini CLI names its events differently and answers in its own shape:
	// map them to the common names, and the answer back.
	orig := event
	if provider == "gemini" {
		event = geminiEvents[event]
		if event == "" {
			return writeJSON(out, map[string]any{})
		}
	}
	reply := func(v map[string]any) error { return writeJSON(out, translate(provider, orig, v)) }
	// The agent moved on: what it asked is answered (in its own pane).
	if Settled != nil && Settled(h, env.Agent, event, p) > 0 && event == "Notification" && Router != nil {
		Router(h) // it is idle: mail that waited for the dialog goes in now
	}
	// The human halted this agent mid-turn: the turn ends at its next step.
	// Only a step inside a turn takes the stamp, never a prompt going in (the
	// human's own next message must not be eaten) nor a session start.
	if (event == "PreToolUse" || event == "PostToolUse" || event == "Stop" || event == "SubagentStop") && h.TakeHalt(env.Agent) {
		h.Log(map[string]any{"kind": "halted", "agent": env.Agent, "event": orig})
		v := map[string]any{"continue": false, "stopReason": "Halted by the human (Office: manage)."}
		if event == "PreToolUse" {
			v = deny("Halted by the human. Stop now: end your turn and wait for the human.")
			v["continue"], v["stopReason"] = false, "Halted by the human (Office: manage)."
		}
		return reply(v)
	}
	recordActivity(h, env.Agent, event, p)
	switch event {
	case "PreToolUse":
		tool, _ := p["tool_name"].(string)
		input, _ := p["tool_input"].(map[string]any)
		cwd, _ := p["cwd"].(string)
		if s := spend(h, env, event, p); s.Deny != "" {
			return reply(deny(s.Deny))
		}
		if reason := decideInTime(func() string {
			if r := h.ToolBlock(env.Agent, tool); r != "" {
				return r // the human paused the agent or gated the tool
			}
			return PreToolUse(h, env, tool, input, cwd)
		}); reason != "" {
			h.Log(map[string]any{"kind": "guard-refused", "agent": env.Agent, "tool": tool, "reason": reason})
			_ = h.AppendActivity(env.Agent, hive.Activity{Kind: "denied", Tool: tool, Text: reason})
			return reply(deny(reason))
		}
		return reply(map[string]any{})
	case "PostToolUse", "UserPromptSubmit", "SessionStart":
		if event == "PostToolUse" {
			recordDeliverables(h, env, p)
		}
		// The breaker (cost) adds its note or stops the turn; the human's notes
		// and the mail come from the context providers.
		s := spend(h, env, event, p)
		if s.Block != "" {
			return reply(withSpend(event, "", s))
		}
		if src, _ := p["source"].(string); event == "SessionStart" && src != "compact" {
			h.ForgetTurn(env.Agent)
		}
		return reply(withSpend(event, Context(h, env.Agent, event), s))
	case "PermissionRequest":
		if Asker != nil {
			if d := Asker(h, env.Agent, p); d != nil {
				return reply(map[string]any{"hookSpecificOutput": map[string]any{"hookEventName": "PermissionRequest", "decision": d}})
			}
		}
		return reply(map[string]any{}) // the CLI asks in its own pane
	case "StopFailure":
		spend(h, env, event, p) // an API error ended the turn: the breaker counts it
		if TurnEnd != nil {
			TurnEnd(h, env.Agent, true)
		}
		return reply(map[string]any{})
	case "Stop", "SubagentStop":
		spend(h, env, event, p)
		if event == "Stop" {
			// Claude Code lists the jobs that run on after the turn.
			jobs, _ := p["background_tasks"].([]any)
			what := ""
			for _, j := range jobs {
				if m, ok := j.(map[string]any); ok && what == "" {
					for _, k := range []string{"command", "description", "name"} {
						if s, _ := m[k].(string); s != "" && what == "" {
							what = s
						}
					}
				}
			}
			h.EndTurn(env.Agent, len(jobs), what)
			h.FileRead(env.Agent, time.Time{}, time.Now()) // what it read and needs no answer
		}
		if event == "Stop" && TurnEnd != nil {
			TurnEnd(h, env.Agent, false)
		}
		if event == "Stop" && Checkpoint != nil {
			Checkpoint(h, env.Agent)
		}
		if event == "Stop" && Router != nil {
			Router(h)
		}
		return reply(map[string]any{})
	}
	return reply(map[string]any{})
}

// decideInTime runs the guard within Budget of process start; past it (or
// on a crash in the guard) the call is refused, never left to the CLI's own
// timeout, which would let it through.
func decideInTime(f func() string) string {
	left := Budget - time.Since(Start)
	const late = "Refused: the office guard could not decide on this call in time. Try again; if it keeps happening, tell the human."
	if left <= 0 {
		return late
	}
	ch := make(chan string, 1)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				ch <- "The office could not check this call (its guard hit an error). Try again in a moment; if it keeps happening, tell the human."
			}
		}()
		ch <- f()
	}()
	select {
	case r := <-ch:
		return r
	case <-time.After(left):
		return late
	}
}

// Asker takes a worker's permission prompt to the human through the
// orchestrator (office.AskPermission) and returns the decision; nil leaves
// the prompt in the worker's pane.
var Asker func(h *hive.Hive, agent string, p map[string]any) map[string]any

func deny(reason string) map[string]any {
	return map[string]any{"hookSpecificOutput": map[string]any{
		"hookEventName": "PreToolUse", "permissionDecision": "deny", "permissionDecisionReason": reason}}
}

func writeJSON(w io.Writer, v any) error {
	b, _ := json.Marshal(v)
	_, err := fmt.Fprintln(w, string(b))
	return err
}

// LoadGuard reads agents/<name>/guard.json.
func LoadGuard(h *hive.Hive, name string) (*GuardFile, error) {
	b, err := hive.ReadNoFollow(h.Root, filepath.Join(h.AgentDir(name), "guard.json"))
	if err != nil {
		return nil, err
	}
	var g GuardFile
	if err := json.Unmarshal(b, &g); err != nil {
		return nil, err
	}
	if len(g.Policy.Roots) == 0 {
		return nil, fmt.Errorf("no roots in guard.json")
	}
	return &g, nil
}

// PreToolUse returns why a tool call is refused, or "".
func PreToolUse(h *hive.Hive, env Env, tool string, input map[string]any, cwd string) string {
	if tool == "" {
		return ""
	}
	if input == nil {
		input = map[string]any{}
	}
	lower := strings.ToLower(tool)
	g, err := LoadGuard(h, env.Agent)
	if err != nil {
		// Fail closed: without its policy nothing that writes or runs goes ahead.
		if shellTools[lower] || len(guard.WrittenPathsOf(tool, input)) > 0 {
			return "Refused: this agent's guard policy (guard.json) could not be read, so this call cannot be checked. Tell the human; do not try to work around it."
		}
		return ""
	}
	if shellTools[lower] && !g.Sandboxed && g.Sandbox != "off" {
		return "Refused: your shell has no OS sandbox here (this agent was started without one), so shell commands are not allowed. Use the file tools inside your folders, or ask god to have the human install bubblewrap and restart you."
	}
	if r := otherAgentWrite(g, tool, input, cwd, env.Home); r != "" {
		return r
	}
	if r := hiveWrite(g, tool, input, cwd, env.Home); r != "" {
		return r
	}
	// Sensitivity zones: what was labelled above this agent's clearance after
	// its start (a new deliverable, a label added since) is denied now too.
	g.Policy.Deny = append(g.Policy.Deny, policy.DeniedFor(h, env.Agent)...)
	if v := guard.Check(tool, input, g.Policy, env.Home, cwd); v != nil && v.Deny {
		return v.Reason
	}
	return ""
}

// otherAgentWrite refuses a write into another agent's hive folder (field
// report: no placeholder files in other agents' folders; mail goes through
// the writer's own outbox).
func otherAgentWrite(g *GuardFile, tool string, input map[string]any, cwd, home string) string {
	if g.AgentsDir == "" {
		return ""
	}
	base := cwd
	if base == "" || !filepath.IsAbs(base) {
		base = g.Policy.Cwd
	}
	if g.Policy.Home != "" {
		home = g.Policy.Home
	}
	paths := guard.WrittenPathsOf(tool, input)
	if shellTools[strings.ToLower(tool)] {
		cmd, _ := input["command"].(string)
		paths = append(paths, guard.ShellWrittenPaths(cmd)...)
	}
	own := filepath.Join(g.AgentsDir, g.Self)
	others := filepath.Join(g.AgentsDir, "*")
	for _, p := range paths {
		abs := guard.ResolveFor(p, base, home)
		if guard.WithinPattern(abs, others) && !guard.Within(abs, own) && !guard.Within(g.AgentsDir, abs) {
			return fmt.Sprintf("Refused: %s is inside another agent's folder. Never write into another agent's folder, not even a placeholder: send it a message through your outbox (hive_send) instead.", p)
		}
	}
	return ""
}

// hiveWrite refuses a write inside the hive root outside this agent's own
// places in it (its folder, research/, and for the orchestrator board.md and
// tasks.json), even when a guard root such as /tmp also holds the hive.
func hiveWrite(g *GuardFile, tool string, input map[string]any, cwd, home string) string {
	if g.HiveRoot == "" {
		return ""
	}
	base := cwd
	if base == "" || !filepath.IsAbs(base) {
		base = g.Policy.Cwd
	}
	if g.Policy.Home != "" {
		home = g.Policy.Home
	}
	paths := guard.WrittenPathsOf(tool, input)
	if shellTools[strings.ToLower(tool)] {
		cmd, _ := input["command"].(string)
		paths = append(paths, guard.ShellWrittenPaths(cmd)...)
	}
	for _, p := range paths {
		abs := guard.ResolveFor(p, base, home)
		if !guard.Within(abs, g.HiveRoot) {
			continue
		}
		ok := false
		for _, w := range g.HiveWritable {
			if guard.Within(abs, w) {
				ok = true
				break
			}
		}
		if !ok {
			return fmt.Sprintf("Refused: %s is in the shared hive, where you may write only in your own folder and research/. Send a message (hive_send) instead.", p)
		}
	}
	return ""
}

// Steer returns the context to add for unread mail not yet shown to the
// agent (each message once, oldest first).
func Steer(h *hive.Hive, name, event string) string {
	pending := h.Pending(name)
	if len(pending) == 0 {
		return ""
	}
	fresh := h.Unseen(name, "steered", pending)
	if len(fresh) == 0 || h.AutoPaused(name) {
		return "" // paused: the mail waits for the resume
	}
	if event == "SessionStart" {
		// No turn runs at session start: the context only waits for the
		// first prompt. Mark nothing, so the router still wakes the agent
		// (real-Claude E2E: a fresh hire's mail sat unread).
		return "<hive-mail>\n" + h.MailText(name, fresh, pending) + "\n</hive-mail>"
	}
	// The router will not wake an agent for mail it was already shown; if its
	// turn ends without taking it on, the stall check reminds it (stall.go).
	h.MarkShown(name, fresh)
	return "<hive-mail>\n" + h.MailText(name, fresh, pending) + "\n</hive-mail>"
}

// geminiEvents: Gemini CLI's hook events by the common name.
var geminiEvents = map[string]string{
	"BeforeTool": "PreToolUse", "AfterTool": "PostToolUse", "BeforeAgent": "UserPromptSubmit",
	"AfterAgent": "Stop", "SessionStart": "SessionStart",
	// Claude-style names, should a Gemini build send them.
	"PreToolUse": "PreToolUse", "PostToolUse": "PostToolUse", "Stop": "Stop", "UserPromptSubmit": "UserPromptSubmit",
}

// translate turns a Claude-shaped answer into the provider's. Codex takes
// Claude's shape as is.
func translate(provider, event string, v map[string]any) map[string]any {
	if provider != "gemini" || len(v) == 0 {
		return v
	}
	out := map[string]any{}
	if c, ok := v["continue"]; ok {
		out["continue"] = c
		if r, ok := v["stopReason"]; ok {
			out["stopReason"] = r
		}
	}
	if d, ok := v["decision"]; ok {
		out["decision"], out["reason"] = d, v["reason"] // the breaker's block
	}
	if hs, ok := v["hookSpecificOutput"].(map[string]any); ok {
		if hs["permissionDecision"] == "deny" {
			out["decision"] = "deny"
			out["reason"] = hs["permissionDecisionReason"]
		}
		if ctx, ok := hs["additionalContext"]; ok {
			out["hookSpecificOutput"] = map[string]any{"hookEventName": event, "additionalContext": ctx}
		}
	}
	return out
}

// ContextProvider adds text to a running turn (PostToolUse,
// UserPromptSubmit, SessionStart) as additionalContext. Providers run in
// order; their non-empty texts are joined. Add one with AddContext (the
// human's notes and the hive mail are built in).
type ContextProvider func(h *hive.Hive, agent, event string) string

var contextProviders = []ContextProvider{HumanSteer, Steer}

// AddContext appends a provider (e.g. a cost breaker's note).
func AddContext(p ContextProvider) { contextProviders = append(contextProviders, p) }

// Context is every provider's text for this event, in order.
func Context(h *hive.Hive, agent, event string) string {
	var parts []string
	for _, p := range contextProviders {
		if s := p(h, agent, event); s != "" {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, "\n")
}

// HumanSteer delivers the human's waiting notes (Office: manage, t), once
// each, ahead of the mail. At session start nothing is marked (no turn
// runs yet); the notes wait for the first prompt.
func HumanSteer(h *hive.Hive, agent, event string) string {
	s := h.PendingSteers(agent)
	if len(s) == 0 {
		return ""
	}
	if event != "SessionStart" {
		h.MarkSteersShown(agent, s)
		h.Log(map[string]any{"kind": "human-steer-delivered", "agent": agent, "n": len(s)})
	}
	return hive.SteerText(s)
}

// recordDeliverables labels the research/ folders a write touched with the
// writer's clearance (policy deliverable labels).
func recordDeliverables(h *hive.Hive, env Env, p map[string]any) {
	tool, _ := p["tool_name"].(string)
	input, _ := p["tool_input"].(map[string]any)
	cwd, _ := p["cwd"].(string)
	paths := guard.WrittenPathsOf(tool, input)
	if shellTools[strings.ToLower(tool)] {
		cmd, _ := input["command"].(string)
		paths = append(paths, guard.ShellWrittenPaths(cmd)...)
	}
	for _, w := range paths {
		abs := guard.ResolveFor(w, cwd, env.Home)
		if guard.Within(abs, filepath.Join(h.Root, "research")) {
			policy.RecordDeliverable(h, env.Agent, abs)
		}
	}
}
