package main

// Office: manage as a Bubble Tea program. One model drives both entry
// points: the popup (sb manage) and the dashboard tab (sb manage
// --dashboard). Every action works by key and by mouse: nav, rows,
// buttons, cards and dialogs are click zones recorded by the last View;
// the wheel scrolls whatever is under it. Data comes from a tea.Cmd once
// a second; herdr calls run in tea.Cmds, never in Update.

import (
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/bubbles/textarea"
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
	navSchedules
	navSecrets
	navSetup
	navChanges
	nNav
)

var navItems = [nNav]struct{ icon, name string }{
	{"◉", "Agents"}, {"≋", "Activity"}, {"✉", "Conversations"}, {"≡", "Tasks"}, {"▤", "Deliverables"},
	{"✚", "Hires"}, {"$", "Cost / Limits"}, {"◈", "Memory"}, {"⇄", "Connectors"}, {"✦", "Skills"},
	{"◷", "Schedules"}, {"⊠", "Secrets"}, {"◫", "Setup"}, {"±", "Changes"},
}

// navGroups is the sidebar's order: what belongs together is together. Tab
// follows it too.
var navGroups = []struct {
	name string
	navs []int
}{
	{"Team", []int{navAgents, navActivity, navConvs}},
	{"Work", []int{navTasks, navDelivs, navSchedules, navChanges}},
	{"Staff and money", []int{navHires, navCost}},
	{"Know-how", []int{navMemory, navConns, navSkills}},
	{"This office", []int{navSecrets, navSetup}},
}

