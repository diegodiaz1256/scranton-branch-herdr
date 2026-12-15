package main

// Office TUI: the Changes view. Every agent with a worktree: its branch
// against the base (commits ahead and behind, lines, files, what is not
// committed). Enter opens its files, Enter again a file's diff (side by
// side when the screen is wide). In the diff the human marks lines, writes
// comments, and sends them all to the agent as one message (a note mid-turn
// when it is working).

import (
	"fmt"
	"strings"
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
	agent   string // the agent whose files or diff are open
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
	// comments waiting to be sent, by agent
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

// selChange is the selected agent's status in the list.
func (m *tuiModel) selChange() *office.BranchStatus {
	if m.ch.level != chAgents && m.ch.agent != "" {
		for i := range m.d.Rev.Changes {
			if m.d.Rev.Changes[i].Agent == m.ch.agent {
				return &m.d.Rev.Changes[i]
			}
		}
		return nil
	}
	if i := m.sel[navChanges]; i >= 0 && i < len(m.d.Rev.Changes) {
		return &m.d.Rev.Changes[i]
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
func (m *tuiModel) openDiff(agent, path string) tea.Cmd {
	m.ch.level, m.ch.agent, m.ch.path = chDiff, agent, path
	m.ch.loading, m.ch.diff, m.ch.rows, m.ch.diffErr = true, nil, nil, ""
	m.ch.cursor, m.ch.top, m.ch.mark = 0, 0, -1
	h := m.h
	return func() tea.Msg {
		txt, err := office.FileDiff(h, agent, "", path)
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
		m.sel[navChanges] = clampInt(m.sel[navChanges]+d, 0, max(len(m.d.Rev.Changes)-1, 0))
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
	agent := m.ch.agent
	m.modal = newForm("Comment on "+hive.Clean(c.Where(), 80), []field{areaField("Comment", "", "what the agent should change here")}, func(m *tuiModel, v []string) tea.Cmd {
		if strings.TrimSpace(v[0]) == "" {
			m.modal.err = "Write the comment."
			return nil
		}
		c.Text = strings.TrimSpace(v[0])
		if m.ch.comments == nil {
			m.ch.comments = map[string][]office.LineComment{}
		}
		m.ch.comments[agent] = append(m.ch.comments[agent], *c)
		m.ch.mark = -1
		m.modal = nil
		m.status = fmt.Sprintf("%d comment(s) for %s waiting: R sends them", len(m.ch.comments[agent]), agent)
		return nil
	})
	m.modal.ok = "Add"
}

// sendComments: R, every waiting comment to the agent at once.
func (m *tuiModel) sendComments(agent string) tea.Cmd {
	cs := m.ch.comments[agent]
	if len(cs) == 0 {
		m.status = "no comments waiting for " + agent + ": c comments the line under the cursor"
		return nil
	}
	busy := false
	if r := m.rowByName(agent); r != nil {
		st := rowState(*r)
		busy = st == "working" || st == "thinking" || st == "starting"
	}
	branch := m.d.Branches[agent]
	if branch == "" {
		branch = "your branch"
	}
	c, h := m.c, m.h
	m.modal = newConfirm("Send review", fmt.Sprintf("Send %d comment(s) to %s as one message%s?", len(cs), agent, map[bool]string{true: " (a note into its current turn when short enough)", false: ""}[busy]), func(m *tuiModel) tea.Cmd {
		delete(m.ch.comments, agent)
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
				m.status = "no agent works in a worktree: hire one with the worktree option"
				return nil, true
			}
			if s.Err != "" {
				m.status = s.Agent + ": " + s.Err
				return nil, true
			}
			m.ch.level, m.ch.agent, m.ch.file = chFiles, s.Agent, 0
			return nil, true
		case "R":
			if s != nil {
				return m.sendComments(s.Agent), true
			}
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
				return m.openDiff(m.ch.agent, fs[i].Path), true
			}
			return nil, true
		case "left", "h":
			m.changesBack()
			return nil, true
		case "R":
			return m.sendComments(m.ch.agent), true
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
			return m.sendComments(m.ch.agent), true
		case "n", "N":
			fs := m.changeFiles()
			for i, f := range fs {
				if f.Path == m.ch.path {
					j := i + map[string]int{"n": 1, "N": -1}[k]
					if j >= 0 && j < len(fs) {
						m.ch.file = j
						return m.openDiff(m.ch.agent, fs[j].Path), true
					}
				}
			}
		case "r":
			return m.openDiff(m.ch.agent, m.ch.path), true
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
		title = "Pull request for " + hive.Clean(s.Agent, 32)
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
	return append([]key.Binding{kb("⏎", "files"), kb("R", "send review")}, m.changesActionKeys()...)
}

// changesActionKeys: the per-agent actions' keys (changesAction).
func (m *tuiModel) changesActionKeys() []key.Binding {
	return []key.Binding{kb("m", "merge"), kb("p", "pull request"), kb("t", "test merged"), kb("X", "decline request"), kb("u", "rerun setup"), kb("K", "checkpoints")}
}

// reviewData is what the Changes view shows.
type reviewData struct {
	Changes  []office.BranchStatus
	Requests []office.MergeRequest          // the orchestrator's merge requests
	PRs      map[string]*office.PRRecord    // the agents' pull requests and their checks
	Overlaps []office.Overlap               // files two agents both changed, and their conflicts
	Ckpts    map[string][]office.Checkpoint // the agents' turn checkpoints, newest first
}

// prPolling: a gh call for the pull requests' checks is under way.
var (
	prPolling  atomic.Bool
	prPolledAt atomic.Int64
)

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

// prEvery: how often the pull requests' checks are read (gh).
const prEvery = 60 * time.Second

// loadChanges reads every agent branch while the view is open (every
// changesEvery), the merge requests and pull requests always (the badge,
// the agent rows); gh polls the checks in the background.
func (l *loader) loadChanges(d *tuiData) {
	if l.changes.Load() && time.Since(l.changesAt) >= changesEvery {
		var list []office.BranchStatus
		ck := map[string][]office.Checkpoint{}
		for _, n := range office.AgentBranches(l.h) {
			list = append(list, office.BranchStatusOf(l.h, n, ""))
			ck[n] = office.Checkpoints(l.h, n)
		}
		l.last.Rev.Changes, l.last.Rev.Ckpts, l.changesAt = list, ck, time.Now()
	}
	d.Rev.Changes = l.last.Rev.Changes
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
	var open []string
	for _, n := range office.AgentBranches(l.h) {
		if p := office.LoadPR(l.h, n); p != nil {
			d.Rev.PRs[n] = p
			open = append(open, n)
		}
	}
	if len(open) > 0 && time.Since(time.Unix(prPolledAt.Load(), 0)) >= prEvery && office.GhBin() != "" && prPolling.CompareAndSwap(false, true) {
		prPolledAt.Store(time.Now().Unix())
		h := l.h
		go func() {
			defer prPolling.Store(false)
			for _, n := range open {
				office.PollPR(h, n)
			}
		}()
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
	list := m.d.Rev.Changes
	body := []string{stDim.Render(clip("Each agent with a worktree: its branch against the base it was cut from. ⏎ its files and diffs.", cw)), ""}
	if len(list) == 0 {
		body = append(body, stFaint.Render(clip("No agent works in a worktree. Hire one with Worktree on (a, then the worktree toggle) to review its work here.", cw)))
		return panel("Changes", w, h, body, true, 1)
	}
	sel := m.sel[navChanges]
	room := max(h-2-len(body)-8, 3)
	top := listTop(sel, len(list), room)
	for i := top; i < min(top+room, len(list)); i++ {
		line := "  " + m.changeLine(list[i], cw-2)
		if i == sel {
			line = selLine(line, cw)
		}
		m.z.add(x0+1, y0+1+len(body), w-2, 1, "chg:"+itoa(i))
		body = append(body, line)
	}
	m.z.add(x0, y0+3, w, room, "scroll:list")
	body = append(body, stFaint.Render(strings.Repeat("─", cw)))
	if i := sel; i < len(list) {
		body = append(body, m.changeDetail(list[i], cw)...)
	}
	return panel(fmt.Sprintf("Changes · %d", len(list)), w, h, body, true, 1)
}

// changeLine is an agent's row: name, ahead/behind, lines, files, dirty.
func (m *tuiModel) changeLine(s office.BranchStatus, w int) string {
	name := stGold.Render(fit(hive.Clean(s.Agent, 24), 16))
	if s.Err != "" {
		return name + " " + fg(colBlocked).Render(clip(hive.Clean(s.Err, 200), w-17))
	}
	add, del := s.Totals()
	ab := fmt.Sprintf("↑%d ↓%d", s.Ahead, s.Behind)
	stat := fg(colSuccess).Render(fmt.Sprintf("+%d", add)) + " " + fg(colBlocked).Render(fmt.Sprintf("-%d", del))
	files := fmt.Sprintf("%d file(s)", len(s.Committed))
	dirty := ""
	if len(s.Dirty) > 0 {
		dirty = fg(colWorking).Render(fmt.Sprintf(" · %d not committed", len(s.Dirty)))
	}
	if n := len(m.ch.comments[s.Agent]); n > 0 {
		dirty += stGold.Render(fmt.Sprintf(" · ✎%d", n))
	}
	if r := m.mergeReq(s.Agent); r != nil {
		dirty += stBadge.Render(" god asks: " + r.Mode + " ")
	}
	if p := m.d.Rev.PRs[s.Agent]; p != nil {
		dirty += " " + prBadge(p)
	}
	if with := m.conflictsWith(s.Agent); len(with) > 0 {
		dirty += fg(colBlocked).Render(" ⚠ conflicts with " + strings.Join(with, ", "))
	}
	return name + " " + fit(ab, 10) + fit(stat, 14) + stDim.Render(fit(files, 11)) + dirty
}

// changeDetail: the selected agent's branch in full.
func (m *tuiModel) changeDetail(s office.BranchStatus, w int) []string {
	short := func(sha string) string { return sha[:min(len(sha), 8)] }
	out := []string{
		clip("Branch  "+hive.Clean(s.Branch, 80)+" in "+hive.Clean(s.Worktree, 200), w),
		clip("Base    "+hive.Clean(s.Base, 80)+" at "+short(s.BaseHead)+" · merge base "+short(s.MergeBase), w),
	}
	if s.Behind > 0 {
		out = append(out, fg(colWorking).Render(clip(fmt.Sprintf("%s moved on by %d commit(s) since: a merge may conflict.", s.Base, s.Behind), w)))
	}
	if len(s.Dirty) > 0 {
		out = append(out, fg(colWorking).Render(clip(fmt.Sprintf("%d file(s) not committed: a merge takes only what is committed.", len(s.Dirty)), w)))
	}
	if r := m.mergeReq(s.Agent); r != nil {
		out = append(out, stGold.Render(clip(fmt.Sprintf("%s asks you to merge it (%s)%s: m merges, X declines", hive.Clean(r.By, 32), r.Mode, map[bool]string{true: ": " + hive.Clean(r.Note, 200), false: ""}[r.Note != ""]), w)))
	}
	if p := m.d.Rev.PRs[s.Agent]; p != nil {
		out = append(out, clip("PR      "+hive.Clean(p.URL, 200)+" · "+prBadge(p)+" "+stDim.Render(hive.Clean(p.Detail, 120)), w))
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

func (m *tuiModel) viewChangeFiles(x0, y0, w, h int) []string {
	cw := w - 4
	s := m.selChange()
	if s == nil {
		m.ch.level = chAgents
		return panel("Changes", w, h, []string{stDim.Render("that agent has no worktree any more")}, true, 1)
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
	return panel(fmt.Sprintf("Changes · %s · %d file(s) (* not committed)", hive.Clean(s.Agent, 32), len(fs)), w, h, body, true, 1)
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
	title := fmt.Sprintf("%s · %s", hive.Clean(m.ch.agent, 32), hive.Clean(m.ch.path, 200))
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
