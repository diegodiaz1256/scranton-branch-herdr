package main

// The Office TUI as a small popup: the plugin's actions and Alt keys that
// ask one thing (message, steer, hire, fire, an inbox, the office picker,
// the launcher, the shortcuts) run one dialog of the TUI alone, filling
// the popup, and close when it is done. The outcome is a herdr toast; an
// error goes back to the dialog with what was typed. Actions that are a
// view (memory, connectors, your own mail) open the TUI on that view.
// Also here: what the human sees before there is an office or an agent.

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

// soloModes: one dialog alone; anything else start knows is a view.
var soloModes = map[string]bool{"send": true, "steer": true, "fire": true, "stop-all": true, "office-close": true, "hire": true, "edit": true, "office": true, "keys": true, "launcher": true, "quick": true, "jump": true, "approvals": true, "update": true, "away": true}

// noOfficeModes work without an open office.
var noOfficeModes = map[string]bool{"office": true, "keys": true, "launcher": true, "quick": true, "approvals": true}

// tuiMode: the popup modes the TUI answers.
func tuiMode(mode string) bool {
	switch mode {
	case "memory", "connectors", "inbox", "status", "manage":
		return true
	}
	return soloModes[mode]
}

// plainUI: the previous line view was asked for, or there is no terminal.
func plainUI() bool { return os.Getenv("SB_PLAIN") != "" || !ttyIn || !ttyOut }

// envCtx is the context a popup was opened in (openPopup passes it on).
func envCtx() pluginCtx {
	p := pluginCtx{FocusedPaneCwd: os.Getenv("SB_CWD"), WorkspaceID: os.Getenv("SB_WORKSPACE")}
	if p.FocusedPaneCwd == "" {
		p = readPluginCtx()
	}
	// The quick menu's popup also gets the action's whole context: the
	// focused pane (a split goes beside it) and the selected text.
	if s := os.Getenv("SB_CTX"); s != "" {
		var q pluginCtx
		if json.Unmarshal([]byte(s), &q) == nil {
			p.FocusedPaneID, p.SelectedText = q.FocusedPaneID, q.SelectedText
		}
	}
	return p
}

// popupTUI runs the TUI for one popup mode. Without an office it asks for
// one first and goes on from there.
func popupTUI(mode, target, then string) error {
	office.HireBin = sbBin()
	if mode == "keys" || mode == "launcher" {
		return runOfficeTUI(herdr.New(), nil, envCtx(), tuiOpts{mode: mode})
	}
	if mode == "quick" || mode == "approvals" {
		c, h, err := openHive()
		if err != nil {
			h = nil // no office here: the global actions, every office's approvals
		}
		return runOfficeTUI(c, h, envCtx(), tuiOpts{mode: mode, target: target})
	}
	c, h, err := openHive()
	if errors.Is(err, hive.ErrNoOffice) {
		h, err = nil, nil
		if mode != "office" {
			then = orDefaultStr(map[string]string{"send": "message-god", "office-close": "close"}[mode], mode)
			mode = "office"
		}
	}
	if err != nil && mode != "office" {
		toast(c, "Scranton Branch", err.Error())
		return err
	}
	return runOfficeTUI(c, h, envCtx(), tuiOpts{mode: mode, target: target, then: then})
}