// navStep is the view d places after (before) nav in the sidebar.
func navStep(nav, d int) int {
	var all []int
	for _, g := range navGroups {
		all = append(all, g.navs...)
	}
	for i, n := range all {
		if n == nav {
			return all[(i+d+len(all))%len(all)]
		}
	}
	return navAgents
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
// mode (otui_solo.go): the dialog or view a popup is for, with the agent it
// is about; then: the action to go on with once an office is open.
type tuiOpts struct {
	dash, hires        bool
	mode, target, then string
}

// tuiModel is the whole program state.
type tuiModel struct {
	c      *herdr.Client
	h      *hive.Hive
	ctx    pluginCtx
	dash   bool
	self   *selfBin // the running sb, to notice an update
	trig   trigView // the Schedules view's Triggers section (otui_triggers.go)
	reexec bool     // quit to run the updated sb in its place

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
	convMax  int // the last convTop that still scrolls (set on draw)
	reply    textarea.Model
	replying bool
	replyTo  string // the thread the reply box is for
	// Deliverables: the preview (focused: the arrows scroll it).
	prevOpen         bool
	prevTop, prevMax int
	prevRoom         int        // its lines on screen
	dv               delivState // line cursor, comments, searched contents
	// Memory: the search box and the results.
	memIn      textinput.Model
	memFocus   bool
	memItems   []memory.Item
	memTotal   int
	memErr     string
	memLoaded  bool
	connCat    bool   // Connectors: the catalog instead of the installed list
	memMode    string // semantic | keyword (the badge)
	memLabel   string
	memNote    string
	mg         memGraphState // Memory's Top and Map views
	previews   map[string]preview
	w, ht      int
	status     string
	bad        bool // the status is an error
	statusAt   time.Time
	modal      *modal
	z          *zones
	clock      time.Time
	lastClick  string
	lastClickT time.Time
	hiresMode  bool
	started    time.Time
	inflight   int       // approvals running
	visitAt    time.Time // the last visit written (cmd_away.go)
	touched    bool      // a key or a click since then
	loadedOnce bool
	again      bool   // load once more after the running one
	project    string // the office's folder
	// What to select once the data has it: a thread just started, a card
	// just changed, the first unread conversation, the deliverable a
	// link was clicked for (its path; the preview opens on it).
	wantThread, wantCard, wantDeliv string
	wantUnread                      bool
	drag                            string         // the card under the pressed button
	gDrag                           string         // the graph's task under the pressed button
	gOY                             int            // the graph's scroll (rows)
	gSel                            string         // the agent the graph last followed
	gPos                            map[int][2]int // row → its box's centre on the graph
	dragOpen                        bool           // letting it go where it was opens it

	// A popup with one dialog (otui_solo.go).
	solo, busy   bool
	mode, target string
	then, after  string
	last         *modal // the form that was sent, for a retry
	off          officesView
	wv           waitView // otui_waiting.go

	jobs jobs

	// Agents: the panel's tab, the panel alone (zoom), every screen at once
	// (wall, wallCols wide), the prompt's scroll.
	tab, wallCols, promptTop int
	zoom, wall               bool
	machine                  []setupItem // Setup: what checkMachine found

	// Skills (otui_skills.go).
	sk skillsView

	// Searches, filters, the graph and file history (otui_filters.go).
	vf viewFilters
	// Deliverables: topics, pins and statuses (otui_docs.go), the document
	// alone (otui_reader.go).
	dl docsView
	rd readerView

	// Secrets (otui_secrets.go).
	sv secretsView
	// Changes: branches, files, diffs and review comments (otui_changes.go).
	ch changesView
}

func newTUIModel(c *herdr.Client, h *hive.Hive, ctx pluginCtx, dash bool) *tuiModel {
	m := &tuiModel{c: c, h: h, ctx: ctx, dash: dash, z: &zones{}, previews: map[string]preview{}, convTop: -1, w: 100, ht: 30, clock: time.Now()}
	m.reply = newArea("", "your answer")
	m.memIn = textinput.New()
	m.memIn.Prompt = "⌕ "
	m.memIn.Placeholder = "search what the office knows"
	m.vf = newViewFilters()
	m.sv = newSecretsView()
	m.rd = newReaderView()
	if h != nil {
		m.ld = newLoader(c, h)
		m.d.Session = h.Name()
		m.project = h.Office().Project
	}
	return m
}

type tickMsg time.Time

// statusMsg is how an action ended: the status line; reload reads the
// office again.
type statusMsg struct {
	text         string
	reload       bool
	quit         bool
	op           bool   // an approval ended
	fail         bool   // it did not work: text says why
	thread, card string // select this conversation, this task
	report       *modal // the outcome, worth a dialog
}

// fireMsg: an agent was fired; its worktree may be removed next.
type fireMsg struct {
	name, branch, text string
	docker             bool // it had Docker through the office: offer to remove what it made
}

func tick() tea.Cmd { return tea.Tick(time.Second, func(t time.Time) tea.Msg { return tickMsg(t) }) }

func (m *tuiModel) Init() tea.Cmd {
	cmds := []tea.Cmd{m.reload(), tick()}
	if !m.solo {
		cmds = append(cmds, m.checkSetup())
	}
	if m.mode != "" {
		cmds = append(cmds, m.start(m.mode, m.target))
	} else if m.h == nil && m.c != nil {
		c := m.c
		cmds = append(cmds, func() tea.Msg { return loadOffices(c) })
	}
	return tea.Batch(cmds...)
}

// reload starts a load unless one runs.
func (m *tuiModel) reload() tea.Cmd {
	if m.ld == nil {
		return nil
	}
	if m.loading {
		m.again = true
		return nil
	}
	m.loading = true
	sel := ""
	if r := m.selRow(); r != nil {
		sel = r.Name
	}
	m.ld.wall.Store(m.nav == navAgents && m.wall)
	m.ld.screen.Store(m.nav == navAgents)
	m.ld.changes.Store(m.nav == navChanges)
	m.ld.tree.Store(m.ch.tree)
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
		return len(m.delivRows())
	case navHires:
		return len(m.d.Hires)
	case navCost:
		return len(m.d.Rows)
	case navMemory:
		return m.memLen()
	case navConns:
		return m.connLen()
	case navSkills:
		return len(m.sk.list)
	case navSchedules:
		return len(m.d.Schedules)
	case navSecrets:
		return len(m.vaultRows())
	case navSetup:
		return len(m.setupItems())
	case navChanges:
		return len(m.changeRows())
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
	if m.nav == navSchedules && m.trig.on {
		m.trig.sel = clampInt(m.trig.sel+d, 0, max(len(m.trig.list)-1, 0))
		return
	}
	switch m.nav {
	case navTasks:
		m.taskRow[m.taskCol] += d
	case navChanges:
		m.changesMove(d)
		return
	case navConvs:
		if m.convOpen {
			m.scrollConv(d)
			return
		}
		m.sel[navConvs] += d
		m.convTop = -1
	case navDelivs:
		if hs := m.vf.hist; hs != nil && m.histOpen() {
			hs.sel = clampInt(hs.sel+d, 0, max(len(hs.commits)-1, 0))
			return
		}
		if m.prevOpen && m.dv.ok {
			m.delivMove(d)
			return
		}
		if m.prevOpen {
			m.prevTop = clampInt(clampInt(m.prevTop, 0, m.prevMax)+d, 0, m.prevMax)
			return
		}
		m.sel[navDelivs] += d
		m.prevTop = 0
	case navAgents:
		if m.zoom && m.tab == tabPrompt {
			m.promptTop = max(m.promptTop+d, 0)
			return
		}
		if m.wall && (d == 1 || d == -1) {
			d *= max(m.wallCols, 1)
			if n := m.sel[navAgents] + d; n < 0 || n >= len(m.d.Rows) {
				return
			}
		}
		m.sel[navAgents] += d
		m.promptTop = 0
	default:
		m.sel[m.nav] += d
	}
	m.clampSel()
}

func (m *tuiModel) setNav(n int) tea.Cmd {
	m.nav = clampInt(n, 0, nNav-1)
	m.convOpen, m.replying, m.prevOpen, m.rd.on = false, false, false, false
	m.reply.Blur()
	if m.nav == navTasks && m.selCard() == nil {
		for i, col := range m.kanban() { // an empty column is no place to start
			if len(col) > 0 {
				m.taskCol = i
				break
			}
		}
	}
	if m.nav == navDelivs && m.h != nil {
		if _, err := os.Stat(office.DocsPath(m.h)); err != nil { // the first look: what is there is not news
			m.updateDocs(func(*office.Docs) {})
		}
	}
	if m.nav == navSkills {
		m.loadSkills()
	}
	if m.nav == navSecrets {
		m.refreshVault()
	}
	if m.nav == navChanges && m.ld != nil {
		m.ld.changes.Store(true)
		return m.reload()
	}
	if m.nav == navSetup {
		return m.checkSetup()
	}
	if m.nav == navMemory && !m.memLoaded && m.h != nil {
		m.memLoaded, m.mg.asked = true, true
		return tea.Batch(memCmd(m.h, ""), memGraphCmd(m.h))
	}
	return nil
}

func fileExt(p string) string {
	if i := strings.LastIndexByte(p, '.'); i >= 0 && !strings.ContainsRune(p[i:], '/') {
		return p[i:]
	}
	return ""
}

// typing: a text box has the keys.
func (m *tuiModel) typing() bool {
	return m.rd.finding || (m.nav == navConvs && m.replying) || (m.nav == navMemory && m.memFocus) ||
		(m.nav == navTasks && m.vf.taskFocus) || (m.nav == navDelivs && m.vf.delivFocus) || (m.nav == navSecrets && m.sv.focus)
}

// Update handles one message; a popup with nothing left to ask closes.
func (m *tuiModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	was := m.status
	cmd := m.update(msg)
	m.noteOpened()
	if m.status != was {
		m.statusAt = m.clock
	}
	if m.solo && m.modal == nil && !m.busy {
		return m, tea.Quit
	}
	return m, cmd
}

func (m *tuiModel) update(msg tea.Msg) tea.Cmd {
	if m.filterMsg(msg) {
		return nil
	}
	if m.changesMsg(msg) {
		return nil
	}
	if cmd, ok := m.waitUpdate(msg); ok {
		return cmd
	}
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w, m.ht = msg.Width, msg.Height
	case tickMsg:
		if cmd := m.visited(); cmd != nil {
			return tea.Batch(cmd, m.ticked(msg))
		}
		return m.ticked(msg)
	case machineMsg:
		m.machine = msg.items
		if m.status == "looking again…" {
			m.status = "up to date"
		}
		m.clampSel()
	case connVersionMsg:
		m.connVersion(msg)
	case staleMsg:
		m.updateLoaded(msg)
	case docDiffMsg:
		m.docDiffDone(msg)
	case dataMsg:
		if msg.gen != m.gen {
			return nil
		}
		m.loading = false
		m.setData(msg.d)
		var cmd tea.Cmd
		if m.wantUnread {
			m.wantUnread = false
			if m.d.HumanUnread > 0 {
				cmd = m.nextUnread()
			}
		}
		if m.hiresMode && len(m.d.Hires) == 0 && m.inflight == 0 && m.modal == nil {
			return tea.Quit
		}
		if m.again {
			m.again = false
			return tea.Batch(cmd, m.reload())
		}
		return cmd
	case renamedMsg:
		return m.renamed(msg)
	case statusMsg:
		m.status, m.bad = msg.text, msg.fail
		if msg.op {
			m.inflight = max(m.inflight-1, 0)
		}
		if msg.quit {
			return tea.Quit
		}
		if msg.thread != "" {
			m.wantThread = msg.thread
		}
		if msg.card != "" {
			m.wantCard = msg.card
		}
		if m.solo {
			return m.soloDone(msg)
		}
		if msg.report != nil { // an export or an import: Esc goes back to the list
			m.modal = msg.report
			c := m.c
			return tea.Batch(m.reload(), func() tea.Msg { return loadOffices(c) })
		}
		if msg.reload {
			return m.reload()
		}
	case fireMsg:
		m.status, m.bad, m.busy = msg.text, false, false
		if msg.docker {
			next := msg
			next.docker = false
			name := msg.name
			m.modal = newConfirm("Docker clean-up", name+" is fired. Remove its Docker containers, volumes, networks and images (those labelled for it)?", func(m *tuiModel) tea.Cmd {
				m.busy = true
				return func() tea.Msg {
					var b strings.Builder
					if err := dockerPrune(m.h, name, &b); err != nil {
						next.text += "; Docker clean-up: " + err.Error()
					} else {
						next.text += "; " + strings.TrimSpace(b.String())
					}
					return next
				}
			})
			m.modal.ok = "Remove"
			m.modal.back = func(m *tuiModel) {
				if next.branch != "" {
					m.modal = m.worktreeAsk(next.name, next.branch)
				}
			}
			return m.reload()
		}
		if msg.branch == "" {
			if m.solo {
				return m.soloDone(statusMsg{text: msg.text})
			}
			return m.reload()
		}
		m.modal = m.worktreeAsk(msg.name, msg.branch)
		return m.reload()
	case officesMsg:
		sel := ""
		if o := m.selOffice(); o != nil {
			sel = o.Name
		}
		m.off.officesMsg = msg
		if !m.off.loaded && sel == "" {
			sel = msg.active
		}
		m.off.loaded = true
		m.off.sel = clampInt(m.off.sel, 0, max(len(msg.list)-1, 0))
		for i, o := range msg.list {
			if o.Name == sel {
				m.off.sel = i
			}
		}
		if m.h == nil && m.mode == "" && m.modal == nil && len(msg.list) > 0 {
			m.showOffices("")
		}
	case appOfficesMsg:
		if md := m.modal; md != nil && md.tag == "import" {
			md.items = m.importItems(msg.list, true)
			md.msel = min(md.msel, max(len(md.shown())-1, 0))
		}
	case officeMsg:
		return m.opened(msg)
	case memGraphMsg:
		m.setMemGraph(msg)
	case memMsg:
		m.memItems, m.memTotal, m.memErr = msg.items, msg.total, ""
		m.memMode, m.memLabel, m.memNote = msg.mode, msg.label, msg.note
		if msg.err != nil {
			m.memErr = msg.err.Error()
		}
		m.clampSel()
	case awayMsg:
		m.awayRead(msg)
	case visitMsg:
		if msg.short != "" && m.modal == nil && m.status == "" {
			m.status, m.bad = msg.short, false
		}
	case tea.MouseMsg:
		m.touched = m.touched || msg.Action != tea.MouseActionMotion
		return m.mouse(msg)
	case tea.KeyMsg:
		m.touched = true
		return m.key(msg)
	}
	return nil
}

