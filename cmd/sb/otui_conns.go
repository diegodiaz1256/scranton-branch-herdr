package main

// The Office TUI's Connectors view: the installed connectors with their
// state (ready, needs secret, reachable, failing) and grants, the preset
// catalog, and dialogs to add from a preset, edit values (a secret is
// never shown: an empty box keeps it), set grants, test and remove. Every
// action has a key and a button.

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"scranton-branch-herdr/internal/connect"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

// connState is a connector's state for the list (computed by the loader).
type connState struct{ state, detail string }

func loadConnStates(h *hive.Hive, conns map[string]office.Connector) map[string]connState {
	st := connect.LoadStatus(h)
	out := map[string]connState{}
	for id, c := range conns {
		s, ok := st[id]
		a, b := connect.State(c, s, ok)
		out[id] = connState{a, b}
	}
	return out
}

// secretField is a text box that does not echo what is typed.
func secretField(label, val, placeholder string) field {
	f := textField(label, val, placeholder)
	f.in.EchoMode = textinput.EchoPassword
	f.in.EchoCharacter = '•'
	return f
}

func (m *tuiModel) connIDs() []string { return office.ConnectorIDs(m.d.Conns) }

func (m *tuiModel) connLen() int {
	if m.connCat {
		return len(connect.Catalog)
	}
	return len(m.connIDs())
}

func (m *tuiModel) selConn() (string, office.Connector, bool) {
	ids := m.connIDs()
	if i := m.sel[navConns]; !m.connCat && i >= 0 && i < len(ids) {
		return ids[i], m.d.Conns[ids[i]], true
	}
	return "", office.Connector{}, false
}

// connKey handles a key in the Connectors view.
func (m *tuiModel) connKey(k string) (tea.Cmd, bool) {
	m.sel[navConns] = clampInt(m.sel[navConns], 0, max(m.connLen()-1, 0))
	switch k {
	case "v", "c":
		m.connCat = !m.connCat
		m.sel[navConns] = 0
		return nil, true
	case "n", "+":
		if m.connCat {
			if i := m.sel[navConns]; i < len(connect.Catalog) {
				m.openPresetForm(connect.Catalog[i])
			}
			return nil, true
		}
		m.openPresetPicker()
		return nil, true
	}
	if m.connCat {
		if k == "enter" || k == "a" {
			if i := m.sel[navConns]; i < len(connect.Catalog) {
				m.openPresetForm(connect.Catalog[i])
			}
			return nil, true
		}
		return nil, false
	}
	id, c, ok := m.selConn()
	if !ok {
		return nil, false
	}
	switch k {
	case "enter":
		m.modal = newText("Connector "+hive.Clean(id, 40), connectorDetail(m.h, id, c))
	case "e":
		m.openConnEdit(id, c)
	case "g":
		m.openConnGrants(id, c)
	case "t":
		m.status = "testing " + id + "…"
		return m.run(func() statusMsg {
			s := connect.Test(m.h, id, 60*time.Second)
			mark := "ok"
			if !s.OK {
				mark = "FAILED"
			}
			return statusMsg{text: fmt.Sprintf("test %s %s: %s", id, mark, hive.Clean(s.Msg, 200)), reload: true}
		}), true
	case "u":
		return m.checkConnVersion(id, c), true
	case "d", "-", "delete":
		m.removeConnector(id)
	default:
		return nil, false
	}
	return nil, true
}

// connClick handles the view's zones.
func (m *tuiModel) connClick(kind, rest string, double bool) tea.Cmd {
	i := atoiSafe(rest)
	switch kind {
	case "ctab":
		m.connCat = rest == "cat"
		m.sel[navConns] = 0
	case "conn", "ccat":
		if m.sel[navConns] == i || double {
			m.sel[navConns] = i
			cmd, _ := m.connKey("enter")
			return cmd
		}
		m.sel[navConns] = i
	case "cbtn":
		cmd, _ := m.connKey(rest)
		return cmd
	}
	return nil
}

