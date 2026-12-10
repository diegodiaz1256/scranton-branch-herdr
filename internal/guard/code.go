package guard

import (
	"regexp"
	"strings"
)

const reQ = `['"]`
const reVar = `([A-Za-z_][A-Za-z0-9_]*)`

// codeWrites: calls that change files, across python/node/perl/ruby/php.
var codeWrites = regexp.MustCompile(strings.Join([]string{
	// The file argument may hold calls of its own: up to two levels of
	// parentheses before the mode.
	`open` + reS + `*\((?:[^()]|\((?:[^()]|\([^()]*\))*\))*?,` + reS + `*(?:mode` + reS + `*=` + reS + `*)?['"][^'"]*[wax+]`,
	`\.(?:write_text|write_bytes|unlink|rmdir|mkdir|touch|rename|replace|symlink_to)` + reS + `*\(`,
	`\bos\.(?:remove|unlink|rename|replace|makedirs|mkdir|rmdir|removedirs|chmod|symlink|link)\b`,
	`\bshutil\.`,
	`\b(?:writeFileSync|appendFileSync|unlinkSync|renameSync|mkdirSync|copyFileSync|cpSync|rmSync|rmdirSync|truncateSync|writeFile|appendFile|unlink|rename|mkdir|copyFile|cp|rm|rmdir|symlink|truncate|createWriteStream|writeTextFile|remove)` + reS + `*\(`,
	`\bFile\.(?:write|delete|rename|open)\b`,
	`\bFileUtils\.`,
	`\bfile_put_contents\b`,
	`\b(?:unlink|rmtree)\b`,
	`\bopen` + reS + `*\(?` + reS + `*\w*` + reS + `*,` + reS + `*['"]?[>+]`,
}, "|"))

// codeRuns: code that starts a program: a call, not the word in prose.
var codeRuns = regexp.MustCompile(`\b(?:subprocess|child_process)\b|\b(?:os\.system|os\.popen|popen|execSync|execFileSync|spawnSync|exec|execFile|spawn|system|Command|Bun\.spawn(?:Sync)?|shell_exec|passthru|proc_open|qx|%x)` + reS + `*[({]|\b(?:system|exec)` + reS + `+['"]`)

// backtickRuns: interpreters where a backtick string runs a command.
var backtickRuns = setOf("perl", "ruby", "php")

// codeGit: "git" as a program name inside code (the TS lookahead becomes a
// consumed group: only whether it matches is used).
var codeGit = regexp.MustCompile(`(?:^|["'\x60` + jsWS + `\[(,])git(?:\.exe)?(?:["'\x60` + jsWS + `,\])]|$)`)

// codeStart: where a path built at run time starts: the agent's home, its
// temp folder, or an environment variable by name.
type codeStart struct {
	home bool
	tmp  bool
	env  string
}

type codePath struct {
	path  string
	built bool
	start *codeStart
}

// endReader is a TS regex of the form /(?<![\w$])(?:alt)\s*$/: the
// lookbehind is checked by hand at each candidate start.
type endReader struct {
	any      *regexp.Regexp // unanchored, to reject quickly
	anchored *regexp.Regexp // ^(?:alt)\s*$
}

func newEndReader(alt string) endReader {
	return endReader{
		any:      regexp.MustCompile(`(?:` + alt + `)` + reS + `*$`),
		anchored: regexp.MustCompile(`^(?:` + alt + `)` + reS + `*$`),
	}
}

// find returns the leftmost match's submatches, or nil.
func (e endReader) find(s string) []string {
	if !e.any.MatchString(s) {
		return nil
	}
	for i := 0; i < len(s); i++ {
		if i > 0 {
			c := s[i-1]
			if c == '$' || isWordRune(rune(c)) {
				continue
			}
		}
		if m := e.anchored.FindStringSubmatch(s[i:]); m != nil {
			return m
		}
	}
	return nil
}

