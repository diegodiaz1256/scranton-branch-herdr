package main

// Office TUI: the Changes view. Every repository of the office: the branch
// of each checkout and who works there, the agents' worktrees, the branches
// pushed, each against its base (commits ahead and behind, lines, files,
// what is not committed) and with its merge request. Enter opens its files, Enter again a file's diff (side by
// side when the screen is wide). In the diff the human marks lines, writes
// comments, and sends them all to the agent as one message (a note mid-turn
// when it is working).

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

// Changes view levels.
const (
	chAgents = iota
	chFiles
	chDiff
)

// changesView is the view's own state.
type changesView struct {
	level   int
	tree    bool   // the branches as a tree, instead of the list
	agent   string // the row whose files or diff are open (BranchStatus.Key)
	file    int    // the selected file (level files)
	path    string // the file whose diff is open
	diff    []office.DiffFile
	diffErr string
	loading bool
	rows    []diffRow
	cursor  int
	mark    int // the other end of a marked range (-1: none)
	top     int
	split   int // 0 auto, 1 side by side, 2 unified
	// comments waiting to be sent, by row (its Key: the agent of a worktree)
	comments map[string][]office.LineComment
	lastTest string // the last test asked for (merge, PR, test forms)
}

// diffRow is one line of the drawn diff: a hunk header, or a line on the
// left (old), the right (new) or both.
type diffRow struct {
	head string
	l, r *office.DiffLine
}

// diffMsg is a file's diff, read off the UI goroutine.
type diffMsg struct {
	agent, path string
	files       []office.DiffFile
	err         error
}

func (m *tuiModel) changesMsg(msg tea.Msg) bool {
	if r, ok := msg.(mergeDoneMsg); ok {
		if len(r.lines) == 0 {
			r.lines = []string{"done"}
		}
		m.status, m.bad = r.lines[len(r.lines)-1], r.fail
		m.modal = newText(r.title, r.lines)
		return true
	}
	d, ok := msg.(diffMsg)
	if !ok {
		return false
	}
	if d.agent != m.ch.agent || d.path != m.ch.path {
		return true
	}
	m.ch.loading, m.ch.diff, m.ch.diffErr = false, d.files, ""
	if d.err != nil {
		m.ch.diffErr = d.err.Error()
	}
	m.ch.buildRows(m.splitOn())
	return true
}

// changeRows is what the list or the tree has, in its order.
func (m *tuiModel) changeRows() []office.BranchStatus {
	if m.ch.tree {
		return m.d.Rev.TreeRows
	}
	return m.d.Rev.Changes
}

// selChange is the selected agent's status in the list.
func (m *tuiModel) selChange() *office.BranchStatus {
	rows := m.changeRows()
	if m.ch.level != chAgents && m.ch.agent != "" {
		if i := rowIndex(rows, m.ch.agent); i >= 0 {
			return &rows[i]
		}
		return nil
	}
	if i := m.sel[navChanges]; i >= 0 && i < len(rows) {
		return &rows[i]
	}
	return nil
}

func (m *tuiModel) changeFiles() []office.FileStat {
	if s := m.selChange(); s != nil {
		return s.Files()
	}
	return nil
}

// splitOn: side by side (wide enough, or asked for).
func (m *tuiModel) splitOn() bool {
	switch m.ch.split {
	case 1:
		return true
	case 2:
		return false
	}
	return m.w >= 140
}

// buildRows lays the diff out (unified or side by side).
func (cv *changesView) buildRows(split bool) {
	cv.rows = cv.rows[:0]
	for fi := range cv.diff {
		f := &cv.diff[fi]
		if f.Binary {
			cv.rows = append(cv.rows, diffRow{head: "binary file: not shown"})
		}
		for hi := range f.Hunks {
			hk := &f.Hunks[hi]
			cv.rows = append(cv.rows, diffRow{head: hk.Header})
			ls := hk.Lines
			for i := 0; i < len(ls); {
				l := &ls[i]
				switch {
				case l.Kind == ' ':
					cv.rows = append(cv.rows, diffRow{l: l, r: l})
					i++
				case !split:
					if l.Kind == '-' {
						cv.rows = append(cv.rows, diffRow{l: l})
					} else {
						cv.rows = append(cv.rows, diffRow{r: l})
					}
					i++
				default: // a run of deletions beside the additions after it
					j := i
					for j < len(ls) && ls[j].Kind == '-' {
						j++
					}
					k := j
					for k < len(ls) && ls[k].Kind == '+' {
						k++
					}
					for n := 0; n < max(j-i, k-j); n++ {
						var row diffRow
						if i+n < j {
							row.l = &ls[i+n]
						}
						if j+n < k {
							row.r = &ls[j+n]
						}
						cv.rows = append(cv.rows, row)
					}
					i = k
				}
			}
		}
	}
	cv.cursor = clampInt(cv.cursor, 0, max(len(cv.rows)-1, 0))
	cv.mark = -1
}

// openDiff reads a file's diff.
func (m *tuiModel) openDiff(s office.BranchStatus, path string) tea.Cmd {
	agent := s.Key()
	m.ch.level, m.ch.agent, m.ch.path = chDiff, agent, path
	m.ch.loading, m.ch.diff, m.ch.rows, m.ch.diffErr = true, nil, nil, ""
	m.ch.cursor, m.ch.top, m.ch.mark = 0, 0, -1
	h := m.h
	return func() tea.Msg {
		var txt string
		var err error
		if s.Kind == "" {
			txt, err = office.FileDiff(h, agent, "", path) // as it is now
		} else {
			txt, err = office.RowDiff(s, path)
		}
		return diffMsg{agent: agent, path: path, files: office.ParseDiff(txt), err: err}
	}
}

// changesBack goes up a level; false: already at the top.
func (m *tuiModel) changesBack() bool {
	switch m.ch.level {
	case chDiff:
		m.ch.level = chFiles
	case chFiles:
		m.ch.level = chAgents
	default:
		return false
	}
	return true
}

// changesMove moves the selection (or the diff's cursor) by d.
func (m *tuiModel) changesMove(d int) {
	switch m.ch.level {
	case chAgents:
		m.sel[navChanges] = clampInt(m.sel[navChanges]+d, 0, max(len(m.changeRows())-1, 0))
	case chFiles:
		m.ch.file = clampInt(m.ch.file+d, 0, max(len(m.changeFiles())-1, 0))
	case chDiff:
		m.ch.cursor = clampInt(m.ch.cursor+d, 0, max(len(m.ch.rows)-1, 0))
	}
}