// openPresetPicker: choose a preset (type to filter), then its form.
func (m *tuiModel) openPresetPicker() {
	var items []menuItem
	for _, p := range connect.Catalog {
		p := p
		items = append(items, menuItem{p.Name + " · " + p.Desc, p.Transport, func(m *tuiModel) tea.Cmd { m.openPresetForm(p); return nil }})
	}
	m.modal = newMenu("Add a connector: pick a preset", items)
}

const secretHint = "the value, env:NAME or op://vault/item/field (never shown again)"

// presetForm fields; keys says what each value is.
func presetFields(p connect.PresetDef, id string) ([]field, []string) {
	fs := []field{textField("Id", id, "a-z, 0-9, _ -")}
	keys := []string{"id"}
	add := func(f field, key, hint string) {
		f.hint = hint
		fs, keys = append(fs, f), append(keys, key)
	}
	switch p.ID {
	case "custom-stdio":
		add(textField("Command", "", "npx -y some-mcp-server --flag"), "command", "the server's command line; <cwd> becomes the agent's folder")
		add(textField("Env", "", "K=V; K=V"), "env", "plain variables (not secret)")
		add(secretField("Secret env", "", "TOKEN=…; KEY=op://…"), "secrets", "K=V pairs: "+secretHint)
	case "custom-http":
		add(textField("URL", "", "https://example.com/mcp"), "url", "a streamable-HTTP MCP endpoint")
		add(secretField("Authorization", "", "Bearer …"), "header:Authorization", "the header's value (Bearer …), env:NAME or op://…; empty: no auth")
	}
	for _, f := range p.Fields {
		label := f.Label
		if f.Optional {
			label += " (optional)"
		}
		hint := f.Help
		if f.Secret {
			hint = strings.TrimSpace(hint + " · " + secretHint)
		}
		switch {
		case len(f.Options) > 0:
			add(selectField(label, f.Options, f.Default), "f:"+f.Key, hint)
		case f.Secret:
			add(secretField(label, "", f.Placeholder), "f:"+f.Key, hint)
		default:
			add(textField(label, f.Default, f.Placeholder), "f:"+f.Key, hint)
		}
	}
	if p.Transport == "rest" {
		add(textField("Methods", "", "POST, PATCH (empty: reads only)"), "methods", "methods allowed besides GET; * for all")
		add(textField("Extra hosts", "", "uploads.example.com"), "hosts", "other https hosts a full URL may name (comma separated)")
	}
	add(textField("Agents", "", "comma separated; empty: everyone"), "agents", "who may use it (Grants changes it later)")
	add(selectField("Access", []string{lvRead, lvFull}, lvRead), "access", "read-only: they may look, not change anything")
	return fs, keys
}

func splitList(s string) []string {
	var out []string
	for _, x := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' }) {
		if x = strings.TrimSpace(x); x != "" {
			out = append(out, x)
		}
	}
	return out
}

// pairs parses "K=V; K=V".
func pairs(s string) (map[string]string, error) {
	out := map[string]string{}
	for _, kv := range strings.Split(s, ";") {
		if kv = strings.TrimSpace(kv); kv == "" {
			continue
		}
		k, v, ok := strings.Cut(kv, "=")
		if !ok || strings.TrimSpace(k) == "" {
			return nil, fmt.Errorf("%q: want K=V", kv)
		}
		out[strings.TrimSpace(k)] = strings.TrimSpace(v)
	}
	return out, nil
}

func uniqueConnID(conns map[string]office.Connector, base string) string {
	id := strings.ReplaceAll(base, ".", "-")
	if _, ok := conns[id]; !ok {
		return id
	}
	for n := 2; ; n++ {
		if _, ok := conns[fmt.Sprintf("%s-%d", id, n)]; !ok {
			return fmt.Sprintf("%s-%d", id, n)
		}
	}
}

