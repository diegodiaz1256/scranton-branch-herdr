package office

// Hive bridges for engines other than Claude Code (agentProvider.ts
// hookBridge / bridge): sb's tool guard and mail steering as lifecycle
// hooks, sb's MCP server (and the office's connectors), each in a
// per-agent config so the user's own CLI config is never changed.
//
//   - codex: a per-agent CODEX_HOME (agents/<name>/.codex) whose
//     config.toml is the user's, plus [[hooks.*]] tables running
//     `sb hook codex` and [mcp_servers.*]; the user's login is linked in.
//     Its sessions stay there, so `codex resume --last` is this agent's.
//   - gemini: GEMINI_CLI_SYSTEM_SETTINGS_PATH pointing at
//     agents/<name>/.gemini-hive/system-settings.json (hooks running
//     `sb hook gemini`, mcpServers); auth and user settings stay in ~/.gemini.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"scranton-branch-herdr/internal/hive"
)

// mcpServersFor: sb's own server plus the agent's connectors.
func mcpServersFor(h *hive.Hive, name, sbBin string, env map[string]string) map[string]any {
	servers := map[string]any{"sb": map[string]any{"type": "stdio", "command": sbBin, "args": []string{"mcp"}, "env": env}}
	for id, s := range ConnectorServers(h, name, sbBin) {
		servers[id] = s
	}
	return servers
}

func tomlStr(s string) string { b, _ := json.Marshal(s); return string(b) }

// installCodex writes the agent's CODEX_HOME and returns it.
func installCodex(h *hive.Hive, name, sbBin string, env map[string]string) (string, error) {
	home := filepath.Join(h.AgentDir(name), ".codex")
	if err := hive.SafeDir(h.Root, home, true); err != nil {
		return "", err
	}
	user, _ := os.UserHomeDir()
	userCodex := filepath.Join(user, ".codex")
	// Its supervisor prepares it again from inside the pane, where CODEX_HOME
	// is already the agent's own.
	if v := os.Getenv("CODEX_HOME"); v != "" && !strings.HasPrefix(v, h.Root+string(filepath.Separator)) {
		userCodex = v
	}
	if _, err := os.Stat(filepath.Join(userCodex, "auth.json")); err == nil {
		_ = os.Remove(filepath.Join(home, "auth.json"))
		_ = os.Symlink(filepath.Join(userCodex, "auth.json"), filepath.Join(home, "auth.json"))
	}
	var b strings.Builder
	if base, err := os.ReadFile(filepath.Join(userCodex, "config.toml")); err == nil {
		b.Write(base)
		b.WriteString("\n")
	}
	hookCmd := shellQuote(sbBin) + " hook codex"
	b.WriteString("\n# --- Scranton Branch (sb): hive hooks and tools (written on every start) ---\n")
	for _, ev := range []string{"PreToolUse", "PostToolUse", "Stop", "SessionStart", "UserPromptSubmit"} {
		// timeout is in seconds here (0 would mean one second).
		fmt.Fprintf(&b, "\n[[hooks.%s]]\n[[hooks.%s.hooks]]\ntype = \"command\"\ncommand = %s\ntimeout = 30\n", ev, ev, tomlStr(hookCmd))
	}
	servers := mcpServersFor(h, name, sbBin, env)
	ids := make([]string, 0, len(servers))
	for id := range servers {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		s, _ := servers[id].(map[string]any)
		if url, _ := s["url"].(string); url != "" {
			if _, hdr := s["headers"]; hdr {
				continue // codex takes no inline headers: left out
			}
			fmt.Fprintf(&b, "\n[mcp_servers.%s]\nurl = %s\n", tomlStr(id), tomlStr(url))
			continue
		}
		cmd, _ := s["command"].(string)
		fmt.Fprintf(&b, "\n[mcp_servers.%s]\ncommand = %s\n", tomlStr(id), tomlStr(cmd))
		if id == "sb" {
			// runner_run waits for the run (up to an hour) and the human's approval.
			b.WriteString("tool_timeout_sec = 3800\n")
		}
		if args, ok := s["args"].([]string); ok {
			q := make([]string, len(args))
			for i, a := range args {
				q[i] = tomlStr(a)
			}
			fmt.Fprintf(&b, "args = [%s]\n", strings.Join(q, ", "))
		}
		if e, ok := s["env"].(map[string]string); ok && len(e) > 0 {
			keys := make([]string, 0, len(e))
			for k := range e {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			fmt.Fprintf(&b, "[mcp_servers.%s.env]\n", tomlStr(id))
			for _, k := range keys {
				fmt.Fprintf(&b, "%s = %s\n", tomlStr(k), tomlStr(e[k]))
			}
		}
	}
	return home, hive.WriteNoFollow(h.Root, filepath.Join(home, "config.toml"), []byte(b.String()), 0o600)
}

// installPi writes the agent's own pi folder (PI_CODING_AGENT_DIR) and
// returns it: sb's tools and the agent's connectors in mcp.json (pi speaks
// MCP since 0.99), the human's pi login linked (a token pi refreshes stays
// fresh for both), their default provider, model and custom models copied.
// The human's own ~/.pi is never changed.
func installPi(h *hive.Hive, name, sbBin string, env map[string]string) (string, error) {
	home := filepath.Join(h.AgentDir(name), ".pi-agent")
	if err := hive.SafeDir(h.Root, home, true); err != nil {
		return "", err
	}
	user, _ := os.UserHomeDir()
	userPi := filepath.Join(user, ".pi", "agent")
	if v := os.Getenv("PI_CODING_AGENT_DIR"); v != "" && !strings.HasPrefix(v, h.Root+string(filepath.Separator)) {
		userPi = v
	}
	if _, err := os.Stat(filepath.Join(userPi, "auth.json")); err == nil {
		_ = os.Remove(filepath.Join(home, "auth.json"))
		_ = os.Symlink(filepath.Join(userPi, "auth.json"), filepath.Join(home, "auth.json"))
	}
	for _, f := range []string{"settings.json", "models.json", "models-store.json"} {
		if b, err := os.ReadFile(filepath.Join(userPi, f)); err == nil {
			if err := hive.WriteNoFollow(h.Root, filepath.Join(home, f), b, 0o600); err != nil {
				return "", err
			}
		}
	}
	servers := mcpServersFor(h, name, sbBin, env)
	for id, v := range servers {
		s, ok := v.(map[string]any)
		if !ok {
			continue
		}
		if id == "sb" {
			s["exposure"] = "direct" // the hive's tools in plain sight
			s["description"] = "Scranton Branch office: mail with the other agents, the roster, shared memory"
			continue
		}
		// A connector's tools are found with tool_search and then called like
		// any tool: pi's default (codemode) needs the model to write a script,
		// which many models served through a compatible endpoint get wrong.
		s["exposure"] = "deferred"
		s["description"] = "Connector " + id + ": the office's " + id + " tools"
	}
	b, err := json.MarshalIndent(map[string]any{"mcpServers": servers}, "", "  ")
	if err != nil {
		return "", err
	}
	// 0600: a remote connector's headers may hold its token.
	if err := hive.WriteNoFollow(h.Root, filepath.Join(home, "mcp.json"), append(b, '\n'), 0o600); err != nil {
		return "", err
	}
	return home, nil
}

// installGemini writes the agent's Gemini system settings; their path.
func installGemini(h *hive.Hive, name, sbBin string, env map[string]string) (string, error) {
	dir := filepath.Join(h.AgentDir(name), ".gemini-hive")
	cmd := shellQuote(sbBin) + " hook gemini"
	hook := func(n, matcher string) []any {
		e := map[string]any{"sequential": true, "hooks": []any{map[string]any{
			"name": "sb-" + n, "type": "command", "command": cmd, "timeout": 30000}}}
		if matcher != "" {
			e["matcher"] = matcher
		}
		return []any{e}
	}
	settings := map[string]any{
		"hooksConfig": map[string]any{"enabled": true, "notifications": false},
		"hooks": map[string]any{
			"SessionStart": hook("session-start", ""),
			"BeforeAgent":  hook("before-agent", ""),
			"BeforeTool":   hook("before-tool", ".*"),
			"AfterTool":    hook("after-tool", ".*"),
			"AfterAgent":   hook("after-agent", ""),
		},
		"mcpServers": mcpServersFor(h, name, sbBin, env),
	}
	b, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return "", err
	}
	p := filepath.Join(dir, "system-settings.json")
	return p, hive.WriteNoFollow(h.Root, p, append(b, '\n'), 0o600)
}