// rangeRows: the marked rows (the cursor alone when nothing is marked).
func (cv *changesView) rangeRows() (int, int) {
	a, b := cv.cursor, cv.cursor
	if cv.mark >= 0 {
		a, b = min(cv.mark, cv.cursor), max(cv.mark, cv.cursor)
	}
	return a, b
}

// commentAt makes a comment for rows a..b (nil: only hunk headers there).
func (cv *changesView) commentAt(a, b int) *office.LineComment {
	c := &office.LineComment{Path: cv.path}
	newLines, oldLines := []int{}, []int{}
	for i := a; i <= b && i < len(cv.rows); i++ {
		r := cv.rows[i]
		if r.head != "" {
			continue
		}
		switch {
		case r.r != nil:
			c.Quote = append(c.Quote, r.r.Text)
			newLines = append(newLines, r.r.New)
		case r.l != nil:
			c.Quote = append(c.Quote, r.l.Text)
			oldLines = append(oldLines, r.l.Old)
		}
	}
	switch {
	case len(newLines) > 0:
		c.Line, c.End = newLines[0], newLines[len(newLines)-1]
	case len(oldLines) > 0:
		c.Line, c.End, c.Old = oldLines[0], oldLines[len(oldLines)-1], true
	default:
		return nil
	}
	if c.End == c.Line {
		c.End = 0
	}
	return c
}

// commented: does a comment of agent's cover this row?
func (cv *changesView) commented(agent string, r diffRow) bool {
	for _, c := range cv.comments[agent] {
		if c.Path != cv.path {
			continue
		}
		in := func(n int) bool { return n >= c.Line && n <= max(c.End, c.Line) }
		if !c.Old && r.r != nil && in(r.r.New) || c.Old && r.l != nil && r.r == nil && in(r.l.Old) {
			return true
		}
	}
	return false
}

// openComment: c, a comment on the marked lines.
func (m *tuiModel) openComment() {
	a, b := m.ch.rangeRows()
	c := m.ch.commentAt(a, b)
	if c == nil {
		m.status = "pick a line of the diff (space marks a range)"
		return
	}
	row := m.selChange()
	if row == nil || row.Agent == "" {
		m.status = "no agent works on this branch: nobody to send a comment to"
		return
	}
	key, agent := m.ch.agent, row.Agent
	m.modal = newForm("Comment on "+hive.Clean(c.Where(), 80), []field{areaField("Comment", "", "what the agent should change here")}, func(m *tuiModel, v []string) tea.Cmd {
		if strings.TrimSpace(v[0]) == "" {
			m.modal.err = "Write the comment."
			return nil
		}
		c.Text = strings.TrimSpace(v[0])
		if m.ch.comments == nil {
			m.ch.comments = map[string][]office.LineComment{}
		}
		m.ch.comments[key] = append(m.ch.comments[key], *c)
		m.ch.mark = -1
		m.modal = nil
		m.status = fmt.Sprintf("%d comment(s) for %s waiting: R sends them", len(m.ch.comments[key]), agent)
		return nil
	})
	m.modal.ok = "Add"
}

// sendComments: R, every comment waiting on a row to its agent at once.
func (m *tuiModel) sendComments(s *office.BranchStatus) tea.Cmd {
	if s == nil || s.Agent == "" {
		m.status = "no agent works on this branch"
		return nil
	}
	key, agent := s.Key(), s.Agent
	cs := m.ch.comments[key]
	if len(cs) == 0 {
		m.status = "no comments waiting for " + agent + ": c comments the line under the cursor"
		return nil
	}
	busy := false
	if r := m.rowByName(agent); r != nil {
		st := rowState(*r)
		busy = st == "working" || st == "thinking" || st == "starting"
	}
	branch := s.Branch
	if branch == "" {
		branch = "your branch"
	}
	c, h := m.c, m.h
	m.modal = newConfirm("Send review", fmt.Sprintf("Send %d comment(s) to %s as one message%s?", len(cs), agent, map[bool]string{true: " (a note into its current turn when short enough)", false: ""}[busy]), func(m *tuiModel) tea.Cmd {
		delete(m.ch.comments, key)
		return m.run(func() statusMsg {
			txt, err := sendReview(c, h, agent, branch, cs, busy)
			if err != nil {
				return failed("review: " + err.Error())
			}
			return statusMsg{text: txt, reload: true}
		})
	})
	m.modal.ok = "Send"
	return nil
}

// sendReview delivers comments: mid-turn as a steer note when it fits,
// else as one hive request (which wakes the agent).
func sendReview(c *herdr.Client, h *hive.Hive, agent, branch string, cs []office.LineComment, busy bool) (string, error) {
	if busy && c != nil {
		if r, err := h.Role(agent); err == nil && office.HookKinds[r.Kind] {
			if note := office.ReviewSteer(branch, cs, 3900); note != "" {
				if txt, err := office.Steer(c, h, agent, note); err == nil {
					return "review: " + txt, nil
				}
			}
		}
	}
	subj, body := office.ReviewMessage(branch, cs)
	msg := h.Send(map[string]any{"to": agent, "act": "request", "subject": subj, "body": body}, "human", nil)
	if c != nil {
		_, _ = office.RouteAndWake(c, h)
	}
	return fmt.Sprintf("review sent to %s (%d comment(s), %s)", agent, len(cs), msg.ID), nil
}

