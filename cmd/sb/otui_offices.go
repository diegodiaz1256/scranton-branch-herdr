package main

// Offices in the TUI: the picker (which one is open, how many agents, its
// project, last use), and its dialogs to open, create, close, export and
// import one. It is a dialog over the dashboard (O) and the whole of the
// Office: open popup. One office runs at a time: opening another asks to
// close the running one first.

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
	"scranton-branch-herdr/internal/transfer"
)

// officesMsg is the picker's list; live is the office that is open.
type officesMsg struct {
	list []hive.OfficeInfo
	live string
}

// officeMsg: an office was opened (h nil: it could not be).
type officeMsg struct {
	h    *hive.Hive
	text string
	err  error
}

// appOfficesMsg: the Scranton Branch app's offices on this machine.
type appOfficesMsg struct{ list []transfer.AppOffice }

type officesView struct {
	officesMsg
	sel    int
	loaded bool
}

func loadOffices(c *herdr.Client) officesMsg {
	s := office.Session(c)
	o := officesMsg{list: hive.ListOffices(s), live: office.LiveOffice(c)}
	if o.live == "" {
		o.live = hive.ActiveOffice(s, c.ServerID())
	}
	return o
}

// backToOffices is where Esc goes from the picker's own dialogs.
func backToOffices(m *tuiModel) { m.showOffices("") }

// openOffices shows the picker and reads the list.
func (m *tuiModel) openOffices(note string) tea.Cmd {
	m.showOffices(note)
	c := m.c
	if c == nil {
		return nil
	}
	return func() tea.Msg { return loadOffices(c) }
}

func (m *tuiModel) showOffices(note string) {
	md := &modal{kind: mCustom, title: "Offices", wide: 100, tag: "offices", err: note}
	md.body = (*tuiModel).officesBody
	md.onKey = (*tuiModel).officesKey
	md.onHit = func(m *tuiModel, id string, double bool) tea.Cmd {
		kind, rest, _ := strings.Cut(id, ":")
		if kind == "ob" {
			return m.officesKey(rest)
		}
		i := atoiSafe(rest)
		if kind == "of" && m.off.sel == i && double {
			return m.officesKey("enter")
		}
		if kind == "of" {
			m.off.sel = i
		}
		return nil
	}
	m.modal = md
}

func (m *tuiModel) selOffice() *hive.OfficeInfo {
	if i := m.off.sel; i >= 0 && i < len(m.off.list) {
		return &m.off.list[i]
	}
	return nil
}

// tilde shortens the home folder.
func tilde(p string) string {
	if home, _ := os.UserHomeDir(); home != "" && (p == home || strings.HasPrefix(p, home+"/")) {
		return "~" + p[len(home):]
	}
	return p
}

// clipLeft cuts a path at its start: its end says which one it is.
func clipLeft(s string, w int) string {
	if strWidth(s) <= w {
		return s
	}
	rs := []rune(s)
	for len(rs) > 0 && strWidth(string(rs)) > w-1 {
		rs = rs[1:]
	}
	return "…" + string(rs)
}

