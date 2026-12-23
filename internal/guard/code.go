package guard

import (
	"os"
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
	built bool // joined with + to something else
	tail  bool // it comes after that +: the path does not start here
	call  bool // an argument of a call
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
	codeCommentRe  = regexp.MustCompile(`^(?://(?:` + reS + `|$)|/\*)`)
)

// What a string in code is when it is no path: text being written or
// searched, a module's name, a route. By the call it is an argument of.
var (
	// The file is their first argument; the rest is content.
	contentAfterFile = regexp.MustCompile(`(?:^|\W)(?:writeFileSync|writeFile|appendFileSync|appendFile|writeTextFile|file_put_contents|File\.write|Bun\.write)$`)
	// They take content only (File.write and Bun.write are above).
	contentOnly = regexp.MustCompile(`(?:\.(?:write|writelines|write_text|write_bytes|startswith|endswith|startsWith|endsWith|includes|indexOf|replaceAll)|\bre\.(?:sub|search|match|findall|compile))$`)
	// str.replace(old, new); Path.replace(target) has one argument.
	textReplace = regexp.MustCompile(`\.replace$`)
	osReplace   = regexp.MustCompile(`(?:^|\W)os\.replace$`)
	// router.get("/home", …), fetch("/home"): the first argument.
	routeCall = regexp.MustCompile(`(?:\.(?:get|post|put|patch|use|route|all|head|options|navigate)|(?:^|\W)fetch)$`)
	// import x from '../y', require('../y')
	moduleName = regexp.MustCompile(`(?:(?:^|\W)(?:from|import)` + reS + `*|(?:^|\W)(?:require|import|require_relative)` + reS + `*\(` + reS + `*)$`)
	callName   = regexp.MustCompile(`[\w$.]+$`)
	routeParam = regexp.MustCompile(`/:[A-Za-z_]`) // /users/:id
	topOnlyRe  = regexp.MustCompile(`^/[^/\\]*$`)
	topDirRe   = regexp.MustCompile(`^/([^/\\]{2,})`) // one letter is a drive (/c/…)
)

// topExists: a folder of that name is at the root of this machine.
var topExists = func(name string) bool {
	_, err := os.Lstat("/" + name)
	return err == nil
}

// route reports whether an absolute path in code can only be a route or
// some other text: nothing can be written below a top folder that is not
// there, and a bare "/name" outside a call names no file being written.
func (c codePath) route() bool {
	if c.tail || strings.HasPrefix(c.path, "//") {
		return false
	}
	if routeParam.MatchString(c.path) || topOnlyRe.MatchString(c.path) && !c.call {
		return true
	}
	m := topDirRe.FindStringSubmatch(c.path)
	return m != nil && !topExists(m[1])
}

type openCall struct {
	name string
	arg  int
}

// isContent: the literal that is this call's current argument, followed by
// after, is content and not a file.
func (c openCall) isContent(after string) bool {
	switch {
	case contentAfterFile.MatchString(c.name):
		return c.arg > 0
	case contentOnly.MatchString(c.name):
		return true
	case textReplace.MatchString(c.name) && !osReplace.MatchString(c.name):
		return c.arg > 0 || strings.HasPrefix(after, ",")
	case routeCall.MatchString(c.name):
		return c.arg == 0
	}
	return false
}

// codePaths: string literals in code that look like paths (absolute, ~, or
// climbing out). A hand-written scan for the TS
// /(["'`])((?:\\.|(?!\1)[^\\\n])*)\1/g (a backreference), without the
// literals that are content, module names or comments.
// `built`: the literal is joined with `+` to something else. `start`: what
// the code before that `+` is, when the guard knows it.
func codePaths(code string) []codePath {
	rs := []rune(code)
	n := len(rs)
	var out []codePath
	var calls []openCall
	content := func(end int) bool {
		return len(calls) > 0 && calls[len(calls)-1].isContent(strings.TrimLeftFunc(string(rs[end:min(n, end+64)]), isJSSpace))
	}
	for p := 0; p < n; {
		q := rs[p]
		if q != '"' && q != '\'' && q != '`' {
			switch q {
			case '(', '[', '{':
				name := ""
				if q == '(' {
					name = callName.FindString(string(rs[max(0, p-64):p]))
				}
				calls = append(calls, openCall{name: name})
			case ')', ']', '}':
				if len(calls) > 0 {
					calls = calls[:len(calls)-1]
				}
			case ',':
				if len(calls) > 0 {
					calls[len(calls)-1].arg++
				}
			}
			p++
			continue
		}
		// A """text""" that is content: nothing in it is a path.
		if p+2 < n && rs[p+1] == q && rs[p+2] == q {
			if e := indexRunes(rs, p+3, q); e >= 0 {
				if content(e + 3) {
					p = e + 3
					continue
				}
				if !codePathLikeRe.MatchString(string(rs[p+3 : e])) {
					p += 3 // code or text: look at the strings in it
					continue
				}
			}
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
		if content(end) || moduleName.MatchString(string(rs[max(0, at-64):at])) {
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
		out = append(out, codePath{path: s, built: built, tail: hasBefore, start: start,
			call: len(calls) > 0 && calls[len(calls)-1].name != ""})
	}
	return out
}

// indexRunes finds three q in a row from i; -1 when there are none.
func indexRunes(rs []rune, i int, q rune) int {
	for ; i+2 < len(rs); i++ {
		if rs[i] == '\\' {
			i++
			continue
		}
		if rs[i] == q && rs[i+1] == q && rs[i+2] == q {
			return i
		}
	}
	return -1
}
