package main

// The quick menu's items: every built-in one has a stable id (sb quick
// list), a section and a key hint. quick.json hides, pins and renames
// them and adds custom ones; the most used come first.

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

// qItem is one quick menu entry.
type qItem struct {
	id, sec, title, key string
	run                 func(m *tuiModel) tea.Cmd
}

const (
	secProblems = "quick.json"
	secPinned   = "Pinned"
	secRecent   = "Recent"
	secAgent    = "Focused agent"
	secAgents   = "Agents"
	secOffice   = "Office"
	secViews    = "Views"
	secCustom   = "Custom"
	secMenu     = "This menu"
)

// quickCatalog is every built-in item for the focused agent target ("":
// none), before quick.json.
func (m *tuiModel) quickCatalog(target string) []qItem {
	var items []qItem
	if m.h != nil {
		if target != "" {
			items = append(items, m.agentItems(target)...)
		}
		items = append(items, m.quickOtherAgents(target)...)
	}
	items = append(items, m.quickOffice(target)...)
	if m.h != nil {
		items = append(items, quickViewItems()...)
	}
	return append(items, m.quickMenuItems(target)...)
}

// quickItems is the menu as shown: problems of quick.json first, then the
// pinned items, the most used, the rest by section, the custom ones.
func (m *tuiModel) quickItems(target string) []qItem {
	cfg, probs := loadQuickConfig()
	return m.arrangeQuick(m.quickCatalog(target), target, cfg, probs, loadQuickUsage(), time.Now())
}

func (m *tuiModel) arrangeQuick(items []qItem, target string, cfg quickConfig, probs []string, usage map[string]quickUse, now time.Time) []qItem {
	shown := hive.Clean(target, 32)
	if m.h != nil && target != "" {
		shown = hive.Clean(office.DisplayName(m.h, target), 32)
	}
	all := append(slices.Clone(items), m.quickCustomItems(target, cfg)...)
	var kept []qItem
	for _, it := range all {
		if cfg.hidden(it.id) && !strings.HasPrefix(it.id, "menu.") {
			continue // the menu's own items cannot hide: they undo it
		}
		if t, ok := cfg.Rename[it.id]; ok && strings.TrimSpace(t) != "" {
			it.title = hive.Clean(strings.ReplaceAll(t, "{agent}", shown), 80)
		}
		kept = append(kept, it)
	}
	take := func(id string) (qItem, bool) {
		for i, it := range kept {
			if it.id == id {
				kept = slices.Delete(kept, i, i+1)
				return it, true
			}
		}
		return qItem{}, false
	}
	var head []qItem
	if len(probs) > 0 {
		lines := append([]string{"Fix " + quickConfigPath() + " (sb quick edit):", ""}, probs...)
		head = append(head, qItem{"menu.problems", secProblems, "⚠ quick.json has " + itoa(len(probs)) + " problem(s): show them", "",
			func(m *tuiModel) tea.Cmd { m.modal = newText("quick.json", lines); return nil }})
	}
	for _, id := range cfg.Pin {
		if it, ok := take(id); ok {
			it.sec = secPinned
			head = append(head, it)
		}
	}
	n := cfg.recentN()
	for _, id := range mostUsed(usage, now, len(usage)) {
		if n <= 0 {
			break
		}
		if strings.HasPrefix(id, "menu.") {
			continue
		}
		if it, ok := take(id); ok {
			it.sec = secRecent
			head = append(head, it)
			n--
		}
	}
	return append(head, kept...)
}

// openQuick opens the quick menu for target. Picking an item counts it.
func (m *tuiModel) openQuick(target string) {
	items := m.quickItems(target)
	title := "Quick actions"
	if target != "" && m.h != nil {
		title += ": " + hive.Clean(office.DisplayName(m.h, target), 32)
	}
	md := newMenu(title, nil)
	for _, it := range items {
		it := it
		md.items = append(md.items, menuItem{it.title, it.key, m.quickRun(it)})
		md.secs = append(md.secs, it.sec)
		md.ids = append(md.ids, it.id)
	}
	md.onPick = func(id string) { countQuickUse(id, time.Now()) }
	md.wide = 104
	m.modal = md
}

// quickRun runs an item; one that ends with only a status line shows it
// (a popup would close without a word).
func (m *tuiModel) quickRun(it qItem) func(m *tuiModel) tea.Cmd {
	return func(m *tuiModel) tea.Cmd {
		was := m.status
		cmd := it.run(m)
		if m.solo && cmd == nil && m.modal == nil && m.after == "" && m.status != was && m.status != "" {
			m.modal = newText(it.title, []string{m.status})
		}
		return cmd
	}
}