func (m *tuiModel) officesBody(cw, room int) ([]string, []bz) {
	md := m.modal
	specs := []btnSpec{{"n", "New office", "ob:n", false}, {"i", "Import", "ob:i", false}}
	o := m.selOffice()
	if o != nil {
		specs = append([]btnSpec{{"⏎", "Open", "ob:enter", true}}, specs...)
		if o.Name == m.off.live {
			specs = append(specs, btnSpec{"c", "Close", "ob:c", false})
		}
		specs = append(specs, btnSpec{"e", "Export", "ob:e", false})
	} else {
		specs[0].primary = true
	}
	btns, bzs := flowButtons(append(specs, btnSpec{"Esc", "Cancel", "cancel", false}), cw)
	var body []string
	var zs []bz
	if md.err != "" {
		for _, l := range wrapText(hive.Clean(md.err, 600), cw, 4) {
			body = append(body, fg(colBlocked).Bold(true).Render(l))
		}
		body = append(body, "")
	}
	switch {
	case !m.off.loaded:
		body = append(body, stDim.Render("reading the offices…"))
	case len(m.off.list) == 0:
		body = append(body, "", stCream.Bold(true).Render("No offices yet."), "")
		for _, l := range wrapText("An office is one project with its own orchestrator, agents, mail and memory. Create one for a folder you work in, or import one from the Scranton Branch app.", cw, 0) {
			body = append(body, stDim.Render(l))
		}
	default:
		pw := max(cw-2-18-10-8-9, 0)
		if cw < 66 {
			pw = 0
		}
		body = append(body, stFaint.Render("  "+fit("OFFICE", 18)+fit("STATE", 10)+fit("AGENTS", 8)+fit("USED", 9)+clip("PROJECT", pw)))
		n := max(room-len(btns)-len(body)-3, 2)
		if !m.solo {
			n = min(n, 12)
		}
		top := listTop(m.off.sel, len(m.off.list), n)
		for i := top; i < min(top+n, len(m.off.list)); i++ {
			of := m.off.list[i]
			state := stDim.Render(fit("closed", 10))
			if of.Name == m.off.live {
				state = fg(colSuccess).Bold(true).Render(fit("● open", 10))
			}
			used := orDefaultStr(strings.TrimSuffix(since(of.LastUsed, m.clock), " ago"), "never")
			line := "  " + stCream.Bold(true).Render(fit(clip(hive.Clean(of.Name, 32), 17), 18)) + state + fit(itoa(of.Agents), 8) +
				stDim.Render(fit(used, 9)+clipLeft(hive.Clean(tilde(of.Project), 300), pw))
			if i == m.off.sel {
				line = selLine(line, cw)
			}
			zs = append(zs, bz{len(body), 0, cw, "of:" + itoa(i)})
			body = append(body, line)
		}
		if pw == 0 && o != nil {
			body = append(body, "", stDim.Render("project  "+clipLeft(hive.Clean(tilde(orDefaultStr(o.Project, "(none)")), 300), cw-9)))
		}
	}
	for m.solo && len(body) < room-len(btns)-1 {
		body = append(body, "")
	}
	body = append(body, "")
	for _, z := range bzs {
		z.line += len(body)
		zs = append(zs, z)
	}
	return append(body, btns...), zs
}

func (m *tuiModel) officesKey(k string) tea.Cmd {
	n := len(m.off.list)
	o := m.selOffice()
	switch k {
	case "up", "k":
		m.off.sel = max(m.off.sel-1, 0)
	case "down", "j":
		m.off.sel = min(m.off.sel+1, max(n-1, 0))
	case "home", "g":
		m.off.sel = 0
	case "end", "G":
		m.off.sel = max(n-1, 0)
	case "q":
		m.closeModal()
	case "n", "+":
		m.openNewOffice()
	case "i":
		return m.openImport()
	case "enter":
		if o != nil {
			return m.askOpenOffice(o.Name, "", true)
		}
		if m.off.loaded {
			m.openNewOffice()
		}
	case "c":
		if o != nil && o.Name == m.off.live {
			m.confirmCloseOffice(o.Name)
		}
	case "e":
		if o != nil {
			m.openExport(o.Name)
		}
	default:
		if len(k) == 1 && k[0] >= '1' && k[0] <= '9' && int(k[0]-'1') < n {
			m.off.sel = int(k[0] - '1')
		}
	}
	return nil
}