// ticked is one second of the clock.
func (m *tuiModel) ticked(msg tickMsg) tea.Cmd {
	m.clock = time.Time(msg)
	if m.waitingOpen() {
		if cmd := m.loadWaiting(); m.solo {
			return tea.Batch(cmd, tick())
		} else {
			return tea.Batch(cmd, m.reload(), tick())
		}
	}
	if m.solo { // one dialog: what it needs was read at the start
		return tick()
	}
	if m.rd.alone { // the document is read as it is on disk; the office can wait
		if m.clock.Second()%10 == 0 {
			return tea.Batch(m.reload(), tick())
		}
		return tick()
	}
	if m.dash && m.self != nil && m.modal == nil && !m.busy && m.self.changed() {
		m.reexec = true
		return tea.Quit
	}
	if cmd := m.followWorkspace(); cmd != nil {
		return tea.Batch(cmd, tick())
	}
	return tea.Batch(m.reload(), tick())
}

// setData takes a new snapshot. Each view keeps what is selected, not its
// row number: lists move under the human as mail and work come in.
func (m *tuiModel) setData(d tuiData) {
	agent, cost, hire, deliv, conn, card, conv := "", "", "", "", "", "", m.wantThread
	if r := m.selRow(); r != nil {
		agent = r.Name
	}
	if r := m.selRow2(navCost); r != nil {
		cost = r.Name
	}
	if p := m.selHire(); p != nil {
		hire = p.Name
	}
	if l, i := m.delivRows(), m.sel[navDelivs]; i > 0 && i < len(l) {
		deliv = l[i].rowKey()
	}
	if id, _, ok := m.selConn(); ok {
		conn = id
	}
	if c := m.selCard(); c != nil {
		card = c.key()
	}
	if t := m.selThread(); t != nil && conv == "" {
		conv = t.ID
	}
	var ev *feedItem
	if i := m.sel[navActivity]; i > 0 && i < len(m.d.Feed) { // the first row follows the newest
		it := m.d.Feed[i]
		ev = &it
	}
	m.d = d
	m.loadedOnce = true
	for i, r := range d.Rows {
		if r.Name == agent {
			m.sel[navAgents] = i
		}
		if r.Name == cost {
			m.sel[navCost] = i
		}
	}
	for i, p := range d.Hires {
		if p.Name == hire {
			m.sel[navHires] = i
		}
	}
	if deliv != "" {
		m.selDelivRow(deliv)
	}
	if _, ok := findDeliverable(m.d.Delivs, m.wantDeliv); ok && m.wantDeliv != "" {
		if !m.showDeliv(m.wantDeliv) {
			m.prevOpen = false
		}
		m.prevOpen, m.wantDeliv = m.prevOpen && m.nav == navDelivs, ""
	}
	for i, t := range d.Threads {
		if t.ID == conv {
			m.sel[navConvs] = i
			if t.ID == m.wantThread {
				m.wantThread, m.convOpen, m.convTop = "", m.nav == navConvs, -1
			}
		}
	}
	for i := range d.Feed {
		if ev != nil && d.Feed[i] == *ev {
			m.sel[navActivity] = i
			break
		}
	}
	if conn != "" && !m.connCat {
		for i, id := range m.connIDs() {
			if id == conn {
				m.sel[navConns] = i
			}
		}
	}
	if card != "" {
		m.selectCard(card)
	}
	if m.wantCard != "" && m.selectCard(m.wantCard) {
		m.wantCard = ""
	}
	m.clampSel()
}

// run runs an action off the UI goroutine.
func (m *tuiModel) run(fn func() statusMsg) tea.Cmd {
	return m.jobs.track(func() tea.Msg { return fn() })
}

// jobStatus runs a job that closes panes (cmd_job.go).
func jobStatus(j job) statusMsg {
	text, err := j.detached()
	if err != nil {
		return failed(err.Error())
	}
	return statusMsg{text: text, reload: true}
}

// jobs are the actions under way: the program closes when the human says
// so, and the process ends when they did.
type jobs struct {
	wg    sync.WaitGroup
	mu    sync.Mutex
	n     int
	ended bool // nobody reads the messages any more
	late  string
}

func (j *jobs) track(fn func() tea.Msg) tea.Cmd {
	return func() tea.Msg {
		j.mu.Lock()
		j.n++
		j.wg.Add(1)
		j.mu.Unlock()
		defer j.wg.Done()
		msg := fn()
		j.mu.Lock()
		defer j.mu.Unlock()
		j.n--
		if j.ended {
			switch msg := msg.(type) {
			case statusMsg:
				j.late = msg.text
			case fireMsg:
				j.late = msg.text
				if msg.branch != "" {
					j.late += "; its worktree stays"
				}
			case officeMsg:
				j.late = msg.outcome()
			case waitDoneMsg:
				j.late = msg.text
			}
		}
		return msg
	}
}

