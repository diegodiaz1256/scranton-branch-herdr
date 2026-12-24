package main

// The Office TUI's data: one snapshot read from small files (and one
// herdr agent list) by a tea.Cmd, never on the UI's goroutine. One load
// runs at a time, so the loader's caches need no lock.

import (
	"os"
	"sync/atomic"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"scranton-branch-herdr/internal/avatar"
	"scranton-branch-herdr/internal/cost"
	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/memory"
	"scranton-branch-herdr/internal/office"
)

// tuiData is one snapshot of the office.
type tuiData struct {
	Session     string
	Hires       []office.PendingHire
	Rows        []manageRow
	Now         map[string]agentNow
	Feed        []feedItem
	Threads     []thread
	Tasks       []taskCard
	Delivs      []deliverable
	Costs       map[string]office.CostInfo
	Goals       map[string]string
	Branches    map[string]string
	HumanUnread int
	HumanPend   map[string]bool // ids of the human's unread messages
	Notes       []manageNote    // the newest messages for the human
	Conns       map[string]office.Connector
	ConnStates  map[string]connState
	Icons       avatar.Mode
	At          time.Time
	Schedules   []office.Schedule
	Temps       []office.Temp
	TempMax     int
	Paused      bool                // the whole office
	Live        map[string][]string // what panes show now (the selected agent's; all on the wall)
	Usage       []cost.RateLimits   // the plans' 5-hour and weekly windows, Claude first
	Mail        []logMsg            // the routed mail, oldest first (the agents graph)
	Vault       vaultData           // secrets, runners, asks, grants: never a value
	Asks        []office.PermAskReq // workers' permission requests waiting for the human

	Waiting []office.WaitItem // every open office's (otui_waiting.go)
	MemFail string            // the shared memory's index fails: since when ("" it does not)

	// The agents' branches, merge requests, pull requests (otui_changes.go).
	Rev    reviewData
	Policy policyData // sensitivity zones: levels, clearances, gateway state, held mail
}

// todayUSD is the office's spend today.
func (d tuiData) todayUSD() float64 {
	t := 0.0
	for _, c := range d.Costs {
		t += c.Today
	}
	return t
}

// counts: agents working, idle, halted (any halt), offline.
func (d tuiData) counts() (working, idle, halted, offline int) {
	for _, r := range d.Rows {
		switch s := rowState(r); s {
		case "working", "starting", "thinking", "approval":
			working++
		case "HALTED", "breaker", "limited", "paused":
			halted++
		case "offline", "crashed":
			offline++
		default:
			idle++
		}
	}
	return
}

// loader reads the snapshot; its caches live across loads.
type loader struct {
	c         *herdr.Client
	h         *hive.Hive
	mc        mailCache
	doingSent map[string]string
	screens   map[string]string
	tasksAt   time.Time
	screenAt  time.Time
	last      tuiData
	wall      atomic.Bool // read every agent's screen
	screen    atomic.Bool // read the selected one's
	stale     atomic.Bool // tasks.json was just changed: read it now
	usageAt   time.Time   // when the usage windows were read (every 10s)

	// The Changes view is open: its branches are read every changesEvery.
	changes   atomic.Bool
	tree      atomic.Bool // with its branch trees
	changesAt time.Time
}

func newLoader(c *herdr.Client, h *hive.Hive) *loader {
	return &loader{c: c, h: h, doingSent: map[string]string{}, screens: map[string]string{}}
}

// dataMsg carries a snapshot; gen drops one from a previous office.
type dataMsg struct {
	d   tuiData
	gen int
}

// loadCmd reads a snapshot. sel is the selected agent (its screen tail is
// read for engines without hooks).
func (l *loader) loadCmd(gen int, sel string) tea.Cmd {
	return func() tea.Msg { return dataMsg{d: l.load(sel), gen: gen} }
}

