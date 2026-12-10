package guard

import (
	"bytes"
	"encoding/json"
	"os"
	"regexp"
	"strings"
)

// Port of officeOffline (src/shared/hookOffline.ts): what an agent's hook
// decides alone when the office (the app's hook server) does not answer,
// from the folders it was given at spawn (HIVE_GUARD).

// OfflinePolicy is HIVE_GUARD: the agent's folders, the office's controls,
// whether it is contained (absent: true) and whether an OS sandbox holds its shell.
type OfflinePolicy struct {
	Roots     []string `json:"roots"`
	Controls  []string `json:"controls"`
	Contained *bool    `json:"contained"`
	Sandboxed bool     `json:"sandboxed"`
}

var offlineWriteTools = setOf("write", "edit", "multiedit", "notebookedit", "create", "write_file", "edit_file", "create_file", "replace", "str_replace", "insert", "write_to_file", "replace_file_content", "multi_replace_file_content", "str_replace_editor", "str_replace_based_edit_tool", "apply_patch", "patch")

var offlineShellTools = setOf("bash", "powershell", "shell", "run_shell_command", "exec_command", "local_shell", "run_command", "run_terminal_cmd", "execute_command")

var offlinePathKeys = []string{"file_path", "filePath", "path", "Path", "TargetFile", "targetFile", "target_file", "AbsolutePath", "absolutePath", "absolute_path", "notebook_path", "filename", "file"}

var offlinePatchRe = regexp.MustCompile(`(?m)^\*\*\* (?:Add File|Update File|Move to): (` + reDot + `+?)` + reS + `*$`)

// officeNorm is NormPath without the quote stripping (hookOffline.ts officeNorm).
func officeNorm(p string) string {
	s := strings.ReplaceAll(jsTrim(p), `\`, "/")
	if loc := wslShareRe.FindStringIndex(s); loc != nil {
		s = s[loc[1]:]
	}
	if s == "" {
		s = "/"
	}
	if len(s) >= 2 && isASCIILetter(s[0]) && s[1] == ':' && (len(s) == 2 || s[2] == '/') {
		n := 2
		if len(s) > 2 {
			n = 3
		}
		s = "/" + strings.ToLower(s[:1]) + "/" + s[n:]
	}
	for _, pre := range []string{"/mnt/", "/cygdrive/"} {
		if strings.HasPrefix(s, pre) && len(s) > len(pre) && isASCIILetter(s[len(pre)]) {
			i := len(pre) + 1
			if i == len(s) || s[i] == '/' {
				s = "/" + strings.ToLower(s[len(pre):i]) + s[i:]
				break
			}
		}
	}
	drive := isDriveNorm(s)
	var out []string
	for _, x := range strings.Split(s, "/") {
		if x == "" || x == "." {
			continue
		}
		if x == ".." {
			if len(out) > 0 {
				out = out[:len(out)-1]
			}
		} else {
			out = append(out, x)
		}
	}
	j := "/" + strings.Join(out, "/")
	if drive {
		return strings.ToLower(j)
	}
	return j
}

func officeWithin(p, root string) bool {
	a, b := officeNorm(p), officeNorm(root)
	if !strings.Contains(b, "*") {
		return b == "/" || a == b || strings.HasPrefix(a, b+"/")
	}
	xs, ys := strings.Split(a, "/"), strings.Split(b, "/")
	if len(xs) < len(ys) {
		return false
	}
	for i, y := range ys {
		if y == "*" {
			if xs[i] == "" {
				return false
			}
		} else if y != xs[i] {
			return false
		}
	}
	return true
}

const offlineWait = "The office (the app) did not answer, so this call could not be checked. Wait a few seconds and try again; if it keeps happening, tell the human the office is not responding."

// Offline is why a tool call the office did not answer is refused, or "" to
// let it go. Only for a hive agent (agentID non-empty); strict (a custodian,
// HIVE_GUARD_STRICT=1) waits for the office on every call. cwd empty: the
// process's working folder. home: where `~` points (HOME or USERPROFILE).
func Offline(tool string, input map[string]any, cwd string, g OfflinePolicy, agentID string, strict bool, home string) string {
	if agentID == "" {
		return ""
	}
	if strict {
		return "Refused: the office could not be asked about this call, and this agent may not act without its answer. Try again in a moment."
	}
	name := strings.ToLower(tool)
	inp := input
	if inp == nil {
		inp = map[string]any{}
	}
	if offlineShellTools[name] {
		if g.Sandboxed {
			return ""
		}
		return "Refused for now: your shell has no OS sandbox here. " + offlineWait
	}
	var paths []string
	if offlineWriteTools[name] {
		for _, k := range offlinePathKeys {
			if v, ok := inp[k].(string); ok && v != "" {
				paths = append(paths, v)
				break
			}
		}
	}
	// JSON.stringify(inp).replace(/\\n/g, '\n'): patch text anywhere in the input.
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(inp); err == nil {
		text := strings.ReplaceAll(strings.TrimSuffix(buf.String(), "\n"), `\n`, "\n")
		for _, m := range offlinePatchRe.FindAllStringSubmatch(text, -1) {
			paths = append(paths, m[1])
		}
	}
	if len(paths) == 0 {
		return ""
	}
	base := cwd
	if base == "" {
		base, _ = os.Getwd()
	}
	for _, p := range paths {
		raw := jsTrim(p)
		var abs string
		switch {
		case isTilde(raw):
			abs = home + raw[1:]
		case absFileRe.MatchString(raw):
			abs = raw
		default:
			abs = base + "/" + raw
		}
		for _, c := range g.Controls {
			if officeWithin(abs, c) {
				return "Refused: " + raw + " is one of the office's control files (agent settings, hooks, the hive's bin/). Agents never change them. If something there needs changing, tell the human what and why."
			}
		}
		if g.Contained == nil || *g.Contained {
			in := false
			for _, r := range g.Roots {
				if officeWithin(abs, r) {
					in = true
					break
				}
			}
			if !in {
				return "Refused for now: " + raw + " is outside your folders. " + offlineWait
			}
		}
	}
	return ""
}
