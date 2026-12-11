package hook

// The Office dashboard's activity feed: one compact line per event in the
// agent's own hive folder (agents/<name>/activity.jsonl), written here, by
// the agent's hook process. Never fails a hook.

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"scranton-branch-herdr/internal/hive"
)

// recordActivity appends the event to the agent's feed: a prompt (a turn
// starts), a tool call with its target, a stop with the last reply line,
// a session start.
func recordActivity(h *hive.Hive, agent, event string, p map[string]any) {
	var a hive.Activity
	switch event {
	case "UserPromptSubmit":
		s, _ := p["prompt"].(string)
		a = hive.Activity{Kind: "prompt", Text: firstLine(s)}
	case "PreToolUse":
		tool, _ := p["tool_name"].(string)
		input, _ := p["tool_input"].(map[string]any)
		a = hive.Activity{Kind: "tool", Tool: tool, Target: ToolTarget(tool, input)}
	case "Stop":
		s, _ := p["last_assistant_message"].(string)
		if s == "" {
			s, _ = p["prompt_response"].(string) // Gemini AfterAgent
		}
		a = hive.Activity{Kind: "stop", Text: lastLine(s)}
	case "SessionStart":
		a = hive.Activity{Kind: "start"}
	default:
		return
	}
	_ = h.AppendActivity(agent, a)
}

// targetKeys: the input fields that say what a tool works on, best first.
var targetKeys = []string{"command", "cmd", "file_path", "path", "notebook_path", "absolute_path", "pattern", "url", "query",
	"description", "subject", "to", "prompt", "name"}

// ToolTarget is a short "what": the file, command, pattern or URL of a
// tool call (home-relative paths keep their last two parts).
func ToolTarget(tool string, input map[string]any) string {
	if input == nil {
		return ""
	}
	for _, k := range targetKeys {
		switch v := input[k].(type) {
		case string:
			if v = strings.TrimSpace(v); v != "" {
				if strings.Contains(k, "path") && strings.Count(v, "/") > 2 {
					v = "…/" + filepath.Join(filepath.Base(filepath.Dir(v)), filepath.Base(v))
				}
				return firstLine(v)
			}
		case []any:
			if len(v) > 0 {
				return firstLine(fmt.Sprint(v...))
			}
		}
	}
	// Anything else: its first string field, by name.
	keys := make([]string, 0, len(input))
	for k := range input {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if s, ok := input[k].(string); ok && strings.TrimSpace(s) != "" {
			return firstLine(k + "=" + s)
		}
	}
	return ""
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = strings.TrimSpace(s[:i]) + " …"
	}
	return hive.Clean(s, 200)
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if l := strings.TrimSpace(lines[i]); l != "" {
			return hive.Clean(l, 300)
		}
	}
	return ""
}
