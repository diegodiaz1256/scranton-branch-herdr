package guard

import (
	"regexp"
	"sort"
	"strings"
)

// Policy is what an agent may do with its tools beyond what its CLI allows
// (toolGuard.ts GuardPolicy).
type Policy struct {
	// Roots: folders the agent may write in (absolute; any spelling: C:\, /c/, /mnt/c/).
	Roots []string `json:"roots"`
	// Cwd: the agent's working folder: relative paths resolve against it.
	Cwd string `json:"cwd"`
	// Git false: no git at all (the Git capability is off).
	Git bool `json:"git"`
	// Contained false: the agent may write anywhere (the human let it out).
	Contained bool `json:"contained"`
	// Home: where `~` points for this agent. Empty: the caller's home.
	Home string `json:"home,omitempty"`
	// Deny: folders the agent may neither read nor write.
	Deny []string `json:"deny,omitempty"`
	// DenyOwners: who holds each Deny folder (keyed as spelled in Deny).
	DenyOwners map[string][]string `json:"denyOwners,omitempty"`
	// Distro: the WSL distro the agent runs in (a WSL floor), else empty.
	Distro string `json:"distro,omitempty"`
	// Vars: the agent's own values for TMPDIR, TEMP, TMP, CLAUDE_CODE_TMPDIR.
	Vars map[string]string `json:"vars,omitempty"`
	// FenceHint: said instead of the usual "you work in…" when a write is refused.
	FenceHint string `json:"fenceHint,omitempty"`
	// Controls: the office's own control files; `*` stands for one folder name.
	Controls []string `json:"controls,omitempty"`
}

// Verdict is a refusal.
type Verdict struct {
	Deny   bool   `json:"deny"`
	Reason string `json:"reason"`
}

var gitOffReason = "Refused: git is switched off for you (Capabilities). Leave git to an agent that has it, or tell the human."

func deny(reason string) *Verdict { return &Verdict{Deny: true, Reason: reason} }

var (
	leadVarRe   = regexp.MustCompile(`(?i)^(?:\$\{(\w+)\}|\$env:(\w+)|\$(\w+)|%(\w+)%)`)
	pctVarRe    = regexp.MustCompile(`%[A-Za-z_]+%`)
	unknownLead = regexp.MustCompile(`%[A-Za-z_]+%|^\$`)
	restVarRe   = regexp.MustCompile(`%[A-Za-z_]+%|\$`)
)

// Check is guardToolCall: why a call is refused, or nil. `home` resolves `~`
// (the policy's own home wins). `cwd` is where the agent's shell is now, as
// its hook reports it: relative paths resolve against it.
func Check(tool string, input map[string]any, p Policy, home string, cwd string) *Verdict {
	if tool == "" {
		return nil
	}
	if p.Home != "" {
		home = p.Home
	}
	start := p.Cwd
	if c := jsTrim(cwd); c != "" && isAbsolute(c) {
		start = c
	}
	inp := input
	if inp == nil {
		inp = map[string]any{}
	}
	g := &checker{p: p, home: home}
	for _, c := range p.Controls {
		if c != "" {
			g.controls = append(g.controls, c)
		}
	}

	// A denied folder (another agent's confidential vault): reading counts too.
	if len(p.Deny) > 0 {
		if hit := deniedHit(tool, inp, p, home); hit != nil {
			// The word as typed when it is a full path, else the folder it reached.
			namedPath := hit.dir
			if isAbsolute(jsTrim(hit.path)) {
				namedPath = hit.path
			}
			named := g.shown(namedPath)
			var owners []string
			for _, o := range p.DenyOwners[hit.dir] {
				if o != "" {
					owners = append(owners, o)
				}
			}
			if len(owners) > 0 {
				who := "its custodian"
				if len(owners) == 1 {
					who = owners[0]
				}
				return deny("Refused: " + named + " is confidential material only its custodian (" + strings.Join(owners, ", ") + ") and the human may open. Ask " + who + " through the hive (your outbox) for what you need.")
			}
			return deny("Refused: " + named + " is reserved for the office's confidential vaults; it is not for agents. Leave it alone; if the job needs something in it, tell the human.")
		}
	}

	// Files a tool writes, in every CLI's spelling.
	for _, w := range WrittenPathsOf(tool, inp) {
		if v := g.writeRefusal(w, start); v != nil {
			return v
		}
	}
	if !shellTools[tool] {
		return nil
	}
	cmd := commandOf(inp, true)
	if cmd == "" {
		return nil
	}
	return g.checkShell(cmd, 0, start)
}

