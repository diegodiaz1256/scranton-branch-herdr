package transfer

// Connectors in a file: everything but the secret values. An env var or
// header whose value is a secret (office.Connector.SecretKeys) travels by
// name only; a reference (op://, env:) is not a secret and is kept; other
// values (LOG_LEVEL=debug) are kept as they are.

import (
	"fmt"
	"os"
	"regexp"
	"runtime"
	"sort"
	"strings"

	"scranton-branch-herdr/internal/office"
)

// Rest is a REST integration connector (the gateway's broker), keyless.
type Rest struct {
	BaseURL    string   `json:"baseUrl,omitempty"`
	Auth       string   `json:"auth,omitempty"`
	AuthHeader string   `json:"authHeader,omitempty"`
	Methods    []string `json:"methods,omitempty"`
	Hosts      []string `json:"hosts,omitempty"`
	TokenRef   string   `json:"tokenRef,omitempty"`   // a reference, kept
	NeedsToken bool     `json:"needsToken,omitempty"` // it had a key: set it again
}

var connIDRe = regexp.MustCompile(`^[A-Za-z0-9@][A-Za-z0-9_.-]{0,63}$`)

// isRef: a value resolved when used, maybe after a scheme ("Bearer op://…").
func isRef(v string) bool {
	if i := strings.LastIndexByte(v, ' '); i >= 0 {
		v = v[i+1:]
	}
	return office.IsSecretRef(v)
}

// tokenName is how a REST connector's key is listed in requiredSecrets.
func tokenName(id string) string { return id + " token" }

// seedRedactor adds every connector's secret values to red.
func seedRedactor(conns map[string]office.Connector, red *Redactor) {
	for _, c := range conns {
		sec := c.SecretKeys()
		for k, v := range c.Env {
			if sec[k] && !isRef(v) {
				red.Add(v)
			}
		}
		for k, v := range c.Headers {
			if sec[k] && !isRef(v) {
				red.Add(v)
			}
		}
		if c.Token != "" && !isRef(c.Token) {
			red.Add(c.Token)
		}
	}
}

// exportConnector is c without secret values; need collects what must be
// set again. prev is what an earlier import asked for (nil: none).
func exportConnector(id string, c office.Connector, prev *Connector, red *Redactor, need map[string]bool) Connector {
	e := Connector{ID: id, Preset: c.Preset, Type: c.Type, Command: c.Command, Args: SafeArgs(c.Args, red), URL: SafeURL(c.URL),
		Agents: c.Agents, Access: c.Access, Note: red.Text(c.Note), UVOverrides: c.UVOverrides}
	sec := c.SecretKeys()
	for k, v := range c.Env {
		e.EnvNames = append(e.EnvNames, k)
		switch {
		case isRef(v):
			e.Refs = setKV(e.Refs, k, v)
		case sec[k]:
			need[k] = true
		default:
			e.Values = setKV(e.Values, k, red.Text(v))
		}
	}
	for k, v := range c.Headers {
		e.HeaderNames = append(e.HeaderNames, k)
		switch {
		case isRef(v):
			e.HeaderRefs = setKV(e.HeaderRefs, k, v)
		case sec[k]:
			need[k] = true
		default:
			e.HeaderValues = setKV(e.HeaderValues, k, red.Text(v))
		}
	}
	for k := range sec {
		e.Secret = append(e.Secret, k)
	}
	if c.Kind() == "rest" || c.BaseURL != "" {
		e.Rest = &Rest{BaseURL: SafeURL(c.BaseURL), Auth: c.Auth, AuthHeader: c.AuthHeader, Methods: c.Methods, Hosts: c.Hosts}
		if isRef(c.Token) {
			e.Rest.TokenRef = c.Token
		} else if c.Token != "" || (prev != nil && prev.Rest != nil && prev.Rest.NeedsToken) {
			e.Rest.NeedsToken = true
			need[tokenName(id)] = true
		}
	}
	if prev != nil { // names an import asked for and nobody set yet
		for _, k := range prev.EnvNames {
			if _, set := c.Env[k]; !set {
				e.EnvNames = append(e.EnvNames, k)
				need[k] = true
			}
		}
		for _, k := range prev.HeaderNames {
			if _, set := c.Headers[k]; !set {
				e.HeaderNames = append(e.HeaderNames, k)
				need[k] = true
			}
		}
		for _, k := range prev.Secret {
			if !sec[k] {
				e.Secret = append(e.Secret, k)
			}
		}
	}
	sort.Strings(e.EnvNames)
	sort.Strings(e.HeaderNames)
	e.Secret = uniqSorted(e.Secret)
	return e
}

func setKV(m map[string]string, k, v string) map[string]string {
	if m == nil {
		m = map[string]string{}
	}
	m[k] = v
	return m
}

func uniqSorted(xs []string) []string {
	if len(xs) == 0 {
		return nil
	}
	sort.Strings(xs)
	out := xs[:1]
	for _, x := range xs[1:] {
		if x != out[len(out)-1] {
			out = append(out, x)
		}
	}
	return out
}