// envReads: code reading an environment variable (one capture: its name),
// across node/deno/bun, python, perl, ruby and php.
var envReads = func() []endReader {
	alts := []string{
		`process\.env\.` + reVar,
		`process\.env\[` + reS + `*` + reQ + reVar + reQ + reS + `*\]`,
		`Bun\.env\.` + reVar,
		`Deno\.env\.get\(` + reS + `*` + reQ + reVar + reQ + reS + `*\)`,
		`os\.environ\[` + reS + `*` + reQ + reVar + reQ + reS + `*\]`,
		`os\.(?:environ\.get|getenv)\(` + reS + `*` + reQ + reVar + reQ + reS + `*(?:,` + reS + `*` + reQ + `[^'"]*` + reQ + reS + `*)?\)`,
		`\$ENV\{` + reS + `*` + reQ + `?` + reVar + reQ + `?` + reS + `*\}`,
		`ENV\[` + reS + `*` + reQ + reVar + reQ + reS + `*\]`,
		`ENV\.fetch\(` + reS + `*` + reQ + reVar + reQ + reS + `*\)`,
		`getenv\(` + reS + `*` + reQ + reVar + reQ + reS + `*\)`,
	}
	out := make([]endReader, len(alts))
	for i, a := range alts {
		out[i] = newEndReader(a)
	}
	return out
}()

// homeReads: code naming the agent's home folder.
var homeReads = newEndReader(`homedir\(` + reS + `*\)|expanduser\(` + reS + `*` + reQ + `~` + reQ + reS + `*\)|Path\.home\(` + reS + `*\)|str\(` + reS + `*Path\.home\(` + reS + `*\)` + reS + `*\)|Dir\.home(?:\(` + reS + `*\))?|File\.expand_path\(` + reS + `*` + reQ + `~` + reQ + reS + `*\)`)

// tmpReads: code naming the temp folder.
var tmpReads = newEndReader(`tmpdir\(` + reS + `*\)|tempfile\.gettempdir\(` + reS + `*\)|Dir\.tmpdir(?:\(` + reS + `*\))?|sys_get_temp_dir\(` + reS + `*\)`)

// startOf: what the code just before a `+` starts a path from, if known.
func startOf(before string) *codeStart {
	if homeReads.find(before) != nil {
		return &codeStart{home: true}
	}
	if tmpReads.find(before) != nil {
		return &codeStart{tmp: true}
	}
	for _, re := range envReads {
		if m := re.find(before); m != nil {
			return &codeStart{env: m[1]}
		}
	}
	return nil
}

var (
	codePathLikeRe = regexp.MustCompile(`^(?:[a-zA-Z]:[\\/]|/|~[\\/]|\.\.[\\/])`)
	codeCommentRe  = regexp.MustCompile(`^(?://(?:` + reS + `|$)|/\*` + reS + `)`)
)

// codePaths: string literals in code that look like paths (absolute, ~, or
// climbing out). A hand-written scan for the TS
// /(["'`])((?:\\.|(?!\1)[^\\\n])*)\1/g (a backreference).
// `built`: the literal is joined with `+` to something else. `start`: what
// the code before that `+` is, when the guard knows it.
func codePaths(code string) []codePath {
	rs := []rune(code)
	n := len(rs)
	var out []codePath
	for p := 0; p < n; {
		q := rs[p]
		if q != '"' && q != '\'' && q != '`' {
			p++
			continue
		}
		j := p + 1
		for j < n {
			if rs[j] == '\\' {
				if j+1 < n && !isLineTerm(rs[j+1]) {
					j += 2
					continue
				}
				break
			}
			if rs[j] == q || rs[j] == '\n' {
				break
			}
			j++
		}
		if j >= n || rs[j] != q {
			p++
			continue
		}
		end := j + 1
		s := strings.ReplaceAll(string(rs[p+1:j]), `\\`, `\`)
		at := p
		p = end
		if !codePathLikeRe.MatchString(s) {
			continue
		}
		// A comment written as content, not a path; `//server/share` still is one.
		if codeCommentRe.MatchString(s) {
			continue
		}
		prefix := string(rs[:at])
		// /\+\s*$/ on the code before the literal.
		trimmed := trimRightWS(prefix)
		hasBefore := strings.HasSuffix(trimmed, "+")
		after := strings.TrimLeftFunc(string(rs[end:]), isJSSpace)
		built := hasBefore || strings.HasPrefix(after, "+")
		var start *codeStart
		if hasBefore {
			start = startOf(trimmed[:len(trimmed)-1])
		}
		out = append(out, codePath{path: s, built: built, start: start})
	}
	return out
}