// openPresetForm: the values a preset needs, then save.
func (m *tuiModel) openPresetForm(p connect.PresetDef) {
	fs, keys := presetFields(p, uniqueConnID(m.d.Conns, strings.TrimPrefix(p.ID, "custom-")))
	title := "Add " + p.Name
	if p.Docs != "" {
		title += " · " + p.Docs
	}
	m.modal = newForm(title, fs, func(m *tuiModel, v []string) tea.Cmd {
		set := map[string]string{}
		var id string
		var agents, methods, hosts []string
		full := false
		var env, secrets map[string]string
		for i, k := range keys {
			val := strings.TrimSpace(v[i])
			var err error
			switch {
			case k == "id":
				id = val
			case k == "agents":
				agents = splitList(val)
			case k == "access":
				full = val == lvFull
			case k == "methods":
				methods = upperAll(splitList(val))
			case k == "hosts":
				hosts = splitList(val)
			case k == "env":
				env, err = pairs(val)
			case k == "secrets":
				secrets, err = pairs(val)
			case strings.HasPrefix(k, "f:"):
				set[k[2:]] = val
			default: // command, url, header:Authorization
				if val != "" {
					set[k] = val
				}
			}
			if err != nil {
				m.modal.err = err.Error()
				return nil
			}
		}
		if _, ok := m.d.Conns[id]; ok {
			m.modal.err = "connector " + id + " exists: pick another id"
			return nil
		}
		c, err := connect.FromPreset(p, set, agents)
		if err != nil {
			m.modal.err = err.Error()
			return nil
		}
		if !full {
			c.NewGrants()
		}
		for k, val := range env {
			if c.Env == nil {
				c.Env = map[string]string{}
			}
			c.Env[k] = val
		}
		for k, val := range secrets {
			if c.Env == nil {
				c.Env = map[string]string{}
			}
			c.Env[k] = val
			c.Secret = append(c.Secret, k)
		}
		c.Methods, c.Hosts = methods, hosts
		if err := checkConnector(m.h, id, c); err != nil {
			m.modal.err = err.Error()
			return nil
		}
		if c.Kind() == "rest" {
			if err := connect.CheckRest(c); err != nil {
				m.modal.err = err.Error()
				return nil
			}
		}
		m.connCat = false
		return m.run(func() statusMsg {
			c, _ := pinNew(c)
			if err := saveConnector(m.h, id, &c); err != nil {
				return failed("connector: " + err.Error())
			}
			state, detail := connect.State(c, connect.Status{}, false)
			if state != "ready" {
				return statusMsg{text: "connector " + id + " added, " + state + ": " + hive.Clean(detail, 120), reload: true}
			}
			return statusMsg{text: "connector " + id + " added; t tests it; agents get it on their next start", reload: true}
		})
	})
}