// backToQuick: Esc in a dialog the quick menu opened goes back to it.
func backToQuick(target string) func(m *tuiModel) {
	return func(m *tuiModel) { m.openQuick(target) }
}

// quickVarsFor are the placeholders' values for target.
func (m *tuiModel) quickVarsFor(target string) quickVars {
	v := quickVars{Agent: target, Selection: m.ctx.SelectedText, Cwd: m.ctx.cwd()}
	if m.h != nil {
		v.Office = m.h.Name()
		if target != "" {
			if e, err := office.CurrentEdit(m.h, target); err == nil && e.Cwd != "" {
				v.Cwd = e.Cwd
			}
		}
	}
	return v
}

// quickCustomItems are quick.json's own items.
func (m *tuiModel) quickCustomItems(target string, cfg quickConfig) []qItem {
	var items []qItem
	v := m.quickVarsFor(target)
	for _, c := range cfg.Custom {
		c := c
		sec := orDefaultStr(hive.Clean(c.Section, 32), secCustom)
		title := hive.Clean(strings.ReplaceAll(c.Title, "{agent}", orDefaultStr(target, "the agent")), 80)
		var run func(m *tuiModel) tea.Cmd
		switch {
		case c.Prompt != "":
			if m.h == nil {
				continue
			}
			run = func(m *tuiModel) tea.Cmd {
				to := c.To
				if to == "" || to == "{agent}" {
					to = orDefaultStr(target, m.h.Office().Orchestrator)
				}
				if to == "" {
					m.status = "no agent to send it to: focus one, or say \"to\" in quick.json"
					return nil
				}
				text := expandPrompt(c.Prompt, v)
				if strings.Contains(c.Prompt, "{selection}") && strings.TrimSpace(v.Selection) == "" {
					m.openMessage(to, strings.TrimSpace(text)) // nothing selected: the human writes it
					return nil
				}
				m.status = "sending to " + to + "…"
				return m.chat(to, text)
			}
		case c.Shell != "":
			run = func(m *tuiModel) tea.Cmd {
				env := v.env()
				env["SB_SHELL_CMD"] = expandShell(c.Shell)
				return m.afterDo(quickDo{Kind: "shell", Cwd: v.Cwd, Pane: m.ctx.FocusedPaneID, Env: env, Label: c.ID})
			}
		case c.View != "":
			id := "view-" + c.View
			if strings.Contains(c.Filter, "{agent}") && target != "" {
				id += "@" + target
			}
			run = after(id)
		case c.Action != "":
			run = after(c.Action)
		}
		items = append(items, qItem{"custom." + c.ID, sec, title, hive.Clean(c.Key, 12), run})
	}
	return items
}

// ---- After the popup ----

// quickDo is something that runs once the popup is gone (herdr places a
// split or a tab beside the pane the human was in, not over the popup):
// sb action quick-do, with this in SB_QUICK_DO.
type quickDo struct {
	Kind  string            `json:"kind"` // split (a shell) | shell (a command, then a shell) | view | open
	Cwd   string            `json:"cwd,omitempty"`
	Pane  string            `json:"pane,omitempty"`
	Path  string            `json:"path,omitempty"`
	Label string            `json:"label,omitempty"`
	Env   map[string]string `json:"env,omitempty"`
}

func (m *tuiModel) afterDo(d quickDo) tea.Cmd {
	b, _ := json.Marshal(d)
	os.Setenv("SB_QUICK_DO", string(b))
	m.after = "quick-do"
	return tea.Quit
}

// ---- Office ----

