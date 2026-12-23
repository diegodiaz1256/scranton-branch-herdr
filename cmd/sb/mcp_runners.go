package main

// An agent's runner tools (office/vault.go, connect/runners.go): commands
// the human defined that run with secrets the agent never sees. Every call
// goes to the office's gateway with the agent's token; the agent names a
// runner and nothing else (no command, no arguments, no environment).

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"scranton-branch-herdr/internal/connect"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/mcp"
)

// runnerCall is the gateway round trip (tests replace it).
var runnerCall = connect.RunnerCall

// onlyArgs refuses arguments a tool does not take.
func onlyArgs(tool string, a map[string]any, allowed ...string) error {
	var extra []string
	for k := range a {
		ok := false
		for _, x := range allowed {
			ok = ok || k == x
		}
		if !ok {
			extra = append(extra, k)
		}
	}
	if len(extra) == 0 {
		return nil
	}
	sort.Strings(extra)
	return fmt.Errorf("%s takes only %s, not %s: the command, its arguments and its environment are the human's", tool, strings.Join(allowed, ", "), strings.Join(extra, ", "))
}

func strList(v any) []string {
	var out []string
	switch x := v.(type) {
	case []any:
		for _, e := range x {
			if s, ok := e.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}
	case string:
		for _, s := range strings.Split(x, ",") {
			if s = strings.TrimSpace(s); s != "" {
				out = append(out, s)
			}
		}
	}
	return out
}

func runnerTools(h *hive.Hive, self string) []mcp.Tool {
	return []mcp.Tool{
		{Name: "runner_list", Description: "The runners you may use: commands the human set up that run with secrets (API keys, passwords, database URLs) you never see. Also the names of the secrets you may name in a proposal.",
			InputSchema: mcp.Obj(nil, map[string]any{}),
			Handler: func(a map[string]any) (string, error) {
				return runnerCall(h, self, connect.RunnerRequest{Op: "list"})
			}},
		{Name: "connector_tools", Description: "What the office's connectors (GitHub, GitLab, Jira, REST APIs…) can do and you do not see: tools hidden by a read-only grant, connectors not given to you, toolsets a server keeps closed, and what the human runs to open each. Call it before saying that an integration cannot do something, and before a workaround.",
			InputSchema: mcp.Obj(nil, map[string]any{}),
			Handler: func(a map[string]any) (string, error) {
				return runnerCall(h, self, connect.RunnerRequest{Op: "connectors"})
			}},
		{Name: "runner_run", Description: "Run a runner by name, in your folder, with its secrets set. You get its exit code and output, every secret masked as ***. You cannot change its command or add arguments. The human may be asked to approve it first (especially after you changed files).",
			InputSchema: mcp.Obj([]string{"name"}, map[string]any{"name": mcp.Str("the runner's name (runner_list)")}),
			Ask: func(a map[string]any) (string, error) {
				if err := onlyArgs("runner_run", a, "name"); err != nil {
					return "", err
				}
				name := str(a, "name")
				if name == "" {
					return "", errors.New("name is required (runner_list shows the runners)")
				}
				return runnerCall(h, self, connect.RunnerRequest{Op: "run", Name: name})
			}},
		{Name: "runner_propose", Description: "Propose a new runner when a task needs a secret no runner provides. The human reviews the exact command, may edit it, and enters any secret that does not exist yet; the answer comes to your inbox. Never ask for a secret's value.",
			InputSchema: mcp.Obj([]string{"name", "command", "why"}, map[string]any{
				"name":           mcp.Str("short name: lowercase letters, digits, - and _"),
				"command":        mcp.Str("the shell command, run in your folder"),
				"secrets_needed": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "names of the environment variables it needs (e.g. DATABASE_URL)"},
				"why":            mcp.Str("what it is for, for the human"),
				"description":    mcp.Str("one line shown in runner_list (optional)"),
			}),
			Handler: func(a map[string]any) (string, error) {
				if err := onlyArgs("runner_propose", a, "name", "command", "secrets_needed", "why", "description"); err != nil {
					return "", err
				}
				return runnerCall(h, self, connect.RunnerRequest{Op: "propose", Name: str(a, "name"), Command: str(a, "command"),
					Secrets: strList(a["secrets_needed"]), Why: str(a, "why"), Description: str(a, "description")})
			}},
	}
}
