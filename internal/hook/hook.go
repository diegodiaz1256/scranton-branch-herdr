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

	"scranton-branch-herdr/internal/guard"
	"scranton-branch-herdr/internal/hive"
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
}

// Shell tools across CLIs (toolGuard.ts SHELL_TOOLS + hookOffline.ts).
var shellTools = map[string]bool{"bash": true, "powershell": true, "shell": true, "run_shell_command": true, "exec_command": true,
	"local_shell": true, "run_command": true, "run_terminal_cmd": true, "execute_command": true}

// Router is called on Stop (and after a send) to route mail when this
// process may; nil in tests.
var Router func(h *hive.Hive)

// Run handles one hook event: payload in, JSON answer out.
func Run(provider string, env Env, in io.Reader, out io.Writer) (err error) {
	raw, _ := io.ReadAll(io.LimitReader(in, 8<<20))
	var p map[string]any
	_ = json.Unmarshal(raw, &p)
	if p == nil {
		p = map[string]any{}
	}
	event, _ := p["hook_event_name"].(string)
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
	switch event {
	case "PreToolUse":
		tool, _ := p["tool_name"].(string)
		input, _ := p["tool_input"].(map[string]any)
		cwd, _ := p["cwd"].(string)
		if reason := PreToolUse(h, env, tool, input, cwd); reason != "" {
			h.Log(map[string]any{"kind": "guard-refused", "agent": env.Agent, "tool": tool, "reason": reason})
			return writeJSON(out, deny(reason))
		}
		return writeJSON(out, map[string]any{})
	case "PostToolUse", "UserPromptSubmit", "SessionStart":
		if ctx := Steer(h, env.Agent, event); ctx != "" {
			return writeJSON(out, map[string]any{"hookSpecificOutput": map[string]any{"hookEventName": event, "additionalContext": ctx}})
		}
		return writeJSON(out, map[string]any{})
	case "Stop", "SubagentStop":
		if event == "Stop" && Router != nil {
			Router(h)
		}
		return writeJSON(out, map[string]any{})
	}
	return writeJSON(out, map[string]any{})
}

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
	b, err := os.ReadFile(filepath.Join(h.AgentDir(name), "guard.json"))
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
	if shellTools[lower] && !g.Sandboxed {
		return "Refused: your shell has no OS sandbox here (this agent was started without one), so shell commands are not allowed. Use the file tools inside your folders, or ask god to have the human install bubblewrap and restart you."
	}
	if r := otherAgentWrite(g, tool, input, cwd, env.Home); r != "" {
		return r
	}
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

// Steer returns the context to add for unread mail not yet shown to the
// agent (each message once, oldest first).
func Steer(h *hive.Hive, name, event string) string {
	pending := h.Pending(name)
	if len(pending) == 0 {
		return ""
	}
	fresh := h.Unseen(name, "steered", pending)
	if len(fresh) == 0 {
		return ""
	}
	h.MarkSeen(name, "steered", fresh)
	// The router will not wake an agent for mail it was already shown.
	h.MarkSeen(name, "nudged", fresh)
	return "<hive-mail>\n" + hive.NudgeText(h.AgentDir(name), pending) + "\n</hive-mail>"
}
