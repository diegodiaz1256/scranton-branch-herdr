package main

// Office: manage as a Bubble Tea program. One model drives both entry
// points: the popup (sb manage) and the dashboard tab (sb manage
// --dashboard). Every action works by key and by mouse: nav, rows,
// buttons, cards and dialogs are click zones recorded by the last View;
// the wheel scrolls whatever is under it. Data comes from a tea.Cmd once
// a second; herdr calls run in tea.Cmds, never in Update.

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/memory"
	"scranton-branch-herdr/internal/office"
)

func itoa(n int) string         { return strconv.Itoa(n) }
func ansiStrip(s string) string { return ansi.Strip(s) }

// The sidebar's views, in order (1-9 select them).
const (
	navAgents = iota
	navActivity
	navConvs
	navTasks
	navDelivs
	navHires
	navCost
	navMemory
	navConns
	navSkills
	nNav
)

var navItems = [nNav]struct{ icon, name string }{
	{"◉", "Agents"}, {"≋", "Activity"}, {"✉", "Conversations"}, {"≡", "Tasks"}, {"▤", "Deliverables"},
	{"✚", "Hires"}, {"$", "Cost / Limits"}, {"◈", "Memory"}, {"⇄", "Connectors"}, {"✦", "Skills"},
}

// zone is a clickable rectangle of the last frame.
type zone struct {
	x, y, w, h int
	id         string
}

type zones struct{ list []zone }

func (z *zones) reset()                        { z.list = z.list[:0] }
func (z *zones) add(x, y, w, h int, id string) { z.list = append(z.list, zone{x, y, w, h, id}) }

// at is the topmost zone under (x, y) whose id has the prefix ("" any).
func (z *zones) at(x, y int, prefix string) string {
	for i := len(z.list) - 1; i >= 0; i-- {
		q := z.list[i]
		if prefix == "" && strings.HasPrefix(q.id, "scroll:") {
			continue // wheel areas are not clickable
		}
		if x >= q.x && x < q.x+q.w && y >= q.y && y < q.y+q.h && strings.HasPrefix(q.id, prefix) {
			return q.id
		}
	}
	return ""
}

// tuiOpts: the entry point. dash: the dashboard tab (Enter focuses and
// stays open). hires: the hire-review popup (opens on Hires, ignores keys
// for its first moments, closes once every request is decided).
type tuiOpts struct{ dash, hires bool }

// tuiModel is the whole program state.
type tuiModel struct {
	c    *herdr.Client
	h    *hive.Hive
	ctx  pluginCtx
	dash bool

	ld      *loader
	loading bool
	gen     int
	d       tuiData

	nav     int
	sel     [nNav]int
	taskCol int
	taskRow [4]int
	// Conversations: the reader (narrow screens open it over the list),
	// its scroll (-1: the newest) and the reply box.
	convOpen bool
	convTop  int
	reply    textinput.Model
	replying bool
	// Memory: the search box and the results.
	memIn      textinput.Model
	memFocus   bool
	memItems   []memory.Item
	memTotal   int
	memErr     string
	memLoaded  bool
	memMode    string // semantic | keyword (the badge)
	memLabel   string
	memNote    string
	feedTop    int
	previews   map[string][]string
	w, ht      int
	status     string
	modal      *modal
	z          *zones
	clock      time.Time
	lastClick  string
	lastClickT time.Time
	hiresMode  bool
	started    time.Time
	inflight   int // approvals running
	loadedOnce bool

	// Skills (otui_skills.go).
	sk skillsView
}

func newTUIModel(c *herdr.Client, h *hive.Hive, ctx pluginCtx, dash bool) *tuiModel {
	m := &tuiModel{c: c, h: h, ctx: ctx, dash: dash, z: &zones{}, previews: map[string][]string{}, status: "ready · ? help · : actions", convTop: -1, w: 100, ht: 30, clock: time.Now()}
	m.reply = textinput.New()
	m.reply.Prompt = "› "
	m.reply.Placeholder = "reply as you (r or click, Enter sends, Esc cancels)"
	m.reply.CharLimit = 4000
	m.memIn = textinput.New()
	m.memIn.Prompt = "⌕ "
	m.memIn.Placeholder = "search the shared memory (/ or click, Enter searches)"
	if h != nil {
		m.ld = newLoader(c, h)
		m.d.Session = h.Name()
	}
	return m
}

type tickMsg time.Time

// statusMsg sets the status line; reload reads the office again.
type statusMsg struct {
	text   string
	reload bool
	quit   bool
	op     bool // an approval ended
}

// fireMsg: an agent was fired; its worktree may be removed next.
type fireMsg struct {
	name, branch, text string
}

// execDoneMsg: a legacy dialog (inbox, office picker) is closed.
type execDoneMsg struct{ reopen bool }

func tick() tea.Cmd { return tea.Tick(time.Second, func(t time.Time) tea.Msg { return tickMsg(t) }) }

func (m *tuiModel) Init() tea.Cmd {
	return tea.Batch(m.reload(), tick())
}