type checker struct {
	p        Policy
	home     string
	controls []string
}

// varValue: the agent's value of an environment variable the guard knows.
func (g *checker) varValue(name string) (string, bool) {
	n := strings.ToUpper(name)
	if n == "HOME" || n == "USERPROFILE" {
		if g.home != "" {
			return g.home, true
		}
		return "~", true
	}
	keys := make([]string, 0, len(g.p.Vars))
	for k := range g.p.Vars {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if strings.ToUpper(k) == n {
			if v := g.p.Vars[k]; v != "" {
				return v, true
			}
			return "", false
		}
	}
	return "", false
}

// expand: a leading $VAR, ${VAR}, $env:VAR or %VAR% the guard knows spelled
// out; false when it starts with one it does not know.
func (g *checker) expand(raw string) (string, bool) {
	m := leadVarRe.FindStringSubmatch(raw)
	if m == nil {
		if unknownLead.MatchString(raw) {
			return "", false
		}
		return raw, true
	}
	name := m[1] + m[2] + m[3] + m[4]
	v, ok := g.varValue(name)
	rest := raw[len(m[0]):]
	if !ok || restVarRe.MatchString(rest) {
		return "", false
	}
	return v + rest, true
}

func (g *checker) resolve(p, base string) (string, bool) {
	raw, ok := g.expand(unq(p))
	if !ok {
		return "", false
	}
	return ResolveFor(raw, base, g.home), true
}

