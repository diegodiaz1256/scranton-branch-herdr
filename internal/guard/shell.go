package guard

import (
	"encoding/base64"
	"regexp"
	"strings"
	"unicode/utf16"
)

// sinks: paths a write may always reach (the null devices).
var sinks = setOf("/dev/null", "/dev/stdout", "/dev/stderr", "nul", "$null")

// shellTools: every CLI's shell tool (run_command: Antigravity's, its command in CommandLine).
var shellTools = setOf("Bash", "PowerShell", "bash", "shell", "run_shell_command", "exec_command", "local_shell", "run_command")

// moves: commands that move the shell somewhere else.
var moves = setOf("cd", "pushd", "chdir", "set-location", "sl", "push-location")

// writes: commands whose path arguments are written, moved or deleted.
var writes = setOf(
	"rm", "rmdir", "mv", "cp", "mkdir", "touch", "ln", "tee", "chmod", "chown", "install", "rsync", "truncate", "dd", "unlink", "shred",
	"del", "erase", "rd", "move", "copy", "ren", "rename", "xcopy", "robocopy", "md",
	"remove-item", "ri", "new-item", "ni", "set-content", "sc", "add-content", "ac", "out-file", "copy-item", "cpi", "move-item", "mi",
	"rename-item", "rni", "clear-content", "clc", "expand-archive", "compress-archive",
)

// prefixes: wrappers before the real command.
var prefixes = setOf("sudo", "command", "env", "time", "nohup", "exec", "builtin", "xargs", "&", ".", "call", "start")

// copies read their sources: only where they write counts.
var copies = setOf("cp", "copy", "copy-item", "cpi", "xcopy", "rsync", "install", "ln")

// notContent: commands in writes that change no file's content.
var notContent = setOf("mkdir", "md", "rmdir", "rd", "chmod", "chown")

// shells that run a command line given as an argument.
var shells = setOf("bash", "sh", "zsh", "dash", "ksh", "fish", "cmd", "powershell", "pwsh", "wsl")

// inlineFlags: interpreters and the flag that takes inline code.
var inlineFlags = map[string][]string{
	"python": {"-c"}, "python3": {"-c"}, "py": {"-c"}, "node": {"-e", "--eval", "-p", "--print"}, "deno": {"eval"}, "bun": {"-e", "--eval"},
	"perl": {"-e", "-E"}, "ruby": {"-e"}, "php": {"-r"},
}

type shellCmd struct {
	words []string
	depth int
}

// SplitCommands splits a command line into simple commands (on && || ; | &
// and newlines), keeping quoted text together.
func SplitCommands(cmd string) [][]string {
	out := [][]string{}
	for _, c := range splitShell(cmd) {
		out = append(out, c.words)
	}
	return out
}

// splitShell is SplitCommands with how deep in `( … )` / `$( … )` each command sits.
func splitShell(cmd string) []shellCmd {
	rs := []rune(cmd)
	var out []shellCmd
	var words []string
	var cur []rune
	var quote rune
	hasWord := false
	depth := 0
	endWord := func() {
		if hasWord {
			words = append(words, string(cur))
		}
		cur = cur[:0]
		hasWord = false
	}
	endCmd := func() {
		endWord()
		if len(words) > 0 {
			out = append(out, shellCmd{words: words, depth: depth})
		}
		words = nil
	}
	at := func(i int) rune {
		if i < 0 || i >= len(rs) {
			return 0
		}
		return rs[i]
	}
	for i := 0; i < len(rs); i++ {
		ch := rs[i]
		if quote != 0 {
			if ch == quote {
				quote = 0
			} else {
				cur = append(cur, ch)
			}
			continue
		}
		if ch == '"' || ch == '\'' {
			quote = ch
			hasWord = true
			continue
		}
		if ch == '\n' || ch == ';' {
			endCmd()
			continue
		}
		if ch == '&' || ch == '|' {
			// `2>&1` and `&>` are redirects, not separators.
			if ch == '&' && (at(i-1) == '>' || at(i+1) == '>') {
				cur = append(cur, ch)
				hasWord = true
				continue
			}
			endCmd()
			if at(i+1) == ch {
				i++
			}
			continue
		}
		if ch == '(' {
			endCmd()
			depth++
			continue
		}
		if ch == ')' {
			endCmd()
			if depth > 0 {
				depth--
			}
			continue
		}
		if ch == '{' || ch == '}' {
			endWord()
			continue
		}
		if isJSSpace(ch) {
			endWord()
			continue
		}
		cur = append(cur, ch)
		hasWord = true
	}
	endCmd()
	return out
}