// reload starts a load unless one runs.
func (m *tuiModel) reload() tea.Cmd {
	if m.ld == nil || m.loading {
		return nil
	}
	m.loading = true
	sel := ""
	if r := m.selRow(); r != nil {
		sel = r.Name
	}
	return m.ld.loadCmd(m.gen, sel)
}

func (m *tuiModel) selRow() *manageRow {
	i := m.sel[navAgents]
	if i >= 0 && i < len(m.d.Rows) {
		return &m.d.Rows[i]
	}
	return nil
}

func (m *tuiModel) selHire() *office.PendingHire {
	i := m.sel[navHires]
	if i >= 0 && i < len(m.d.Hires) {
		return &m.d.Hires[i]
	}
	return nil
}

// listLen is the selectable length of a view.
func (m *tuiModel) listLen(nav int) int {
	switch nav {
	case navAgents:
		return len(m.d.Rows)
	case navActivity:
		return len(m.d.Feed)
	case navConvs:
		return len(m.d.Threads)
	case navDelivs:
		return len(m.d.Delivs)
	case navHires:
		return len(m.d.Hires)
	case navCost:
		return len(m.d.Rows)
	case navMemory:
		return len(m.memItems)
	case navConns:
		return len(office.ConnectorIDs(m.d.Conns))
	case navSkills:
		return len(m.sk.list)
	}
	return 0
}

func (m *tuiModel) clampSel() {
	for n := 0; n < nNav; n++ {
		m.sel[n] = clampInt(m.sel[n], 0, max(m.listLen(n)-1, 0))
	}
	cols := m.kanban()
	m.taskCol = clampInt(m.taskCol, 0, 3)
	for i := range cols {
		m.taskRow[i] = clampInt(m.taskRow[i], 0, max(len(cols[i])-1, 0))
	}
}

// moveSel moves the current view's selection by d.
func (m *tuiModel) moveSel(d int) {
	switch m.nav {
	case navTasks:
		m.taskRow[m.taskCol] += d
	case navConvs:
		m.sel[navConvs] += d
		m.convTop = -1
	default:
		m.sel[m.nav] += d
	}
	m.clampSel()
	if m.nav == navDelivs {
		m.ensurePreview()
	}
}

func (m *tuiModel) setNav(n int) tea.Cmd {
	m.nav = clampInt(n, 0, nNav-1)
	m.convOpen, m.replying = false, false
	m.reply.Blur()
	if m.nav == navDelivs {
		m.ensurePreview()
	}
	if m.nav == navSkills {
		m.loadSkills()
	}
	if m.nav == navMemory && !m.memLoaded && m.h != nil {
		m.memLoaded = true
		return memCmd(m.h, "")
	}
	return nil
}

func (m *tuiModel) ensurePreview() {
	i := m.sel[navDelivs]
	if i >= len(m.d.Delivs) || m.h == nil {
		return
	}
	p := m.d.Delivs[i].Path
	if _, ok := m.previews[p]; !ok {
		switch strings.ToLower(fileExt(p)) {
		case ".html", ".htm":
			m.previews[p] = htmlPreview(p, 400)
			return
		case ".png", ".jpg", ".jpeg", ".gif":
			m.previews[p] = imagePreview(p, max(m.w*45/100-4, 10), max(m.ht-8, 4))
			return
		}
		if isRich(p) {
			m.previews[p] = []string{"(" + strings.TrimPrefix(strings.ToLower(fileExt(p)), ".") + " file: Enter or o opens it with the system app)"}
		} else {
			m.previews[p] = filePreview(m.h.Root, p, 200)
		}
	}
}

func fileExt(p string) string {
	if i := strings.LastIndexByte(p, '.'); i >= 0 && !strings.ContainsRune(p[i:], '/') {
		return p[i:]
	}
	return ""
}

// typing: a text box has the keys.
func (m *tuiModel) typing() bool {
	return (m.nav == navConvs && m.replying) || (m.nav == navMemory && m.memFocus)
}

