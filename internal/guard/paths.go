// Package guard is a port of the office's tool-call guard (src/shared/toolGuard.ts,
// the file-writing part of src/shared/agentSteps.ts and the offline rules of
// src/shared/hookOffline.ts): what an agent may do with its tools beyond what
// its CLI itself allows, checked at PreToolUse.
//
// JavaScript regular expressions do things RE2 cannot (lookbehind,
// backreferences); those parts are written out by hand so that the behaviour,
// not the regex, is what is ported. JS `\s`, `.` and trim() differ from Go's,
// so the JS sets are spelled out below.
package guard

import (
	"regexp"
	"strings"
	"unicode/utf16"
)

// jsWS is the body of a character class matching what JS `\s` matches.
const jsWS = `\t\n\v\f\r \x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}`

// reS is JS `\s` as a Go class; reDot is JS `.` (no line terminators).
const (
	reS   = `[` + jsWS + `]`
	reDot = `[^\n\r\x{2028}\x{2029}]`
)

// isJSSpace reports what JS `\s` (and String.prototype.trim) treats as white space.
func isJSSpace(r rune) bool {
	switch r {
	case '\t', '\n', '\v', '\f', '\r', ' ', 0xa0, 0x1680, 0x2028, 0x2029, 0x202f, 0x205f, 0x3000, 0xfeff:
		return true
	}
	return r >= 0x2000 && r <= 0x200a
}

// isWordByte is JS `\w` (ASCII only, as JS without the u flag).
func isWordRune(r rune) bool {
	return r == '_' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
}

func jsTrim(s string) string { return strings.TrimFunc(s, isJSSpace) }

func trimRightWS(s string) string { return strings.TrimRightFunc(s, isJSSpace) }

func isQuote(b byte) bool { return b == '"' || b == '\'' }

// stripQuotes is JS `.replace(/^["']|["']$/g, ”)`: one leading and one
// trailing quote, whichever kind.
func stripQuotes(s string) string {
	if s != "" && isQuote(s[0]) {
		s = s[1:]
	}
	if s != "" && isQuote(s[len(s)-1]) {
		s = s[:len(s)-1]
	}
	return s
}

// unq is the TS `p.trim().replace(/^["']|["']$/g, ”)`.
func unq(s string) string { return stripQuotes(jsTrim(s)) }

// jsLen is a string's length as JS counts it (UTF-16 units).
func jsLen(s string) int { return len(utf16.Encode([]rune(s))) }