var (
	helpMu    sync.Mutex
	helpCache = map[string]string{}
)

// cliHas: does `bin --help` mention flag? (capability check, cached; false
// when the CLI is missing or slow).
func cliHas(bin, flag string) bool {
	helpMu.Lock()
	out, ok := helpCache[bin]
	helpMu.Unlock()
	if !ok {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		b, _ := exec.CommandContext(ctx, bin, "--help").CombinedOutput()
		out = string(b)
		helpMu.Lock()
		helpCache[bin] = out
		helpMu.Unlock()
	}
	return strings.Contains(out, flag)
}

// engineBridge installs the bridge for kind: extra env and leading args.
func engineBridge(h *hive.Hive, kind, name, sbBin string, env map[string]string) (map[string]string, []string, error) {
	switch kind {
	case "codex":
		home, err := installCodex(h, name, sbBin, env)
		if err != nil {
			return nil, nil, err
		}
		var args []string
		// Hooks in a config dir need "hook trust" (an interactive gate);
		// this one is written by sb for this agent only.
		if cliHas("codex", "--dangerously-bypass-hook-trust") {
			args = append(args, "--dangerously-bypass-hook-trust")
		}
		return map[string]string{"CODEX_HOME": home, "CODEX_NON_INTERACTIVE": "1"}, args, nil
	case "pi":
		home, err := installPi(h, name, sbBin, env)
		if err != nil {
			return nil, nil, err
		}
		return map[string]string{"PI_CODING_AGENT_DIR": home}, nil, nil
	case "gemini":
		p, err := installGemini(h, name, sbBin, env)
		if err != nil {
			return nil, nil, err
		}
		return map[string]string{"GEMINI_CLI_SYSTEM_SETTINGS_PATH": p}, nil, nil
	}
	return nil, nil, nil
}