// changesKey: the view's keys.
func (m *tuiModel) changesKey(k string) (tea.Cmd, bool) {
	switch m.ch.level {
	case chAgents:
		s := m.selChange()
		switch k {
		case "enter", "right", "l":
			if s == nil {
				m.status = "no repository to show"
				return nil, true
			}
			if s.Err != "" {
				m.status = rowName(*s) + ": " + s.Err
				return nil, true
			}
			if s.Head == "" {
				m.status = s.Branch + " is only on the remote: git fetch brings it here"
				return nil, true
			}
			m.ch.level, m.ch.agent, m.ch.file = chFiles, s.Key(), 0
			return nil, true
		case "v":
			return m.toggleTree(), true
		case "R":
			if s != nil {
				return m.sendComments(s), true
			}
		case "r":
			mrAt.Store(0)
			m.status = "reading the branches and merge requests…"
			return m.reload(), true
		}
		if s != nil {
			if cmd, ok := m.changesAction(k, *s); ok {
				return cmd, true
			}
		}
	case chFiles:
		fs := m.changeFiles()
		switch k {
		case "enter", "right", "l":
			if i := m.ch.file; i < len(fs) {
				return m.openDiff(*m.selChange(), fs[i].Path), true
			}
			return nil, true
		case "left", "h":
			m.changesBack()
			return nil, true
		case "R":
			return m.sendComments(m.selChange()), true
		}
		if s := m.selChange(); s != nil {
			if cmd, ok := m.changesAction(k, *s); ok {
				return cmd, true
			}
		}
	case chDiff:
		switch k {
		case "left", "h":
			m.changesBack()
		case " ", "v":
			if m.ch.mark >= 0 {
				m.ch.mark = -1
			} else {
				m.ch.mark = m.ch.cursor
			}
		case "c", "enter":
			m.openComment()
		case "s":
			if m.splitOn() {
				m.ch.split = 2
			} else {
				m.ch.split = 1
			}
			m.ch.buildRows(m.splitOn())
		case "R":
			return m.sendComments(m.selChange()), true
		case "n", "N":
			fs := m.changeFiles()
			for i, f := range fs {
				if f.Path == m.ch.path {
					j := i + map[string]int{"n": 1, "N": -1}[k]
					if j >= 0 && j < len(fs) {
						m.ch.file = j
						return m.openDiff(*m.selChange(), fs[j].Path), true
					}
				}
			}
		case "r":
			if s := m.selChange(); s != nil {
				return m.openDiff(*s, m.ch.path), true
			}
		case "]", "[":
			d := map[string]int{"]": 1, "[": -1}[k]
			for i := m.ch.cursor + d; i >= 0 && i < len(m.ch.rows); i += d {
				if m.ch.rows[i].head != "" {
					m.ch.cursor = i
					break
				}
			}
		default:
			return nil, false
		}
		return nil, true
	}
	return nil, false
}

// changesAction: the per-agent actions of the view (merge, PR, tests,
// checkpoints, setup) by key; false: not one.
func (m *tuiModel) changesAction(k string, s office.BranchStatus) (tea.Cmd, bool) {
	if k == "o" {
		if s.MR == nil || !strings.HasPrefix(s.MR.URL, "https://") {
			m.status = "no merge request to open for " + orDefaultStr(s.Branch, "this row")
			return nil, true
		}
		m.status = openSystem(s.MR.URL)
		return nil, true
	}
	if s.Kind != "" && slices.Contains([]string{"m", "p", "u", "K", "t", "X"}, k) {
		m.status = "only for an agent's own sb worktree: this branch is " + map[string]string{office.KindCheckout: "in a checkout of yours", office.KindBranch: "not checked out"}[s.Kind]
		return nil, true
	}
	switch k {
	case "m":
		m.mergeForm(s, "")
	case "p":
		m.mergeForm(s, office.MergePR)
	case "u":
		m.rerunSetup(s.Agent)
	case "K":
		m.openCheckpoints(s.Agent)
	case "t":
		m.mergeForm(s, "test")
	case "X":
		if m.mergeReq(s.Agent) == nil {
			m.status = "no merge request for " + s.Agent
			return nil, true
		}
		h, agent := m.h, s.Agent
		m.modal = newConfirm("Decline merge request", "Drop god's request to merge "+agent+"? god hears of it.", func(m *tuiModel) tea.Cmd {
			return m.run(func() statusMsg {
				office.CloseMergeRequest(h, agent, "the human declined the merge request for "+agent)
				return statusMsg{text: "merge request for " + agent + " declined", reload: true}
			})
		})
	default:
		return nil, false
	}
	return nil, true
}

// mergeReq is god's waiting request for agent (nil: none).
func (m *tuiModel) mergeReq(agent string) *office.MergeRequest {
	for i := range m.d.Rev.Requests {
		if m.d.Rev.Requests[i].Agent == agent {
			return &m.d.Rev.Requests[i]
		}
	}
	return nil
}

// mergeDoneMsg: a merge, PR or test run ended; its report opens.
type mergeDoneMsg struct {
	title string
	lines []string
	fail  bool
}

// mergeForm: m (merge), p (pull request) or t (only test the merged
// result). The merge runs off the UI; its report opens when it ends.
func (m *tuiModel) mergeForm(s office.BranchStatus, kind string) {
	if s.Err != "" {
		m.status = s.Agent + ": " + s.Err
		return
	}
	mode := office.MergeMerge
	if r := m.mergeReq(s.Agent); r != nil && r.Mode != office.MergePR {
		mode = r.Mode
	}
	title := "Merge " + hive.Clean(s.Agent, 32)
	var fields []field
	switch kind {
	case office.MergePR:
		title = "Pull or merge request for " + hive.Clean(s.Agent, 32)
		fields = []field{textField("Base", s.Base, "the branch the PR targets"), textField("Test", m.ch.lastTest, "a runner name or a shell command, run on the merged result first (empty: none)"),
			toggleField("Ask for PR.md", false, "ask the agent to write its description first, instead of opening the PR now")}
	case "test":
		title = "Test " + hive.Clean(s.Agent, 32) + " merged"
		fields = []field{textField("Base", s.Base, "the branch to merge onto"), textField("Test", m.ch.lastTest, "a runner name or a shell command")}
	default:
		fields = []field{selectField("Mode", []string{office.MergeMerge, office.MergeSquash, office.MergeRebase}, mode), textField("Base", s.Base, "the branch to land on"),
			textField("Test", m.ch.lastTest, "a runner name or a shell command; it must pass (empty: none)"),
			toggleField("Force", false, "land even if the tests fail"), toggleField("Clean up", false, "delete its worktree and branch once merged")}
	}
	h, agent := m.h, s.Agent
	m.modal = newForm(title, fields, func(m *tuiModel, v []string) tea.Cmd {
		o := office.MergeOpts{Agent: agent}
		cleanup := false
		switch kind {
		case office.MergePR:
			if v[2] == "y" {
				id := office.AskPRDescription(h, agent)
				m.modal = nil
				m.status = "asked " + agent + " for PR.md (" + id + "); p again once it answers"
				return m.reload()
			}
			o.Mode, o.Base, m.ch.lastTest = office.MergePR, v[0], v[1]
		case "test":
			o.Mode, o.Base, m.ch.lastTest, o.DryRun = office.MergeMerge, v[0], v[1], true
			if strings.TrimSpace(v[1]) == "" {
				m.modal.err = "Say which tests to run."
				return nil
			}
		default:
			o.Mode, o.Base, m.ch.lastTest, o.Force, cleanup = v[0], v[1], v[2], v[3] == "y", v[4] == "y"
		}
		o.Base = strings.TrimSpace(o.Base)
		o.Test = mergeTester(h, strings.TrimSpace(m.ch.lastTest))
		m.modal = nil
		m.status = map[bool]string{true: "testing the merged result…", false: "merging " + agent + "…"}[o.DryRun]
		return m.jobs.track(func() tea.Msg {
			r, err := office.Merge(h, o)
			lines := office.MergeSummary(r, err)
			if r != nil {
				lines = append(lines, finishMerge(h, r)...)
				if r.Landed && cleanup {
					if cerr := office.DeleteAgentBranch(h, agent, false); cerr != nil {
						lines = append(lines, "worktree kept: "+cerr.Error())
					} else {
						lines = append(lines, "worktree and branch deleted")
					}
				}
			}
			return mergeDoneMsg{title: title, lines: lines, fail: err != nil}
		})
	})
	m.modal.ok = map[string]string{office.MergePR: "Open PR", "test": "Test"}[kind]
	if m.modal.ok == "" {
		m.modal.ok = "Merge"
	}
}