// start opens the dialog or the view of a mode.
func (m *tuiModel) start(mode, target string) tea.Cmd {
	switch mode {
	case "send", "message-god":
		m.openMessage(orDefaultStr(target, "god"), "")
	case "steer":
		m.openSteer(target)
	case "fire":
		return m.agentAction("f", manageRow{Name: target})
	case "stop-all":
		return m.globalKey("x")
	case "office-close":
		m.confirmCloseOffice(m.h.Name())
		m.modal.back = nil
	case "policy":
		m.openPolicy()
	case "hire":
		m.openHire()
	case "edit":
		if target == "" {
			return m.globalKey("E")
		}
		m.openEdit(target)
	case "inbox":
		if target != "" && target != "human" {
			m.solo = true
			return m.openInbox(target)
		}
		m.wantUnread = true // once the mail is read from disk
		return m.setNav(navConvs)
	case "memory":
		if target != "" && hive.NameRe.MatchString(target) && m.h != nil {
			// An agent's notes: the search starts with its name.
			m.memIn.SetValue(target)
			m.memLoaded, m.mg.asked = true, true
			m.setNav(navMemory)
			return tea.Batch(memCmd(m.h, target), memGraphCmd(m.h))
		}
		cmd := m.setNav(navMemory)
		m.memFocus = true
		m.memIn.Focus()
		return cmd
	case "connectors":
		return m.setNav(navConns)
	case "review-hires":
		return m.setNav(navHires)
	case "schedules":
		return m.setNav(navSchedules)
	case "wall": // every agent's screen at once
		m.wall, m.zoom = true, false
		return tea.Batch(m.setNav(navAgents), m.reload())
	case "agents", "activity", "conversations", "tasks", "deliverables", "hires", "cost", "skills", "secrets", "setup":
		if target != "" && hive.NameRe.MatchString(target) {
			// The quick menu's "its tasks", "its deliverables": the view
			// narrowed to the agent.
			switch mode {
			case "tasks":
				m.vf.taskIn.SetValue(target)
			case "deliverables":
				m.vf.delivAgent = target
			}
		}
		return m.setNav(viewNav[mode])
	case "deliverable": // sb open: a deliverable link was clicked
		m.wantDeliv = target
		return m.setNav(navDelivs)
	case "read": // sb view: a document alone
		m.rd.alone = true
		cmd := m.setNav(navDelivs)
		m.rd.on, m.rd.path, m.prevOpen = true, target, true
		return cmd
	case "office":
		return m.openOffices("")
	case "jump": // cmd_jump.go
		m.openJump()
	case "update": // otui_update.go
		return m.openUpdate()
	case "away": // cmd_away.go
		return m.openAway()
	case "approvals": // otui_waiting.go
		return m.openWaiting()
	case "keys":
		m.modal = newText("Shortcuts", keysLines())
	case "launcher":
		m.modal = newMenu("Office actions", launcherMenu())
	case "quick":
		m.openQuick(target)
	}
	return nil
}

func keysLines() []string {
	out := []string{"From any pane (no prefix)"}
	out = append(out, strings.Split(strings.TrimRight(keysText(), "\n"), "\n")...)
	out = append(out, "", "Not bound yet? Run sb keys install in a shell.", "")
	return append(out, helpText()...)
}

// launcherMenu: every plugin action. The one picked runs after this popup
// closes, with the context the launcher was opened in.
func launcherMenu(skip ...string) []menuItem {
	titles, keyOf := actionTitles(), map[string]string{}
	for _, k := range keyTable {
		if k.Action != "" {
			keyOf[k.Action] = strings.ReplaceAll(k.Key, "alt+", "Alt+")
		}
	}
	var items []menuItem
	for _, id := range launcherItems("", titles) {
		if slices.Contains(skip, id) {
			continue
		}
		t := strings.TrimPrefix(orDefaultStr(titles[id], id), "Office: ")
		if t != "" {
			t = strings.ToUpper(t[:1]) + t[1:]
		}
		items = append(items, menuItem{t, keyOf[id], func(m *tuiModel) tea.Cmd { m.after = id; return tea.Quit }})
	}
	return items
}

// soloBusy: a popup's dialog was answered and its action runs; the popup
// waits for the outcome.
func (m *tuiModel) soloBusy(cmd tea.Cmd) tea.Cmd {
	if m.solo && cmd != nil && m.modal == nil {
		m.busy = true
	}
	return cmd
}

// toast tells the outcome where the human is after the popup closed.
func (m *tuiModel) toast(text string) {
	if m.c != nil && text != "" {
		toast(m.c, "Scranton Branch", hive.Clean(text, 300))
	}
}

// soloDone: the popup's action ended.
func (m *tuiModel) soloDone(msg statusMsg) tea.Cmd {
	m.busy = false
	if msg.report != nil {
		m.modal = msg.report
		c := m.c
		return func() tea.Msg { return loadOffices(c) }
	}
	if m.mode == "office" {
		return m.openOffices(msg.text) // closed, exported: the list again
	}
	if msg.fail {
		if m.last != nil && m.last.kind == mForm {
			m.modal, m.last.err = m.last, msg.text
			return nil
		}
		m.modal = newText("It did not work", []string{msg.text})
		return nil
	}
	m.toast(msg.text)
	return tea.Quit
}