// openConnEdit: change values. A secret's box starts empty (its value is
// never shown; a reference is) and an empty box keeps it.
func (m *tuiModel) openConnEdit(id string, c office.Connector) {
	sec := c.SecretKeys()
	var fs []field
	var keys []string
	add := func(f field, key, hint string) {
		f.hint = hint
		fs, keys = append(fs, f), append(keys, key)
	}
	secretBox := func(label, cur, key string) {
		val, ph := "", "(not set)"
		switch {
		case connect.HasRef(cur):
			val = cur
		case cur != "":
			ph = "•••• set: leave empty to keep it"
		}
		add(secretField(label, val, ph), key, secretHint)
	}
	switch c.Kind() {
	case "rest":
		add(textField("Base URL", c.BaseURL, "https://api.example.com"), "base_url", "")
		add(selectField("Auth", []string{"bearer", "header", "basic", "github", "none"}, orDefaultStr(c.Auth, "none")), "auth", "")
		add(textField("Auth header", c.AuthHeader, "X-API-Key"), "auth_header", "for auth: header")
		secretBox("Token", c.Token, "secret:token")
		add(textField("Methods", strings.Join(c.Methods, ", "), "POST, PATCH (empty: reads only)"), "methods", "methods allowed besides GET; * for all")
		add(textField("Extra hosts", strings.Join(c.Hosts, ", "), "uploads.example.com"), "hosts", "")
	case "http":
		add(textField("URL", c.URL, "https://example.com/mcp"), "url", "")
		for _, k := range sortedMapKeys(c.Headers) {
			secretBox("Header "+k, c.Headers[k], "secret:"+k)
		}
		if len(c.Headers) == 0 {
			secretBox("Header Authorization", "", "secret:Authorization")
		}
	default:
		add(textField("Command", strings.Join(append([]string{c.Command}, c.Args...), " "), ""), "command", "")
		var plain []string
		for _, k := range sortedMapKeys(c.Env) {
			if sec[k] {
				secretBox(k, c.Env[k], "secret:"+k)
			} else {
				plain = append(plain, k+"="+c.Env[k])
			}
		}
		add(textField("Env", strings.Join(plain, "; "), "K=V; K=V"), "env", "plain variables (not secret)")
		add(secretField("New secret env", "", "TOKEN=…; KEY=op://…"), "newsecrets", "K=V pairs: "+secretHint)
	}
	m.modal = newForm("Edit "+hive.Clean(id, 40), fs, func(m *tuiModel, v []string) tea.Cmd {
		c := c
		set := map[string]string{}
		for i, k := range keys {
			val := strings.TrimSpace(v[i])
			switch {
			case strings.HasPrefix(k, "secret:"):
				if val != "" {
					set[k[7:]] = val
				}
			case k == "methods":
				c.Methods = upperAll(splitList(val))
			case k == "hosts":
				c.Hosts = splitList(val)
			case k == "env", k == "newsecrets":
				p, err := pairs(val)
				if err != nil {
					m.modal.err = err.Error()
					return nil
				}
				if k == "env" {
					for ek := range c.Env {
						if _, keep := p[ek]; !sec[ek] && !keep {
							delete(c.Env, ek)
						}
					}
				}
				for ek, ev := range p {
					if c.Env == nil {
						c.Env = map[string]string{}
					}
					c.Env[ek] = ev
					if k == "newsecrets" && !containsStr(c.Secret, ek) {
						c.Secret = append(c.Secret, ek)
					}
				}
			default:
				set[k] = val
			}
		}
		if c.Kind() == "http" {
			for k, val := range set {
				if k != "url" {
					if c.Headers == nil {
						c.Headers = map[string]string{}
					}
					c.Headers[k] = val
					delete(set, k)
				}
			}
		}
		if err := applyEdit(&c, set); err != nil {
			m.modal.err = err.Error()
			return nil
		}
		if err := checkConnector(m.h, id, c); err != nil {
			m.modal.err = err.Error()
			return nil
		}
		if c.Kind() == "rest" {
			if err := connect.CheckRest(c); err != nil {
				m.modal.err = err.Error()
				return nil
			}
		}
		return m.run(func() statusMsg {
			if err := saveConnector(m.h, id, &c); err != nil {
				return failed("connector: " + err.Error())
			}
			return statusMsg{text: "connector " + id + " updated; t tests it", reload: true}
		})
	})
}

// Grant levels in the forms.
const (
	lvNone = "-"
	lvRead = "read-only"
	lvFull = "read and write"
)

func levelLabel(l string) string {
	return map[string]string{office.AccessRead: lvRead, office.AccessFull: lvFull, office.AccessNone: lvNone}[l]
}