// changesClick: a click on a row of the view.
func (m *tuiModel) changesClick(kind string, i int, double bool) tea.Cmd {
	switch kind {
	case "chg":
		m.ch.level = chAgents
		if m.sel[navChanges] == i || double {
			m.sel[navChanges] = i
			cmd, _ := m.changesKey("enter")
			return cmd
		}
		m.sel[navChanges] = i
	case "chgf":
		if m.ch.file == i || double {
			m.ch.file = i
			cmd, _ := m.changesKey("enter")
			return cmd
		}
		m.ch.file = i
	case "chgrow":
		if double {
			m.ch.cursor = i
			m.openComment()
			return nil
		}
		m.ch.cursor = i
	}
	return nil
}

// changesBindings: the footer's keys of the view.
func (m *tuiModel) changesBindings() []key.Binding {
	switch m.ch.level {
	case chFiles:
		return append([]key.Binding{kb("⏎", "diff"), kb("←", "back"), kb("R", "send review")}, m.changesActionKeys()...)
	case chDiff:
		return []key.Binding{kb("↑↓", "line"), kb("space", "mark range"), kb("c", "comment"), kb("R", "send review"), kb("s", "split/unified"), kb("n N", "next/prev file"), kb("[ ]", "hunk"), kb("←", "back")}
	}
	return append([]key.Binding{kb("⏎", "files"), kb("v", map[bool]string{true: "list", false: "branch tree"}[m.ch.tree]), kb("R", "send review"), kb("r", "refresh")}, m.changesActionKeys()...)
}

// changesActionKeys: the per-agent actions' keys (changesAction).
func (m *tuiModel) changesActionKeys() []key.Binding {
	return []key.Binding{kb("m", "merge"), kb("p", "open PR/MR"), kb("o", "PR/MR in browser"), kb("t", "test merged"), kb("X", "decline request"), kb("u", "rerun setup"), kb("K", "checkpoints")}
}

// reviewData is what the Changes view shows.
type reviewData struct {
	Changes  []office.BranchStatus          // every row, the repositories one after another
	Repos    []office.RepoGroup             // their headings (Changes[i].Group is the Key)
	Trees    []office.BranchTree            // the repositories' branches as trees (read while the tree is shown)
	TreeRows []office.BranchStatus          // the trees' nodes, one after another
	Unlisted []string                       // agents and projects in no repository, and why
	Read     bool                           // the repositories were read (a moment after the view opens)
	Requests []office.MergeRequest          // the orchestrator's merge requests
	PRs      map[string]*office.PRRecord    // the pull requests sb opened, until their forge is read
	Overlaps []office.Overlap               // files two agents both changed, and their conflicts
	Ckpts    map[string][]office.Checkpoint // the agents' turn checkpoints, newest first
}

// The merge requests, read from their forges in the background while the
// view is open (every mrEvery, or r).
var (
	mrReading atomic.Bool
	mrAt      atomic.Int64
	lastMRs   atomic.Pointer[mrSnap]
)

// mrSnap is what the forges last said, of one office.
type mrSnap struct {
	root string
	sets map[string]office.MRSet // by RepoGroup.Key
}

// overlapAt, overlapRunning, lastOverlaps: the overlap check (every
// overlapEvery, in the background; it mails god of a new conflict).
var (
	overlapRunning atomic.Bool
	overlapAt      atomic.Int64
	lastOverlaps   atomic.Pointer[overlapSnap]
)

// overlapSnap is the last check, of one office.
type overlapSnap struct {
	root string
	ov   []office.Overlap
}

// overlapEvery: how often the agents' branches are compared.
const overlapEvery = 60 * time.Second

// mrEvery: how often the forges are asked for the merge requests.
const mrEvery = 60 * time.Second