// viewSolo draws the popup: its dialog, or what it is waiting for.
func (m *tuiModel) viewSolo(w, h int) string {
	if m.modal != nil {
		box, _, _ := m.renderModal(w, h)
		return strings.Join(box, "\n")
	}
	body := []string{stFaint.Render(clip("This can take a moment. Ctrl+C closes the popup; the action goes on.", w-2))}
	return strings.Join(soloFrame("⏳ "+hive.Clean(orDefaultStr(m.status, "working…"), 300), body, w, h), "\n")
}

// soloFrame is a popup's whole content: exactly w x h, a title line, a
// blank one, the body.
func soloFrame(title string, body []string, w, h int) []string {
	out := []string{fit(" "+stGold.Render(clip(title, w-2)), w), strings.Repeat(" ", w)}
	for _, l := range body {
		out = append(out, fit(" "+l, w))
	}
	for len(out) < h {
		out = append(out, strings.Repeat(" ", w))
	}
	return out[:h]
}

// strayKey: a late answer of the terminal to a query, read as keys.
func strayKey(msg tea.KeyMsg) bool {
	k := msg.String()
	return k == "esc" || k == "alt+]" || k == "alt+\\" || strings.Contains(k, "rgb:")
}

// ---- Before there is an office, or an agent ----

// viewWelcome says the one next step, then what comes after it.
func (m *tuiModel) viewWelcome(x0, y0, w, h int) []string {
	cw := min(w-4, 92)
	var body []string
	add := func(ls ...string) { body = append(body, ls...) }
	para := func(s string) {
		if h < 12 {
			return // the button is what matters
		}
		for _, l := range wrapText(s, cw, 0) {
			add(stDim.Render(l))
		}
	}
	step := func(n int, on bool, title, text string) {
		num, t := stFaint.Render(itoa(n)+"  "), stDim.Render(title)
		if on {
			num, t = stGold.Render(itoa(n)+"  "), stCream.Bold(true).Render(title)
		}
		add(num + t)
		for _, l := range wrapText(text, cw-3, 0) {
			add("   " + stFaint.Render(l))
		}
	}
	btn := func(specs ...btnSpec) {
		add("")
		bl, zs := flowButtons(specs, cw)
		m.addZones(x0+2, y0+1+len(body), zs)
		add(bl...)
		add("")
	}
	if h >= 20 {
		add("")
	}
	if m.h == nil {
		add(stGold.Render("Welcome to Scranton Branch"))
		para("An office is one project with an orchestrator that takes your goal, splits it and hires agents for it.")
		btn(btnSpec{"n", "Create an office", "g:n", true}, btnSpec{"O", "Open one", "g:O", false}, btnSpec{"i", "Import", "g:i", false})
		step(1, true, "Create an office", "A name and the folder of your project. Coming from the Scranton Branch app? Import brings an office with its agents, mail and memory.")
		step(2, false, "Tell the orchestrator your goal", "It starts in a pane of its own. Talk to it there, or from any pane with Alt+G.")
		step(3, false, "Approve who it hires", "It asks for each agent, and you approve here.")
		return panel("Start here", w, h, body, true, 1)
	}
	add(stGold.Render("Office " + hive.Clean(m.h.Name(), 32) + " is empty"))
	para("Start its orchestrator: it takes your goal, splits it into tasks and asks you to hire the agents it needs.")
	btn(btnSpec{"o", "Start the orchestrator", "g:o", true}, btnSpec{"a", "Hire an agent yourself", "g:a", false})
	step(1, true, "Start the orchestrator", "It opens in a pane of its own.")
	step(2, false, "Tell it your goal", "Type in its pane, or press m here.")
	step(3, false, "Watch this view", "Who works on what, your mail, the tasks and the files they make. "+fmt.Sprintf("Project: %s.", orDefaultStr(hive.Clean(tilde(m.project), 200), "none set")))
	return panel("Start here", w, h, body, true, 1)
}

// noOfficeKey: the keys while no office is open.
func (m *tuiModel) noOfficeKey(k string) tea.Cmd {
	switch k {
	case "ctrl+c", "q":
		return tea.Quit
	case "esc":
		if !m.dash {
			return tea.Quit
		}
	case "n", "enter", "+":
		m.openNewOffice()
		m.modal.back = nil
	case "O", "o":
		return m.openOffices("")
	case "i":
		cmd := m.openImport()
		m.modal.back = nil
		return cmd
	case "?":
		m.modal = newText("Keys", helpText())
	}
	return nil
}
