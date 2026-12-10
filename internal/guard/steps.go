package guard

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Port of the file-writing part of src/shared/agentSteps.ts: which files a
// tool call writes, for any CLI.

var mcpToolRe = regexp.MustCompile(`^mcp__(` + reDot + `+?)__(` + reDot + `+)$`)

// ParseMcpTool splits `mcp__github-token--work__create_issue` into
// server and tool; ok is false when the name is not an MCP tool.
func ParseMcpTool(tool string) (server, name string, ok bool) {
	m := mcpToolRe.FindStringSubmatch(tool)
	if m == nil {
		return "", "", false
	}
	return m[1], m[2], true
}

// writeToolNames: tools that write a file, by name (lowercase, any CLI).
var writeToolNames = setOf(
	"write", "edit", "multiedit", "notebookedit", "create",
	"write_file", "edit_file", "create_file", "replace", "str_replace", "insert",
	"write_to_file", "replace_file_content", "multi_replace_file_content",
	"str_replace_editor", "str_replace_based_edit_tool",
	"apply_patch", "patch",
)

// pathKeys: where those tools put the path.
var pathKeys = []string{"file_path", "filePath", "path", "Path", "TargetFile", "targetFile", "target_file", "AbsolutePath", "absolutePath", "absolute_path", "notebook_path", "filename", "file"}

// patchFileRe: patch text (Codex apply_patch, OpenCode patch): the files it adds, changes or moves to.
var patchFileRe = regexp.MustCompile(`(?m)^\*\*\* (?:Add File|Update File|Move to): (` + reDot + `+?)` + reS + `*$`)

func setOf(xs ...string) map[string]bool {
	m := make(map[string]bool, len(xs))
	for _, x := range xs {
		m[x] = true
	}
	return m
}

// orderedSet keeps insertion order, like a JS Set.
type orderedSet struct {
	seen map[string]bool
	list []string
}

func (s *orderedSet) add(v string) {
	if s.seen == nil {
		s.seen = map[string]bool{}
	}
	if !s.seen[v] {
		s.seen[v] = true
		s.list = append(s.list, v)
	}
}

func sortedKeys(m map[string]any) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}

func patchPaths(value any, out *orderedSet, depth int) {
	if depth > 3 || value == nil {
		return
	}
	switch v := value.(type) {
	case string:
		if !strings.Contains(v, "*** ") {
			return
		}
		for _, m := range patchFileRe.FindAllStringSubmatch(v, -1) {
			out.add(jsTrim(m[1]))
		}
	case []any:
		for _, x := range v {
			patchPaths(x, out, depth+1)
		}
	case []string:
		for _, x := range v {
			patchPaths(x, out, depth+1)
		}
	case map[string]any:
		// Go maps have no insertion order: keys in sorted order.
		for _, k := range sortedKeys(v) {
			patchPaths(v[k], out, depth+1)
		}
	}
}

// WrittenPathsOf is the files one tool call writes (as the CLI gave them:
// absolute, or relative to its folder). Empty for reads, shell commands
// without a patch, and a connection's tools.
func WrittenPathsOf(tool string, input map[string]any) []string {
	if tool == "" || input == nil {
		return []string{}
	}
	if _, _, ok := ParseMcpTool(tool); ok {
		return []string{}
	}
	name := strings.ToLower(tool)
	out := &orderedSet{}
	patchPaths(input, out, 0)
	if writeToolNames[name] {
		// str_replace_editor's "view" only reads.
		if c, ok := input["command"].(string); !(ok && c == "view") {
			for _, k := range pathKeys {
				if s, ok := input[k].(string); ok && s != "" {
					out.add(jsTrim(s))
					break
				}
			}
		}
	}
	res := []string{}
	for _, p := range out.list {
		if len(p) > 0 && jsLen(p) < 1024 && !strings.Contains(p, "\n") {
			res = append(res, p)
		}
	}
	return res
}

// jsString is JS String(x) for values decoded from JSON (array join).
func jsString(x any) string {
	switch v := x.(type) {
	case nil:
		return ""
	case string:
		return v
	case bool:
		if v {
			return "true"
		}
		return "false"
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case int:
		return strconv.Itoa(v)
	case []any:
		parts := make([]string, len(v))
		for i, e := range v {
			parts[i] = jsString(e)
		}
		return strings.Join(parts, ",")
	case map[string]any:
		return "[object Object]"
	}
	return ""
}

// commandOf: `command` as a string or an argv joined with spaces, else `cmd`,
// else (withCommandLine) Antigravity's `CommandLine`.
func commandOf(inp map[string]any, withCommandLine bool) string {
	switch c := inp["command"].(type) {
	case string:
		return c
	case []any:
		parts := make([]string, len(c))
		for i, e := range c {
			parts[i] = jsString(e)
		}
		return strings.Join(parts, " ")
	case []string:
		return strings.Join(c, " ")
	}
	if s, ok := inp["cmd"].(string); ok {
		return s
	}
	if withCommandLine {
		if s, ok := inp["CommandLine"].(string); ok {
			return s
		}
	}
	return ""
}