// readMRs asks the forges for the merge requests of these repositories.
func readMRs(h *hive.Hive, gs []office.RepoGroup) {
	sets := map[string]office.MRSet{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, g := range gs {
		wg.Go(func() {
			s := office.FetchMRs(h, g)
			mu.Lock()
			defer mu.Unlock()
			sets[g.Key] = s
		})
	}
	wg.Wait()
	if old := lastMRs.Load(); old != nil && old.root == h.Root {
		for k, s := range sets { // a failed read keeps what was known, and says so
			if o := old.sets[k]; s.Err != "" && len(s.By) == 0 {
				s.By = o.By
				sets[k] = s
			}
		}
	}
	lastMRs.Store(&mrSnap{root: h.Root, sets: sets})
}

// loadChanges reads the office's repositories while the view is open (every
// changesEvery), the merge requests waiting always (the badge); the forges
// are asked in the background.
func (l *loader) loadChanges(d *tuiData) {
	if l.changes.Load() && (time.Since(l.changesAt) >= changesEvery || mrAt.Load() == 0 || l.tree.Load() && l.last.Rev.Trees == nil) {
		var sets map[string]office.MRSet
		if p := lastMRs.Load(); p != nil && p.root == l.h.Root {
			sets = p.sets
		}
		rs := office.ReadRepos(l.h, sets)
		var list []office.BranchStatus
		ck := map[string][]office.Checkpoint{}
		for _, g := range rs.Groups {
			for _, s := range g.Rows {
				list = append(list, s)
				if s.Kind == "" {
					ck[s.Agent] = office.Checkpoints(l.h, s.Agent)
				}
			}
		}
		l.last.Rev.Changes, l.last.Rev.Ckpts, l.last.Rev.Repos, l.last.Rev.Unlisted, l.last.Rev.Read, l.changesAt = list, ck, rs.Groups, rs.Unlisted, true, time.Now()
		l.last.Rev.Trees, l.last.Rev.TreeRows = nil, nil
		if l.tree.Load() {
			l.last.Rev.Trees = append([]office.BranchTree{}, office.BranchTrees(l.h, rs)...)
			for _, t := range l.last.Rev.Trees {
				for _, n := range t.Nodes {
					l.last.Rev.TreeRows = append(l.last.Rev.TreeRows, n.BranchStatus)
				}
			}
		}
		if (sets == nil || time.Since(time.Unix(mrAt.Load(), 0)) >= mrEvery) && mrReading.CompareAndSwap(false, true) {
			mrAt.Store(time.Now().Unix())
			h := l.h
			go func() {
				defer mrReading.Store(false)
				readMRs(h, rs.Groups)
			}()
		}
	}
	d.Rev.Repos, d.Rev.Unlisted, d.Rev.Read = l.last.Rev.Repos, l.last.Rev.Unlisted, l.last.Rev.Read
	d.Rev.Changes, d.Rev.Trees, d.Rev.TreeRows = l.last.Rev.Changes, l.last.Rev.Trees, l.last.Rev.TreeRows
	d.Rev.Ckpts = l.last.Rev.Ckpts
	if agents := office.AgentBranches(l.h); len(agents) > 1 && time.Since(time.Unix(overlapAt.Load(), 0)) >= overlapEvery && overlapRunning.CompareAndSwap(false, true) {
		overlapAt.Store(time.Now().Unix())
		h := l.h
		go func() {
			defer overlapRunning.Store(false)
			ov, _ := office.CheckOverlaps(h)
			lastOverlaps.Store(&overlapSnap{root: h.Root, ov: ov})
		}()
	}
	if p := lastOverlaps.Load(); p != nil && p.root == l.h.Root {
		d.Rev.Overlaps = p.ov
	}
	d.Rev.Requests = office.MergeRequests(l.h)
	d.Rev.PRs = map[string]*office.PRRecord{}
	for _, n := range office.AgentBranches(l.h) {
		if p := office.LoadPR(l.h, n); p != nil {
			d.Rev.PRs[n] = p
		}
	}
}

func (m *tuiModel) viewChanges(x0, y0, w, h int) []string {
	switch m.ch.level {
	case chFiles:
		return m.viewChangeFiles(x0, y0, w, h)
	case chDiff:
		return m.viewDiff(x0, y0, w, h)
	}
	cw := w - 4
	list := m.changeRows()
	about, title := "Every repository of the office: its branches against their base, who works on them, their merge requests. ⏎ files and diffs, v the branch tree.", "Changes"
	if m.ch.tree {
		about, title = "Each branch under the one it was cut from; ● an agent that has it checked out now. ⏎ files and diffs, v the list.", "Changes · branch tree"
	}
	body := []string{stDim.Render(clip(about, cw)), ""}
	if m.ch.tree && m.d.Rev.Trees == nil {
		return panel(title, w, h, append(body, stDim.Render("reading the branches…")), true, 1)
	}
	if len(list) == 0 {
		return panel("Changes", w, h, append(body, m.changesEmpty(cw)...), true, 1)
	}
	sel := clampInt(m.sel[navChanges], 0, len(list)-1)
	detail := m.changeDetail(list[sel], cw)
	room := max(h-2-len(body)-1-min(len(detail), max(h/2, 8)), 3)
	type line struct {
		text string
		row  int // -1: a heading
	}
	var lines []line
	group, at := "", 0
	if m.ch.tree {
		i := 0
		for _, t := range m.d.Rev.Trees {
			lines = append(lines, line{m.repoLine(t.Group, cw), -1})
			for _, n := range t.Nodes {
				if i == sel {
					at = len(lines)
				}
				lines = append(lines, line{"  " + m.treeLine(n, t, cw-2), i})
				i++
			}
			if rest := treeRest(t); rest != "" {
				lines = append(lines, line{stFaint.Render(clip("  "+rest, cw)), -1})
			}
		}
	}
	for i, s := range list {
		if m.ch.tree {
			break
		}
		if s.Group != group {
			group = s.Group
			lines = append(lines, line{m.repoLine(group, cw), -1})
		}
		if i == sel {
			at = len(lines)
		}
		lines = append(lines, line{"  " + m.changeLine(s, cw-2), i})
	}
	if len(m.d.Rev.Unlisted) > 0 {
		lines = append(lines, line{stFaint.Render("Not listed"), -1})
		for _, u := range m.d.Rev.Unlisted {
			lines = append(lines, line{stFaint.Render(clip("  "+hive.Clean(u, 300), cw)), -1})
		}
	}
	if at == 1 {
		at = 0 // keep the first heading in sight
	}
	top := listTop(at, len(lines), room)
	if sel == len(list)-1 { // the last row: what follows it can be read too
		top = max(top, min(len(lines)-room, at))
	}
	for _, l := range lines[top:min(top+room, len(lines))] {
		if l.row == sel {
			l.text = selLine(l.text, cw)
		}
		if l.row >= 0 {
			m.z.add(x0+1, y0+1+len(body), w-2, 1, "chg:"+itoa(l.row))
		}
		body = append(body, l.text)
	}
	m.z.add(x0, y0+3, w, room, "scroll:list")
	body = append(body, stFaint.Render(strings.Repeat("─", cw)))
	return panel(fmt.Sprintf("%s · %d", title, len(list)), w, h, append(body, detail...), true, 1)
}

// changesEmpty says why nothing is listed.
func (m *tuiModel) changesEmpty(cw int) []string {
	if !m.d.Rev.Read {
		return []string{stDim.Render("reading the repositories…")}
	}
	out := []string{stFaint.Render(clip("No git repository in this office.", cw)), ""}
	for _, u := range m.d.Rev.Unlisted {
		out = append(out, clip("· "+hive.Clean(u, 300), cw))
	}
	if len(m.d.Rev.Unlisted) == 0 {
		out = append(out, stFaint.Render(clip("It has no project folder and no agent: sb office project add DIR, or hire one (a).", cw)))
	}
	return append(out, "", stFaint.Render(clip("An agent is listed when its working folder is in a git repository.", cw)))
}

// repoLine is a repository's heading: its name, where, and why its merge
// requests are missing.
func (m *tuiModel) repoLine(key string, w int) string {
	for _, g := range m.d.Rev.Repos {
		if g.Key != key {
			continue
		}
		l := stBold.Render(hive.Clean(g.Name, 80))
		if g.Path != "" {
			l += stDim.Render("  " + hive.Clean(tilde(g.Path), 200))
		} else {
			l += stDim.Render("  no folder of it in this office")
		}
		if g.MRErr != "" {
			l += fg(colWorking).Render("  ! " + hive.Clean(g.MRErr, 300))
		}
		return clip(l, w)
	}
	return stBold.Render(clip(hive.Clean(key, 200), w))
}

// rowName is who or what a row is: its agent, else its branch.
func rowName(s office.BranchStatus) string {
	return orDefaultStr(s.Agent, orDefaultStr(s.Branch, "detached HEAD"))
}

// changeLine is a branch's row: who works on it, the branch, ahead/behind,
// lines, files, dirty, its merge request.
func (m *tuiModel) changeLine(s office.BranchStatus, w int) string {
	who := hive.Clean(s.Agent, 24)
	if n := len(s.Agents); n > 1 {
		who += fmt.Sprintf(" +%d", n-1)
	}
	name := stGold.Render(fit(orDefaultStr(who, "—"), 13))
	bw := 14 // the longest branch of the list, within a quarter of the row
	for _, o := range m.d.Rev.Changes {
		bw = max(bw, strWidth(o.Branch))
	}
	bw = min(bw, clampInt(w/4, 14, 40))
	name += " " + fit(hive.Clean(orDefaultStr(s.Branch, "(detached)"), 120), bw)
	if s.Err != "" {
		return name + " " + fg(colBlocked).Render(clip(hive.Clean(s.Err, 200), w-bw-15))
	}
	flags := m.changeFlags(s)
	if s.Head == "" {
		return name + " " + stDim.Render(fit("pushed, not fetched here", 25)) + strings.Join(flags, stFaint.Render(" · "))
	}
	l, d := s.Totals()
	stats := fit(fmt.Sprintf("↑%d ↓%d", s.Ahead, s.Behind), 9)
	if w >= 90 {
		stats += " " + fit(fg(colSuccess).Render(fmt.Sprintf("+%d", l))+" "+fg(colBlocked).Render(fmt.Sprintf("-%d", d)), 12) + stDim.Render(fit(fmt.Sprintf("%d file(s)", len(s.Committed)), 11))
	}
	return name + " " + stats + " " + strings.Join(flags, stFaint.Render(" · "))
}

// changeFlags: what waits on a branch: not committed, to push, its merge
// request, conflicts, comments.
func (m *tuiModel) changeFlags(s office.BranchStatus) []string {
	var flags []string
	add := func(st string) { flags = append(flags, st) }
	if len(s.Dirty) > 0 {
		add(fg(colWorking).Render(fmt.Sprintf("%d not committed", len(s.Dirty))))
	}
	switch p := m.d.Rev.PRs[s.Agent]; {
	case s.MR != nil:
		add(mrBadge(s.MR))
	case s.Kind == "" && p != nil:
		add(prBadge(p))
	}
	if r := m.mergeReq(s.Agent); r != nil && s.Kind == "" {
		add(stBadge.Render(" god asks: " + r.Mode + " "))
	}
	if with := m.conflictsWith(s.Agent); s.Kind == "" && len(with) > 0 {
		add(fg(colBlocked).Render("⚠ conflicts with " + strings.Join(with, ", ")))
	}
	if n := len(m.ch.comments[s.Key()]); n > 0 {
		add(stGold.Render(fmt.Sprintf("✎%d", n)))
	}
	if s.Unpushed > 0 {
		add(fg(colWorking).Render(fmt.Sprintf("%d to push", s.Unpushed)))
	}
	return flags
}

// changeDetail: the selected branch in full.
func (m *tuiModel) changeDetail(s office.BranchStatus, w int) []string {
	short := func(sha string) string { return sha[:min(len(sha), 8)] }
	where := " in " + hive.Clean(s.Worktree, 200)
	if s.Kind == office.KindBranch {
		where = ", not checked out"
	}
	out := []string{clip("Branch  "+hive.Clean(orDefaultStr(s.Branch, "(detached) "+short(s.Head)), 120)+where, w)}
	if len(s.Agents) > 1 || s.Kind != "" && len(s.Agents) > 0 {
		out = append(out, clip("Agents  "+hive.Clean(strings.Join(s.Agents, ", "), 300), w))
	}
	if s.BaseHead != "" {
		out = append(out, clip("Base    "+hive.Clean(s.Base, 120)+" at "+short(s.BaseHead)+" · merge base "+short(s.MergeBase), w))
	}
	push := ""
	switch {
	case s.Head == "" || s.Branch == "":
	case s.Remote == "" && s.MR != nil:
		push = "its merge request has it; not fetched here"
	case s.Remote == "":
		push = "not pushed"
	case s.Unpushed > 0:
		push = fmt.Sprintf("%s lacks %d commit(s)", s.Remote, s.Unpushed)
	default:
		push = "up to date in " + s.Remote
	}
	if !s.PushedAt.IsZero() {
		if push != "" {
			push += " · "
		}
		push += "pushed by " + s.PushedBy + " " + ago(s.PushedAt, time.Now())
	}
	if push != "" {
		out = append(out, stDim.Render(clip("Remote  "+hive.Clean(push, 300), w)))
	}
	if s.Behind > 0 {
		out = append(out, fg(colWorking).Render(clip(fmt.Sprintf("%s moved on by %d commit(s) since: a merge may conflict.", s.Base, s.Behind), w)))
	}
	if len(s.Dirty) > 0 {
		out = append(out, fg(colWorking).Render(clip(fmt.Sprintf("%d file(s) not committed: a merge takes only what is committed.", len(s.Dirty)), w)))
	}
	if mr := s.MR; mr != nil {
		out = append(out, clip(fmt.Sprintf("%-7s %s → %s · %s", map[string]string{office.ForgeGitLab: "MR", office.ForgeGitHub: "PR"}[mr.Forge], mr.Ref()+" "+hive.Clean(mr.Title, 120), hive.Clean(mr.Base, 80), mr.State), w))
		if mr.Open() {
			ci := map[string]string{"passing": "✓ ", "failing": "✗ ", "pending": "◷ "}[mr.Checks] + orDefaultStr(hive.Clean(mr.Detail, 120), "no checks")
			threads := "threads not read"
			if mr.Threads >= 0 {
				threads = fmt.Sprintf("%d open thread(s)", mr.Threads)
			}
			out = append(out, clip("        "+ci+" · "+mr.ApprovalText()+" · "+threads, w))
			if len(mr.Blocked) > 0 {
				out = append(out, fg(colBlocked).Render(clip("        blocked by: "+hive.Clean(strings.Join(mr.Blocked, "; "), 400), w)))
			}
		}
		out = append(out, stDim.Render(clip("        "+hive.Clean(mr.URL, 300)+"  (o opens it)", w)))
	} else if p := m.d.Rev.PRs[s.Agent]; p != nil && s.Kind == "" {
		out = append(out, clip("PR      "+hive.Clean(p.URL, 200)+" · "+prBadge(p)+" "+stDim.Render(hive.Clean(p.Detail, 120)), w))
	}
	if s.Kind != "" {
		return out
	}
	if r := m.mergeReq(s.Agent); r != nil {
		out = append(out, stGold.Render(clip(fmt.Sprintf("%s asks you to merge it (%s)%s: m merges, X declines", hive.Clean(r.By, 32), r.Mode, map[bool]string{true: ": " + hive.Clean(r.Note, 200), false: ""}[r.Note != ""]), w)))
	}
	if cs := m.d.Rev.Ckpts[s.Agent]; len(cs) > 0 {
		out = append(out, stDim.Render(clip(fmt.Sprintf("Turns   %d checkpoint(s), the last turn %d at %s: K lists them, to roll back", len(cs), cs[0].Turn, cs[0].At.Local().Format("15:04")), w)))
	}
	for _, o := range m.d.Rev.Overlaps {
		if o.A != s.Agent && o.B != s.Agent {
			continue
		}
		if len(o.Conflicts) > 0 {
			out = append(out, fg(colBlocked).Render(clip(fmt.Sprintf("⚠ conflicts with %s in %s", o.With(s.Agent), strings.Join(o.Conflicts, ", ")), w)))
		} else {
			out = append(out, fg(colWorking).Render(clip(fmt.Sprintf("△ %s changed the same file(s) too, no conflict: %s", o.With(s.Agent), strings.Join(o.Files, ", ")), w)))
		}
	}
	return out
}

// mrBadge is a merge request in a few cells: its number, pipeline,
// approvals, open threads and whether something blocks it.
func mrBadge(m *office.MR) string {
	if !m.Open() {
		return stDim.Render(m.Ref() + " " + m.State)
	}
	b := m.Ref()
	if m.State == "draft" {
		b += " draft"
	}
	switch m.Checks {
	case "passing":
		b += fg(colSuccess).Render(" ✓ CI")
	case "failing":
		b += fg(colBlocked).Render(" ✗ CI")
	case "pending":
		b += fg(colWorking).Render(" ◷ CI")
	}
	switch {
	case m.Needed > 0:
		b += fmt.Sprintf(" %d/%d approved", m.Approvals, m.Needed)
	case m.Approvals > 0:
		b += fmt.Sprintf(" %d approved", m.Approvals)
	}
	if m.Threads > 0 {
		b += fg(colWorking).Render(fmt.Sprintf(" %d thread(s)", m.Threads))
	}
	if len(m.Blocked) > 0 {
		b += fg(colBlocked).Render(" blocked")
	}
	return b
}

func (m *tuiModel) viewChangeFiles(x0, y0, w, h int) []string {
	cw := w - 4
	s := m.selChange()
	if s == nil {
		m.ch.level = chAgents
		return panel("Changes", w, h, []string{stDim.Render("that branch is not listed any more")}, true, 1)
	}
	fs := s.Files()
	m.ch.file = clampInt(m.ch.file, 0, max(len(fs)-1, 0))
	body := []string{m.changeLine(*s, cw), ""}
	if len(fs) == 0 {
		body = append(body, stFaint.Render("nothing changed yet"))
	}
	room := max(h-2-len(body), 3)
	top := listTop(m.ch.file, len(fs), room)
	for i := top; i < min(top+room, len(fs)); i++ {
		f := fs[i]
		st := fg(colWorking)
		switch f.Status {
		case "A", "?":
			st = fg(colSuccess)
		case "D":
			st = fg(colBlocked)
		}
		counts := fg(colSuccess).Render(fmt.Sprintf("+%d", f.Add)) + " " + fg(colBlocked).Render(fmt.Sprintf("-%d", f.Del))
		if f.Add < 0 {
			counts = stDim.Render("binary")
		}
		dirty := "  "
		if f.Dirty {
			dirty = fg(colWorking).Render("* ")
		}
		line := "  " + st.Render(fit(f.Status, 2)) + dirty + fit(hive.Clean(f.Path, 300), max(cw-26, 10)) + " " + counts
		if i == m.ch.file {
			line = selLine(line, cw)
		}
		m.z.add(x0+1, y0+1+len(body), w-2, 1, "chgf:"+itoa(i))
		body = append(body, line)
	}
	m.z.add(x0, y0+3, w, room, "scroll:list")
	return panel(fmt.Sprintf("Changes · %s · %d file(s) (* not committed)", hive.Clean(rowName(*s), 60), len(fs)), w, h, body, true, 1)
}

// diffText makes a source line safe to draw: tabs to spaces, no controls.
func diffText(s string) string {
	s = strings.ReplaceAll(s, "\t", "    ")
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069) {
			return -1
		}
		return r
	}, s)
}