// builtPath: where a path built in code from `start` + `piece` lands.
func (g *checker) builtPath(s *codeStart, piece string) (string, bool) {
	var from string
	var ok bool
	switch {
	case s.home:
		from, ok = g.home, g.home != ""
	case s.tmp:
		from, ok = g.varValue("TMPDIR")
		if !ok {
			from, ok = g.varValue("TEMP")
		}
	default:
		from, ok = g.varValue(s.env)
	}
	if !ok || from == "" {
		return "", false
	}
	// Spelled with the base's separators, so a refusal reads as one path.
	tail := piece
	if strings.Contains(from, `\`) && !strings.Contains(from, "/") {
		tail = strings.ReplaceAll(piece, "/", `\`)
	}
	return trailingSepRe.ReplaceAllString(from, "") + tail, true
}

func (g *checker) outside(p, base string) bool {
	raw := unq(p)
	if raw == "" || sinks[strings.ToLower(raw)] {
		return false
	}
	abs, ok := g.resolve(raw, base)
	if !ok {
		return false
	}
	for _, r := range g.p.Roots {
		if Within(abs, r) {
			return false
		}
	}
	return true
}

func (g *checker) isControl(p, base string) bool {
	raw := unq(p)
	if raw == "" || len(g.controls) == 0 {
		return false
	}
	abs, ok := g.resolve(raw, base)
	if !ok {
		return false
	}
	for _, c := range g.controls {
		if WithinPattern(abs, c) {
			return true
		}
	}
	return false
}

func (g *checker) shown(p string) string { return PathForAgent(p, g.p.Distro) }

func (g *checker) fenceTail() string {
	if g.p.FenceHint != "" {
		return g.p.FenceHint
	}
	return "You work in " + g.shown(g.p.Cwd) + " (and your hive folder); if the job needs another place, say so to the orchestrator or the human."
}

func (g *checker) fenceReason(p string) string {
	return "Refused: " + g.shown(p) + " is outside your folders. " + g.fenceTail()
}

// builtReason: a path code builds at run time: the guard saw only a piece of it.
func (g *checker) builtReason(piece string) string {
	return `Refused: this code writes to a path outside your folders (one it builds at run time with "` + g.shown(piece) + `"; the guard cannot tell the whole path). ` + g.fenceTail()
}

func (g *checker) writeRefusal(p, base string) *Verdict {
	if g.isControl(p, base) {
		return deny(ControlReason(g.shown(p)))
	}
	if g.p.Contained && g.outside(p, base) {
		return deny(g.fenceReason(p))
	}
	return nil
}

// checkCode: inline code run by `program`, from `base`: git when git is off,
// or a write to a path outside.
func (g *checker) checkCode(code, base, program string) *Verdict {
	runs := codeRuns.MatchString(code) || (backtickRuns[program] && strings.Contains(code, "`"))
	if !g.p.Git && runs && codeGit.MatchString(code) {
		return deny(gitOffReason)
	}
	if !(g.p.Contained || len(g.controls) > 0) || !codeWrites.MatchString(code) {
		return nil
	}
	for _, cp := range codePaths(code) {
		// Built from a start the guard knows (TMPDIR, the home…): the whole path.
		if cp.start != nil {
			if whole, ok := g.builtPath(cp.start, cp.path); ok {
				if v := g.writeRefusal(whole, base); v != nil {
					return v
				}
				continue
			}
		}
		if g.isControl(cp.path, base) {
			return deny(ControlReason(g.shown(cp.path)))
		}
		if g.p.Contained && !cp.route() && g.outside(cp.path, base) {
			if cp.built {
				return deny(g.builtReason(cp.path))
			}
			return deny(g.fenceReason(cp.path))
		}
	}
	return nil
}

// checkShell: a command line run from `base`, and whatever it hands to
// another shell or interpreter. A cd/pushd moves the commands after it,
// except out of a subshell.
func (g *checker) checkShell(line string, depth int, base string) *Verdict {
	if depth > 3 {
		return nil
	}
	for _, h := range heredocs(line) {
		var v *Verdict
		if shells[h.program] {
			v = g.checkShell(h.body, depth+1, base)
		} else if _, ok := inlineFlags[h.program]; ok {
			v = g.checkCode(h.body, base, h.program)
		}
		if v != nil {
			return v
		}
		// Its lines are code or input, not commands of this shell.
		line = strings.Replace(line, h.body, "", 1)
	}
	here := base
	level := 0
	var outer, pushed []string
	for _, c := range splitShell(line) {
		for ; level < c.depth; level++ {
			outer = append(outer, here)
		}
		for ; level > c.depth; level-- {
			if len(outer) > 0 {
				here = outer[len(outer)-1]
				outer = outer[:len(outer)-1]
			}
		}
		name, args, ok := programOf(c.words)
		if !ok {
			continue
		}
		if !g.p.Git && name == "git" {
			return deny(gitOffReason)
		}
		if shells[name] {
			if inner := nestedCommand(name, args); inner != "" {
				if v := g.checkShell(inner, depth+1, here); v != nil {
					return v
				}
			}
		}
		if code, ok := inlineCode(name, args); ok {
			if v := g.checkCode(code, here, name); v != nil {
				return v
			}
		}
		if !g.p.Contained && len(g.controls) == 0 {
			continue
		}
		if moves[name] {
			// cmd's `cd /d D:\x`: /d is a switch, not a folder.
			margs := args
			if len(args) > 0 && strings.ToLower(args[0]) == "/d" {
				margs = args[1:]
			}
			target, has := "", false
			for _, a := range margs {
				if !strings.HasPrefix(a, "-") {
					target, has = a, true
					break
				}
			}
			if g.p.Contained && has && target != "" && target != "-" && g.outside(target, here) {
				return deny(g.fenceReason(target))
			}
			to, toOK := "", false
			switch {
			case !has:
				to, toOK = g.home, g.home != ""
			case target == "-":
			default:
				to, toOK = g.resolve(target, here)
			}
			if name == "pushd" || name == "push-location" {
				pushed = append(pushed, here)
			}
			if toOK && to != "" {
				here = to
			}
		} else if name == "popd" || name == "pop-location" {
			if len(pushed) > 0 {
				here = pushed[len(pushed)-1]
				pushed = pushed[:len(pushed)-1]
			}
		}
		if name == "git" {
			c := findIndex(args, func(a string) bool { return a == "-C" })
			if g.p.Contained && c >= 0 && c+1 < len(args) && args[c+1] != "" && g.outside(args[c+1], here) {
				return deny(g.fenceReason(args[c+1]))
			}
		}
		if writes[name] {
			// A move or a link changes its source too (`mv hive/bin x`).
			var changed []string
			if name == "mv" || name == "move" || name == "move-item" || name == "mi" || name == "ln" {
				changed = pathArgs(args)
			} else {
				changed = writtenPaths(name, args)
			}
			for _, a := range writtenPaths(name, args) {
				if v := g.writeRefusal(a, here); v != nil {
					return v
				}
			}
			for _, a := range changed {
				if g.isControl(a, here) {
					return deny(ControlReason(g.shown(a)))
				}
			}
		}
		for _, t := range redirectTargets(c.words) {
			if v := g.writeRefusal(t, here); v != nil {
				return v
			}
		}
	}
	return nil
}

// pathInputKeys: keys that name a file or folder a tool reads or writes, across CLIs.
var pathInputKeys = []string{"file_path", "filePath", "path", "notebook_path", "absolute_path", "dir_path", "directory", "target_file", "target_directory", "cwd", "pattern", "glob"}

// DeniedPath is the first path in a denied folder that this call names, or "".
func DeniedPath(tool string, input map[string]any, p Policy, home string) string {
	if h := deniedHit(tool, input, p, home); h != nil {
		return h.path
	}
	return ""
}

type denyHit struct{ path, dir string }

var denySplitRe = regexp.MustCompile(`[=,;]`)

func byNormLenDesc(xs []string) []string {
	out := append([]string(nil), xs...)
	sort.SliceStable(out, func(i, j int) bool { return jsLen(NormPath(out[i])) > jsLen(NormPath(out[j])) })
	return out
}

func deniedHit(tool string, input map[string]any, p Policy, home string) *denyHit {
	var dirs []string
	for _, d := range p.Deny {
		if d != "" {
			dirs = append(dirs, d)
		}
	}
	if len(dirs) == 0 {
		return nil
	}
	if input == nil {
		input = map[string]any{}
	}
	h := home
	if h == "" {
		h = p.Home
	}
	folderOf := func(x string) string {
		raw := unq(x)
		if raw == "" || unknownLead.MatchString(raw) {
			return ""
		}
		abs := ResolveFor(raw, p.Cwd, h)
		// The innermost folder: a vault inside the vaults' folder names its own custodian.
		var in []string
		for _, d := range dirs {
			if Within(abs, d) {
				in = append(in, d)
			}
		}
		if len(in) == 0 {
			return ""
		}
		return byNormLenDesc(in)[0]
	}
	hits := func(x string) *denyHit {
		if d := folderOf(x); d != "" {
			return &denyHit{path: x, dir: d}
		}
		return nil
	}
	var named []string
	addStrings := func(v any) {
		switch t := v.(type) {
		case string:
			named = append(named, t)
		case []any:
			for _, x := range t {
				if s, ok := x.(string); ok {
					named = append(named, s)
				}
			}
		case []string:
			named = append(named, t...)
		}
	}
	for _, k := range pathInputKeys {
		addStrings(input[k])
	}
	switch t := input["paths"].(type) {
	case []any, []string:
		addStrings(t)
	}
	named = append(named, WrittenPathsOf(tool, input)...)
	for _, x := range named {
		if hit := hits(x); hit != nil {
			return hit
		}
	}
	cmd := commandOf(input, false)
	if cmd == "" {
		return nil
	}
	for _, words := range SplitCommands(cmd) {
		for _, w := range words {
			for _, part := range denySplitRe.Split(w, -1) {
				if hit := hits(part); hit != nil {
					return hit
				}
			}
		}
	}
	// The folder spelled inside the text (quotes, globs, another shell's syntax).
	flat := strings.ToLower(strings.ReplaceAll(cmd, `\`, "/"))
	for _, d := range byNormLenDesc(dirs) {
		n := strings.ToLower(NormPath(d))
		parts := strings.Split(n, "/")
		if len(parts) > 2 {
			parts = parts[len(parts)-2:]
		}
		tail := strings.Join(parts, "/")
		if strings.Contains(flat, n) || (strings.Contains(tail, "/") && strings.Contains(flat, tail)) {
			return &denyHit{path: d, dir: d}
		}
	}
	return nil
}
