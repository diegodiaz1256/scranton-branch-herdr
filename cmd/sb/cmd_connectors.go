package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"sort"
	"strings"
	"time"

	"golang.org/x/term"

	"scranton-branch-herdr/internal/connect"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

const connectorsUsage = `usage:
  sb connectors [list]                      installed connectors, status, grants
  sb connectors catalog                     presets (MCP servers and REST APIs)
  sb connectors add <id> --preset P [--set KEY=VALUE]... [--agent a]... [--read-write]
  sb connectors add <id> [--agent a]... [--env K=V]... [--secret K=V]... [--header K=V]... [--url URL] [-- command args...]
  sb connectors add <id> --rest BASE_URL [--auth bearer|header|basic|github|none] [--auth-header H] [--token T] [--method M]... [--host H]...
  sb connectors edit <id> [--set KEY=VALUE]... [--method M]... [--host H]...
  sb connectors grant <id> <agent|*>... [--read-only|--read-write]   (a new grant is read-only)
  sb connectors revoke <id> <agent>...
  sb connectors versions                    the package version each one runs, and the newest
  sb connectors update <id> [VERSION] [--yes]   move to another version: tested, and back if it fails
  sb connectors unpin <id>                  always its newest version
  sb connectors test <id> · show <id> · remove <id> · sync · log [n]
A secret value is the value itself, env:NAME (read where the gateway runs) or
a 1Password reference op://vault/item/field (op read when used). Missing
required values are asked for on a terminal (secrets without echo).`

// promptField asks for a preset value on the terminal (tests replace it).
var promptField = func(f connect.Field) (string, error) {
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return "", fmt.Errorf("%s (--set %s=…) is required", f.Label, f.Key)
	}
	help := f.Help
	if f.Secret {
		help += " (the value, env:NAME or op://vault/item/field)"
	}
	fmt.Fprintf(os.Stderr, "%s — %s\n%s: ", f.Label, help, f.Key)
	if f.Secret {
		b, err := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Fprintln(os.Stderr)
		return strings.TrimSpace(string(b)), err
	}
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && err != io.EOF {
		return "", err
	}
	return strings.TrimSpace(line), nil
}

func parseKV(list []string, flagName string) (map[string]string, error) {
	out := map[string]string{}
	for _, kv := range list {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || k == "" {
			return nil, fmt.Errorf("--%s %q: want KEY=VALUE", flagName, kv)
		}
		out[k] = v
	}
	return out, nil
}

// saveConnector writes one connector (nil removes it) and every agent's
// MCP config.
func saveConnector(h *hive.Hive, id string, c *office.Connector) error {
	m, err := office.LoadConnectors(h)
	if err != nil {
		return err
	}
	if c == nil {
		delete(m, id)
	} else {
		m[id] = *c
	}
	if err := office.SaveConnectors(h, m); err != nil {
		return err
	}
	return writeMCPConfigs(h)
}

func cmdConnectors(args []string) error {
	_, h, err := openHive()
	if err != nil {
		return err
	}
	return connectorsCmd(h, args, os.Stdout)
}