// askOpenOffice opens an office, after asking about the one that runs.
func (m *tuiModel) askOpenOffice(name, project string, god bool) tea.Cmd {
	live := m.off.live
	if live == "" || live == name {
		m.modal = nil
		return m.soloBusy(m.openOfficeCmd("", name, project, god))
	}
	cl, cn := hive.Clean(live, 32), hive.Clean(name, 32)
	m.modal = newConfirm("Open "+cn, cl+" is open, and one office runs at a time. Close it and open "+cn+"? The agents of "+cl+
		" stop; its folders, mail and memory stay.", func(m *tuiModel) tea.Cmd { return m.openOfficeCmd(live, name, project, god) })
	m.modal.ok = "Switch"
	m.modal.back = backToOffices
	return nil
}

func (m *tuiModel) openOfficeCmd(closing, name, project string, god bool) tea.Cmd {
	if m.h != nil && m.h.Name() == name && m.off.live == name && project == "" && !m.solo {
		m.status = name + " is the office shown"
		return nil
	}
	m.status = "opening " + name + "…"
	if god {
		m.status = "opening " + name + ": its orchestrator starts…"
	}
	c, ws := m.c, m.ctx.WorkspaceID
	return func() tea.Msg {
		if closing != "" {
			if _, err := office.CloseOffice(c, &hive.Hive{Root: hive.OfficeRoot(office.Session(c), closing)}); err != nil {
				return officeMsg{err: fmt.Errorf("close %s: %w", closing, err)}
			}
		}
		h, msg, err := openOffice(c, name, project, ws, god)
		return officeMsg{h: h, text: msg, err: err}
	}
}

// opened: the view goes to the office (even when its orchestrator did not
// start: the status says why, and the agents view offers to start it).
func (m *tuiModel) opened(msg officeMsg) tea.Cmd {
	m.busy = false
	if msg.h == nil {
		m.status, m.bad = "office not opened: "+msg.err.Error(), true
		return m.openOffices(m.status)
	}
	m.h = msg.h
	m.gen++
	m.ld, m.loading = newLoader(m.c, msg.h), false
	m.d = tuiData{Session: msg.h.Name()}
	m.sel = [nNav]int{}
	m.memLoaded, m.convOpen, m.replying, m.loadedOnce = false, false, false, false
	m.previews = map[string]preview{}
	m.sk = skillsView{}
	m.off.loaded = false
	m.status, m.bad = "office "+msg.h.Name()+" is open: "+msg.text, false
	if msg.err != nil {
		m.status, m.bad = "office "+msg.h.Name()+" is open, but "+msg.err.Error(), true
	}
	load := m.reload()
	if !m.solo {
		return tea.Batch(load, m.setNav(m.nav))
	}
	// The popup goes on with what the human wanted when it had no office.
	then := m.then
	m.then = ""
	switch then {
	case "hire", "message-god", "memory", "connectors", "manage", "review-hires", "status", "inbox":
		m.mode, m.solo = then, then == "hire" || then == "message-god"
		return tea.Batch(load, m.start(then, ""))
	case "dashboard":
		_ = os.Setenv("SB_OFFICE", m.h.Name())
		m.after = then
	}
	m.toast(m.status)
	return tea.Quit
}

func (m *tuiModel) openNewOffice() {
	base := m.ctx.cwd()
	folder, name := "", ""
	if home, _ := os.UserHomeDir(); base != home {
		folder = tilde(base)
		if n := transfer.Slug(filepath.Base(base)); hive.NameRe.MatchString(n) && (m.c == nil || !hive.OfficeExists(office.Session(m.c), n)) {
			name = n
		}
	}
	fields := []field{textField("Name", name, "a-z, 0-9, _ - (up to 32)"), textField("Project folder", folder, "~/code/my-project"),
		toggleField("Start it now", true, "its orchestrator starts in a pane of its own")}
	fields[1].hint = "Where its agents work. ~ is your home folder."
	m.modal = newForm("New office", fields, func(m *tuiModel, v []string) tea.Cmd {
		bad := func(i int, s string) tea.Cmd { m.modal.err = s; m.modal.focusField(i); return nil }
		if !hive.NameRe.MatchString(v[0]) {
			return bad(0, "Name: start with a lowercase letter, then a-z, 0-9, _ or - (32 at most).")
		}
		if m.c != nil && hive.OfficeExists(office.Session(m.c), v[0]) {
			return bad(0, "There is an office called "+v[0]+" already. Pick another name, or open it from the list.")
		}
		if v[1] == "" {
			return bad(1, "Give the folder its agents work in.")
		}
		dir := expandPath(v[1], base)
		if !isDir(dir) {
			return bad(1, dir+" is not a folder.")
		}
		return m.askOpenOffice(v[0], dir, v[2] == "y")
	})
	m.modal.ok = "Create"
	m.modal.back = backToOffices
}