func (m *tuiModel) viewDiff(x0, y0, w, h int) []string {
	cw := w - 2
	who := "this branch"
	if s := m.selChange(); s != nil {
		who = rowName(*s)
	}
	title := fmt.Sprintf("%s · %s", hive.Clean(who, 60), hive.Clean(m.ch.path, 200))
	if n := len(m.ch.comments[m.ch.agent]); n > 0 {
		title += fmt.Sprintf(" · ✎%d waiting (R sends)", n)
	}
	var body []string
	switch {
	case m.ch.loading:
		body = []string{stDim.Render("reading the diff…")}
	case m.ch.diffErr != "":
		body = []string{fg(colBlocked).Render(clip(hive.Clean(m.ch.diffErr, 400), cw))}
	case len(m.ch.rows) == 0:
		body = []string{stDim.Render("no changes in this file against the base")}
	}
	if body != nil {
		return panel(title, w, h, body, true, 0)
	}
	room := h - 2
	cv := &m.ch
	if cv.cursor < cv.top {
		cv.top = cv.cursor
	}
	if cv.cursor >= cv.top+room {
		cv.top = cv.cursor - room + 1
	}
	cv.top = clampInt(cv.top, 0, max(len(cv.rows)-room, 0))
	a, b := cv.rangeRows()
	split := m.splitOn()
	for i := cv.top; i < min(cv.top+room, len(cv.rows)); i++ {
		r := cv.rows[i]
		var line string
		mark := " "
		if cv.commented(m.ch.agent, r) {
			mark = stGold.Render("✎")
		}
		switch {
		case r.head != "":
			line = fg(colThinking).Render(clip(" "+diffText(r.head), cw))
		case split:
			half := (cw - 2) / 2
			line = mark + diffSide(r.l, half, true) + stFaint.Render("│") + diffSide(r.r, cw-2-half, false)
		default:
			line = mark + diffUnified(r, cw-1)
		}
		if i >= a && i <= b && (cv.mark >= 0 || i == cv.cursor) {
			plain := ansiStrip(line)
			if i == cv.cursor {
				line = stSel.Render(fit(plain, cw))
			} else {
				line = stNavOn.Render(fit(plain, cw))
			}
		}
		m.z.add(x0+1, y0+1+len(body), cw, 1, "chgrow:"+itoa(i))
		body = append(body, line)
	}
	m.z.add(x0, y0+1, w, room, "scroll:diff")
	return panel(title, w, h, body, true, 0)
}