func (m *tuiModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w, m.ht = msg.Width, msg.Height
		return m, nil
	case tickMsg:
		m.clock = time.Time(msg)
		return m, tea.Batch(m.reload(), tick())
	case dataMsg:
		if msg.gen != m.gen {
			return m, nil
		}
		m.loading = false
		m.d = msg.d
		m.loadedOnce = true
		m.clampSel()
		if m.hiresMode && len(m.d.Hires) == 0 && m.inflight == 0 && m.modal == nil {
			return m, tea.Quit
		}
		if m.nav == navDelivs {
			m.ensurePreview()
		}
		return m, nil
	case statusMsg:
		m.status = msg.text
		if msg.op {
			m.inflight = max(m.inflight-1, 0)
		}
		if msg.quit {
			return m, tea.Quit
		}
		if msg.reload {
			return m, m.reload()
		}
		return m, nil
	case fireMsg:
		m.status = msg.text
		if msg.branch != "" {
			name := msg.name
			m.modal = newConfirm("Remove worktree", "Remove worktree "+hive.Clean(msg.branch, 80)+"? Its branch stays.", func(m *tuiModel) tea.Cmd {
				return m.run(func() statusMsg {
					if err := office.RemoveWorktree(m.h, name, false); err != nil {
						return statusMsg{text: "worktree kept: " + err.Error()}
					}
					return statusMsg{text: name + " fired; worktree removed (branch kept)", reload: true}
				})
			})
		}
		return m, m.reload()
	case memMsg:
		m.memItems, m.memTotal, m.memErr = msg.items, msg.total, ""
		m.memMode, m.memLabel, m.memNote = msg.mode, msg.label, msg.note
		if msg.err != nil {
			m.memErr = msg.err.Error()
		}
		m.clampSel()
		return m, nil
	case execDoneMsg:
		if msg.reopen {
			if c2, h2, err := openHive(); err == nil {
				m.c, m.h = c2, h2
				m.gen++
				m.ld, m.loading = newLoader(c2, h2), false
				m.d = tuiData{Session: h2.Name()}
				m.sel = [nNav]int{}
				m.memLoaded = false
				m.status = "office " + h2.Name()
			}
		}
		return m, m.reload()
	case tea.MouseMsg:
		return m, m.mouse(msg)
	case tea.KeyMsg:
		return m, m.key(msg)
	}
	return m, nil
}

// run runs an action off the UI goroutine.
func (m *tuiModel) run(fn func() statusMsg) tea.Cmd {
	return func() tea.Msg { return fn() }
}

// key handles one key press.
func (m *tuiModel) key(msg tea.KeyMsg) tea.Cmd {
	k := msg.String()
	if m.hiresMode && time.Since(m.started) < 1500*time.Millisecond && k != "ctrl+c" {
		return nil // the popup opened under the human's typing: ignore it
	}
	if !m.hiresMode && time.Since(m.started) < 700*time.Millisecond && k != "ctrl+c" {
		return nil // stray terminal replies right after start are not keys
	}
	if m.modal != nil {
		return m.modalKey(msg)
	}
	if m.typing() {
		return m.typingKey(msg)
	}
	switch k {
	case "ctrl+c", "q":
		return tea.Quit
	case "esc":
		if m.nav == navConvs && m.convOpen {
			m.convOpen = false
			return nil
		}
		if m.dash {
			return nil // the dashboard tab stays open: q closes it
		}
		return tea.Quit
	case "?":
		m.modal = newText("Keys", helpText())
		return nil
	case ":", "ctrl+k", "ctrl+p":
		m.modal = newMenu("Actions", m.paletteItems())
		return nil
	case "tab":
		return m.setNav((m.nav + 1) % nNav)
	case "shift+tab":
		return m.setNav((m.nav + nNav - 1) % nNav)
	case "1", "2", "3", "4", "5", "6", "7", "8", "9":
		return m.setNav(int(k[0] - '1'))
	case "0":
		return m.setNav(navSkills)
	case "up", "k":
		m.moveSel(-1)
		return nil
	case "down", "j":
		m.moveSel(1)
		return nil
	case "pgup":
		m.moveSel(-10)
		return nil
	case "pgdown":
		m.moveSel(10)
		return nil
	case "home", "g":
		m.moveSel(-1 << 20)
		return nil
	case "end", "G":
		m.moveSel(1 << 20)
		return nil
	}
	if cmd, ok := m.viewKey(k); ok {
		return cmd
	}
	return m.globalKey(k)
}

// globalKey: the office-wide actions, from any view.
func (m *tuiModel) globalKey(k string) tea.Cmd {
	switch k {
	case "a":
		m.openHire()
	case "x":
		m.modal = newConfirm("Stop all", "Stop every hive agent? Panes close; folders, mail and memory stay.", func(m *tuiModel) tea.Cmd {
			return m.run(func() statusMsg {
				stopped, err := office.StopAll(m.c, m.h)
				if err != nil {
					return statusMsg{text: "stop all: " + err.Error()}
				}
				return statusMsg{text: fmt.Sprintf("stopped %d agent(s): %s", len(stopped), strings.Join(stopped, ", ")), reload: true}
			})
		})
	case "s":
		cmd := m.setNav(navMemory)
		m.memFocus = true
		m.memIn.Focus()
		return cmd
	case "c":
		return m.setNav(navConns)
	case "o":
		m.status = "starting the orchestrator…"
		return m.run(func() statusMsg {
			if err := runAction(m.c, m.h, "orchestrator", m.ctx); err != nil {
				return statusMsg{text: "orchestrator: " + err.Error()}
			}
			return statusMsg{text: "orchestrator is up", reload: true}
		})
	case "O":
		ws, cwd := m.ctx.WorkspaceID, m.ctx.cwd()
		c := m.c
		return m.exec(func() { officePicker(c, bufio.NewReader(os.Stdin), ws, cwd, "") }, true)
	case "Y":
		return m.approveAll()
	}
	return nil
}