func connectorsCmd(h *hive.Hive, args []string, out io.Writer) error {
	sub := "list"
	if len(args) > 0 {
		sub, args = args[0], args[1:]
	}
	m, err := office.LoadConnectors(h)
	if err != nil {
		return err
	}
	need := func(n int) error {
		if len(args) < n {
			return errors.New(connectorsUsage)
		}
		return nil
	}
	get := func() (office.Connector, error) {
		c, ok := m[args[0]]
		if !ok {
			return c, fmt.Errorf("no connector %q (sb connectors list)", args[0])
		}
		return c, nil
	}
	switch sub {
	case "list", "ls":
		if len(m) == 0 {
			fmt.Fprintln(out, "No connectors. See the presets: sb connectors catalog; add one: sb connectors add github --preset github --agent jim")
			return nil
		}
		st := connect.LoadStatus(h)
		for _, id := range office.ConnectorIDs(m) {
			c := m[id]
			s, ok := st[id]
			state, detail := connect.State(c, s, ok)
			fmt.Fprintf(out, "%-16s %-6s %-13s %-16s %s\n", id, c.Kind(), state, grantText(c), connectorTarget(c))
			if state != "ready" && detail != "" {
				fmt.Fprintf(out, "%16s %s\n", "", hive.Clean(detail, 200))
			}
		}
		return nil
	case "catalog":
		for _, p := range connect.Catalog {
			var fs []string
			for _, f := range p.Fields {
				s := f.Key
				if f.Secret {
					s += "*"
				}
				if f.Optional {
					s = "[" + s + "]"
				}
				fs = append(fs, s)
			}
			fmt.Fprintf(out, "%-20s %-5s %-28s %s\n", p.ID, p.Transport, p.Name, p.Desc)
			if len(fs) > 0 || p.Docs != "" {
				fmt.Fprintf(out, "%27s needs: %s  %s\n", "", orDefaultStr(strings.Join(fs, " "), "nothing"), p.Docs)
			}
		}
		fmt.Fprintln(out, "\n* secret (kept outside the hive, used only by the gateway) · [optional]")
		return nil
	case "show":
		if err := need(1); err != nil {
			return err
		}
		c, err := get()
		if err != nil {
			return err
		}
		for _, l := range connectorDetail(h, args[0], c) {
			fmt.Fprintln(out, l)
		}
		return nil
	case "add", "edit":
		if err := need(1); err != nil {
			return err
		}
		return connectorsAdd(h, m, sub == "edit", args[0], args[1:], out)
	case "grant", "revoke":
		level := ""
		args = slices.DeleteFunc(slices.Clone(args), func(a string) bool {
			switch a {
			case "--read-only":
				level = office.AccessRead
			case "--read-write":
				level = office.AccessFull
			default:
				return false
			}
			return true
		})
		if err := need(2); err != nil {
			return err
		}
		for _, a := range args[1:] {
			if a != "*" && !hive.NameRe.MatchString(a) {
				return fmt.Errorf("%q is not an agent name\n%s", a, connectorsUsage)
			}
		}
		c, err := get()
		if err != nil {
			return err
		}
		c.SetAgents(changeGrant(c.Agents, args[1:], sub == "grant", h.Members()))
		for _, a := range args[1:] {
			if sub == "grant" && level != "" {
				c.SetLevel(a, level)
			}
		}
		if err := saveConnector(h, args[0], &c); err != nil {
			return err
		}
		fmt.Fprintf(out, "%s: %s\n", args[0], grantText(c))
		return nil
	case "test":
		if err := need(1); err != nil {
			return err
		}
		if _, err := get(); err != nil {
			return err
		}
		s := connect.Test(h, args[0], 60*time.Second)
		mark := "ok"
		if !s.OK {
			mark = "FAILED"
		}
		fmt.Fprintf(out, "%s %s: %s\n", args[0], mark, hive.Clean(s.Msg, 400))
		if !s.OK {
			return errors.New("test failed")
		}
		return nil
	case "remove", "rm":
		if err := need(1); err != nil {
			return err
		}
		if _, err := get(); err != nil {
			return err
		}
		if err := saveConnector(h, args[0], nil); err != nil {
			return err
		}
		fmt.Fprintln(out, "removed", args[0])
		return nil
	case "sync":
		return syncConnectors(h)
	case "versions":
		return connectorVersions(h, m, out)
	case "update", "pin":
		yes := slices.Contains(args, "--yes")
		args = slices.DeleteFunc(slices.Clone(args), func(a string) bool { return a == "--yes" })
		if err := need(1); err != nil {
			return err
		}
		c, err := get()
		if err != nil {
			return err
		}
		v := ""
		if len(args) > 1 {
			v = args[1]
		}
		return connectorUpdate(h, args[0], c, v, yes, out)
	case "unpin":
		if err := need(1); err != nil {
			return err
		}
		c, err := get()
		if err != nil {
			return err
		}
		if c, err = connect.Unpin(c); err != nil {
			return err
		}
		if err := saveConnector(h, args[0], &c); err != nil {
			return err
		}
		fmt.Fprintf(out, "%s runs its newest version each time it starts\n", args[0])
		return nil
	case "log":
		n := 30
		if len(args) > 0 {
			fmt.Sscan(args[0], &n)
		}
		b, _ := os.ReadFile(connect.LogPath(h))
		lines := strings.Split(strings.TrimSpace(string(b)), "\n")
		if len(lines) > n {
			lines = lines[len(lines)-n:]
		}
		for _, l := range lines {
			fmt.Fprintln(out, hive.Clean(l, 400))
		}
		return nil
	case "help", "-h", "--help":
		fmt.Fprintln(out, connectorsUsage)
		return nil
	}
	return fmt.Errorf("unknown: sb connectors %s\n%s", sub, connectorsUsage)
}

