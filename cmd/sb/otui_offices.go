package main

// Offices in the TUI: the picker (which one is open, how many agents, its
// project, last use), and its dialogs to open, create, close, export and
// import one, and to rename a closed one. It is a dialog over the dashboard (O) and the whole of the
// Office: open popup. Several offices run side by side: opening another
// while one runs asks whether it keeps running.

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
	"scranton-branch-herdr/internal/transfer"
)

// officesMsg is the picker's list; running are the offices open (or with
// agents running) in this herdr server, active the one opened last.
type officesMsg struct {
	list    []hive.OfficeInfo
	running []string
	active  string
}

// isRunning: does the office run in this herdr server?
func (o officesMsg) isRunning(name string) bool { return slices.Contains(o.running, name) }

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
	return officesMsg{list: hive.ListOffices(s), running: office.RunningOffices(c), active: hive.ActiveOffice(s, c.ServerID())}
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
	if w <= 0 {
		return ""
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
		if m.off.isRunning(o.Name) {
			specs = append(specs, btnSpec{"c", "Close", "ob:c", false})
		}
		if o.Name != hive.DefaultOffice {
			specs = append(specs, btnSpec{"r", "Rename", "ob:r", false})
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
		nw, sw, aw := 18, 10, 8
		if cw < 50 {
			nw, sw, aw = 14, 8, 7
		}
		pw := max(cw-2-nw-sw-aw-9, 0)
		if cw < 66 {
			pw = 0
		}
		body = append(body, stFaint.Render("  "+fit("OFFICE", nw)+fit("STATE", sw)+fit("AGENTS", aw)+fit("USED", 9)+clip("PROJECT", pw)))
		n := max(room-len(btns)-len(body)-3, 2)
		if !m.solo {
			n = min(n, 12)
		}
		top := listTop(m.off.sel, len(m.off.list), n)
		for i := top; i < min(top+n, len(m.off.list)); i++ {
			of := m.off.list[i]
			state := stDim.Render(fit("closed", sw))
			if m.off.isRunning(of.Name) {
				state = fg(colSuccess).Bold(true).Render(fit("● running", sw))
			}
			used := orDefaultStr(strings.TrimSuffix(since(of.LastUsed, m.clock), " ago"), "never")
			line := "  " + stCream.Bold(true).Render(fit(clip(hive.Clean(of.Name, 32), nw-1), nw)) + state + fit(itoa(of.Agents), aw) +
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
		if o != nil && m.off.isRunning(o.Name) {
			m.confirmCloseOffice(o.Name)
		}
	case "e":
		if o != nil {
			m.openExport(o.Name)
		}
	case "r", "R":
		if o != nil {
			m.openRenameOffice(o.Name)
		}
	default:
		if len(k) == 1 && k[0] >= '1' && k[0] <= '9' && int(k[0]-'1') < n {
			m.off.sel = int(k[0] - '1')
		}
	}
	return nil
}

// switchFrom is the running office that opening name would replace: the
// one shown, else the one opened last, else the last running; "" when no
// other office runs.
func (m *tuiModel) switchFrom(name string) string {
	var others []string
	for _, n := range m.off.running {
		if n != name {
			others = append(others, n)
		}
	}
	switch {
	case len(others) == 0:
		return ""
	case m.h != nil && slices.Contains(others, m.h.Name()):
		return m.h.Name()
	case slices.Contains(others, m.off.active):
		return m.off.active
	}
	return others[len(others)-1]
}

// askOpenOffice opens an office. When another one runs, it asks first:
// keep it running (the default), close it, or cancel.
func (m *tuiModel) askOpenOffice(name, project string, god bool) tea.Cmd {
	live := m.switchFrom(name)
	if live == "" {
		return m.openChecked("", name, project, god)
	}
	m.modal = newSwitchOffice(live, name, project, god)
	return nil
}

// newSwitchOffice is the three-way question before opening name while live
// runs: ⏎ keeps live running and opens name, c closes live first, Esc
// goes back to the list.
func newSwitchOffice(live, name, project string, god bool) *modal {
	cl, cn := hive.Clean(live, 32), hive.Clean(name, 32)
	keep := func(m *tuiModel) tea.Cmd { return m.openChecked("", name, project, god) }
	closeIt := func(m *tuiModel) tea.Cmd { return m.openChecked(live, name, project, god) }
	md := &modal{kind: mCustom, title: "Open " + cn, wide: 90, tag: "switch-office"}
	md.body = func(m *tuiModel, cw, room int) ([]string, []bz) {
		var body []string
		for _, l := range wrapText(cl+" is running. Keep it running and open "+cn+" next to it, in a workspace of its own? Or close "+cl+
			" first: its agents stop; its folders, mail and memory stay.", cw, 0) {
			body = append(body, stCream.Render(l))
		}
		body = append(body, "")
		btns, zs := flowButtons([]btnSpec{{"⏎", "Keep " + cl + " running and open " + cn, "sw:keep", true},
			{"c", "Close " + cl + " and open " + cn, "sw:close", false}, {"Esc", "Cancel", "cancel", false}}, cw)
		for i := range zs {
			zs[i].line += len(body)
		}
		return append(body, btns...), zs
	}
	md.onKey = func(m *tuiModel, k string) tea.Cmd {
		switch k {
		case "enter", "k", "y":
			return keep(m)
		case "c":
			return closeIt(m)
		case "q", "n":
			m.closeModal()
		}
		return nil
	}
	md.onHit = func(m *tuiModel, id string, _ bool) tea.Cmd {
		switch id {
		case "sw:keep":
			return keep(m)
		case "sw:close":
			return closeIt(m)
		case "cancel":
			m.closeModal()
		}
		return nil
	}
	md.back = backToOffices
	return md
}

func (m *tuiModel) openOfficeCmd(closing, name, project string, god bool, tabs string) tea.Cmd {
	if m.h != nil && m.h.Name() == name && m.off.isRunning(name) && project == "" && !m.solo {
		m.status = name + " is the office shown"
		return nil
	}
	m.status = "opening " + name + "…"
	if god {
		m.status = "opening " + name + ": its orchestrator starts…"
	}
	if closing != "" {
		m.status = "closing " + closing + ", " + m.status
	}
	s, j := office.Session(m.c), job{Do: "open", Closing: closing, Name: name, Project: project, WS: m.ctx.WorkspaceID, God: god, Tabs: tabs, Focus: m.solo && (m.then == "" || m.then == "open")}
	return m.jobs.track(func() tea.Msg {
		text, err := j.detached()
		msg := officeMsg{text: text, err: err}
		if !strings.HasPrefix(fmt.Sprint(err), "office not opened") && hive.OfficeExists(s, name) {
			msg.h, _ = hive.Open(hive.OfficeRoot(s, name))
		}
		return msg
	})
}

// outcome is what happened, in a line.
func (o officeMsg) outcome() string {
	if o.err != nil {
		return o.err.Error()
	}
	return o.text
}

// opened: the view goes to the office (even when its orchestrator did not
// start: the status says why, and the agents view offers to start it).
func (m *tuiModel) opened(msg officeMsg) tea.Cmd {
	m.busy = false
	if msg.h == nil {
		m.status, m.bad = msg.outcome(), true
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
	m.status, m.bad = msg.outcome(), msg.err != nil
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
	if ts := transfer.Templates(); len(ts) > 0 {
		names := []string{"none"}
		for _, t := range ts {
			names = append(names, t.Name)
		}
		fields = append(fields, withHint(selectField("Template", names, "none"), "policy, models, connectors, git rules and settings of another office (sb office template save)"))
	}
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
		if len(v) > 3 && v[3] != "none" && m.c != nil {
			notes, err := newFromTemplate(office.Session(m.c), v[0], dir, v[3])
			if err != nil {
				return bad(3, err.Error())
			}
			if len(notes) > 0 {
				m.modal = newConfirm("Office "+v[0]+" is set up", "Left for you: "+strings.Join(notes, " · "), func(m *tuiModel) tea.Cmd {
					return m.askOpenOffice(v[0], dir, v[2] == "y")
				})
				m.modal.ok = "Open it"
				return nil
			}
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
			return jobStatus(job{Do: "close", Root: hive.OfficeRoot(office.Session(c), name)})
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
		textField("Project folder", "", "empty: the one it has, mapped to this machine"),
		toggleField("Include large files", false, "files over 32 MiB, or past 256 MiB in all, are left out and listed unless this is on"),
		toggleField("Leave research out", false, "the office's research folder stays behind")}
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
		opts := transfer.ImportOpts{Session: s, Name: v[1], Project: v[2], IncludeLarge: v[3] == "y", NoResearch: v[4] == "y"}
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
			if len(res.Skipped) > 0 {
				lines = append(lines, "", "## Left out for their size", "Import again with **Include large files** on to bring them.", "")
				for _, l := range skippedLines(res.Skipped, 30) {
					lines = append(lines, "- "+l)
				}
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

// renamedMsg: an office was renamed (err: it was not). lines are the
// outcome, then its warnings.
type renamedMsg struct {
	from, to, oldRoot, root string
	lines                   []string
	err                     string
}

// openRenameOffice asks for an office's new name, with the rules of a new
// office. A running office is closed first, after a question.
func (m *tuiModel) openRenameOffice(name string) {
	if name == hive.DefaultOffice {
		m.showOffices(office.ErrRenameDefault.Error())
		return
	}
	cn := hive.Clean(name, 32)
	f := textField("New name", name, "a-z, 0-9, _ - (up to 32)")
	f.hint = "Its agents keep their names; their folders, worktrees and sessions move with it."
	m.modal = newForm("Rename "+cn, []field{f}, func(m *tuiModel, v []string) tea.Cmd {
		bad := func(s string) tea.Cmd { m.modal.err = s; m.modal.focusField(0); return nil }
		to := strings.TrimSpace(v[0])
		if !hive.NameRe.MatchString(to) {
			return bad("Name: start with a lowercase letter, then a-z, 0-9, _ or - (32 at most).")
		}
		if to == name {
			return bad(cn + " has that name already.")
		}
		if m.c != nil {
			if err := hive.CheckNewOfficeName(office.Session(m.c), to); err != nil {
				return bad(err.Error() + ".")
			}
		}
		if m.off.isRunning(name) {
			m.confirmRenameRunning(name, to)
			return nil
		}
		return m.renameOfficeCmd(name, to, false)
	})
	m.modal.ok = "Rename"
	m.modal.tag = "rename-office"
	m.modal.back = backToOffices
}

// confirmRenameRunning: the office runs; renaming it closes it first.
func (m *tuiModel) confirmRenameRunning(name, to string) {
	cn, ct := hive.Clean(name, 32), hive.Clean(to, 32)
	m.modal = newConfirm("Rename "+cn, cn+" is open. Close it and rename it to "+ct+"? Its agents stop; folders, mail and memory stay and move with it. Open it again as "+ct+".",
		func(m *tuiModel) tea.Cmd { return m.renameOfficeCmd(name, to, true) })
	m.modal.ok = "Close and rename"
	m.modal.tag = "rename-running"
	m.modal.back = backToOffices
}

// renameOfficeCmd renames the office in a job of its own (closing it
// closes panes, maybe the one this popup is over).
func (m *tuiModel) renameOfficeCmd(name, to string, closeIt bool) tea.Cmd {
	m.status = "renaming " + name + " to " + to + "…"
	if closeIt {
		m.status = "closing " + name + ", " + m.status
	}
	s := office.Session(m.c)
	j := job{Do: "rename", Root: hive.OfficeRoot(s, name), Name: to, Close: closeIt}
	return m.jobs.track(func() tea.Msg {
		text, err := j.detached()
		msg := renamedMsg{from: name, to: to, oldRoot: j.Root, root: hive.OfficeRoot(s, to)}
		if err != nil {
			msg.err = err.Error()
			return msg
		}
		msg.lines = strings.Split(strings.TrimSpace(text), "\n")
		return msg
	})
}

// renamed: the view follows the office to its new folder when it was the
// one shown, and the picker shows the outcome.
func (m *tuiModel) renamed(msg renamedMsg) tea.Cmd {
	if msg.err != "" {
		m.status, m.bad = msg.err, true
		return m.openOffices(msg.err)
	}
	var cmds []tea.Cmd
	if m.h != nil && filepath.Clean(m.h.Root) == filepath.Clean(msg.oldRoot) {
		h := &hive.Hive{Root: msg.root}
		m.h = h
		m.gen++
		m.ld, m.loading = newLoader(m.c, h), false
		m.d = tuiData{Session: h.Name()}
		m.previews = map[string]preview{}
		cmds = append(cmds, m.reload())
	}
	head, notes := "office "+msg.from+" is now "+msg.to, []string(nil)
	if len(msg.lines) > 0 && msg.lines[0] != "" {
		head = msg.lines[0]
	}
	for _, l := range msg.lines[min(1, len(msg.lines)):] {
		notes = append(notes, strings.TrimPrefix(l, "warning: "))
	}
	m.status, m.bad = head, false
	md := newReport("Renamed "+hive.Clean(msg.from, 32), []string{hive.Clean(head, 600)}, notes)
	md.btns = []modalBtn{{"o", "Open it", true, func(m *tuiModel) tea.Cmd { return m.askOpenOffice(msg.to, "", true) }}}
	m.modal = md
	m.off.loaded = false
	if c := m.c; c != nil {
		cmds = append(cmds, func() tea.Msg { return loadOffices(c) })
	}
	return tea.Batch(cmds...)
}