// finish waits for the actions under way once the program ended; it
// returns the outcome nobody saw.
func (j *jobs) finish(doing string) string {
	j.mu.Lock()
	j.ended = true
	n := j.n
	j.mu.Unlock()
	if n == 0 {
		return ""
	}
	fmt.Println("finishing: " + hive.Clean(doing, 300))
	j.wg.Wait()
	return j.late
}

// key handles one key press.
func (m *tuiModel) key(msg tea.KeyMsg) tea.Cmd {
	k := msg.String()
	if m.hiresMode && time.Since(m.started) < 1500*time.Millisecond && k != "ctrl+c" {
		return nil // the popup opened under the human's typing: ignore it
	}
	if !m.hiresMode && time.Since(m.started) < 700*time.Millisecond && k != "ctrl+c" && (m.dash || strayKey(msg)) {
		return nil // stray terminal replies right after start are not keys
	}
	if m.busy {
		if k == "ctrl+c" {
			return tea.Quit
		}
		return nil
	}
	if m.modal != nil {
		return m.modalKey(msg)
	}
	if m.h == nil && m.d.Session == "" {
		return m.noOfficeKey(k)
	}
	if m.typing() {
		return m.typingKey(msg)
	}
	if m.rd.on {
		if cmd, ok := m.readerKey(k); ok {
			return cmd
		}
	}
	if m.nav == navMemory && m.memEffView() == memMap {
		if cmd, ok := m.memViewKey(k); ok {
			return cmd // the arrows move on the map
		}
	}
	switch k {
	case "ctrl+c", "q":
		return tea.Quit
	case "esc":
		if m.nav == navDelivs && m.prevOpen && m.dv.marked {
			m.dv.marked = false
			return nil
		}
		if m.convOpen || m.prevOpen {
			m.convOpen, m.prevOpen = false, false
			return nil
		}
		if m.nav == navChanges && m.changesBack() {
			return nil
		}
		if m.escFilters() {
			return nil
		}
		if m.nav == navAgents && (m.zoom || m.wall) {
			if m.zoom {
				m.zoom = false
			} else {
				m.wall = false
			}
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
		return m.setNav(navStep(m.nav, 1))
	case "shift+tab":
		return m.setNav(navStep(m.nav, -1))
	case "1", "2", "3", "4", "5", "6", "7", "8", "9":
		return m.setNav(int(k[0] - '1'))
	case "0":
		return m.setNav(navSkills)
	case "S":
		return m.setNav(navSchedules)
	case "V":
		return m.setNav(navSecrets)
	case "C":
		if m.nav == navSecrets {
			break // Secrets: duplicate a runner
		}
		return m.setNav(navChanges)
	case "P":
		return m.globalKey(k)
	case "up", "k", "down", "j":
		if m.nav == navAgents && m.vf.graph && m.graphMove(k) {
			return nil // to the nearest box that way
		}
		m.moveSel(map[string]int{"up": -1, "k": -1, "down": 1, "j": 1}[k])
		return nil
	case "pgup":
		m.moveSel(-m.pageStep())
		return nil
	case "pgdown":
		m.moveSel(m.pageStep())
		return nil
	case "home", "g":
		if k == "g" && m.nav == navConns {
			break // Grants
		}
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

// pageStep is what PgUp and PgDn move: a screen of the document that is
// read (two lines stay), else ten rows.
func (m *tuiModel) pageStep() int {
	if m.nav == navDelivs && m.prevOpen && !m.histOpen() && m.prevRoom > 3 {
		return m.prevRoom - 2
	}
	return 10
}

// globalKey: the office-wide actions, from any view.
func (m *tuiModel) globalKey(k string) tea.Cmd {
	switch k {
	case "a":
		m.openHire()
	case "x":
		m.modal = newConfirm("Stop all", "Stop every hive agent? Panes close; folders, mail and memory stay.", func(m *tuiModel) tea.Cmd {
			return m.run(func() statusMsg {
				return jobStatus(job{Do: "stop-all", Root: m.h.Root})
			})
		})
		m.modal.ok = "Stop all"
	case "s":
		return m.start("memory", "")
	case "i":
		return m.nextUnread()
	case "N":
		m.openCompose("")
	case "c":
		return m.setNav(navConns)
	case ",":
		return m.setNav(navSetup)
	case "E":
		m.pickAgent("Edit which agent?", func(m *tuiModel, n string) { m.openEdit(n) })
	case "o":
		m.status = "starting the orchestrator…"
		return m.run(func() statusMsg {
			if err := runAction(m.c, m.h, "orchestrator", m.ctx); err != nil {
				return failed("orchestrator: " + err.Error())
			}
			return statusMsg{text: "orchestrator is up", reload: true}
		})
	case "O":
		return m.openOffices("")
	case "Y":
		return m.approveAll()
	case "!":
		return m.openWaiting()
	case "W":
		return m.openAway()
	case "P":
		return m.toggleOfficePause()
	}
	return nil
}

// viewKey: the current view's keys. false: not one of them.
func (m *tuiModel) viewKey(k string) (tea.Cmd, bool) {
	switch m.nav {
	case navAgents:
		if r := m.selRow(); r != nil {
			switch k {
			case "enter", "m", "t", "h", "r", "i", "f", "e", "A":
				return m.agentAction(k, *r), true
			case "<", ">", "shift+up", "shift+down":
				d := map[string]int{"<": -1, "shift+up": -1, ">": 1, "shift+down": 1}[k]
				name := r.Name
				return m.run(func() statusMsg {
					order, err := office.MoveAgent(m.h, name, d)
					if err != nil {
						return failed(err.Error())
					}
					_, _ = office.RouteAndWake(m.c, m.h) // the sidebar's Alt numbers
					return statusMsg{text: name + " is now Alt+" + itoa(slices.Index(order, name)+1), reload: true}
				}), true
			case "w":
				m.wall, m.zoom, m.vf.graph = !m.wall, false, false
				return m.reload(), true
			case "v":
				m.vf.graph, m.wall, m.zoom = !m.vf.graph, false, false
				return nil, true
			case "z", " ":
				m.zoom = !m.zoom
				if m.zoom {
					m.wall = false
				}
				return nil, true
			case "T":
				if m.vf.graph {
					m.openHandOver(*r)
					return nil, true
				}
			case "left", "right", "l":
				if m.vf.graph && m.graphMove(k) {
					return nil, true
				}
				d := map[string]int{"left": -1, "right": 1, "l": 1}[k]
				if m.wall || m.vf.graph {
					m.sel[navAgents] = clampInt(m.sel[navAgents]+d, 0, len(m.d.Rows)-1)
				} else {
					m.tab, m.promptTop = (m.tab+d+nAgentTabs)%nAgentTabs, 0
				}
				return nil, true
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
		if k == "l" || k == "L" {
			// "I switched account / the limit is over": l this agent, L all
			// (and the usage windows).
			var args []string
			if r := m.selRow2(navCost); k == "l" {
				if r == nil {
					return nil, true
				}
				args = []string{r.Name}
			}
			c, h := m.c, m.h
			return m.run(func() statusMsg {
				msg, err := clearLimits(c, h, args, time.Now())
				if err != nil {
					return failed(err.Error())
				}
				return statusMsg{text: msg, reload: true}
			}), true
		}
	case navConvs:
		switch k {
		case "enter", "right", "l":
			return m.openThread(), true
		case "r":
			return m.startReply(), true
		case "n", "+":
			m.openCompose("")
			return nil, true
		case "u", "i":
			return m.nextUnread(), true
		case "M":
			if m.d.HumanUnread > 0 {
				m.status = "all read"
			}
			return m.markRead("all"), true
		case "left", "h":
			m.convOpen = false
			return nil, true
		case " ":
			if m.convOpen {
				m.scrollConv(10)
			}
			return nil, true
		}
	case navTasks:
		if cmd, ok := m.tasksKey(k); ok {
			return cmd, true
		}
		if c := m.selCard(); c != nil && k == "R" {
			return m.replaceCard(*c), true
		}
	case navDelivs:
		if k == "backspace" && m.prevOpen && !m.histOpen() && m.linkBack() {
			return nil, true
		}
		if cmd, ok := m.docsKey(k); ok {
			return cmd, true
		}
		if cmd, ok := m.delivReviewKey(k); ok {
			return cmd, true
		}
		if cmd, ok := m.delivFilterKey(k); ok {
			return cmd, true
		}
		switch k {
		case "right", "l":
			m.prevOpen = m.delivSelected() != nil
			return nil, true
		case "left", "h":
			m.prevOpen = false
			return nil, true
		case " ":
			m.prevTop = clampInt(m.prevTop+10, 0, m.prevMax)
			return nil, true
		}
		if d := m.delivSelected(); d != nil {
			if cmd, ok := m.delivAction(k, *d); ok {
				return cmd, true
			}
		}
	case navHires:
		if cmd, ok := m.askKey(k); ok { // approvals (otui_approvals.go)
			return cmd, true
		}
		if p := m.selHire(); p != nil {
			switch k {
			case "y", "n", "e", "enter":
				return m.hireAction(k, *p), true
			}
		}
	case navMemory:
		if cmd, ok := m.memViewKey(k); ok {
			return cmd, true
		}
		if k == "z" {
			m.openCondense()
			return nil, true
		}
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
			m.modal = newText(title, nil)
			m.modal.draw = func(_ *tuiModel, w int) []string {
				out := mdMail(it.Text, w)
				for _, l := range foot {
					out = append(out, stFaint.Render(clip(l, w)))
				}
				return out
			}
			return nil, true
		}
		if k == "n" || k == "+" {
			m.openRemember()
			return nil, true
		}
		if k == "/" || k == "enter" {
			m.memFocus = true
			m.memIn.Focus()
			return nil, true
		}
	case navConns:
		if cmd, ok := m.connKey(k); ok {
			return cmd, true
		}
	case navSkills:
		return m.skillsKey(k)
	case navSetup:
		return m.setupKey(k)
	case navSchedules:
		return m.schedKey(k)
	case navSecrets:
		return m.secretsKey(k)
	case navChanges:
		return m.changesKey(k)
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
	if m.rd.on {
		return m.findTypingKey(msg)
	}
	if m.nav == navTasks || m.nav == navDelivs {
		return m.filterTypingKey(msg)
	}
	if m.nav == navSecrets {
		return m.vaultTypingKey(msg)
	}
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
			if strings.TrimSpace(m.memIn.Value()) == "" {
				return tea.Batch(memCmd(m.h, ""), memGraphCmd(m.h)) // back to the top: read it again
			}
			return memCmd(m.h, m.memIn.Value())
		}
		var cmd tea.Cmd
		m.memIn, cmd = m.memIn.Update(msg)
		return cmd
	}
	if cmd, ok := areaKey(&m.reply, msg); ok {
		return cmd
	}
	switch k {
	case "esc":
		m.replying = false // the draft stays for the next r
		m.reply.Blur()
	case "enter", "ctrl+s":
		return m.sendReply()
	}
	return nil
}

// openRemember: the human saves something to the shared memory.
func (m *tuiModel) openRemember() {
	fs := []field{areaField("Remember", "", "a fact, a decision, a lesson: short and self-contained"), textField("Tags", "", "comma separated (optional)")}
	m.modal = newForm("Remember something", fs, func(m *tuiModel, v []string) tea.Cmd {
		if v[0] == "" {
			m.modal.err = "Write what to remember."
			return nil
		}
		return tea.Sequence(m.run(func() statusMsg {
			msg, err := rememberFor(m.h, "human", v[0], v[1])
			if err != nil {
				return failed("not remembered: " + err.Error())
			}
			return statusMsg{text: msg}
		}), memCmd(m.h, m.memIn.Value()), memGraphCmd(m.h))
	})
	m.modal.ok = "Save"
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
				return failed("focus: " + err.Error())
			}
			return statusMsg{text: "focused " + name, quit: !dash}
		})
	case "m":
		m.openMessage(name, "")
	case "e":
		m.openEdit(name)
	case "A":
		m.openAccess(name)
	case "t":
		m.openSteer(name)
	case "h":
		return m.run(func() statusMsg { return statusMsg{text: toggleHalt(m.c, m.h, r), reload: true} })
	case "i":
		return m.openInbox(name)
	case "r":
		if !r.Live {
			m.status = "restarting " + name + " (resumed)…"
			return m.run(func() statusMsg {
				res, err := office.Restart(m.c, m.h, name, 60*time.Second)
				if err != nil {
					return failed("restart: " + err.Error())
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
		now := func(m *tuiModel) tea.Cmd {
			return m.run(func() statusMsg {
				if err := office.Recycle(m.h, name); err != nil {
					return failed("restart: " + err.Error())
				}
				return statusMsg{text: name + " is restarting, resuming its session", reload: true}
			})
		}
		if m.c != nil {
			if lost := office.RestartBlockers(m.c, m.h, name, herdr.Agent{PaneID: r.Pane, Status: r.State}); len(lost) > 0 {
				m.modal = newMenu("Restart "+cn+": "+strings.Join(lost, "; "), []menuItem{
					{"When it is free: nothing is lost", "", func(m *tuiModel) tea.Cmd {
						return m.run(func() statusMsg {
							if err := office.WhenFree(m.h, name, true); err != nil {
								return failed("restart: " + err.Error())
							}
							office.ScheduleWhenFree(m.h, sbBin())
							return statusMsg{text: name + " restarts as soon as it is free"}
						})
					}},
					{"Now: that is lost, its session goes on", "", now},
					{"Not now", "", func(m *tuiModel) tea.Cmd { _ = office.WhenFree(m.h, name, false); return nil }},
				})
				return nil
			}
		} else if r.State != "idle" && r.State != "done" {
			m.status = cn + " is " + hive.Clean(r.State, 12) + ": restart it when it is idle"
			return nil
		}
		m.modal = newConfirm("Restart "+cn, "Restart "+cn+" and continue its session?", now)
		m.modal.ok = "Restart"
	case "f":
		m.modal = newConfirm("Fire "+cn, "Fire "+cn+"? Closes its pane and archives its folder.", func(m *tuiModel) tea.Cmd {
			return m.jobs.track(func() tea.Msg {
				branch := ""
				if office.Worktree(m.h, name) != "" {
					branch = office.WorktreeBranch(m.h, name)
				}
				docker := office.DockerMode(m.h, name) != office.DockerOff
				text, err := job{Do: "fire", Root: m.h.Root, Agent: name}.detached()
				if err != nil {
					return failed(err.Error())
				}
				return fireMsg{name: name, branch: branch, text: text, docker: docker}
			})
		})
		m.modal.ok = "Fire"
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
					return failed("reject: " + err.Error())
				}
				_, _ = office.RouteAndWake(m.c, m.h)
				return statusMsg{text: name + " rejected; " + p.From + " was told", reload: true}
			})
		})
		m.modal.ok = "Reject"
	case "e", "enter":
		if p.Archive || p.Temp != nil && k == "enter" {
			m.modal = newText("Request · "+cn, requestText(p))
			return nil
		}
		fields := []field{textField("Role", p.Role, "agent"), engineField(orDefaultStr(p.Kind, "claude")), modelField(orDefaultStr(p.Kind, "claude"), p.Model),
			textField("Folder", p.Cwd, "office project (~ and relative paths are fine)"), toggleField("Own worktree", p.Worktree, "a git worktree on branch sb/"+name+"/work (git folders only)"),
			withHint(selectField("Docker", []string{"off", "read", "manage"}, orDefaultStr(p.Docker, "off")), "Docker through the office"),
			withHint(selectField("Git over SSH", []string{"off", "read", "write"}, orDefaultStr(p.GitMode(), "off")), "its project's remotes through the office: fetch, or fetch and push (not main, master or deletes)")}
		m.modal = newForm("Edit hire request "+cn, fields, func(m *tuiModel, v []string) tea.Cmd {
			cwd := v[3]
			if cwd != "" {
				cwd = expandPath(cwd, m.ctx.cwd())
				if !isDir(cwd) {
					m.modal.err = cwd + " is not a folder"
					return nil
				}
			}
			p2, err := office.EditHire(m.h, name, v[0], v[1], cwd)
			if err == nil && v[2] != p2.Model {
				p2, err = office.SetHireModel(m.h, name, v[2])
			}
			if err == nil && (v[4] == "y") != p2.Worktree && office.IsGitRepo(orDefaultStr(p2.Cwd, m.h.Office().Project)) {
				_, err = office.SetHireWorktree(m.h, name, v[4] == "y")
			}
			if dk, gm := strings.TrimPrefix(v[5], "off"), strings.TrimPrefix(v[6], "off"); err == nil && (dk != p2.Docker || gm != p2.GitMode()) {
				_, err = office.SetHireAccess(m.h, name, dk, gm)
			}
			if err != nil {
				m.modal.err = "edit: " + err.Error()
				return nil
			}
			m.status = name + " updated: y approves it"
			return m.reload()
		})
		m.modal.named(fEngine).onChange = syncEngine(orDefaultStr(p.Kind, "claude"), p.Model, "")
		m.modal.ok = "Save"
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
			if res.Status == "archived" { // an archive request (archreq.go)
				out = append(out, n+" "+res.Note)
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
		if !p.Archive { // letting someone go is approved one by one
			names = append(names, p.Name)
		}
	}
	if len(names) == 0 {
		m.status = "only archive requests wait: y approves the selected one"
		return nil
	}
	m.modal = newConfirm("Approve all", fmt.Sprintf("Approve all %d hire request(s)?", len(names)), func(m *tuiModel) tea.Cmd { return m.approve(names...) })
	return nil
}