// changeGrant adds or removes agents ("*": everyone).
func changeGrant(cur, names []string, grant bool, members []string) []string {
	set := map[string]bool{}
	for _, a := range cur {
		if a != "-" { // the mark for nobody
			set[a] = true
		}
	}
	everyone := len(cur) == 0 || set["*"]
	for _, n := range names {
		switch {
		case n == "*" && grant:
			return nil
		case n == "*":
			set = map[string]bool{}
			everyone = false
			cur = nil
		case grant:
			if !everyone {
				set[n] = true
			}
		default:
			if everyone { // everyone but n
				set = map[string]bool{}
				for _, m := range members {
					set[m] = true
				}
				everyone = false
			}
			delete(set, n)
		}
	}
	if everyone {
		return nil
	}
	out := []string{}
	for a := range set {
		if a != "*" {
			out = append(out, a)
		}
	}
	sort.Strings(out)
	if len(out) == 0 {
		return []string{"-"} // nobody (an empty list means everyone)
	}
	return out
}

func grantText(c office.Connector) string {
	mark := func(a string) string {
		if c.Level(a) == office.AccessRead {
			return a + "(read-only)"
		}
		return a
	}
	switch {
	case len(c.Agents) == 0:
		out := []string{"everyone"}
		if c.Access["*"] != "" {
			out[0] = "everyone(read-only)"
		}
		for _, a := range sortedMapKeys(c.Access) { // the exceptions
			if a == "*" {
				continue
			} else if c.Level(a) == office.AccessRead {
				out = append(out, mark(a))
			} else {
				out = append(out, a+"(read-write)")
			}
		}
		return strings.Join(out, ",")
	case len(c.Agents) == 1 && c.Agents[0] == "-":
		return "nobody"
	}
	out := make([]string, len(c.Agents))
	for i, a := range c.Agents {
		out[i] = mark(a)
	}
	return strings.Join(out, ",")
}

func connectorTarget(c office.Connector) string {
	switch c.Kind() {
	case "rest":
		return c.BaseURL
	case "http":
		return c.URL
	}
	return strings.Join(append([]string{c.Command}, c.Args...), " ")
}

// connectorDetail: every field, secrets masked.
func connectorDetail(h *hive.Hive, id string, c office.Connector) []string {
	st, tested := connect.LoadStatus(h)[id]
	state, detail := connect.State(c, st, tested)
	name := id
	if p, ok := connect.Preset(c.Preset); ok {
		name += " · " + p.Name
	}
	out := []string{name, "  kind:    " + c.Kind(), "  target:  " + connectorTarget(c), "  agents:  " + grantText(c),
		"  status:  " + state + orDefaultStr(" · "+detail, "")}
	if p, ok := connect.PackageOf(c); ok {
		v := "its newest version, each time (sb connectors update " + id + " pins it)"
		if p.Pinned() {
			v = p.Version + " (u, or sb connectors update " + id + ", moves it)"
		}
		out = append(out, "  version: "+p.Name+" "+v)
	}
	if tested {
		out = append(out, "  tested:  "+st.At.Local().Format("2006-01-02 15:04"))
	}
	if c.ViaGateway() {
		out = append(out, "  route:   through the office's MCP gateway (agents never see its keys)")
	}
	sec := c.SecretKeys()
	for _, k := range sortedMapKeys(c.Env) {
		out = append(out, "  env      "+k+"="+connect.Display(c.Env[k], sec[k]))
	}
	for _, k := range sortedMapKeys(c.Headers) {
		out = append(out, "  header   "+k+": "+connect.Display(c.Headers[k], sec[k]))
	}
	if c.Kind() == "rest" {
		methods := "reads only (GET, POST searches/GraphQL queries)"
		if len(c.Methods) > 0 {
			methods = "GET, " + strings.Join(c.Methods, ", ")
		}
		auth := orDefaultStr(c.Auth, "none")
		if c.AuthHeader != "" {
			auth += " (" + c.AuthHeader + ")"
		}
		out = append(out, "  auth:    "+auth,
			"  token:   "+connect.Display(c.Token, true), "  methods: "+methods)
		if len(c.Hosts) > 0 {
			out = append(out, "  hosts:   "+strings.Join(c.Hosts, ", "))
		}
	}
	for i := range out {
		out[i] = hive.Clean(out[i], 400)
	}
	return out
}