// openConnGrants: what everyone and each agent may do with the connector.
func (m *tuiModel) openConnGrants(id string, c office.Connector) {
	members := m.h.Members()
	sort.Strings(members)
	opts := []string{lvNone, lvRead, lvFull}
	star := lvNone
	if c.Everyone() {
		star = levelLabel(office.AccessFull)
		if c.Access["*"] != "" {
			star = lvRead
		}
	}
	f := selectField("Everyone", opts, star)
	f.hint = "every agent, also the ones hired later"
	fs := []field{f}
	for _, a := range members {
		cur := levelLabel(c.Level(a))
		if cur == star {
			cur = lvNone
		}
		f := selectField(a, opts, cur)
		f.hint = "- : what Everyone has"
		fs = append(fs, f)
	}
	m.modal = newForm("Grants: who may use "+hive.Clean(id, 40), fs, func(m *tuiModel, v []string) tea.Cmd {
		c := c
		level := map[string]string{lvRead: office.AccessRead, lvFull: office.AccessFull}
		c.Agents, c.Access = nil, nil
		if v[0] != lvNone {
			c.SetLevel("*", level[v[0]])
		}
		for i, a := range members {
			l := level[v[i+1]]
			if l == "" {
				continue
			}
			if v[0] == lvNone {
				c.Agents = append(c.Agents, a)
			}
			if v[i+1] != v[0] {
				c.SetLevel(a, l)
			}
		}
		if v[0] == lvNone && len(c.Agents) == 0 {
			c.Agents = []string{"-"}
		}
		return m.run(func() statusMsg {
			if err := saveConnector(m.h, id, &c); err != nil {
				return failed("connector: " + err.Error())
			}
			return statusMsg{text: id + " granted to " + grantText(c) + "; agents get it on their next start", reload: true}
		})
	})
}

func (m *tuiModel) removeConnector(id string) {
	m.modal = newConfirm("Remove connector", "Remove connector "+hive.Clean(id, 40)+"? Agents lose it on their next start.", func(m *tuiModel) tea.Cmd {
		return m.run(func() statusMsg {
			if err := saveConnector(m.h, id, nil); err != nil {
				return failed("connector: " + err.Error())
			}
			return statusMsg{text: "connector " + id + " removed", reload: true}
		})
	})
}

// openConnector: the add flow (palette, legacy callers).
func (m *tuiModel) openConnector() { m.openPresetPicker() }

func connStatePill(s string) string {
	switch s {
	case "reachable":
		return fg(colSuccess).Render("● reachable")
	case "ready":
		return stCream.Render("○ ready")
	case "failing":
		return fg(colBlocked).Render("✗ failing")
	}
	return fg(colWorking).Render("! needs secret")
}