func (l *loader) load(sel string) tuiData {
	h, c := l.h, l.c
	d := tuiData{Session: h.Name(), At: time.Now(), Icons: avatar.Resolve(h.Office().Icons)}
	d.Costs = office.ManageCost(h, time.Now())
	d.Hires, d.Rows = office.PendingHires(h), manageRowsCost(c, h, d.Costs)
	d.Asks = office.WaitingAsks(h)
	if c != nil {
		d.Waiting = office.WaitingAll(c)
	} else {
		d.Waiting = office.Waiting(h)
	}
	d.MemFail = memory.FailingLine(h.Root)
	msgs := readLogMsgs(h)
	d.HumanPend = map[string]bool{}
	for _, p := range h.Pending("human") {
		d.HumanPend[p.ID] = true
	}
	d.HumanUnread = len(d.HumanPend)
	d.Notes = notesFrom(msgs, 10)
	d.Mail = msgs
	members := h.Members()
	d.Now, d.Feed = loadNow(h, members, msgs, 300)
	pushDoing(c, d.Rows, d.Now, l.doingSent)
	d.Threads = l.mc.threads(h)
	if l.stale.Swap(false) || time.Since(l.tasksAt) >= 4*time.Second {
		l.last.Tasks, l.last.Delivs, l.tasksAt = loadTasks(h), loadDeliverables(h, 300), time.Now()
	}
	d.Tasks, d.Delivs = l.last.Tasks, l.last.Delivs
	d.Schedules, d.Temps, d.TempMax, d.Paused = office.Schedules(h), office.Temps(h), h.Office().TempsAtOnce(), h.OfficePaused()
	if time.Since(l.usageAt) >= 10*time.Second {
		l.last.Usage, l.usageAt = cost.AllRateLimits(h, members), time.Now()
	}
	d.Usage = l.last.Usage
	l.loadChanges(&d)
	d.Goals, d.Branches = map[string]string{}, map[string]string{}
	for _, n := range members {
		if r, err := h.Role(n); err == nil {
			d.Goals[n] = r.Goal
		}
		d.Branches[n] = office.WorktreeBranch(h, n)
	}
	d.Conns, _ = office.LoadConnectors(h)
	d.Vault = loadVault(h)
	d.Policy = loadPolicyData(h)
	d.ConnStates = loadConnStates(h, d.Conns)
	d.Live = map[string][]string{}
	for _, r := range d.Rows {
		if r.Live && (l.wall.Load() || l.screen.Load() && r.Name == sel) {
			d.Live[r.Name] = paneScreen(c, r.Pane)
		}
	}
	// Engines without hooks report nothing: the tail of the selected
	// agent's screen instead (one pane read every 2s).
	for _, r := range d.Rows {
		if r.Name == sel && r.Live && time.Since(l.screenAt) >= 2*time.Second {
			if n := d.Now[r.Name]; n.LastReply == "" && n.Tool == "" {
				l.screens[r.Name] = paneTail(c, r.Pane)
			}
			l.screenAt = time.Now()
		}
	}
	for name, s := range l.screens {
		if n, ok := d.Now[name]; ok {
			n.Screen = s
			d.Now[name] = n
		}
	}
	return d
}

// memMsg is a memory search's result.
type memMsg struct {
	q     string
	items []memory.Item
	total int
	mode  string // memory.ModeSemantic | memory.ModeKeyword
	label string // what the badge explains
	note  string // why semantic fell back
	err   error
}

// memCmd searches the shared memory (the newest items for an empty
// query): by meaning when the office has MemPalace, else by words.
func memCmd(h *hive.Hive, q string) tea.Cmd {
	return func() tea.Msg {
		ans, err := memory.Query(h.Root, q, 50)
		return memMsg{q: q, items: ans.Items, total: ans.Total, mode: ans.Mode, label: ans.Label, note: ans.Note, err: err}
	}
}

// isDir is the forms' folder check.
func isDir(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}