// diffSide is one half of a side-by-side row.
func diffSide(l *office.DiffLine, w int, old bool) string {
	if l == nil {
		return strings.Repeat(" ", max(w, 0))
	}
	n := l.New
	if old {
		n = l.Old
	}
	num := stFaint.Render(fmt.Sprintf("%4d ", n))
	text := clip(diffText(l.Text), max(w-6, 1))
	switch {
	case l.Kind == '-':
		return fit(num+fg(colBlocked).Render("-"+text), w)
	case l.Kind == '+':
		return fit(num+fg(colSuccess).Render("+"+text), w)
	}
	return fit(num+" "+text, w)
}

// diffUnified is a unified row: both line numbers, the sign, the text.
func diffUnified(r diffRow, w int) string {
	l := r.r
	if l == nil {
		l = r.l
	}
	nums := func(o, n int) string {
		s := func(x int) string {
			if x == 0 {
				return "    "
			}
			return fmt.Sprintf("%4d", x)
		}
		return stFaint.Render(s(o) + " " + s(n) + " ")
	}
	text := clip(diffText(l.Text), max(w-11, 1))
	switch l.Kind {
	case '-':
		return fit(nums(l.Old, 0)+fg(colBlocked).Render("-"+text), w)
	case '+':
		return fit(nums(0, l.New)+fg(colSuccess).Render("+"+text), w)
	}
	return fit(nums(l.Old, l.New)+" "+text, w)
}

