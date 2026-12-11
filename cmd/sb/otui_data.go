package main

// The Office TUI's data: one snapshot read from small files (and one
// herdr agent list) by a tea.Cmd, never on the UI's goroutine. One load
// runs at a time, so the loader's caches need no lock.

import (
	"os"
	"strings"
	"time"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"

	"scranton-branch-herdr/internal/avatar"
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
	Notes       []manageNote // the newest messages for the human
	Conns       map[string]office.Connector
	ConnStates  map[string]connState
	Icons       avatar.Mode
	At          time.Time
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
		case "working", "starting", "thinking":
			working++
		case "HALTED", "breaker", "limited":
			halted++
		case "offline":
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
	d.Hires, d.Rows = office.PendingHires(h), manageRows(c, h)
	msgs := readLogMsgs(h)
	d.HumanUnread = len(h.Pending("human"))
	d.Notes = notesFrom(msgs, 10)
	members := h.Members()
	d.Now, d.Feed = loadNow(h, members, msgs, 300)
	pushDoing(c, d.Rows, d.Now, l.doingSent)
	d.Threads = l.mc.threads(h)
	if time.Since(l.tasksAt) >= 4*time.Second {
		l.last.Tasks, l.last.Delivs, l.tasksAt = loadTasks(h), loadDeliverables(h, 300), time.Now()
	}
	d.Tasks, d.Delivs = l.last.Tasks, l.last.Delivs
	d.Costs = office.ManageCost(h, time.Now())
	d.Goals, d.Branches = map[string]string{}, map[string]string{}
	for _, n := range members {
		if r, err := h.Role(n); err == nil {
			d.Goals[n] = r.Goal
		}
		d.Branches[n] = office.WorktreeBranch(h, n)
	}
	d.Conns, _ = office.LoadConnectors(h)
	d.ConnStates = loadConnStates(h, d.Conns)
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

// filePreview is the first lines of a text file, cleaned (nil for a
// binary or unreadable one).
func filePreview(root, p string, maxLines int) []string {
	b, err := hive.ReadNoFollow(root, p)
	if err != nil {
		return []string{"(cannot read: " + hive.Clean(err.Error(), 200) + ")"}
	}
	if len(b) > 16<<10 {
		b = b[:16<<10]
	}
	if !utf8.Valid(b) && !utf8.Valid(b[:max(len(b)-4, 0)]) {
		return []string{"(binary file: o opens it with the system app)"}
	}
	var out []string
	for _, l := range strings.Split(string(b), "\n") {
		out = append(out, hive.Clean(strings.ReplaceAll(l, "\t", "    "), 1000))
		if len(out) >= maxLines {
			break
		}
	}
	return out
}

// fileExists for the hire form's folder check.
func isDir(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}