// engineKinds: the hire form's engine choices (herdr agent kinds).
var engineKinds = []string{"claude", "codex", "gemini", "opencode", "qwen", "kimi", "grok", "crush", "pi", "copilot", "cursor"}

// openHire opens the hire form.
func (m *tuiModel) openHire() {
	fields := []field{textField("Name", "", "a-z, 0-9, _ - (up to 32)"), textField("Role", "", "what it does, e.g. backend dev"),
		textField("Goal", "", "standing goal (optional)"), engineField("claude"), modelField("claude", ""), effortField(),
		textField("Folder", tilde(orDefaultStr(m.project, m.ctx.cwd())), "~ and relative paths are fine"), toggleField("Own worktree", false, "git folders only: branch sb/<name>/work"),
		textField(fWTSetup, "", "own worktree: a command run in it first, e.g. npm ci (optional)"), textField(fWTTeardown, "", "own worktree: run before it is removed (optional)")}
	m.modal = newForm("Hire an agent", fields, func(m *tuiModel, v []string) tea.Cmd {
		if m.h == nil {
			m.modal.err = "no office open"
			return nil
		}
		if err := checkNewName(m.h, v[0]); err != nil {
			m.modal.err = err.Error()
			m.modal.focusField(0)
			return nil
		}
		md := m.modal
		cwd := expandPath(orDefaultStr(md.val(fFolder), m.ctx.cwd()), m.ctx.cwd())
		if !isDir(cwd) {
			return md.fail(fFolder, cwd+" is not a folder")
		}
		if !office.EngineInstalled(v[3]) {
			return md.fail(fEngine, v[3]+" is not installed: the Setup view (,) says how")
		}
		o := office.HireOpts{Name: v[0], Role: v[1], Goal: v[2], Kind: v[3], Cwd: cwd, Workspace: m.ctx.WorkspaceID, SbBin: sbBin(), Timeout: 60 * time.Second, Model: md.val(fModel), Effort: md.val(fEffort),
			Worktree: md.val("Own worktree") == "y" && office.IsGitRepo(cwd)}
		if o.Worktree {
			if err := office.SetAgentWorktreeSettings(m.h, o.Name, md.val(fWTSetup), md.val(fWTTeardown)); err != nil {
				return md.fail(fWTSetup, err.Error())
			}
		}
		m.status = "hiring " + o.Name + "…"
		return m.run(func() statusMsg {
			res, err := office.Hire(m.c, m.h, o)
			if err != nil {
				return statusMsg{text: "hire: " + err.Error(), reload: true, fail: true}
			}
			s := fmt.Sprintf("%s hired: pane %s, %s, sandbox %s", res.Name, res.Pane, displayState(res.Status), res.Sandbox)
			if res.Note != "" {
				s += " (" + res.Note + ")"
			}
			return statusMsg{text: s, reload: true}
		})
	})
	m.modal.ok = "Hire"
	m.modal.named(fEngine).onChange = syncEngine("claude", "", "")
	m.modal.named(fEngine).onChange(m.modal)
	m.modal.first = strings.Join(m.modal.values(), "\x00")
}