// viewKey: the current view's keys. false: not one of them.
func (m *tuiModel) viewKey(k string) (tea.Cmd, bool) {
	switch m.nav {
	case navAgents:
		if r := m.selRow(); r != nil {
			switch k {
			case "enter", "m", "t", "h", "r", "i", "f":
				return m.agentAction(k, *r), true
			}
		}
		if k == "enter" || k == "m" {
			m.status = "no agent selected: a hires one, o starts the orchestrator"
			return nil, true
		}
	case navActivity:
		if i := m.sel[navActivity]; i < len(m.d.Feed) {
			if r := m.rowByName(m.d.Feed[i].Agent); r != nil && (k == "enter" || k == "m") {
				return m.agentAction(k, *r), true
			}
		}
	case navCost:
		if k == "enter" {
			m.sel[navAgents] = m.sel[navCost]
			return m.setNav(navAgents), true
		}
		if r := m.selRow2(navCost); r != nil && k == "h" {
			return m.agentAction("h", *r), true
		}
	case navConvs:
		switch k {
		case "enter", "right", "l":
			m.convOpen, m.convTop = true, -1
			return nil, true
		case "r":
			if m.sel[navConvs] < len(m.d.Threads) {
				m.convOpen, m.replying = true, true
				m.reply.Focus()
			}
			return nil, true
		case "left":
			m.convOpen = false
			return nil, true
		}
	case navTasks:
		switch k {
		case "left", "h":
			m.taskCol = max(m.taskCol-1, 0)
			return nil, true
		case "right", "l":
			m.taskCol = min(m.taskCol+1, 3)
			return nil, true
		case "enter":
			if c := m.selCard(); c != nil {
				r := cardReader(*c, 100)
				m.modal = newText(r.Title, r.Lines)
			}
			return nil, true
		}
	case navDelivs:
		if i := m.sel[navDelivs]; i < len(m.d.Delivs) {
			if cmd, ok := m.delivAction(k, m.d.Delivs[i]); ok {
				return cmd, true
			}
		}
	case navHires:
		if p := m.selHire(); p != nil {
			switch k {
			case "y", "n", "e", "enter":
				return m.hireAction(k, *p), true
			}
		}
	case navMemory:
		if i := m.sel[navMemory]; k == "enter" && i < len(m.memItems) {
			it := m.memItems[i]
			title := fmt.Sprintf("Memory · %s · %s", hive.Clean(it.Agent, 32), hive.Clean(day(it.Created), 10))
			if it.ID > 0 {
				title = fmt.Sprintf("Memory #%d · %s · %s", it.ID, hive.Clean(it.Agent, 32), hive.Clean(day(it.Created), 10))
			}
			foot := []string{"", "source: " + hive.Clean(orDefaultStr(it.Source, "memory.db"), 300)}
			if it.Tags != "" {
				foot = append(foot, "tags: "+hive.Clean(it.Tags, 200))
			}
			if it.Score > 0 {
				foot = append(foot, fmt.Sprintf("semantic match: %.2f", it.Score))
			}
			m.modal = newText(title, append(cleanLines(it.Text, 8000), foot...))
			return nil, true
		}
		if k == "/" || k == "enter" {
			m.memFocus = true
			m.memIn.Focus()
			return nil, true
		}
	case navConns:
		switch k {
		case "n", "+":
			m.openConnector()
			return nil, true
		case "d", "-", "delete":
			ids := office.ConnectorIDs(m.d.Conns)
			if i := m.sel[navConns]; i < len(ids) {
				m.removeConnector(ids[i])
			}
			return nil, true
		}
	case navSkills:
		return m.skillsKey(k)
	}
	return nil, false
}

func (m *tuiModel) selRow2(nav int) *manageRow {
	i := m.sel[nav]
	if i >= 0 && i < len(m.d.Rows) {
		return &m.d.Rows[i]
	}
	return nil
}

func (m *tuiModel) rowByName(name string) *manageRow {
	for i := range m.d.Rows {
		if m.d.Rows[i].Name == name {
			return &m.d.Rows[i]
		}
	}
	return nil
}

// typingKey: a text box (reply, memory search) has the keys.
func (m *tuiModel) typingKey(msg tea.KeyMsg) tea.Cmd {
	k := msg.String()
	if m.nav == navMemory {
		switch k {
		case "esc":
			m.memFocus = false
			m.memIn.Blur()
			return nil
		case "enter":
			m.memFocus = false
			m.memIn.Blur()
			m.sel[navMemory] = 0
			if m.h == nil {
				return nil
			}
			return memCmd(m.h, m.memIn.Value())
		}
		var cmd tea.Cmd
		m.memIn, cmd = m.memIn.Update(msg)
		return cmd
	}
	switch k {
	case "esc":
		m.replying = false
		m.reply.Blur()
		return nil
	case "enter":
		text := strings.TrimSpace(m.reply.Value())
		m.replying = false
		m.reply.Blur()
		if text == "" || m.sel[navConvs] >= len(m.d.Threads) {
			return nil
		}
		m.reply.SetValue("")
		t := m.d.Threads[m.sel[navConvs]]
		m.convTop = -1
		return m.run(func() statusMsg {
			to, p := humanReply(t, text)
			msg := m.h.Send(p, "human", nil)
			_, _ = office.RouteAndWake(m.c, m.h)
			return statusMsg{text: "replied to " + to + " (" + msg.Act + ")", reload: true}
		})
	}
	var cmd tea.Cmd
	m.reply, cmd = m.reply.Update(msg)
	return cmd
}