func isASCIILetter(b byte) bool { return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') }

// AgentControlFiles: inside an agent's hive folder, what configures its CLI
// and hooks (Claude's settings.json and mcp.json, Codex's config.toml, the
// Gemini bridge, pi's extension, OpenCode's plugin). Relative, `/`-separated.
var AgentControlFiles = []string{
	"settings.json", "mcp.json", ".codex/config.toml", ".gemini-hive",
	".pi-agent/extensions", ".pi-agent/extensions.json",
	".opencode/plugin", ".opencode/plugins", ".opencode/opencode.json",
}

var wslShareRe = regexp.MustCompile(`(?i)^//(?:wsl\.localhost|wsl\$)/[^/]+`)

// isDriveNorm: `/^\/[a-z](\/|$)/`.
func isDriveNorm(s string) bool {
	return len(s) >= 2 && s[0] == '/' && s[1] >= 'a' && s[1] <= 'z' && (len(s) == 2 || s[2] == '/')
}

// NormPath is the comparable form of a path: forward slashes, drive letters
// as `/c/…`, WSL `/mnt/c/` and Cygwin `/cygdrive/c/` folded in, lower case
// for drive paths, no trailing slash; a WSL share (`\\wsl.localhost\<distro>\x`)
// is `/x`.
func NormPath(p string) string {
	s := strings.ReplaceAll(unq(p), `\`, "/")
	if loc := wslShareRe.FindStringIndex(s); loc != nil {
		s = s[loc[1]:]
	}
	if s == "" {
		s = "/"
	}
	// /^([a-zA-Z]):(\/|$)/
	if len(s) >= 2 && isASCIILetter(s[0]) && s[1] == ':' && (len(s) == 2 || s[2] == '/') {
		n := 2
		if len(s) > 2 {
			n = 3
		}
		s = "/" + strings.ToLower(s[:1]) + "/" + s[n:]
	}
	// /^\/(?:mnt|cygdrive)\/([a-zA-Z])(\/|$)/
	for _, pre := range []string{"/mnt/", "/cygdrive/"} {
		if strings.HasPrefix(s, pre) && len(s) > len(pre) && isASCIILetter(s[len(pre)]) {
			i := len(pre) + 1
			if i == len(s) || s[i] == '/' {
				s = "/" + strings.ToLower(s[len(pre):i]) + s[i:]
				break
			}
		}
	}
	isDrive := isDriveNorm(s)
	var out []string
	for _, part := range strings.Split(s, "/") {
		if part == "" || part == "." {
			continue
		}
		if part == ".." {
			if len(out) > 0 {
				out = out[:len(out)-1]
			}
			continue
		}
		out = append(out, part)
	}
	lead := "/"
	if strings.HasPrefix(s, "//") {
		lead = "//"
	}
	joined := lead + strings.Join(out, "/")
	if isDrive {
		return strings.ToLower(joined)
	}
	return joined
}

var (
	uncAgentRe   = regexp.MustCompile(`(?i)^[\\/]{2}(?:wsl\.localhost|wsl\$)[\\/]([^\\/]+)([\\/]` + reDot + `*)?$`)
	driveAgentRe = regexp.MustCompile(`^([A-Za-z]):[\\/]?(` + reDot + `*)$`)
	slashesRe    = regexp.MustCompile(`/+`)
)

// PathForAgent is a path as an agent in `distro` names it: that distro's
// share path as its Linux path, a drive path as /mnt/<drive>/…, anything else
// as given. No distro: as given.
func PathForAgent(p, distro string) string {
	if distro == "" {
		return p
	}
	t := jsTrim(p)
	if m := uncAgentRe.FindStringSubmatchIndex(t); m != nil {
		if strings.ToLower(t[m[2]:m[3]]) != strings.ToLower(distro) {
			return t
		}
		rest := "/"
		if m[4] >= 0 {
			rest = t[m[4]:m[5]]
		}
		rest = slashesRe.ReplaceAllString(strings.ReplaceAll(rest, `\`, "/"), "/")
		// .replace(/(.)\/$/, '$1')
		if r := []rune(rest); len(r) >= 2 && r[len(r)-1] == '/' && !isLineTerm(r[len(r)-2]) {
			rest = string(r[:len(r)-1])
		}
		return rest
	}
	if m := driveAgentRe.FindStringSubmatch(t); m != nil {
		rest := strings.TrimRight(strings.ReplaceAll(m[2], `\`, "/"), "/")
		out := "/mnt/" + strings.ToLower(m[1])
		if rest != "" {
			out += "/" + rest
		}
		return out
	}
	return t
}

func isLineTerm(r rune) bool { return r == '\n' || r == '\r' || r == 0x2028 || r == 0x2029 }

// isAbsolute: /x, C:\x, C:/x, ~/x, \\server\x.
func isAbsolute(p string) bool {
	if len(p) >= 3 && isASCIILetter(p[0]) && p[1] == ':' && (p[2] == '\\' || p[2] == '/') {
		return true
	}
	if p != "" && (p[0] == '\\' || p[0] == '/') {
		return true
	}
	return isTilde(p)
}

// isTilde: /^~(?:[\\/]|$)/.
func isTilde(p string) bool {
	return p != "" && p[0] == '~' && (len(p) == 1 || p[1] == '/' || p[1] == '\\')
}

// ResolveFor is `p` as an absolute comparable path (relative ones against
// `cwd`; `~` against `home`).
func ResolveFor(p, cwd, home string) string {
	raw := unq(p)
	if isTilde(raw) {
		return NormPath(home + raw[1:])
	}
	if isAbsolute(raw) {
		return NormPath(raw)
	}
	return NormPath(cwd + "/" + raw)
}

// Within is true when `p` is `root` or inside it.
func Within(p, root string) bool {
	a := NormPath(p)
	b := NormPath(root)
	if b == "/" {
		return true
	}
	x, y := a, b
	if isDriveNorm(b) {
		x, y = strings.ToLower(a), strings.ToLower(b)
	}
	if x == y {
		return true
	}
	if strings.HasSuffix(y, "/") {
		return strings.HasPrefix(x, y)
	}
	return strings.HasPrefix(x, y+"/")
}

// WithinPattern is true when `p` is `pattern` or inside it; `*` matches one
// whole folder name.
func WithinPattern(p, pattern string) bool {
	if !strings.Contains(pattern, "*") {
		return Within(p, pattern)
	}
	a := NormPath(p)
	b := NormPath(pattern)
	if isDriveNorm(b) {
		a, b = strings.ToLower(a), strings.ToLower(b)
	}
	xs := strings.Split(a, "/")
	ys := strings.Split(b, "/")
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

// ControlReason is why the office's controls are refused, in the agent's terms.
func ControlReason(p string) string {
	return "Refused: " + p + " is one of the office's control files (agent settings, hooks, the hive's bin/, the project's Claude settings). Agents never change them. If something there needs changing, tell the human what and why."
}