func (m *tuiModel) quickOffice(target string) []qItem {
	var items []qItem
	add := func(id, title, key string, run func(m *tuiModel) tea.Cmd) {
		items = append(items, qItem{"office." + id, secOffice, title, key, run})
	}
	modal := func(open func(m *tuiModel)) func(m *tuiModel) tea.Cmd {
		return func(m *tuiModel) tea.Cmd { open(m); return nil }
	}
	if m.h == nil {
		add("offices", "Offices: open one, create, import", "Alt+O", func(m *tuiModel) tea.Cmd { return m.openOffices("") })
		add("new-office", "Create an office…", "", modal(func(m *tuiModel) { m.openNewOffice() }))
		add("import", "Import an office…", "", func(m *tuiModel) tea.Cmd { return m.openImport() })
		add("keys", "Keys: the Alt shortcuts", "", modal(func(m *tuiModel) { m.modal = newText("Shortcuts", keysLines()) }))
		add("keys-install", "Install the Alt shortcuts in herdr (sb keys install)", "", m.sbInPane("keys install"))
		return items
	}
	name := m.h.Name()
	if target == "" {
		add("hire-here", "Hire an agent here", "a", modal(func(m *tuiModel) { m.openHire() }))
	} else {
		add("hire", "Hire an agent", "a", modal(func(m *tuiModel) { m.openHire() }))
	}
	add("orchestrator", "Start the orchestrator", "o", after("orchestrator"))
	add("message-god", "Message the orchestrator", "Alt+G", func(m *tuiModel) tea.Cmd {
		m.openMessage(orDefaultStr(m.h.Office().Orchestrator, "god"), m.ctx.SelectedText)
		return nil
	})
	add("compose", "New conversation (hive mail)…", "N", modal(func(m *tuiModel) { m.ensureRows(); m.openCompose("") }))
	add("broadcast", "Broadcast to every agent…", "", modal(func(m *tuiModel) { m.ensureRows(); m.openCompose(everyone) }))
	add("mail", "Your mail (conversations)", "i", after("view-conversations"))
	add("approve-all", "Approve all hire requests", "Y", func(m *tuiModel) tea.Cmd { return m.approveAll() })
	add("review-hires", "Review hires", "", after("review-hires"))
	add("task", "New task…", "", modal(func(m *tuiModel) { m.ensureRows(); m.openTask(nil) }))
	add("schedule", "New schedule…", "S n", modal(func(m *tuiModel) { m.ensureRows(); m.schedForm(nil) }))
	add("remember", "Remember something…", "", modal(func(m *tuiModel) { m.openRemember() }))
	add("search-memory", "Search shared memory", "s", after("view-memory"))
	add("connector", "Add a connector…", "", modal(func(m *tuiModel) { m.openConnector() }))
	add("vault", "Secrets and runners", "", modal(func(m *tuiModel) { m.openVault() }))
	add("edit-agent", "Edit an agent…", "E", modal(func(m *tuiModel) {
		m.pickAgent("Edit which agent?", func(m *tuiModel, n string) { m.openEdit(n) })
	}))
	add("rules", "House rules for every agent…", "", modal(func(m *tuiModel) { m.openRules() }))
	add("settings", "Office settings: project, hires, god powers…", "", modal(func(m *tuiModel) { m.openSettings() }))
	add("caps", "Spending caps (per agent and office, a day)…", "", modal(func(m *tuiModel) { m.openSettings(); m.modal.focusField(2) }))
	add("pause", map[bool]string{true: "Resume the office", false: "Pause the office"}[m.h.OfficePaused()], "P", func(m *tuiModel) tea.Cmd {
		m.d.Paused = m.h.OfficePaused()
		return m.toggleOfficePause()
	})
	add("wall", "Every agent's screen at once", "1 w", after("view-wall"))
	add("dashboard", "Open the dashboard (a tab of its own)", "Alt+D", after("dashboard"))
	add("status", "Status: roster, states, inboxes", "", after("status"))
	add("stop-all", "Stop every agent…", "x", func(m *tuiModel) tea.Cmd { return m.globalKey("x") })
	add("offices", "Switch office, or open another", "Alt+O", func(m *tuiModel) tea.Cmd { return m.openOffices("") })
	add("new-office", "Create an office…", "", modal(func(m *tuiModel) { m.openNewOffice() }))
	add("rename", "Rename office "+hive.Clean(name, 24)+"…", "", func(m *tuiModel) tea.Cmd {
		cmd := m.openOffices("")
		m.openRenameOffice(name)
		return cmd
	})
	add("export", "Export office "+hive.Clean(name, 24)+" to a file…", "", func(m *tuiModel) tea.Cmd {
		cmd := m.openOffices("")
		m.openExport(name)
		return cmd
	})
	add("import", "Import an office…", "", func(m *tuiModel) tea.Cmd { return m.openImport() })
	add("close", "Close office "+hive.Clean(name, 24)+"…", "", modal(func(m *tuiModel) { m.confirmCloseOffice(name); m.modal.back = nil }))
	add("away", "What happened while I was away", "", after("away"))
	add("apply-update", "Apply the sb update (idle agents restart resumed)", "", after("apply-update"))
	add("open-link", "Open a file or link…", "", modal(func(m *tuiModel) { m.openLinkForm(target) }))
	add("keys", "Keys: the Alt shortcuts", "Alt+K", modal(func(m *tuiModel) { m.modal = newText("Shortcuts", keysLines()) }))
	add("keys-install", "Install the Alt shortcuts in herdr (sb keys install)", "", m.sbInPane("keys install"))
	// Any plugin action the items above do not cover (a new one).
	covered := []string{"open", "close", "manage", "dashboard", "launcher", "quick", "keys", "review-hires", "orchestrator", "hire", "edit", "message-god",
		"message-agent", "inbox", "halt", "steer", "fire", "status", "memory", "connectors", "stop-all", "schedules", "pause", "open-link", "apply-update"}
	titles := actionTitles()
	for _, id := range actionIDs {
		if slices.Contains(covered, id) || strings.HasPrefix(id, "agent-") {
			continue
		}
		items = append(items, qItem{"action." + id, secOffice, strings.TrimPrefix(orDefaultStr(titles[id], id), "Office: "), "", after(id)})
	}
	return items
}