// viewConns draws the Connectors view.
func (m *tuiModel) viewConns(x0, y0, w, h int) []string {
	cw := w - 4
	ids := m.connIDs()
	m.sel[navConns] = clampInt(m.sel[navConns], 0, max(m.connLen()-1, 0))
	tab := func(label string, on bool) string {
		if on {
			return stNavOn.Render(" " + label + " ")
		}
		return stNav.Render(" " + label + " ")
	}
	t1 := tab(fmt.Sprintf("Installed · %d", len(ids)), !m.connCat)
	t2 := tab(fmt.Sprintf("Catalog · %d", len(connect.Catalog)), m.connCat)
	m.z.add(x0+2, y0+1, vw(t1), 1, "ctab:inst")
	m.z.add(x0+2+vw(t1)+1, y0+1, vw(t2), 1, "ctab:cat")
	body := []string{t1 + " " + t2 + stFaint.Render("  v switches"), ""}
	var btns []btnSpec
	sel := m.sel[navConns]
	var detail []string
	if !m.connCat {
		btns = []btnSpec{{"n", "Add", "cbtn:n", true}}
		if len(ids) == 0 {
			body = append(body, stCream.Bold(true).Render("No connectors yet."), "")
			for _, l := range wrapText("They give agents tools outside this machine: GitHub, Linear, Slack, Notion, Sentry, Postgres, REST APIs… Pick one from the catalog, give its key, and choose who may use it.", cw, 0) {
				body = append(body, stDim.Render(l))
			}
		} else {
			btns = append(btns, btnSpec{"e", "Edit", "cbtn:e", false}, btnSpec{"g", "Grants", "cbtn:g", false},
				btnSpec{"t", "Test", "cbtn:t", false}, btnSpec{"u", "Version", "cbtn:u", false}, btnSpec{"d", "Remove", "cbtn:d", false})
			body = append(body, stFaint.Render("  "+fit("ID", 18)+fit("KIND", 7)+fit("STATE", 16)+fit("AGENTS", 18)+"TARGET"))
		}
		btns = append(btns, btnSpec{"v", "Catalog", "cbtn:v", false})
		if id, c, ok := m.selConn(); ok {
			detail = connectorDetail(m.h, id, c)
		}
	} else {
		btns = []btnSpec{{"⏎", "Add this", "cbtn:enter", true}, {"v", "Installed", "cbtn:v", false}}
		body = append(body, stFaint.Render("  "+fit("PRESET", 21)+fit("TYPE", 7)+fit("NAME", 28)+"NEEDS"))
		if sel < len(connect.Catalog) {
			p := connect.Catalog[sel]
			detail = []string{p.Name + " · " + p.Desc}
			for _, f := range p.Fields {
				s := "  " + f.Key
				if f.Secret {
					s += " (secret)"
				}
				if f.Optional {
					s += " (optional)"
				}
				detail = append(detail, s+": "+f.Help)
			}
			if p.Docs != "" {
				detail = append(detail, "  docs: "+p.Docs)
			}
			if p.Transport == "stdio" && p.Command != "" {
				detail = append(detail, "  runs: "+strings.Join(append([]string{p.Command}, p.Args...), " "))
			}
		}
	}
	bl, zs := flowButtons(btns, cw)
	detailH := min(len(detail), max(h/3, 4))
	room := h - 2 - len(body) - len(bl) - 2 - detailH
	n := m.connLen()
	top := listTop(sel, n, room)
	for i := top; i < min(top+room, n); i++ {
		var line, zid string
		if !m.connCat {
			c := m.d.Conns[ids[i]]
			st := m.d.ConnStates[ids[i]]
			line = "  " + stGold.Render(fit(hive.Clean(ids[i], 32), 18)) + fit(c.Kind(), 7) + fit(connStatePill(st.state), 16) +
				stDim.Render(fit(hive.Clean(grantText(c), 60), 18)) + hive.Clean(connectorTarget(c), 300)
			zid = "conn:" + itoa(i)
		} else {
			p := connect.Catalog[i]
			var need []string
			for _, f := range p.Fields {
				if !f.Optional {
					need = append(need, f.Key)
				}
			}
			mark := "  "
			for _, c := range m.d.Conns {
				if c.Preset == p.ID {
					mark = fg(colSuccess).Render("✓ ")
				}
			}
			line = mark + stGold.Render(fit(p.ID, 21)) + fit(p.Transport, 7) + fit(p.Name, 28) + stDim.Render(orDefaultStr(strings.Join(need, " "), "nothing"))
			zid = "ccat:" + itoa(i)
		}
		if i == sel {
			line = selLine(line, cw)
		}
		m.z.add(x0+1, y0+1+len(body), w-2, 1, zid)
		body = append(body, line)
	}
	m.z.add(x0, y0+3, w, room+1, "scroll:list")
	for len(body) < h-2-len(bl)-1-detailH-1 {
		body = append(body, "")
	}
	if detailH > 0 {
		body = append(body, stFaint.Render(strings.Repeat("─", cw)))
		for _, l := range detail[:detailH] {
			body = append(body, stDim.Render(clip(l, cw)))
		}
	}
	body = append(body, "")
	m.addZones(x0+2, y0+1+len(body), zs)
	body = append(body, bl...)
	return panel("Connectors", w, h, body, true, 1)
}