func (m *tuiModel) confirmCloseOffice(name string) {
	cn := hive.Clean(name, 32)
	m.modal = newConfirm("Close "+cn, "Close office "+cn+"? Its agents stop; folders, mail and memory stay. Nothing of it starts until you open it again.", func(m *tuiModel) tea.Cmd {
		c := m.c
		return m.run(func() statusMsg {
			stopped, err := office.CloseOffice(c, &hive.Hive{Root: hive.OfficeRoot(office.Session(c), name)})
			if err != nil {
				return failed("close " + name + ": " + err.Error())
			}
			return statusMsg{text: fmt.Sprintf("office %s closed, %d agent(s) stopped", name, len(stopped)), reload: true}
		})
	})
	m.modal.ok = "Close it"
	m.modal.back = backToOffices
}

func (m *tuiModel) openExport(name string) {
	f := textField("File", "~/"+name+transfer.Ext, "")
	f.hint = "One file with its agents, mail, tasks, memory, skills and connectors. Secret values stay out."
	m.modal = newForm("Export "+hive.Clean(name, 32), []field{f}, func(m *tuiModel, v []string) tea.Cmd {
		file := expandPath(v[0], m.ctx.cwd())
		if file != "" && isDir(file) {
			file = filepath.Join(file, name+transfer.Ext)
		}
		switch _, err := os.Lstat(file); {
		case file == "":
			m.modal.err = "Give a file name."
		case err == nil:
			m.modal.err = tilde(file) + " exists: give another name."
		case !isDir(filepath.Dir(file)):
			m.modal.err = tilde(filepath.Dir(file)) + " is not a folder."
		}
		if m.modal.err != "" {
			return nil
		}
		m.status = "exporting " + name + "…"
		s := office.Session(m.c)
		return m.run(func() statusMsg {
			man, warns, err := exportOffice(s, name, file)
			if err != nil {
				return failed("export: " + err.Error())
			}
			lines := []string{fmt.Sprintf("Office **%s** (%d agents) is in `%s`.", name, len(man.Agents), tilde(file))}
			if len(man.RequiredSecrets) > 0 {
				lines = append(lines, "", "## Secrets left out", "Set them where you import it: "+strings.Join(man.RequiredSecrets, ", "))
			}
			return statusMsg{text: "exported to " + tilde(file), report: newReport("Exported "+name, lines, warns)}
		})
	})
	m.modal.ok = "Export"
	m.modal.back = backToOffices
}

// newReport is a result worth reading: the outcome, then the notes. Esc
// goes back to the picker.
func newReport(title string, lines, notes []string) *modal {
	if len(notes) > 0 {
		lines = append(lines, "", "## Notes")
		for _, n := range notes {
			lines = append(lines, "- "+n)
		}
	}
	md := newText(title, nil)
	md.draw = func(_ *tuiModel, w int) []string { return mdLines(strings.Join(lines, "\n"), w) }
	md.back = backToOffices
	return md
}

// openImport: a file, or one of the app's offices on this machine (they
// are looked up meanwhile, which may read a Windows drive).
func (m *tuiModel) openImport() tea.Cmd {
	m.modal = newMenu("Import an office from", m.importItems(nil, m.c == nil))
	m.modal.tag = "import"
	m.modal.back = backToOffices
	if m.c == nil {
		return nil
	}
	return func() tea.Msg { return appOfficesMsg{transfer.ListAppOffices()} }
}