// agentAction is one per-agent action (the detail pane's buttons, the
// context menu, the keys).
func (m *tuiModel) agentAction(k string, r manageRow) tea.Cmd {
	name, cn := r.Name, hive.Clean(r.Name, 32)
	switch k {
	case "enter":
		if !r.Live {
			m.status = cn + " is offline: r restarts it (resumed), m starts it with your message"
			return nil
		}
		dash := m.dash
		return m.run(func() statusMsg {
			if err := m.c.Call("agent.focus", map[string]any{"target": orDefaultStr(r.Pane, r.Name)}, nil); err != nil {
				return statusMsg{text: "focus: " + err.Error()}
			}
			return statusMsg{text: "focused " + name, quit: !dash}
		})
	case "m":
		m.modal = newForm("Message "+cn, []field{textField("Message", "", "typed into its session (offline: it starts, resumed)")}, func(m *tuiModel, v []string) tea.Cmd {
			if v[0] == "" {
				m.modal.err = "write a message first"
				return nil
			}
			m.status = "sending to " + name + "…"
			return m.run(func() statusMsg {
				res, err := office.Chat(m.c, m.h, name, v[0], func(string) {})
				switch {
				case err != nil:
					return statusMsg{text: "message: " + err.Error()}
				case res.Truncated:
					return statusMsg{text: "sent to " + name + ", cut to 4000 characters", reload: true}
				case res.Delivered:
					return statusMsg{text: "typed into " + name + "'s session; it answers there (Enter focuses it)", reload: true}
				}
				return statusMsg{text: name + " is busy: your message is typed in when it is idle", reload: true}
			})
		})
	case "t":
		m.modal = newForm("Steer "+cn+" (mid-turn note)", []field{textField("Note", "", "read at its next tool call")}, func(m *tuiModel, v []string) tea.Cmd {
			if v[0] == "" {
				m.modal.err = "write a note first"
				return nil
			}
			return m.run(func() statusMsg {
				msg, err := office.Steer(m.c, m.h, name, v[0])
				if err != nil {
					msg = "steer: " + err.Error()
				}
				return statusMsg{text: msg, reload: true}
			})
		})
	case "h":
		return m.run(func() statusMsg { return statusMsg{text: toggleHalt(m.c, m.h, r), reload: true} })
	case "i":
		h := m.h
		return m.exec(func() { _ = inboxPopup(h, name, bufio.NewReader(os.Stdin)) }, false)
	case "r":
		if !r.Live {
			m.status = "restarting " + name + " (resumed)…"
			return m.run(func() statusMsg {
				res, err := office.Restart(m.c, m.h, name, 60*time.Second)
				if err != nil {
					return statusMsg{text: "restart: " + err.Error()}
				}
				msg := name + " is back in pane " + res.Pane + ", session resumed"
				if res.Note != "" {
					msg += " (" + res.Note + ")"
				}
				return statusMsg{text: msg, reload: true}
			})
		}
		if m.h != nil {
			if _, err := office.LoadSpec(m.h, name); err != nil {
				m.status = cn + " is not supervised: type /exit in its pane, then r here"
				return nil
			}
		}
		if r.State != "idle" && r.State != "done" {
			m.status = cn + " is " + hive.Clean(r.State, 12) + ": restart it when it is idle"
			return nil
		}
		m.modal = newConfirm("Restart "+cn, "Restart "+cn+" and continue its session?", func(m *tuiModel) tea.Cmd {
			return m.run(func() statusMsg {
				if err := office.Recycle(m.h, name); err != nil {
					return statusMsg{text: "restart: " + err.Error()}
				}
				return statusMsg{text: name + " is restarting, resuming its session", reload: true}
			})
		})
	case "f":
		m.modal = newConfirm("Fire "+cn, "Fire "+cn+"? Closes its pane and archives its folder.", func(m *tuiModel) tea.Cmd {
			return func() tea.Msg {
				branch := ""
				if office.Worktree(m.h, name) != "" {
					branch = office.WorktreeBranch(m.h, name)
				}
				dst, err := office.Fire(m.c, m.h, name)
				if err != nil {
					return statusMsg{text: "fire: " + err.Error()}
				}
				return fireMsg{name: name, branch: branch, text: name + " fired, archived in " + dst}
			}
		})
	}
	return nil
}