var (
	assignRe  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)
	progExtRe = regexp.MustCompile(`\.(exe|cmd|bat|ps1)$`)
)

// programOf: the program a simple command runs, lower case, without folder or .exe.
func programOf(words []string) (name string, args []string, ok bool) {
	i := 0
	for i < len(words) && (assignRe.MatchString(words[i]) || prefixes[strings.ToLower(words[i])]) {
		i++
	}
	if i >= len(words) {
		return "", nil, false
	}
	parts := strings.Split(strings.ReplaceAll(words[i], `\`, "/"), "/")
	base := parts[len(parts)-1]
	return progExtRe.ReplaceAllString(strings.ToLower(base), ""), words[i+1:], true
}

var (
	redirectRe   = regexp.MustCompile(`^(?:\d|&)?>>?(` + reDot + `*)$`)
	redirectOpRe = regexp.MustCompile(`^(?:\d|&)?>`)
)

// redirectTargets: redirect targets in a simple command (`> f`, `>>f`, `2> f`, `&> f`).
func redirectTargets(words []string) []string {
	var out []string
	for i, w := range words {
		m := redirectRe.FindStringSubmatch(w)
		if m == nil {
			continue
		}
		t := m[1]
		if t == "" && i+1 < len(words) {
			t = words[i+1]
		}
		if t != "" && !strings.HasPrefix(t, "&") {
			out = append(out, t)
		}
	}
	return out
}

// pathArgs: arguments that look like paths (not flags, not redirect operators).
func pathArgs(args []string) []string {
	var out []string
	for _, a := range args {
		if a != "" && !strings.HasPrefix(a, "-") && !redirectOpRe.MatchString(a) {
			out = append(out, a)
		}
	}
	return out
}

// writtenPaths: the paths a write command changes.
func writtenPaths(name string, args []string) []string {
	if name == "dd" {
		var out []string
		for _, a := range args {
			if strings.HasPrefix(a, "of=") {
				out = append(out, a[3:])
			}
		}
		return out
	}
	paths := pathArgs(args)
	if name == "robocopy" {
		if len(paths) >= 2 {
			return paths[1:2]
		}
		return nil
	}
	if copies[name] {
		if len(paths) > 0 {
			return paths[len(paths)-1:]
		}
		return nil
	}
	return paths
}

var (
	cmdCRe      = regexp.MustCompile(`(?i)^/[ck]$`)
	psEncRe     = regexp.MustCompile(`(?i)^-(?:e|ec|encodedcommand)$`)
	psCmdRe     = regexp.MustCompile(`(?i)^-(?:c|command)$`)
	wslOptValRe = regexp.MustCompile(`^-(?:d|u|-distribution|-user|-cd)$`)
	shCRe       = regexp.MustCompile(`^-[a-z]*c$`)
)

func findIndex(args []string, f func(string) bool) int {
	for i, a := range args {
		if f(a) {
			return i
		}
	}
	return -1
}

// atob is the browser's forgiving base64 decode; ok false where atob throws.
func atob(s string) ([]byte, bool) {
	s = strings.Map(func(r rune) rune {
		switch r {
		case '\t', '\n', '\f', '\r', ' ':
			return -1
		}
		return r
	}, s)
	if len(s)%4 == 0 {
		if strings.HasSuffix(s, "==") {
			s = s[:len(s)-2]
		} else if strings.HasSuffix(s, "=") {
			s = s[:len(s)-1]
		}
	}
	if len(s)%4 == 1 {
		return nil, false
	}
	b, err := base64.RawStdEncoding.DecodeString(s)
	if err != nil {
		return nil, false
	}
	return b, true
}

// nestedCommand: the command line a shell is asked to run, or "" (none).
func nestedCommand(name string, args []string) string {
	if name == "cmd" {
		i := findIndex(args, cmdCRe.MatchString)
		if i >= 0 {
			return strings.Join(args[i+1:], " ")
		}
		return ""
	}
	if name == "powershell" || name == "pwsh" {
		enc := findIndex(args, psEncRe.MatchString)
		if enc >= 0 && enc+1 < len(args) && args[enc+1] != "" {
			// Base64 of UTF-16LE.
			bin, ok := atob(args[enc+1])
			if !ok {
				return ""
			}
			units := make([]uint16, 0, len(bin)/2)
			for k := 0; k+1 < len(bin); k += 2 {
				units = append(units, uint16(bin[k])|uint16(bin[k+1])<<8)
			}
			return string(utf16.Decode(units))
		}
		i := findIndex(args, psCmdRe.MatchString)
		if i >= 0 {
			return strings.Join(args[i+1:], " ")
		}
		return ""
	}
	if name == "wsl" {
		i := findIndex(args, func(a string) bool { return a == "-e" || a == "--exec" || a == "--" })
		if i >= 0 {
			return strings.Join(args[i+1:], " ")
		}
		// `wsl -d Ubuntu rm -rf /x`: skip wsl's own options and their values.
		j := 0
		for j < len(args) && strings.HasPrefix(args[j], "-") {
			if wslOptValRe.MatchString(args[j]) {
				j += 2
			} else {
				j++
			}
		}
		if j >= len(args) {
			return ""
		}
		return strings.Join(args[j:], " ")
	}
	i := findIndex(args, shCRe.MatchString)
	if i >= 0 && i+1 < len(args) {
		return args[i+1]
	}
	return ""
}

// inlineCode: inline code an interpreter is asked to run.
func inlineCode(name string, args []string) (string, bool) {
	flags, ok := inlineFlags[name]
	if !ok {
		return "", false
	}
	i := findIndex(args, func(a string) bool {
		for _, f := range flags {
			if a == f {
				return true
			}
		}
		return false
	})
	if i >= 0 && i+1 < len(args) {
		return args[i+1], true
	}
	return "", false
}

type heredoc struct{ program, body string }

func isHeredocSep(r rune) bool { return isJSSpace(r) || r == ';' || r == '&' || r == '|' || r == '(' }

func isProgRune(r rune) bool { return isWordRune(r) || r == '.' || r == '/' || r == '\\' || r == '-' }

// heredocs: heredoc bodies fed to a program on the command line
// (`python - <<'EOF' … EOF`). A hand-written match of the TS regex
//
//	/(?:^|[\s;&|(])([\w./\\-]+)[^\n]*?<<-?\s*(['"]?)(\w+)\2[^\n]*\n([\s\S]*?)\n\s*\3\s*(?=\n|$|\))/g
//
// (backreferences are not RE2), trying alternatives in the same order.
func heredocs(cmd string) []heredoc {
	rs := []rune(cmd)
	n := len(rs)
	var out []heredoc
	for p := 0; p <= n; {
		end, h, ok := heredocAt(rs, p)
		if ok {
			out = append(out, h)
			if end <= p {
				end = p + 1
			}
			p = end
			continue
		}
		p++
	}
	return out
}

func heredocAt(rs []rune, p int) (int, heredoc, bool) {
	n := len(rs)
	var starts []int
	if p == 0 {
		starts = append(starts, 0)
	}
	if p < n && isHeredocSep(rs[p]) {
		starts = append(starts, p+1)
	}
	for _, ws := range starts {
		we := ws
		for we < n && isProgRune(rs[we]) {
			we++
		}
		if we == ws {
			continue
		}
		// A shorter program word only moves where [^\n]*? starts: same result.
		for lt := we; lt+1 < n; lt++ {
			if rs[lt] == '\n' {
				break
			}
			if rs[lt] == '<' && rs[lt+1] == '<' {
				if end, body, ok := heredocAfter(rs, lt+2); ok {
					word := strings.Split(strings.ReplaceAll(string(rs[ws:we]), `\`, "/"), "/")
					prog := strings.TrimSuffix(strings.ToLower(word[len(word)-1]), ".exe")
					return end, heredoc{program: prog, body: body}, true
				}
			}
		}
	}
	return 0, heredoc{}, false
}

// heredocAfter matches `-?\s*(['"]?)(\w+)\2[^\n]*\n([\s\S]*?)\n\s*\3\s*(?=\n|$|\))`
// from pos: the match end and the body.
func heredocAfter(rs []rune, pos int) (int, string, bool) {
	n := len(rs)
	var dashes []int
	if pos < n && rs[pos] == '-' {
		dashes = append(dashes, pos+1)
	}
	dashes = append(dashes, pos)
	for _, d := range dashes {
		k := d
		for k < n && isJSSpace(rs[k]) {
			k++
		}
		// A shorter \s* leaves white space where the tag must start: no match.
		type qopt struct {
			q    rune
			qlen int
		}
		var qs []qopt
		if k < n && (rs[k] == '\'' || rs[k] == '"') {
			qs = append(qs, qopt{rs[k], 1})
		}
		qs = append(qs, qopt{0, 0})
		for _, qo := range qs {
			ts := k + qo.qlen
			wEnd := ts
			for wEnd < n && isWordRune(rs[wEnd]) {
				wEnd++
			}
			for te := wEnd; te > ts; te-- {
				cl := te
				if qo.qlen == 1 {
					if te < n && rs[te] == qo.q {
						cl = te + 1
					} else {
						continue
					}
				}
				nl := -1
				for j := cl; j < n; j++ {
					if rs[j] == '\n' {
						nl = j
						break
					}
				}
				if nl < 0 {
					continue
				}
				tag := rs[ts:te]
				b := nl + 1
				for be := b; be < n; be++ {
					if rs[be] != '\n' {
						continue
					}
					m := be + 1
					for m < n && isJSSpace(rs[m]) {
						m++
					}
					if m+len(tag) > n || string(rs[m:m+len(tag)]) != string(tag) {
						continue
					}
					after := m + len(tag)
					e2 := after
					for e2 < n && isJSSpace(rs[e2]) {
						e2++
					}
					if e2 == n || rs[e2] == ')' {
						return e2, string(rs[b:be]), true
					}
					for j := e2 - 1; j >= after; j-- {
						if rs[j] == '\n' {
							return j, string(rs[b:be]), true
						}
					}
				}
			}
		}
	}
	return 0, "", false
}

var (
	varRefRe      = regexp.MustCompile(`\$([A-Za-z_]\w*)`)
	varSetRe      = regexp.MustCompile(`(?s)^([A-Za-z_]\w*)=(.*)$`)
	absLikeRe     = regexp.MustCompile(`^(?:[A-Za-z]:[\\/]|[\\/]|~)`)
	inPlaceRe     = regexp.MustCompile(`^-[a-z]*i`)
	unknownVarRe  = regexp.MustCompile(`^\$|%[A-Za-z_]+%`)
	trailingSepRe = regexp.MustCompile(`[\\/]+$`)
)

// ShellWrittenPaths is the files a shell command line writes, as spelled
// (relative ones joined onto a `cd` before them): redirects, tee, copies and
// moves, touch, deletes, `sed -i`, and the same inside `bash -c` or a heredoc
// fed to a shell. Variables and sinks (/dev/null) are left out.
func ShellWrittenPaths(cmd string) []string { return shellWrittenPaths(cmd, 0) }

func shellWrittenPaths(cmd string, depth int) []string {
	if depth > 3 || cmd == "" {
		return []string{}
	}
	var out []string
	for _, h := range heredocs(cmd) {
		if shells[h.program] {
			out = append(out, shellWrittenPaths(h.body, depth+1)...)
		}
		cmd = strings.Replace(cmd, h.body, "", 1)
	}
	dir := ""
	// Variables the line itself sets, as written.
	vars := map[string]string{}
	expand := func(s string) string {
		return varRefRe.ReplaceAllStringFunc(s, func(m string) string {
			if v, ok := vars[m[1:]]; ok {
				return v
			}
			return m
		})
	}
	tidy := func(p string) string {
		var o []string
		for _, s := range strings.Split(p, "/") {
			if s == "." {
				continue
			}
			if s == ".." && len(o) > 0 && o[len(o)-1] != ".." && o[len(o)-1] != "" {
				o = o[:len(o)-1]
				continue
			}
			o = append(o, s)
		}
		return strings.Join(o, "/")
	}
	at := func(p string) string {
		raw := expand(unq(p))
		// A variable the line did not set: where it points is not known here.
		if strings.HasPrefix(raw, "$") {
			return ""
		}
		if dir == "" || absLikeRe.MatchString(raw) {
			return raw
		}
		return tidy(trailingSepRe.ReplaceAllString(dir, "") + "/" + raw)
	}
	mapAt := func(xs []string) []string {
		r := make([]string, len(xs))
		for i, x := range xs {
			r[i] = at(x)
		}
		return r
	}
	// A `cd` inside `( … )` moves only the rest of that subshell.
	var outer []string
	level := 0
	for _, c := range splitShell(cmd) {
		for ; level < c.depth; level++ {
			outer = append(outer, dir)
		}
		for ; level > c.depth; level-- {
			if len(outer) > 0 {
				dir = outer[len(outer)-1]
				outer = outer[:len(outer)-1]
			}
		}
		name, args, ok := programOf(c.words)
		// `H=../hive` on its own (or exported) sets it for the rest of the line.
		setFrom := c.words
		if ok {
			setFrom = nil
			if name == "export" {
				setFrom = args
			}
		}
		for _, w := range setFrom {
			if m := varSetRe.FindStringSubmatch(w); m != nil {
				vars[m[1]] = expand(unq(m[2]))
			}
		}
		if !ok {
			continue
		}
		if moves[name] {
			t := ""
			found := false
			for _, a := range args {
				if !strings.HasPrefix(a, "-") {
					t, found = a, true
					break
				}
			}
			// Into a folder that is not known: what is written there is not either.
			if found && t != "" {
				dir = at(t)
				if dir == "" {
					dir = "$"
				}
			} else {
				dir = "~"
			}
			continue
		}
		if shells[name] {
			if inner := nestedCommand(name, args); inner != "" {
				out = append(out, mapAt(shellWrittenPaths(inner, depth+1))...)
			}
		}
		if writes[name] && !notContent[name] {
			out = append(out, mapAt(writtenPaths(name, args))...)
		}
		// `sed -i 's/a/b/' f`, `perl -i -pe '…' f`: the script comes first.
		if name == "sed" || name == "perl" {
			inPlace := false
			for _, a := range args {
				if inPlaceRe.MatchString(a) || strings.HasPrefix(a, "--in-place") {
					inPlace = true
					break
				}
			}
			if inPlace {
				if pa := pathArgs(args); len(pa) > 1 {
					out = append(out, mapAt(pa[1:])...)
				}
			}
		}
		out = append(out, mapAt(redirectTargets(c.words))...)
	}
	set := &orderedSet{}
	for _, p := range out {
		set.add(p)
	}
	res := []string{}
	for _, p := range set.list {
		if p != "" && !strings.HasPrefix(p, "&") && !sinks[strings.ToLower(p)] && !unknownVarRe.MatchString(p) {
			res = append(res, p)
		}
	}
	return res
}

var absFileRe = regexp.MustCompile(`^(?:[A-Za-z]:[\\/]|[\\/])`)

// splitAny is JS s.split(/[\\/]/).
func splitAny(s string) []string {
	var out []string
	start := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '/' || s[i] == '\\' {
			out = append(out, s[start:i])
			start = i + 1
		}
	}
	return append(out, s[start:])
}

// CallWrittenFiles is every file one tool call writes, made absolute against
// the folder it ran in: a write tool's path (any CLI) and, for a shell, what
// its command line writes. `~` and unknown folders drop. At most 50.
func CallWrittenFiles(tool string, input map[string]any, cwd string) []string {
	if tool == "" || input == nil {
		return []string{}
	}
	paths := WrittenPathsOf(tool, input)
	if shellTools[tool] {
		paths = append(paths, ShellWrittenPaths(commandOf(input, true))...)
	}
	base := trailingSepRe.ReplaceAllString(jsTrim(cwd), "")
	abs := func(f string) string {
		if absFileRe.MatchString(f) {
			return f
		}
		if base == "" || strings.HasPrefix(f, "~") {
			return ""
		}
		posix := strings.HasPrefix(base, "/")
		var parts []string
		if posix {
			parts = strings.Split(base, "/")
		} else {
			parts = splitAny(base)
		}
		parts = append(parts, splitAny(f)...)
		unc := strings.HasPrefix(base, `\\`)
		var o []string
		for i, part := range parts {
			if part == "." || (part == "" && i > 0 && !(unc && i < 2)) {
				continue
			}
			if part == ".." {
				if len(o) > 1 {
					o = o[:len(o)-1]
				}
				continue
			}
			o = append(o, part)
		}
		if posix {
			return strings.Join(o, "/")
		}
		return strings.Join(o, `\`)
	}
	set := &orderedSet{}
	for _, p := range paths {
		if a := abs(p); a != "" {
			set.add(a)
		}
	}
	if len(set.list) > 50 {
		return set.list[:50]
	}
	if set.list == nil {
		return []string{}
	}
	return set.list
}