// importConnectors turns the file's connectors into sb's, with what is
// still missing as warnings.
func importConnectors(cs []Connector, rename func(string) string, warn func(string, ...any)) map[string]office.Connector {
	out := map[string]office.Connector{}
	for _, c := range cs {
		if !connIDRe.MatchString(c.ID) {
			warn("connector %q skipped: bad id", c.ID)
			continue
		}
		oc := office.Connector{Preset: c.Preset, Command: c.Command, Args: c.Args, URL: c.URL, Type: c.Type, Note: c.Note,
			Secret: c.Secret, UVOverrides: c.UVOverrides}
		if oc.URL == "" && oc.Command != "" {
			if cmd, args, how := localCommand(oc.Command, oc.Args); how != "" {
				warn("connector %s: %s (was: %s)", c.ID, how, strings.Join(append([]string{oc.Command}, oc.Args...), " "))
				oc.Command, oc.Args = cmd, args
			}
		}
		for _, a := range c.Agents {
			oc.Agents = append(oc.Agents, rename(a))
		}
		for a, l := range c.Access {
			if a != "*" {
				a = rename(a)
			}
			oc.Access = setKV(oc.Access, a, l)
		}
		for k, v := range c.Values {
			oc.Env = setKV(oc.Env, k, v)
		}
		for k, v := range c.Refs {
			if isRef(v) {
				oc.Env = setKV(oc.Env, k, v)
			}
		}
		for k, v := range c.HeaderValues {
			oc.Headers = setKV(oc.Headers, k, v)
		}
		for k, v := range c.HeaderRefs {
			if isRef(v) {
				oc.Headers = setKV(oc.Headers, k, v)
			}
		}
		var missing []string
		for _, k := range c.EnvNames {
			if _, ok := oc.Env[k]; !ok {
				missing = append(missing, k)
			}
		}
		for _, k := range c.HeaderNames {
			if _, ok := oc.Headers[k]; !ok {
				missing = append(missing, k)
			}
		}
		if r := c.Rest; r != nil {
			oc.BaseURL, oc.Auth, oc.AuthHeader, oc.Methods, oc.Hosts = r.BaseURL, r.Auth, r.AuthHeader, r.Methods, r.Hosts
			if isRef(r.TokenRef) {
				oc.Token = r.TokenRef
			} else if r.NeedsToken {
				missing = append(missing, "its key")
			}
		}
		if len(missing) > 0 {
			how := fmt.Sprintf("sb connectors edit %s --set KEY=VALUE", c.ID)
			if len(missing) == 1 && missing[0] == "its key" {
				how = fmt.Sprintf("sb connectors edit %s --token TOKEN", c.ID)
			}
			warn("connector %s needs secrets set here: %s (%s)", c.ID, strings.Join(missing, ", "), how)
		}
		out[c.ID] = oc
	}
	return out
}

// localCommand makes a stdio connector's command line one this machine
// runs, and says what it changed ("" when nothing). The app may have kept
// it in a shape only Windows (or a shell) reads:
//
//	cmd /c npx caveman-shrink npx server ...  the command is after the wrapper
//	"npx caveman-shrink npx server", no args  one string: split it
//	npx.cmd, C:\Users\me\dir                 Windows names and paths
//
// Every argument after the wrapper is kept, in order: a wrapper server
// such as caveman-shrink takes the server it wraps as its arguments.
func localCommand(cmd string, args []string) (string, []string, string) {
	if runtime.GOOS == "windows" {
		return cmd, args, ""
	}
	var how []string
	if len(args) == 0 && strings.ContainsAny(strings.TrimSpace(cmd), " \t") {
		if _, err := os.Stat(localPath(cmd)); err != nil {
			if f := splitCommandLine(cmd); len(f) > 1 {
				cmd, args = f[0], f[1:]
				how = append(how, "its command line was one string, split")
			}
		}
	}
	base := strings.ToLower(cmd)
	if i := strings.LastIndexAny(base, `\/`); i >= 0 {
		base = base[i+1:]
	}
	if (base == "cmd" || base == "cmd.exe") && len(args) > 0 {
		i := 0
		for i < len(args) && strings.HasPrefix(args[i], "/") && len(args[i]) == 2 && strings.ContainsRune("cCkKsSqQdD", rune(args[i][1])) {
			i++
		}
		if i > 0 && i < len(args) {
			rest := args[i:]
			if len(rest) == 1 {
				rest = splitCommandLine(rest[0])
			}
			if len(rest) > 0 {
				cmd, args = rest[0], append([]string{}, rest[1:]...)
				how = append(how, "the Windows cmd /c wrapper was removed")
			}
		}
	}
	if IsWindowsPath(cmd) {
		cmd = localPath(cmd)
		how = append(how, "Windows paths mapped to this machine")
	}
	if !strings.ContainsAny(cmd, "/") { // a bare npx.cmd never runs here
		low := strings.ToLower(cmd)
		for _, ext := range []string{".cmd", ".exe", ".bat"} {
			if strings.HasSuffix(low, ext) {
				cmd = cmd[:len(cmd)-len(ext)]
				how = append(how, "the Windows "+ext+" suffix was dropped")
				break
			}
		}
	}
	mapped := false
	out := make([]string, len(args))
	for i, a := range args {
		out[i] = a
		if IsWindowsPath(a) {
			out[i] = localPath(a)
			mapped = true
		}
	}
	if mapped && !strings.Contains(strings.Join(how, ","), "Windows paths") {
		how = append(how, "Windows paths mapped to this machine")
	}
	return cmd, out, strings.Join(how, "; ")
}

// splitCommandLine splits a command line on blanks, honouring "double" and
// 'single' quotes.
func splitCommandLine(s string) []string {
	var out []string
	var cur strings.Builder
	var quote rune
	in := false
	for _, r := range s {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
		case r == '"' || r == '\'':
			quote, in = r, true
		case r == ' ' || r == '\t':
			if in {
				out = append(out, cur.String())
				cur.Reset()
				in = false
			}
		default:
			cur.WriteRune(r)
			in = true
		}
	}
	if in {
		out = append(out, cur.String())
	}
	return out
}