// hireAction: y approve, n reject, e edit (Enter edits too).
func (m *tuiModel) hireAction(k string, p office.PendingHire) tea.Cmd {
	name, cn := p.Name, hive.Clean(p.Name, 32)
	switch k {
	case "y":
		return m.approve(name)
	case "n":
		m.modal = newForm("Reject "+cn, []field{textField("Reason", "", "optional: the requester is told")}, func(m *tuiModel, v []string) tea.Cmd {
			return m.run(func() statusMsg {
				if err := office.RejectHire(m.h, name, v[0]); err != nil {
					return statusMsg{text: "reject: " + err.Error()}
				}
				_, _ = office.RouteAndWake(m.c, m.h)
				return statusMsg{text: name + " rejected; " + p.From + " was told", reload: true}
			})
		})
	case "e", "enter":
		fields := []field{textField("Role", p.Role, "agent"), selectField("Engine", engineKinds, orDefaultStr(p.Kind, "claude")),
			textField("Folder", p.Cwd, "office project (~ and relative paths are fine)"), toggleField("Own worktree", p.Worktree, "a git worktree on branch sb/"+name+" (git folders only)")}
		m.modal = newForm("Edit hire request "+cn, fields, func(m *tuiModel, v []string) tea.Cmd {
			cwd := v[2]
			if cwd != "" {
				cwd = expandPath(cwd, m.ctx.cwd())
				if !isDir(cwd) {
					m.modal.err = cwd + " is not a folder"
					return nil
				}
			}
			p2, err := office.EditHire(m.h, name, v[0], v[1], cwd)
			if err == nil && (v[3] == "y") != p2.Worktree && office.IsGitRepo(orDefaultStr(p2.Cwd, m.h.Office().Project)) {
				_, err = office.SetHireWorktree(m.h, name, v[3] == "y")
			}
			if err != nil {
				m.modal.err = "edit: " + err.Error()
				return nil
			}
			m.status = name + " updated: y approves it"
			return m.reload()
		})
	}
	return nil
}

func (m *tuiModel) approve(names ...string) tea.Cmd {
	m.status = "approving " + strings.Join(names, ", ") + "…"
	m.inflight++
	return m.run(func() statusMsg {
		var out []string
		for _, n := range names {
			res, err := office.ApproveHire(m.c, m.h, n, sbBin())
			if err != nil {
				out = append(out, "approve "+n+": "+err.Error()+" (still waiting: e edits it, n rejects it)")
				continue
			}
			out = append(out, fmt.Sprintf("%s hired: pane %s, %s, sandbox %s", n, res.Pane, displayState(res.Status), res.Sandbox))
		}
		_, _ = office.RouteAndWake(m.c, m.h)
		return statusMsg{text: strings.Join(out, " · "), reload: true, op: true}
	})
}

func (m *tuiModel) approveAll() tea.Cmd {
	if len(m.d.Hires) == 0 {
		m.status = "no hire requests waiting"
		return nil
	}
	var names []string
	for _, p := range m.d.Hires {
		names = append(names, p.Name)
	}
	m.modal = newConfirm("Approve all", fmt.Sprintf("Approve all %d hire request(s)?", len(names)), func(m *tuiModel) tea.Cmd { return m.approve(names...) })
	return nil
}

// engineKinds: the hire form's engine choices (herdr agent kinds).
var engineKinds = []string{"claude", "codex", "gemini", "opencode", "qwen", "kimi", "grok", "crush", "pi", "copilot", "cursor"}

// openHire opens the hire form.
func (m *tuiModel) openHire() {
	fields := []field{textField("Name", "", "a-z, 0-9, _ - (up to 32)"), textField("Role", "", "what it does, e.g. backend dev"),
		textField("Goal", "", "standing goal (optional)"), selectField("Engine", engineKinds, "claude"),
		textField("Folder", m.ctx.cwd(), "~ and relative paths are fine"), toggleField("Own worktree", false, "git folders only: branch sb/<name>")}
	m.modal = newForm("Hire an agent (sandboxed, in its own pane)", fields, func(m *tuiModel, v []string) tea.Cmd {
		if m.h == nil {
			m.modal.err = "no office open"
			return nil
		}
		if err := checkNewName(m.h, v[0]); err != nil {
			m.modal.err = err.Error()
			m.modal.focusField(0)
			return nil
		}
		cwd := expandPath(orDefaultStr(v[4], m.ctx.cwd()), m.ctx.cwd())
		if !isDir(cwd) {
			m.modal.err = cwd + " is not a folder"
			m.modal.focusField(4)
			return nil
		}
		o := office.HireOpts{Name: v[0], Role: v[1], Goal: v[2], Kind: v[3], Cwd: cwd, Workspace: m.ctx.WorkspaceID, SbBin: sbBin(), Timeout: 60 * time.Second,
			Worktree: v[5] == "y" && office.IsGitRepo(cwd)}
		m.status = "hiring " + o.Name + "…"
		return m.run(func() statusMsg {
			res, err := office.Hire(m.c, m.h, o)
			if err != nil {
				return statusMsg{text: "hire: " + err.Error(), reload: true}
			}
			s := fmt.Sprintf("%s hired: pane %s, %s, sandbox %s", res.Name, res.Pane, displayState(res.Status), res.Sandbox)
			if res.Note != "" {
				s += " (" + res.Note + ")"
			}
			return statusMsg{text: s, reload: true}
		})
	})
}