func (m *tuiModel) importItems(list []transfer.AppOffice, loaded bool) []menuItem {
	items := []menuItem{{"A " + transfer.Ext + " file, or an app office folder…", "", func(m *tuiModel) tea.Cmd { m.openImportForm(nil); return nil }}}
	for _, o := range list {
		t := fmt.Sprintf("App office %s · %d agent(s) · %s", hive.Clean(o.Name, 32), o.Agents, hive.Clean(tilde(o.Local), 80))
		items = append(items, menuItem{t, strings.TrimSuffix(since(o.LastUsed, m.clock), " ago"), func(m *tuiModel) tea.Cmd { m.openImportForm(&o); return nil }})
	}
	if !loaded {
		items = append(items, menuItem{"(looking for the app's offices on this machine…)", "", func(m *tuiModel) tea.Cmd { return m.openImport() }})
	}
	return items
}

func (m *tuiModel) openImportForm(app *transfer.AppOffice) {
	title, from, hint := "Import an office", "", "An exported file, or the folder of an app office."
	if app != nil {
		title, from, hint = "Import "+hive.Clean(app.Name, 32)+" from the app", app.Local, "Read only: the app's office stays as it is."
	}
	fields := []field{textField("From", from, "~/office"+transfer.Ext), textField("Name", "", "empty: the name it has"),
		textField("Project folder", "", "empty: the one it has, mapped to this machine")}
	fields[0].hint = hint
	m.modal = newForm(title, fields, func(m *tuiModel, v []string) tea.Cmd {
		bad := func(i int, s string) tea.Cmd { m.modal.err = s; m.modal.focusField(i); return nil }
		from := expandPath(v[0], m.ctx.cwd())
		if _, err := os.Stat(from); from == "" || err != nil {
			return bad(0, orDefaultStr(tilde(from), "From")+": no such file or folder.")
		}
		s := office.Session(m.c)
		if v[1] != "" && !hive.NameRe.MatchString(v[1]) {
			return bad(1, "Name: start with a lowercase letter, then a-z, 0-9, _ or - (32 at most).")
		}
		if v[1] != "" && hive.OfficeExists(s, v[1]) {
			return bad(1, "There is an office called "+v[1]+" already.")
		}
		if v[2] != "" {
			if v[2] = expandPath(v[2], m.ctx.cwd()); !isDir(v[2]) {
				return bad(2, v[2]+" is not a folder.")
			}
		}
		src := app
		if app != nil && from != app.Local {
			src = nil // another folder was typed
		}
		m.status = "importing…"
		opts := transfer.ImportOpts{Session: s, Name: v[1], Project: v[2]}
		return m.run(func() statusMsg {
			res, warns, err := importOffice(src, from, opts)
			if err != nil {
				return failed("import: " + err.Error())
			}
			lines := []string{fmt.Sprintf("Office **%s** is here with %d agents, all stopped.", res.Office, len(res.Agents))}
			for _, a := range sortedMapKeys(res.Agents) {
				if b := res.Agents[a]; a != b {
					lines = append(lines, "- "+a+" is now `"+b+"`")
				}
			}
			if len(res.RequiredSecrets) > 0 {
				lines = append(lines, "", "## Secrets to set here", strings.Join(res.RequiredSecrets, ", "), "", "In Connectors, `e` on each one.")
			}
			md := newReport("Imported "+res.Office, lines, append(warns, res.Warnings...))
			md.btns = []modalBtn{{"o", "Open it", true, func(m *tuiModel) tea.Cmd { return m.askOpenOffice(res.Office, "", true) }}}
			return statusMsg{text: "imported " + res.Office, report: md}
		})
	})
	m.modal.ok = "Import"
	m.modal.back = backToOffices
	if app != nil {
		m.modal.focusField(1)
	}
}