func sortedMapKeys(m map[string]string) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}

func connectorsAdd(h *hive.Hive, m map[string]office.Connector, edit bool, id string, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("connectors add", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var agents, envs, secrets, headers, sets, methods, hosts listFlag
	fs.Var(&agents, "agent", "agent allowed to use it (repeatable; default everyone)")
	fs.Var(&envs, "env", "K=V for the server (repeatable)")
	fs.Var(&secrets, "secret", "K=V secret env for the server (repeatable)")
	fs.Var(&headers, "header", "K=V header for a remote server (repeatable)")
	fs.Var(&sets, "set", "KEY=VALUE for a preset field (repeatable)")
	fs.Var(&methods, "method", "REST: a method allowed besides reads (repeatable, * for all)")
	fs.Var(&hosts, "host", "REST: another https host a full URL may name (repeatable)")
	preset := fs.String("preset", "", "catalog id (sb connectors catalog)")
	urlF := fs.String("url", "", "remote MCP server URL (http)")
	restF := fs.String("rest", "", "REST API base URL (the broker)")
	auth := fs.String("auth", "", "REST auth: bearer | header | basic | github | none")
	authHeader := fs.String("auth-header", "", "REST: header name for --auth header")
	token := fs.String("token", "", "REST credential (value, env:NAME or op://…)")
	readWrite := fs.Bool("read-write", false, "let its agents change things too (default: read-only)")
	noPrompt := fs.Bool("no-prompt", false, "never ask; fail on a missing value")
	rest, cmdline := splitDashDash(args)
	if err := fs.Parse(rest); err != nil {
		return fmt.Errorf("%v\n%s", err, connectorsUsage)
	}
	setv, err := parseKV(sets, "set")
	if err != nil {
		return err
	}
	envv, err := parseKV(envs, "env")
	if err != nil {
		return err
	}
	secv, err := parseKV(secrets, "secret")
	if err != nil {
		return err
	}
	hdrv, err := parseKV(headers, "header")
	if err != nil {
		return err
	}
	var c office.Connector
	if edit {
		var ok bool
		if c, ok = m[id]; !ok {
			return fmt.Errorf("no connector %q (sb connectors list)", id)
		}
		if err := applyEdit(&c, setv); err != nil {
			return err
		}
		if len(agents) > 0 {
			c.SetAgents(agents)
		}
	} else {
		if _, ok := m[id]; ok {
			return fmt.Errorf("connector %q exists: sb connectors edit %s", id, id)
		}
		switch {
		case *preset != "":
			p, ok := connect.Preset(*preset)
			if !ok {
				return fmt.Errorf("no preset %q (sb connectors catalog)", *preset)
			}
			if *urlF != "" {
				setv["url"] = *urlF
			}
			if len(cmdline) > 0 {
				setv["command"] = strings.Join(cmdline, " ")
			}
			for _, f := range p.Fields {
				if v := setv[f.Key]; strings.TrimSpace(v) != "" || f.Optional || f.Default != "" {
					continue
				}
				if *noPrompt {
					return fmt.Errorf("%s (--set %s=…) is required", f.Label, f.Key)
				}
				v, err := promptField(f)
				if err != nil {
					return err
				}
				setv[f.Key] = v
			}
			c, err = connect.FromPreset(p, setv, agents)
			if err != nil {
				return err
			}
		case *restF != "":
			c = office.Connector{Type: "rest", BaseURL: *restF, Auth: orDefaultStr(*auth, "bearer"), AuthHeader: *authHeader, Token: *token, Agents: agents}
		default:
			c = office.Connector{URL: *urlF, Agents: agents}
			if c.URL != "" {
				c.Type = "http"
			}
			if len(cmdline) > 0 {
				c.Command, c.Args = cmdline[0], cmdline[1:]
			}
			if c.URL == "" && c.Command == "" {
				return errors.New("a connector needs --preset, --url, --rest or a command after --\n" + connectorsUsage)
			}
		}
	}
	if !edit {
		c.NewGrants()
	}
	if *readWrite {
		c.Access = nil
	}
	for k, v := range envv {
		if c.Env == nil {
			c.Env = map[string]string{}
		}
		c.Env[k] = v
	}
	for k, v := range secv {
		if c.Env == nil {
			c.Env = map[string]string{}
		}
		c.Env[k] = v
		if !containsStr(c.Secret, k) {
			c.Secret = append(c.Secret, k)
		}
	}
	for k, v := range hdrv {
		if c.Headers == nil {
			c.Headers = map[string]string{}
		}
		c.Headers[k] = v
	}
	if edit && c.Kind() == "rest" {
		if *auth != "" {
			c.Auth = *auth
		}
		if *authHeader != "" {
			c.AuthHeader = *authHeader
		}
		if *token != "" {
			c.Token = *token
		}
	}
	if len(methods) > 0 {
		c.Methods = upperAll(methods)
	}
	if len(hosts) > 0 {
		c.Hosts = hosts
	}
	if err := checkConnector(h, id, c); err != nil {
		return err
	}
	if c.Kind() == "rest" {
		if err := connect.CheckRest(c); err != nil {
			return err
		}
	}
	pinned := ""
	if !edit {
		c, pinned = pinNew(c)
	}
	if err := saveConnector(h, id, &c); err != nil {
		return err
	}
	state, detail := connect.State(c, connect.Status{}, false)
	verb := "added"
	if edit {
		verb = "updated"
	}
	fmt.Fprintf(out, "%s %s (%s, %s): %s", verb, id, c.Kind(), grantText(c), state)
	if state != "ready" {
		fmt.Fprintf(out, " · %s", detail)
	}
	if pinned != "" {
		fmt.Fprintf(out, "\n%s", pinned)
	}
	if !edit && !*readWrite {
		fmt.Fprintf(out, "\nread-only; to let an agent change things: sb connectors grant %s <agent|*> --read-write", id)
	}
	if edit && c.ViaGateway() {
		fmt.Fprintln(out, "\nagents that have it open get a server started with the new settings on their next call (the gateway restarts it); check it: sb connectors test", id)
	} else if edit {
		fmt.Fprintln(out, "\nan agent runs this one itself (no key): restart the agents that use it ("+grantText(c)+"); check it: sb connectors test", id)
	} else {
		fmt.Fprintln(out, "\nagents get it on their next start; check it: sb connectors test", id)
	}
	return nil
}

// applyEdit sets values: a REST field, a known header (with the preset's
// format), else an env var. An empty value removes the key.
func applyEdit(c *office.Connector, set map[string]string) error {
	p, _ := connect.Preset(c.Preset)
	field := func(k string) (connect.Field, bool) {
		for _, f := range p.Fields {
			if f.Key == k {
				return f, true
			}
		}
		return connect.Field{}, false
	}
	for k, v := range set {
		if c.Kind() == "rest" {
			switch k {
			case "base_url":
				c.BaseURL = v
				continue
			case "auth":
				c.Auth = v
				continue
			case "auth_header":
				c.AuthHeader = v
				continue
			case "token":
				c.Token = v
				continue
			}
		}
		f, known := field(k)
		_, isHeader := c.Headers[k]
		if (known && f.Header) || isHeader {
			if c.Headers == nil {
				c.Headers = map[string]string{}
			}
			if v == "" {
				delete(c.Headers, k)
				continue
			}
			if known && f.Format != "" && !strings.HasPrefix(v, strings.SplitN(f.Format, " ", 2)[0]+" ") {
				v = fmt.Sprintf(f.Format, v)
			}
			c.Headers[k] = v
			continue
		}
		switch k {
		case "url":
			c.URL = v
			continue
		case "command":
			f := strings.Fields(v)
			if len(f) == 0 {
				return errors.New("command: empty")
			}
			c.Command, c.Args = f[0], f[1:]
			continue
		}
		if c.Env == nil {
			c.Env = map[string]string{}
		}
		if v == "" {
			delete(c.Env, k)
			continue
		}
		if known && (f.HostOnly || f.SiteURL) {
			if fc, err := connect.FromPreset(connect.PresetDef{Transport: "stdio", Command: "x", Fields: []connect.Field{f}}, map[string]string{k: v}, nil); err == nil {
				v = fc.Env[k]
			}
		}
		c.Env[k] = v
	}
	return nil
}

func upperAll(l []string) []string {
	out := make([]string, len(l))
	for i, s := range l {
		out[i] = strings.ToUpper(strings.TrimSpace(s))
	}
	return out
}

func containsStr(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}