// openConnector opens the new-connector form.
func (m *tuiModel) openConnector() {
	fields := []field{textField("Id", "", "a-z, 0-9, _ -"), textField("Command or URL", "", "npx -y @modelcontextprotocol/server-github  or  https://…"),
		textField("Agents", "", "comma separated; empty: everyone")}
	m.modal = newForm("Add a connector (MCP server)", fields, func(m *tuiModel, v []string) tea.Cmd {
		f := strings.Fields(v[1])
		if v[0] == "" || len(f) == 0 {
			m.modal.err = "give an id and a command or URL"
			return nil
		}
		c := office.Connector{}
		if strings.HasPrefix(f[0], "http://") || strings.HasPrefix(f[0], "https://") {
			c.URL = f[0]
		} else {
			c.Command, c.Args = f[0], f[1:]
		}
		for _, a := range strings.Split(v[2], ",") {
			if a = strings.TrimSpace(a); a != "" {
				c.Agents = append(c.Agents, a)
			}
		}
		if err := checkConnector(m.h, v[0], c); err != nil {
			m.modal.err = err.Error()
			return nil
		}
		id := v[0]
		return m.run(func() statusMsg {
			all, err := office.LoadConnectors(m.h)
			if err == nil {
				all[id] = c
				err = office.SaveConnectors(m.h, all)
			}
			if err == nil {
				err = writeMCPConfigs(m.h)
			}
			if err != nil {
				return statusMsg{text: "connector: " + err.Error()}
			}
			return statusMsg{text: "connector " + id + " added; agents get it on their next start", reload: true}
		})
	})
}

func (m *tuiModel) removeConnector(id string) {
	m.modal = newConfirm("Remove connector", "Remove connector "+hive.Clean(id, 40)+"?", func(m *tuiModel) tea.Cmd {
		return m.run(func() statusMsg {
			all, err := office.LoadConnectors(m.h)
			if err == nil {
				delete(all, id)
				err = office.SaveConnectors(m.h, all)
			}
			if err == nil {
				err = writeMCPConfigs(m.h)
			}
			if err != nil {
				return statusMsg{text: "connector: " + err.Error()}
			}
			return statusMsg{text: "connector " + id + " removed", reload: true}
		})
	})
}

// delivAction: Enter opens (viewer pane, or the system app for rich
// files), o the system app, d the folder.
func (m *tuiModel) delivAction(k string, d deliverable) (tea.Cmd, bool) {
	switch k {
	case "enter":
		return m.run(func() statusMsg {
			if isRich(d.Path) {
				return statusMsg{text: openSystem(d.Path)}
			}
			if err := openViewer(m.c, d.Path); err != nil {
				return statusMsg{text: "open: " + err.Error() + " · " + d.Path}
			}
			return statusMsg{text: "opened " + d.Rel + " in a pane (q closes it)"}
		}), true
	case "o":
		return m.run(func() statusMsg { return statusMsg{text: openSystem(d.Path)} }), true
	case "d":
		return m.run(func() statusMsg {
			if err := openViewer(m.c, dirOf(d.Path)); err != nil {
				return statusMsg{text: "open: " + err.Error()}
			}
			return statusMsg{text: "opened the folder in a pane"}
		}), true
	}
	return nil, false
}

// cleanLines splits agent text into lines and cleans each one.
func cleanLines(s string, maxLen int) []string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		out = append(out, hive.Clean(l, maxLen))
	}
	return out
}

func dirOf(p string) string {
	if i := strings.LastIndexByte(p, '/'); i > 0 {
		return p[:i]
	}
	return p
}

// funcExec runs a cooked-mode dialog while Bubble Tea has released the
// terminal.
type funcExec struct{ fn func() }

func (f funcExec) Run() error          { f.fn(); return nil }
func (f funcExec) SetStdin(io.Reader)  {}
func (f funcExec) SetStdout(io.Writer) {}
func (f funcExec) SetStderr(io.Writer) {}

func (m *tuiModel) exec(fn func(), reopen bool) tea.Cmd {
	return tea.Exec(funcExec{fn: func() {
		fmt.Print("\x1b[H\x1b[2J")
		keyQueue = nil
		fn()
	}}, func(error) tea.Msg { return execDoneMsg{reopen: reopen} })
}

// kanban is the task board's columns: doing, blocked, todo, done.
var kanbanNames = [4]string{"Doing", "Blocked", "To do", "Done"}

func kanbanCol(status string) int {
	switch status {
	case "doing", "in_progress", "in-progress", "active", "working":
		return 0
	case "blocked":
		return 1
	case "done", "cancelled", "canceled", "complete", "completed":
		return 3
	}
	return 2
}