// delivAction: Enter opens (viewer pane, or the system app for rich
// files; the human's choice for the type first), w the "open with" menu, z
// the reader (otui_reader.go), r the source, T the contents, e an editor,
// o the system app, d the folder, y copies the text, p the path.
func (m *tuiModel) delivAction(k string, d deliverable) (tea.Cmd, bool) {
	switch k {
	case "z":
		return m.openAs(d, howFull), true
	case "w":
		m.openWithMenu(d)
		return nil, true
	case "r":
		m.toggleSource(d)
		return nil, true
	case "T":
		m.openContents(d)
		return nil, true
	case "e":
		return m.openAs(d, howEditor), true
	case "y":
		if text, ok := m.delivMarkedText(d); ok {
			// A range marked in the preview: only those lines.
			n := strings.Count(text, "\n")
			return m.run(func() statusMsg {
				if err := copyClipboard(text); err != nil {
					return failed("copy: " + err.Error())
				}
				return statusMsg{text: fmt.Sprintf("copied %d line(s) of %s", n, d.Rel)}
			}), true
		}
		return m.run(func() statusMsg {
			b, err := readCapped(d.Path)
			if err != nil {
				return failed("copy: " + err.Error())
			}
			if strings.ContainsRune(string(b[:min(len(b), 4096)]), 0) {
				return failed("not a text file: p copies its path")
			}
			if err := copyClipboard(string(b)); err != nil {
				return failed("copy: " + err.Error())
			}
			return statusMsg{text: fmt.Sprintf("copied %s (%d bytes)", d.Rel, len(b))}
		}), true
	case "p":
		return m.run(func() statusMsg {
			if err := copyClipboard(d.Path); err != nil {
				return failed("copy: " + err.Error())
			}
			return statusMsg{text: "copied the path: " + d.Path}
		}), true
	case "enter":
		return m.openDefault(d), true
	case "o":
		return m.openAs(d, howApp), true
	case "d":
		return m.run(func() statusMsg {
			if err := openViewer(m.c, dirOf(d.Path)); err != nil {
				return failed("open: " + err.Error())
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

// paletteItems is every action, for the command palette.
func (m *tuiModel) paletteItems() []menuItem {
	var items []menuItem
	for i := 0; i < nNav; i++ {
		n := i
		items = append(items, menuItem{"Go to " + navItems[i].name, navKey(i), func(m *tuiModel) tea.Cmd { return m.setNav(n) }})
	}
	if r := m.selRow(); r != nil {
		items = append(items, m.agentMenu(*r)...)
	}
	items = append(items,
		menuItem{"Hire an agent", "a", func(m *tuiModel) tea.Cmd { m.openHire(); return nil }},
		menuItem{"Approve all hire requests", "Y", func(m *tuiModel) tea.Cmd { return m.approveAll() }},
		menuItem{"Start the orchestrator", "o", func(m *tuiModel) tea.Cmd { return m.globalKey("o") }},
		menuItem{"New conversation (hive mail)", "N", func(m *tuiModel) tea.Cmd { m.openCompose(""); return nil }},
		menuItem{"Next unread message for you", "i", func(m *tuiModel) tea.Cmd { return m.nextUnread() }},
		menuItem{"New task", "", func(m *tuiModel) tea.Cmd { m.nav = navTasks; m.openTask(nil); return nil }},
		menuItem{"Remember something", "", func(m *tuiModel) tea.Cmd { m.openRemember(); return nil }},
		menuItem{"Edit an agent…", "E", func(m *tuiModel) tea.Cmd { return m.globalKey("E") }},
		menuItem{"Every agent's screen at once", "1 w", func(m *tuiModel) tea.Cmd { m.setNav(navAgents); m.wall, m.zoom = true, false; return m.reload() }},
		menuItem{"House rules for every agent", "", func(m *tuiModel) tea.Cmd { m.openRules(); return nil }},
		menuItem{"Office settings: project, hires, spending caps", "", func(m *tuiModel) tea.Cmd { m.openSettings(); return nil }},
		menuItem{"Offices: open, create, export, import", "O", func(m *tuiModel) tea.Cmd { return m.globalKey("O") }},
		menuItem{"Search shared memory", "s", func(m *tuiModel) tea.Cmd { return m.globalKey("s") }},
		menuItem{"Add a connector", "", func(m *tuiModel) tea.Cmd { m.nav = navConns; m.openConnector(); return nil }},
		menuItem{map[bool]string{true: "Resume the office", false: "Pause the office"}[m.d.Paused], "P", func(m *tuiModel) tea.Cmd { return m.toggleOfficePause() }},
		menuItem{"New schedule", "S n", func(m *tuiModel) tea.Cmd { m.nav = navSchedules; m.schedForm(nil); return nil }},
		menuItem{"Add a secret", "V n", func(m *tuiModel) tea.Cmd {
			m.setNav(navSecrets)
			m.setVaultTab(vtSecrets)
			m.openSecretForm(nil)
			return nil
		}},
		menuItem{"Add a runner", "V n", func(m *tuiModel) tea.Cmd {
			m.setNav(navSecrets)
			m.setVaultTab(vtRunners)
			m.openRunnerForm(nil, nil)
			return nil
		}},
		menuItem{"Runs and proposals waiting for you", "V", func(m *tuiModel) tea.Cmd { m.setNav(navSecrets); m.setVaultTab(vtRequests); return nil }},
		menuItem{"Apply the sb update: who restarts now, later or not", "", func(m *tuiModel) tea.Cmd { return m.openUpdate() }},
		menuItem{"Gather the office: every agent's pane back in its workspace", "", func(m *tuiModel) tea.Cmd { return m.gather() }},
		menuItem{"Stop every agent", "x", func(m *tuiModel) tea.Cmd { return m.globalKey("x") }},
		menuItem{"Closing time: agents save their work, then the office closes", "", func(m *tuiModel) tea.Cmd { return m.closingTime() }},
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
		{map[bool]string{true: "Resume ", false: "Pause "}[r.Paused] + cn + " (its tools and mail)", "", func(m *tuiModel) tea.Cmd { return m.toggleAgentPause(r) }},
		{"Edit " + cn + " (role, engine, model, permissions, instructions)", "e", act("e")},
		{"What " + cn + " may use (connectors, skills)", "A", act("A")},
		{"Restart " + cn + " (session)", "r", act("r")},
		{"Move " + cn + " to another workspace (it keeps running)", "", func(m *tuiModel) tea.Cmd { return m.openMoveAgent(r.Name) }},
		{"Inbox of " + cn, "i", act("i")},
		{"Fire " + cn, "f", act("f")},
	}
}

// helpText is the ? dialog.
func helpText() []string {
	return []string{
		"In the office view",
		"  1-9 0, Tab        views; S for Schedules, V for Secrets (or click the sidebar)",
		"  1-9 0, Tab        views; S for Schedules, C for Changes (or click the sidebar)",
		"  ↑↓ jk g G PgUp PgDn  select or scroll (or click, and the wheel)",
		"  :                 every action, type to filter",
		"  !                 approvals: everything that waits for you, in every open office",
		"  W                 what happened while you were away",
		"  a                 hire an agent",
		"  i                 your next unread message",
		"  N                 new conversation",
		"  O                 offices: open, create, close, export, import",
		"  E                 edit an agent, from any view",
		"  ,                 setup: the office's settings, what is installed and what is not",
		"  o                 start the orchestrator",
		"  P                 pause or resume the office (your messages go through)",
		"  x                 stop every agent",
		"  q                 close (Esc too, in the popup)",
		"",
		"Agents (right-click a row for its menu)",
		"  Enter             go to its pane",
		"  m t               message it · steer it mid-turn",
		"  w                 every agent's screen at once (arrows move, Enter goes there)",
		"  v                 graph: agents, their state and task, the mail between them",
		"                    (arrows move between boxes; drag a task from the side onto an agent, or T, to hand it over)",
		"  ←→ z              its screen, info or prompt · that alone, full size",
		"  e A               edit it · the connectors and skills it may use",
		"  h r               halt or unhalt · restart and resume",
		"  i f               its inbox · fire it",
		"  < > (Shift+↑↓)    move it up or down: its Alt number follows",
		"",
		"Conversations",
		"  Enter →           read (it counts as read) · ← back to the list",
		"  n r               new conversation · reply",
		"  u M               next unread · mark all read",
		"",
		"Tasks (or drag a card onto a column)",
		"  ←→ ↑↓             column · card",
		"  n e w             new · edit · assign",
		"  < > t             move left or right · move to a status",
		"  d R r             cancel · replace with new instructions · answer its question",
		"  / f               search title, who, status · filter by status (Esc clears)",
		"",
		"Deliverables",
		"  Enter w           open it as you chose for its type · open with… (preview, full screen, split, tab, browser, editor, app; a: always)",
		"  z e o d           full screen · in an editor (VS Code) · system app · its folder",
		"  Enter ← → (topic) open or close a folder · * pin a file · . show the working files (data, logs, scripts)",
		"  ● ~ · D           new · changed since you last opened it · what changed",
		"  t                 its status: draft, needs review, approved, outdated",
		"  r T               the source or the formatted text · its contents (headings)",
		"  full screen       / n N find in the document · q or ← back",
		"  y p               copy its text (the marked lines, if any) · copy its path",
		"  → Space           scroll the preview · ← back to the list",
		"  / f F v           search path and text · filter by type · by folder · order (Esc clears)",
		"  H                 its git history: ↑↓ a commit, Enter shows that version",
		"  → ↑↓ space c R    in the preview: line · mark a range · comment the lines · send the comments to its author (one message)",
		"  A                 ask its author about the file (the chat opens with the path cited)",
		"  @ in a message    pick a deliverable: Enter writes its full path, Esc closes the list",
		"  (search)          / also looks inside text files (first MiB); ¶ marks a match found only in the text",
		"",
		"Changes (C): agents working in a worktree",
		"  Enter → ←         an agent's files · a file's diff · back",
		"  in a diff         ↑↓ line · space marks a range · c comment · R send all comments",
		"                    s side by side or unified · n N next or previous file · [ ] hunk",
		"  m p t X           merge (merge, squash or rebase; tests first) · pull request (gh) · test the merged result · decline god's request",
		"  K                 its turn checkpoints (one per turn, the last 20): pick one to roll its files back",
		"  u                 run the agent's worktree setup again (sb worktree config sets it; ports: PORT, SB_PORT_BASE)",

		"",
		"Other views",
		"  Hires             y approve · n reject · e edit · Y approve all",
		"  Approvals (Hires) l allow once · L always allow · d deny (note) · v the whole request",
		"  Cost              Enter go to the agent · h halt",
		"  Memory            / search · n remember something · Enter read · z condensing",
		"                    v top / map / newest · on the map ←→↑↓ pick a concept, Enter its notes",
		"  Connectors        n add · e edit · g grants · t test · d remove · v catalog",
		"  Skills            n add · e agents · d remove · Enter read · R reload",
		"  Schedules         n new · e edit · p pause or resume · r run now · d remove · v triggers",
		"  Triggers (S v)    n new · p on or off · t test · d remove · ⏎ details · v schedules",
		"",
		"Secrets (V): v or ←→ switch Secrets · Runners · Requests · Grants; / searches",
		"  Secrets           n add · e edit · r new value · w who · t test · u used by",
		"                    y copy the name · R rename · D copy to an office · I import .env · d remove",
		"  Runners           n add · e edit · r run now · A run as an agent · p switch off/on",
		"                    m approval · s secrets · h history · R rename · C duplicate · d remove",
		"  Requests          y approve (or review a proposal) · a always · n decline · e edit and add",
		"  Grants            d revoke · D all of the agent · r all for the runner",
		"  Anywhere here     L lock or unlock every runner · X export metadata · F the secret folder",
		"",
		"Writing",
		"  Enter sends or goes on · Ctrl+J breaks the line · Tab next field",
		"  Ctrl+S sends from any field · Esc cancels",
	}
}

// navKey is the key of a view in the sidebar.
func navKey(i int) string {
	switch i {
	case navSchedules:
		return "S"
	case navSecrets:
		return "V"
	case navChanges:
		return "C"
	case navSetup:
		return ","
	}
	return itoa((i + 1) % 10)
}

// runOfficeTUI runs the Office TUI on the alternate screen with the mouse
// on (clicks and the wheel; Shift+drag still selects text in most
// terminals). h is nil while no office is open.
func runOfficeTUI(c *herdr.Client, h *hive.Hive, ctx pluginCtx, o tuiOpts) error {
	setupColors()
	m := newTUIModel(c, h, ctx, o.dash)
	m.started = time.Now()
	m.mode, m.target, m.then, m.solo = o.mode, o.target, o.then, soloModes[o.mode]
	if o.hires {
		m.hiresMode = true
		m.nav = navHires
	}
	m.self = newSelfBin()
	_, err := tea.NewProgram(m, tea.WithAltScreen(), tea.WithMouseCellMotion()).Run()
	m.toast(m.jobs.finish(m.status))
	if err != nil {
		return err
	}
	if m.reexec {
		// sb was updated: the dashboard goes on as the new version (what
		// it starts is prepared by the new code).
		return m.self.exec(os.Environ())
	}
	if m.after != "" {
		return runActionFromLauncher(m.after)
	}
	return nil
}

// followWorkspace: the office of this pane's workspace changed (another one
// was opened here, from a popup or the CLI): the view goes to it.
func (m *tuiModel) followWorkspace() tea.Cmd {
	if m.h == nil || m.c == nil || m.ctx.WorkspaceID == "" || m.busy {
		return nil
	}
	s := office.Session(m.c)
	n := hive.OfficeForWorkspace(s, m.ctx.WorkspaceID)
	if n == "" || n == m.h.Name() {
		return nil
	}
	h, err := hive.Open(hive.OfficeRoot(s, n))
	if err != nil {
		return nil
	}
	return m.opened(officeMsg{h: h, text: "this workspace shows office " + n + " now"})
}

// worktreeAsk: remove a fired agent's worktree too?
func (m *tuiModel) worktreeAsk(name, branch string) *modal {
	return newConfirm("Remove worktree", name+" is fired. Remove its worktree "+hive.Clean(branch, 80)+" too? The branch stays.", func(m *tuiModel) tea.Cmd {
		return m.run(func() statusMsg {
			if err := office.RemoveWorktree(m.h, name, false); err != nil {
				return failed("worktree kept: " + err.Error())
			}
			return statusMsg{text: name + " fired; worktree removed (branch kept)", reload: true}
		})
	})
}