// ensureRows: the forms that list agents work before the first load.
func (m *tuiModel) ensureRows() {
	if len(m.d.Rows) > 0 || m.h == nil {
		return
	}
	god := m.h.Office().Orchestrator
	for _, n := range office.Order(m.h) {
		m.d.Rows = append(m.d.Rows, manageRow{Name: n, God: n == god})
	}
}

// sbInPane runs `sb <args>` in a new pane beside the human's.
func (m *tuiModel) sbInPane(args string) func(m *tuiModel) tea.Cmd {
	return func(m *tuiModel) tea.Cmd {
		return m.afterDo(quickDo{Kind: "shell", Cwd: m.ctx.cwd(), Pane: m.ctx.FocusedPaneID, Label: "sb",
			Env: map[string]string{"SB_SHELL_CMD": `"$SB_BIN" ` + args, "SB_BIN": sbBin()}})
	}
}

// openLinkForm: a path opens in the viewer, a URL with the desktop's app.
func (m *tuiModel) openLinkForm(target string) {
	m.modal = newForm("Open a file or link", []field{withHint(textField("Path or URL", strings.TrimSpace(m.ctx.SelectedText), "a file, a folder or https://…"),
		"a file or folder opens in the viewer beside this pane; a link in your browser")}, func(m *tuiModel, v []string) tea.Cmd {
		p := strings.TrimSpace(v[0])
		if p == "" {
			m.modal.err = "Give a path or a URL."
			return nil
		}
		if strings.Contains(p, "://") {
			return m.afterDo(quickDo{Kind: "open", Path: p})
		}
		p = expandPath(p, m.quickVarsFor(target).Cwd)
		if _, err := os.Stat(p); err != nil {
			m.modal.err = tilde(p) + " is not there."
			return nil
		}
		return m.afterDo(quickDo{Kind: "view", Path: p})
	})
	m.modal.ok = "Open"
	m.modal.back = backToQuick(target)
}

// ---- The menu itself ----

func (m *tuiModel) quickMenuItems(target string) []qItem {
	return []qItem{
		{"menu.customize", secMenu, "Customize this menu: pin, hide, rename…", "", func(m *tuiModel) tea.Cmd { m.openCustomize(target); return nil }},
		{"menu.edit-file", secMenu, "Edit quick.json in $EDITOR (custom items, a pane)", "", func(m *tuiModel) tea.Cmd {
			if err := ensureQuickFile(); err != nil {
				m.status = err.Error()
				return nil
			}
			return m.afterDo(quickDo{Kind: "shell", Cwd: m.ctx.cwd(), Pane: m.ctx.FocusedPaneID, Label: "quick.json",
				Env: map[string]string{"SB_SHELL_CMD": `${VISUAL:-${EDITOR:-vi}} "$SB_FILE"`, "SB_FILE": quickConfigPath()}})
		}},
		{"menu.ids", secMenu, "Show every item's id (for quick.json)", "", func(m *tuiModel) tea.Cmd {
			var lines []string
			for _, it := range m.quickItems(target) {
				lines = append(lines, fit(it.id, 28)+"  "+it.title)
			}
			m.modal = newText("Quick menu ids · "+tilde(quickConfigPath()), lines)
			m.modal.back = backToQuick(target)
			return nil
		}},
	}
}

// ensureQuickFile writes the example quick.json when there is none.
func ensureQuickFile() error {
	if _, err := os.Stat(quickConfigPath()); err == nil {
		return nil
	}
	if err := os.MkdirAll(hive.StateBase(), 0o755); err != nil {
		return err
	}
	return hive.WriteAtomic(quickConfigPath(), []byte(quickExample))
}