func (m *tuiModel) kanban() [4][]taskCard {
	var cols [4][]taskCard
	for _, c := range m.d.Tasks {
		i := kanbanCol(c.Status)
		cols[i] = append(cols[i], c)
	}
	return cols
}

func (m *tuiModel) selCard() *taskCard {
	cols := m.kanban()
	col := cols[m.taskCol]
	if i := m.taskRow[m.taskCol]; i < len(col) {
		return &col[i]
	}
	return nil
}

// paletteItems is every action, for the command palette.
func (m *tuiModel) paletteItems() []menuItem {
	var items []menuItem
	for i := 0; i < nNav; i++ {
		n := i
		items = append(items, menuItem{"Go to " + navItems[i].name, itoa(i + 1), func(m *tuiModel) tea.Cmd { return m.setNav(n) }})
	}
	if r := m.selRow(); r != nil {
		items = append(items, m.agentMenu(*r)...)
	}
	items = append(items,
		menuItem{"Hire an agent", "a", func(m *tuiModel) tea.Cmd { m.openHire(); return nil }},
		menuItem{"Approve all hire requests", "Y", func(m *tuiModel) tea.Cmd { return m.approveAll() }},
		menuItem{"Start the orchestrator", "o", func(m *tuiModel) tea.Cmd { return m.globalKey("o") }},
		menuItem{"Switch office", "O", func(m *tuiModel) tea.Cmd { return m.globalKey("O") }},
		menuItem{"Search shared memory", "s", func(m *tuiModel) tea.Cmd { return m.globalKey("s") }},
		menuItem{"Add a connector", "c n", func(m *tuiModel) tea.Cmd { m.nav = navConns; m.openConnector(); return nil }},
		menuItem{"Stop every agent", "x", func(m *tuiModel) tea.Cmd { return m.globalKey("x") }},
		menuItem{"Keys and help", "?", func(m *tuiModel) tea.Cmd { m.modal = newText("Keys", helpText()); return nil }},
		menuItem{"Quit", "q", func(m *tuiModel) tea.Cmd { return tea.Quit }},
	)
	return items
}

// agentMenu: the per-agent actions (context menu, palette).
func (m *tuiModel) agentMenu(r manageRow) []menuItem {
	cn := hive.Clean(r.Name, 32)
	halt := "Halt "
	if r.HumanHalted {
		halt = "Unhalt "
	}
	act := func(k string) func(m *tuiModel) tea.Cmd {
		return func(m *tuiModel) tea.Cmd { return m.agentAction(k, r) }
	}
	return []menuItem{
		{"Focus " + cn + "'s pane", "enter", act("enter")},
		{"Message " + cn, "m", act("m")},
		{"Steer " + cn + " mid-turn", "t", act("t")},
		{halt + cn, "h", act("h")},
		{"Restart " + cn + " (resume)", "r", act("r")},
		{"Inbox of " + cn, "i", act("i")},
		{"Fire " + cn, "f", act("f")},
	}
}

// helpText is the ? dialog.
func helpText() []string {
	return []string{
		"Everywhere",
		"  1-9 0 / Tab / Shift+Tab views (0: Skills; or click the sidebar)",
		"  ↑↓ jk PgUp PgDn g G     select (or click, wheel scrolls)",
		"  : or Ctrl+K             command palette (every action, type to filter)",
		"  a hire · x stop all · s memory · c connectors · o orchestrator · O switch office",
		"  ? this help · q / Esc   close",
		"",
		"Agents (buttons in the detail pane; right-click a row for its menu)",
		"  Enter focus its pane · m message · t steer mid-turn · h halt/unhalt",
		"  r restart and resume · i inbox · f fire",
		"",
		"Hires: y approve · n reject · e edit · Y approve all",
		"Activity: Enter focus that agent · m message it",
		"Conversations: Enter/→ read · r reply as you · ← / Esc back",
		"Tasks: ←→ hl column · ↑↓ card · Enter all fields (click a selected card opens it)",
		"Deliverables: Enter open (viewer pane / system app) · o system app · d folder",
		"Cost: Enter go to the agent · h halt/unhalt",
		"Memory: / or Enter search · Esc leaves the box",
		"Connectors: n add · d remove",
		"Skills: n add · e agents · d remove · Enter read SKILL.md · R reload (marketplaces: sb skills market)",
		"",
		"Dialogs: Tab/↑↓ fields · ←→ Space choices · Enter next/OK · Ctrl+S OK · Esc or a click outside cancels",
	}
}

// runOfficeTUI runs the Office TUI on the alternate screen with the mouse
// on (clicks and the wheel; Shift+drag still selects text in most
// terminals).
func runOfficeTUI(c *herdr.Client, h *hive.Hive, ctx pluginCtx, o tuiOpts) error {
	setupColors()
	m := newTUIModel(c, h, ctx, o.dash)
	m.started = time.Now()
	if o.hires {
		m.hiresMode, m.started = true, time.Now()
		m.nav = navHires
	}
	_, err := tea.NewProgram(m, tea.WithAltScreen(), tea.WithMouseCellMotion()).Run()
	return err
}
