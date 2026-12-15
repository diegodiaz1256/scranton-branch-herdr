package office

// What the human can tune per engine: the model (a list to pick from, or
// any name), the effort, and for Claude Code when it asks for permission
// and which tools it may not use.

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"scranton-branch-herdr/internal/hive"
)

// ModelChoice is one row of a model list.
type ModelChoice struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

// models.json is the app's catalog (src/shared/modelCatalog.json) plus
// Claude's aliases.
//
//go:embed models.json
var modelsJSON []byte

var modelCatalog = sync.OnceValue(func() map[string][]ModelChoice {
	m := map[string][]ModelChoice{}
	_ = json.Unmarshal(modelsJSON, &m)
	return m
})

// Models lists the known models of an engine (any other name works too).
func Models(kind string) []ModelChoice { return modelCatalog()[kind] }

// TakesModel: sb can tell this engine its model (crush has it in its own
// config only).
func TakesModel(kind string) bool { return kind != "crush" }

// Efforts lists the effort levels of an engine (nil: it has none).
func Efforts(kind string) []string {
	switch kind {
	case "claude":
		return []string{"low", "medium", "high", "xhigh", "max"}
	case "codex":
		return []string{"low", "medium", "high", "xhigh"}
	}
	return nil
}

// Permission modes of an agent (claude). The sandbox and the guard stay on
// in all of them.
const (
	PermAuto  = "auto"        // Claude Code's auto mode: a classifier decides, and asks when in doubt (default)
	PermAsk   = "manual"      // asks before it edits or runs
	PermEdits = "acceptEdits" // edits files without asking
	PermNever = "never"       // asks nothing
)

var (
	engineOnce  sync.Mutex
	engineFound = map[string]bool{}
)

// EngineInstalled: the engine's program is on this machine (remembered: a
// PATH with Windows folders in it is slow to search).
func EngineInstalled(kind string) bool {
	engineOnce.Lock()
	defer engineOnce.Unlock()
	ok, seen := engineFound[kind]
	if !seen {
		_, err := exec.LookPath(binFor(kind))
		ok = err == nil
		engineFound[kind] = ok
	}
	return ok
}

// ForgetEngines makes the next EngineInstalled look again.
func ForgetEngines() {
	engineOnce.Lock()
	engineFound = map[string]bool{}
	engineOnce.Unlock()
}

// engineArgs are the flags for o's model and effort.
func engineArgs(o HireOpts) []string {
	var a []string
	if la := localModelArgs(o); la != nil { // localmodels.go
		a = append(a, la...)
	} else if o.Model != "" && TakesModel(o.Kind) {
		a = append(a, "--model", o.Model)
	}
	if o.Effort != "" {
		switch o.Kind {
		case "claude":
			a = append(a, "--effort", o.Effort)
		case "codex":
			a = append(a, "-c", "model_reasoning_effort="+o.Effort)
		}
	}
	return a
}

var toolRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_*-]{0,99}(\([^()]{1,200}\))?$`)

// ParseTools reads "WebFetch, Bash(git push:*)": Claude Code's permission
// rules, separated by commas (one inside parentheses is the rule's).
func ParseTools(s string) ([]string, error) {
	var out []string
	depth, from := 0, 0
	add := func(t string) error {
		if t = strings.TrimSpace(t); t == "" {
			return nil
		}
		if !toolRe.MatchString(t) {
			return fmt.Errorf("blocked tool %q: a tool name like WebFetch, or a rule like Bash(git push:*)", t)
		}
		out = append(out, t)
		return nil
	}
	for i, r := range s {
		switch {
		case r == '(':
			depth++
		case r == ')':
			depth--
		case r == ',' && depth == 0:
			if err := add(s[from:i]); err != nil {
				return nil, err
			}
			from = i + 1
		}
	}
	return out, add(s[from:])
}

// ParseFolders reads a comma separated list of folders an agent may also
// write in. Each must exist and pass the same check as a working folder.
func ParseFolders(h *hive.Hive, name, s string) ([]string, error) {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p == "" {
			continue
		}
		if !filepath.IsAbs(p) {
			return nil, fmt.Errorf("%s: write the whole path", p)
		}
		p = filepath.Clean(p)
		if !isFolder(p) {
			return nil, fmt.Errorf("%s is not a folder", p)
		}
		if err := CheckCwd(h, p, name); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return uniq(out), nil
}

// extraFolders are o.Folders that still are folders it may have (checked
// again on every start: one may have become a link into the hive).
func extraFolders(h *hive.Hive, o HireOpts) []string {
	var out []string
	for _, p := range o.Folders {
		if isFolder(p) && CheckCwd(h, p, o.Name) == nil {
			out = append(out, p)
		}
	}
	return out
}

// officeModel is the model hires of this engine inherit from the
// orchestrator: only when it runs the same engine.
func officeModel(h *hive.Hive, kind string) string {
	off := h.Office()
	if r, err := h.Role(off.Orchestrator); err == nil && orDefault(r.Kind, "claude") != orDefault(kind, "claude") {
		return ""
	}
	return off.Model
}