// openCustomize lists every item with its state; one picked can be
// pinned, hidden or renamed. quick.json keeps it (its custom items stay
// as they are).
func (m *tuiModel) openCustomize(target string) {
	cfg, _ := loadQuickConfig()
	all := append(m.quickCatalog(target), m.quickCustomItems(target, cfg)...)
	var items []menuItem
	for _, it := range all {
		if strings.HasPrefix(it.id, "menu.") {
			continue
		}
		it := it
		mark := ""
		switch {
		case slices.Contains(cfg.Pin, it.id):
			mark = "[pinned] "
		case cfg.hidden(it.id):
			mark = "[hidden] "
		}
		if t := cfg.Rename[it.id]; t != "" {
			mark += "[renamed] "
		}
		items = append(items, menuItem{mark + it.title, it.id, func(m *tuiModel) tea.Cmd { m.customizeItem(target, it); return nil }})
	}
	m.modal = newMenu("Customize the quick menu · Enter on an item", items)
	m.modal.back = backToQuick(target)
}

func (m *tuiModel) customizeItem(target string, it qItem) {
	cfg, _ := loadQuickConfig()
	save := func(done string, fn func(c *quickConfig)) func(m *tuiModel) tea.Cmd {
		return func(m *tuiModel) tea.Cmd {
			if err := updateQuickConfig(fn); err != nil {
				m.modal = newText("Not saved", []string{err.Error()})
				m.modal.back = func(m *tuiModel) { m.openCustomize(target) }
				return nil
			}
			m.status = done
			m.openCustomize(target)
			return nil
		}
	}
	id := it.id
	without := func(s []string) []string {
		return slices.DeleteFunc(slices.Clone(s), func(x string) bool { return x == id })
	}
	var items []menuItem
	if slices.Contains(cfg.Pin, id) {
		items = append(items, menuItem{"Unpin", "", save("unpinned", func(c *quickConfig) { c.Pin = without(c.Pin) })})
	} else {
		items = append(items, menuItem{"Pin to the top", "", save("pinned", func(c *quickConfig) { c.Pin = append(without(c.Pin), id); c.Hide = without(c.Hide) })})
	}
	if slices.Contains(cfg.Hide, id) {
		items = append(items, menuItem{"Show it again", "", save("shown", func(c *quickConfig) { c.Hide = without(c.Hide) })})
	} else {
		items = append(items, menuItem{"Hide it", "", save("hidden", func(c *quickConfig) { c.Hide = append(without(c.Hide), id); c.Pin = without(c.Pin) })})
	}
	items = append(items, menuItem{"Rename it…", "", func(m *tuiModel) tea.Cmd {
		m.modal = newForm("Rename "+id, []field{withHint(textField("Title", orDefaultStr(cfg.Rename[id], it.title), ""), "{agent} is the focused agent's name; empty puts the built-in title back")},
			func(m *tuiModel, v []string) tea.Cmd {
				t := hive.Clean(v[0], 80)
				return save("renamed", func(c *quickConfig) {
					if c.Rename == nil {
						c.Rename = map[string]string{}
					}
					delete(c.Rename, id)
					if t != "" {
						c.Rename[id] = t
					}
				})(m)
			})
		m.modal.ok = "Save"
		m.modal.back = func(m *tuiModel) { m.openCustomize(target) }
		return nil
	}})
	m.modal = newMenu(hive.Clean(it.title, 60)+" ("+id+")", items)
	m.modal.back = func(m *tuiModel) { m.openCustomize(target) }
}

// updateQuickConfig changes pin, hide and rename in quick.json and keeps
// every other key as written (custom items too, even broken ones). A file
// that does not parse is not touched.
func updateQuickConfig(fn func(c *quickConfig)) error {
	raw := map[string]json.RawMessage{}
	b, err := os.ReadFile(quickConfigPath())
	switch {
	case err == nil:
		if err := json.Unmarshal(b, &raw); err != nil {
			return &quickFileError{err}
		}
	case !os.IsNotExist(err):
		return err
	}
	var c quickConfig
	for k, p := range map[string]any{"pin": &c.Pin, "hide": &c.Hide, "rename": &c.Rename} {
		if v, ok := raw[k]; ok {
			if err := json.Unmarshal(v, p); err != nil {
				return &quickFileError{err}
			}
		}
	}
	fn(&c)
	for k, v := range map[string]any{"pin": c.Pin, "hide": c.Hide, "rename": c.Rename} {
		j, _ := json.Marshal(v)
		raw[k] = j
	}
	out, err := json.MarshalIndent(raw, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(hive.StateBase(), 0o755); err != nil {
		return err
	}
	return hive.WriteAtomic(quickConfigPath(), append(out, '\n'))
}

type quickFileError struct{ err error }

func (e *quickFileError) Error() string {
	return "quick.json does not parse (" + e.err.Error() + "): fix it first, with sb quick edit"
}