// changesTick: the loader reads the branches while the view is open.
var changesEvery = 3 * time.Second

// prBadge is a pull request's CI state.
func prBadge(p *office.PRRecord) string {
	switch p.Checks {
	case "passing":
		return fg(colSuccess).Render("PR ✓ CI")
	case "failing":
		return fg(colBlocked).Render("PR ✗ CI")
	case "pending":
		return fg(colWorking).Render("PR ◷ CI")
	}
	return stDim.Render("PR")
}

// conflictsWith: the agents whose branches conflict with agent's.
func (m *tuiModel) conflictsWith(agent string) []string {
	var out []string
	for _, o := range m.d.Rev.Overlaps {
		if len(o.Conflicts) > 0 && (o.A == agent || o.B == agent) {
			out = append(out, o.With(agent))
		}
	}
	return out
}

// The hire and edit forms' worktree fields.
const (
	fWTSetup    = "Worktree setup"
	fWTTeardown = "Worktree teardown"
)

// rerunSetup: u, the agent's worktree setup again (its log in its folder).
func (m *tuiModel) rerunSetup(agent string) {
	h := m.h
	cfg := office.WorktreeConfig(h, agent)
	if cfg.Setup == "" && cfg.EnvTemplate == "" {
		m.status = "no worktree setup: sb worktree config --setup CMD, or the agent's edit form (E)"
		return
	}
	m.modal = newConfirm("Worktree setup", "Run "+agent+"'s setup again in its worktree?\n"+hive.Clean(cfg.Setup, 300), func(m *tuiModel) tea.Cmd {
		m.status = "running " + agent + "'s setup…"
		return m.jobs.track(func() tea.Msg {
			msg, err := office.RunWorktreeHook(h, agent, "setup", true)
			lines := []string{orNone(msg)}
			if err != nil {
				lines = []string{"✗ " + err.Error()}
			}
			if b, rerr := hive.ReadNoFollow(h.Root, office.HookLog(h, agent, "setup")); rerr == nil {
				ls := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
				lines = append(lines, "")
				for _, l := range ls[max(len(ls)-20, 0):] {
					lines = append(lines, hive.Clean(l, 300))
				}
			}
			return mergeDoneMsg{title: "Setup of " + agent, lines: lines, fail: err != nil}
		})
	})
	m.modal.ok = "Run"
}

// openCheckpoints: K, the agent's turn checkpoints; picking one rolls its
// worktree's files back to the end of that turn (after a confirm).
func (m *tuiModel) openCheckpoints(agent string) {
	cs := m.d.Rev.Ckpts[agent]
	if len(cs) == 0 {
		cs = office.Checkpoints(m.h, agent)
	}
	if len(cs) == 0 {
		m.status = agent + " has no checkpoints yet: one is taken at the end of each of its turns"
		return
	}
	var items []menuItem
	for _, c := range cs {
		c := c
		items = append(items, menuItem{fmt.Sprintf("turn %d · %s · %s", c.Turn, c.At.Local().Format("01-02 15:04:05"), c.SHA[:min(len(c.SHA), 8)]), "",
			func(m *tuiModel) tea.Cmd { m.confirmRollback(agent, c.Turn); return nil }})
	}
	m.modal = newMenu("Roll "+hive.Clean(agent, 32)+" back to…", items)
}

func (m *tuiModel) confirmRollback(agent string, turn int) {
	if r := m.rowByName(agent); r != nil {
		if st := rowState(*r); st == "working" || st == "thinking" || st == "starting" {
			m.status, m.bad = agent+" is working: halt it first (h in Agents), then roll back", true
			return
		}
	}
	h := m.h
	m.modal = newConfirm("Roll back", fmt.Sprintf("Put %s's worktree files back as they were at the end of turn %d? What changed since goes (kept as a new checkpoint, so this can be undone); its branch and commits stay. %s is told.", agent, turn, agent), func(m *tuiModel) tea.Cmd {
		return m.run(func() statusMsg {
			kept, err := office.Rollback(h, agent, turn)
			if err != nil {
				return failed("rollback: " + err.Error())
			}
			m.ld.changes.Store(true)
			return statusMsg{text: fmt.Sprintf("%s's files are back at turn %d (the state before is turn %d)", agent, turn, kept), reload: true}
		})
	})
	m.modal.ok = "Roll back"
}
