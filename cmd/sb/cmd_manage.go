package main

// Office: manage. One large herdr popup, keyboard driven, refreshed every
// second: the roster (god first) and the latest notes for the human, with
// the per-agent actions of the original app's Agents page (focus, message,
// inbox, restart and continue, fire) and the office-wide ones (hire,
// orchestrator, memory, connectors, stop all). Every string an agent could
// have written goes through hive.Clean before it reaches the terminal.

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"golang.org/x/sys/unix"
	"golang.org/x/term"

	"scranton-branch-herdr/internal/avatar"
	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/memory"
	"scranton-branch-herdr/internal/office"
)

func registerManageCmds() {
	register("manage", "Office: manage (the office TUI: agents, activity, conversations, tasks, hires, cost; --dashboard: a tab of its own; --plain: the line view)", cmdManage)
	office.HireReviewPopup = openHireReview
	register("view", "show a file in $PAGER or a folder listing (the dashboard's viewer pane)", cmdView)
}

// manageRow is one roster line.
type manageRow struct {
	Name, Role, Engine, State, Task, Sandbox, Pane string
	Display                                        string // the name the human gave it ("": Name)
	Unread, Queued                                 int
	Mail                                           hive.MailCount // Unread by state, and the notices apart
	God, Live                                      bool
	// HumanHalted: halted by the human (h, sb halt) until unhalted.
	// Cost is the COST cell; CostState is the breaker's "halted",
	// "limited" or "" (office.ManageCost). The two halts are separate.
	HumanHalted     bool
	Paused          bool // the human paused this agent (sb pause <name>)
	Cost, CostState string
	// Icon: the agent's avatar prefix ("<glyph> ", internal/avatar).
	Icon string
	// Asking: its permission requests waiting for the human (approvals).
	// Crashed: its CLI keeps exiting and its supervisor waits.
	Asking  int
	Crashed bool
	// Why: what it waits for, when it does not move (office.StateReason).
	Why string
}

// manageNote is one recent message for the human.
type manageNote struct {
	When, From, Subject string
	ID                  string // the message
}

func manageRows(c *herdr.Client, h *hive.Hive) []manageRow {
	return manageRowsCost(c, h, office.ManageCost(h, time.Now()))
}

// manageRowsCost is manageRows with the costs already read (the dashboard
// reads them once per tick).
func manageRowsCost(c *herdr.Client, h *hive.Hive, costs map[string]office.CostInfo) []manageRow {
	live, _ := office.LiveAgents(c, h)
	if live == nil {
		live = map[string]herdr.Agent{}
	}
	tasks := office.CurrentTasks(h)
	asks := office.AsksBy(office.WaitingAsks(h))
	god := h.Office().Orchestrator
	var rows []manageRow
	for _, n := range office.Order(h) {
		r, err := h.Role(n)
		if err != nil {
			continue
		}
		mail := h.CountMail(n, h.Pending(n))
		row := manageRow{Name: n, Display: r.Display, Role: r.Role, Engine: r.Kind, State: "offline", Task: tasks[n], Sandbox: r.Sandbox,
			Unread: mail.Open(), Mail: mail, Queued: h.ChatQueued(n), God: n == god,
			HumanHalted: office.HumanHalted(h, n), Paused: h.AgentPaused(n), Cost: costs[n].Cell, CostState: costs[n].State,
			Icon: avatar.For(n, r.Role, r.Kind, n == god, office.IconMode(h)).Prefix()}
		row.Asking = asks[n]
		_, row.Crashed = office.Crashed(h, n)
		if b := office.WorktreeBranch(h, n); b != "" {
			row.Task = strings.TrimSpace("[" + b + "] " + row.Task)
		}
		if s, err := office.LoadSpec(h, n); err == nil && s.Opts.Model != "" {
			row.Engine += "/" + s.Opts.Model
		}
		if a, ok := live[n]; ok {
			row.State, row.Pane, row.Live = a.Status, a.PaneID, true
			row.Why = office.StateReason(h, n, a.Status, time.Now())
		}
		rows = append(rows, row)
	}
	return rows
}

// manageNotes reads the newest messages addressed to the human from the
// tail of log.jsonl.
func manageNotes(h *hive.Hive, max int) []manageNote {
	b := logTail(h)
	var notes []manageNote
	for _, line := range bytes.Split(b, []byte{'\n'}) {
		var e struct {
			Kind, Ts, From, To, Subject string
		}
		if json.Unmarshal(line, &e) != nil || e.Kind != "msg" || e.To != "human" {
			continue
		}
		when := e.Ts
		if len(when) >= 16 {
			when = when[11:16]
		}
		notes = append(notes, manageNote{When: when, From: e.From, Subject: e.Subject})
	}
	if len(notes) > max {
		notes = notes[len(notes)-max:]
	}
	return notes
}

// manageHelp is the key help, full and short; it wraps to the width and
// falls back to the short form when the full one needs more than 3 lines.
var manageHelp = [2][]string{
	{"1-4/Tab view", "↑↓/jk select", "Enter focus pane", "m message", "t steer mid-turn", "h halt/unhalt", "i inbox", "r restart/resume", "f fire",
		"a hire", "o orchestrator", "O switch office", "s memory", "c connectors", "x stop all", "q/Esc close"},
	{"1-4/Tab", "↑↓ sel", "⏎ focus", "m msg", "t steer", "h halt", "i inbox", "r restart", "f fire", "a hire", "o god", "O office",
		"s mem", "c conn", "x stop", "q quit"},
}

// wrapItems joins items with " · " into lines at most w cells wide.
func wrapItems(items []string, w int) []string {
	var lines []string
	cur := ""
	for _, it := range items {
		switch {
		case cur == "":
			cur = it
		case strWidth(cur)+3+strWidth(it) <= w:
			cur += " · " + it
		default:
			lines = append(lines, cur)
			cur = it
		}
	}
	if cur != "" {
		lines = append(lines, cur)
	}
	return lines
}

func helpLines(w int) []string {
	l := wrapItems(manageHelp[0], w)
	if len(l) > 3 {
		l = wrapItems(manageHelp[1], w)
	}
	if len(l) > 3 {
		l = l[:3]
	}
	return l
}

// manageCols are the roster's column widths in cells (gutter included);
// 0 hides a column. They follow the width: narrow views drop the sandbox,
// then the engine, then the task.
type manageCols struct{ name, role, engine, state, unread, cost, sandbox, task int }

func clampInt(v, lo, hi int) int { return max(lo, min(v, hi)) }

func manageColumns(w int) manageCols {
	avail := w - 2 // the "▶ " marker
	c := manageCols{state: 9, unread: 7}
	if w >= 72 {
		c.engine = clampInt(avail*14/100, 9, 24)
	}
	if w >= 90 {
		c.cost = clampInt(avail*10/100, 8, 20)
	}
	if w >= 110 {
		c.sandbox = clampInt(avail*9/100, 8, 16)
	}
	c.name = clampInt(avail*16/100, 10, 24)
	c.role = clampInt(avail*18/100, 8, 30)
	c.task = avail - (c.name + c.role + c.engine + c.state + c.unread + c.cost + c.sandbox)
	if c.task < 6 {
		c.role += max(c.task, 0)
		c.task = 0
	}
	return c
}

// manageLayout is where the rows and the prompt land for a size.
type manageLayout struct {
	help                 []string
	hireLines            int // hire requests shown (0: none waiting)
	noteLines, rowsAvail int
	showNotes            bool
	detailLines          int // the selected agent's block (0: none)
	promptRow            int // 1-based: the status line, where prompts go
}

func layoutManage(nHires, nRows, nNotes, nDetail, width, height int) manageLayout {
	l := manageLayout{help: helpLines(width - 1), hireLines: min(nHires, 5), noteLines: max(min(nNotes, 5), 1), showNotes: true, detailLines: nDetail}
	// Title, tab bar, [hires title, hires, blank], header, rows, blank,
	// [detail, blank], [notes title, notes, blank], status, help. Notes
	// shrink first, then the detail, then the hire list, then the notes go.
	fixed := func() int {
		f := 5 + len(l.help)
		if l.hireLines > 0 {
			f += 2 + l.hireLines
		}
		if l.detailLines > 0 {
			f += 1 + l.detailLines
		}
		if l.showNotes {
			f += 2 + l.noteLines
		}
		return f
	}
	want := min(max(nRows, 1), 4)
	for height-fixed() < want && l.noteLines > 1 {
		l.noteLines--
	}
	for height-fixed() < want && l.detailLines > 1 {
		l.detailLines--
	}
	for height-fixed() < want && l.hireLines > 1 {
		l.hireLines--
	}
	if height-fixed() < min(want, 3) {
		l.showNotes = false
	}
	if height-fixed() < min(want, 3) {
		l.detailLines = 0
	}
	for height-fixed() < 1 && len(l.help) > 1 {
		l.help = l.help[:len(l.help)-1] // a tiny popup: less help
	}
	l.rowsAvail = max(height-fixed(), 1)
	l.promptRow = height - len(l.help)
	return l
}

// manageTop is the first row shown so that sel stays visible.
func manageTop(sel, nRows, avail int) int {
	if nRows <= avail {
		return 0
	}
	return clampInt(sel-avail/2, 0, nRows-avail)
}

const hireHelp = "y approve · n reject · e edit role/engine/folder · Y approve all"

func orDefaultStr(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

// renderManage draws the whole view: exactly height lines (no newline
// after the last) of at most width-1 cells, since a full last column
// wraps on some terminals. The selection runs over the waiting hire
// requests first, then the roster; both lists scroll to keep it visible.
// Pure: no I/O, so it is tested.
func renderManage(session string, hires []office.PendingHire, rows []manageRow, notes []manageNote, humanUnread, sel, width, height int, status string) string {
	return renderDash(dashView{Session: session, Hires: hires, Rows: rows, Notes: notes, HumanUnread: humanUnread, Sel: sel, Width: width, Height: height, Status: status})
}

// agentsDetail is the selected agent's block in the Agents view (none
// while a hire request is selected).
func agentsDetail(v dashView, w int) []string {
	if v.Sel < len(v.Hires) {
		// A hire request: its future face and what it asks for.
		p := v.Hires[v.Sel]
		av := avatar.For(p.Name, p.Role, p.Kind, false, v.Icons)
		engine := orDefaultStr(p.Kind, "claude")
		if p.Model != "" {
			engine += "/" + p.Model
		}
		text := []string{
			"\x1b[1m" + cutWidth("hire request: "+av.Prefix()+hive.Clean(p.Name, 32)+" · "+hive.Clean(orDefaultStr(p.Role, "agent"), 80), w) + "\x1b[0m",
			cutWidth("  engine "+hive.Clean(engine, 40)+" · from "+hive.Clean(p.From, 32), w),
			cutWidth("  folder "+hive.Clean(orDefaultStr(p.Cwd, "(office project)"), 200), w),
			cutWidth("  goal "+hive.Clean(orDefaultStr(p.Goal, "-"), 300), w),
		}
		return withPortrait(av, text, w)
	}
	i := v.Sel - len(v.Hires)
	if i < 0 || i >= len(v.Rows) {
		return nil
	}
	r := v.Rows[i]
	return withPortrait(avatar.For(r.Name, r.Role, r.Engine, r.God, v.Icons), agentDetail(r, v.Now[r.Name], v.Clock, w), w)
}

// withPortrait puts the avatar's portrait left of the
// text lines (cut to the room left); none in icon mode none or narrow views.
func withPortrait(av avatar.Avatar, text []string, w int) []string {
	face := av.Tinted()
	pw, _ := avatar.PortraitSize(av.Mode)
	if len(face) == 0 || w < pw+50 {
		return text
	}
	n := max(len(face), len(text))
	out := make([]string, n)
	room := w - pw - 1
	for i := 0; i < n; i++ {
		f := strings.Repeat(" ", pw)
		if i < len(face) {
			f = face[i]
		}
		t := ""
		if i < len(text) {
			t = text[i]
			if strWidth(csiRe.ReplaceAllString(t, "")) > room {
				t = cutWidth(csiRe.ReplaceAllString(t, ""), room)
			}
		}
		out[i] = f + " " + t
	}
	return out
}

// renderAgents is the Agents view: the hire requests, the roster (what
// each agent does now in TASK while it works), the selected agent's
// detail and the latest notes for the human.
func renderAgents(v dashView) string {
	session, hires, rows, notes, humanUnread, sel, width, height, status := v.Session, v.Hires, v.Rows, v.Notes, v.HumanUnread, v.Sel, v.Width, v.Height, v.Status
	width, height = max(width, 40), max(height, 10)
	w := width - 1
	detail := agentsDetail(v, w)
	l := layoutManage(len(hires), len(rows), len(notes), len(detail), width, height)
	rsel := sel - len(hires)
	top := manageTop(max(rsel, 0), len(rows), l.rowsAvail)
	end := min(top+l.rowsAvail, len(rows))

	var b strings.Builder
	n := 0
	line := func(s string) {
		if n > 0 {
			b.WriteString("\r\n")
		}
		b.WriteString(s + "\x1b[K")
		n++
	}
	count := fmt.Sprintf("%d agent(s)", len(rows))
	if top > 0 || end < len(rows) {
		count = fmt.Sprintf("agents %d–%d of %d", top+1, end, len(rows))
	}
	_, _ = session, humanUnread
	line(dashTitle(v, count))
	line(tabBar(v, w))
	c := manageColumns(w)
	if l.hireLines > 0 {
		head := fmt.Sprintf("Hire requests (%d)", len(hires))
		line("\x1b[1;33m" + cutWidth(head, w) + "\x1b[0m\x1b[2m" + cutWidth("  "+hireHelp, max(w-strWidth(head), 0)) + "\x1b[0m")
		htop := 0
		if sel < len(hires) {
			htop = manageTop(sel, len(hires), l.hireLines)
		}
		folderW := max(c.task+c.sandbox, 0)
		for i := htop; i < min(htop+l.hireLines, len(hires)); i++ {
			p := hires[i]
			engine := orDefaultStr(p.Kind, "claude")
			if p.Model != "" {
				engine += "/" + p.Model
			}
			cells := col(avatar.For(p.Name, p.Role, p.Kind, false, v.Icons).Prefix()+hive.Clean(p.Name, 32), c.name) + col(hive.Clean(orDefaultStr(p.Role, "agent"), 80), c.role) + col(hive.Clean(engine, 40), c.engine) +
				col("from "+hive.Clean(p.From, 32), c.state+c.unread) + pad(hive.Clean(orDefaultStr(p.Cwd, "(office project)"), 200), folderW)
			if i == sel {
				line("\x1b[7m▶ " + cells + "\x1b[0m")
			} else {
				line("  " + cells)
			}
		}
		line("")
	}
	hdr := "  " + col("AGENT", c.name) + col("ROLE", c.role) + col("ENGINE", c.engine) + col("STATE", c.state) + col("UNREAD", c.unread) + col("COST", c.cost) + col("SANDBOX", c.sandbox) + pad("TASK", c.task)
	line("\x1b[2m" + cutWidth(hdr, w) + "\x1b[0m")
	if len(rows) == 0 {
		line(cutWidth("  (no agents yet: o starts the orchestrator, a hires an agent)", w))
	}
	for i := top; i < end; i++ {
		r := rows[i]
		name := r.Icon + hive.Clean(r.Name, 32)
		if r.God {
			name += " ★"
		}
		unread := fmt.Sprint(r.Unread)
		if r.Queued > 0 {
			unread += fmt.Sprintf("+%dq", r.Queued)
		}
		state := rowState(r)
		color := ""
		switch state {
		case "HALTED", "breaker":
			color = "\x1b[1;31m"
		case "limited":
			color = "\x1b[35m"
		case "offline":
			color = "\x1b[2m"
		case "working", "starting":
			color = "\x1b[33m"
		case "blocked":
			color = "\x1b[31m"
		case "idle", "done":
			color = "\x1b[32m"
		}
		cells := col(name, c.name) + col(hive.Clean(r.Role, 80), c.role) + col(hive.Clean(r.Engine, 40), c.engine) + color + col(state, c.state) + "\x1b[0m"
		if i == rsel {
			cells = strings.ReplaceAll(cells, "\x1b[0m", "\x1b[0m\x1b[7m")
		}
		task := hive.Clean(r.Task, 200)
		if d := v.Now[r.Name].doing(v.Clock); d != "" && r.Live {
			task = "▸ " + hive.Clean(d, 200)
		}
		rest := col(unread, c.unread) + col(hive.Clean(r.Cost, 40), c.cost) + col(hive.Clean(r.Sandbox, 16), c.sandbox) + pad(task, c.task)
		if i == rsel {
			line("\x1b[7m▶ " + cells + rest + "\x1b[0m")
		} else {
			line("  " + cells + rest)
		}
	}
	line("")
	if l.detailLines > 0 {
		for _, d := range detail[:l.detailLines] {
			line(d)
		}
		line("")
	}
	if l.showNotes {
		line("\x1b[1mLatest for you\x1b[0m")
		if len(notes) == 0 {
			line(cutWidth("  (nothing yet; the agents answer your chat in their own pane)", w))
		}
		for i, shown := len(notes)-1, 0; i >= 0 && shown < l.noteLines; i, shown = i-1, shown+1 {
			nt := notes[i]
			line("  \x1b[2m" + pad(hive.Clean(nt.When, 5), 6) + "\x1b[0m" + pad(hive.Clean(nt.From, 32)+":", 13) + pad(hive.Clean(nt.Subject, 300), w-21))
		}
		line("")
	}
	for n < l.promptRow-1 {
		line("")
	}
	line(cutWidth(hive.Clean(status, 300), w))
	for _, h := range l.help {
		line("\x1b[2m" + h + "\x1b[0m")
	}
	return b.String()
}

// readKey reads one raw chunk from fd 0 with a timeout (poll), so the
// view can refresh between keys and hand stdin to a sub-dialog cleanly.
// nextKey splits a chunk into keys.
func readKey(timeout time.Duration) string {
	fds := []unix.PollFd{{Fd: 0, Events: unix.POLLIN}}
	n, err := unix.Poll(fds, int(timeout/time.Millisecond))
	if err != nil || n == 0 {
		return ""
	}
	var buf [4096]byte
	k, _ := os.Stdin.Read(buf[:])
	return string(buf[:k])
}

// readLineRaw edits one line on the status row (1-based) in raw mode.
// Enter returns it; Esc or Ctrl-C cancels.
func readLineRaw(prompt string, row, width int) (string, bool) {
	var r []rune
	draw := func() {
		p := cutWidth(prompt, max(width/2, width-24))
		text := string(r)
		// Long input: show its tail.
		room := max(width-2-strWidth(p), 4)
		for strWidth(text) > room {
			_, sz := utf8.DecodeRuneInString(text)
			text = text[sz:]
		}
		fmt.Printf("\x1b[%d;1H\x1b[K\x1b[1m%s\x1b[0m %s\x1b[?25h", row, p, text)
	}
	draw()
	defer fmt.Print("\x1b[?25l")
	for {
		k := nextKey(time.Hour)
		if t, ok := pasteText(k); ok {
			k = strings.NewReplacer("\r", " ", "\n", " ").Replace(t)
		}
		switch {
		case k == "":
			continue
		case k == "\x1b" || k == "\x03":
			return "", false
		case strings.HasPrefix(k, "\x1b"):
			continue // arrows and other sequences
		}
		for _, c := range k {
			switch {
			case c == '\r' || c == '\n':
				keyQueue = nil
				s := strings.TrimSpace(string(r))
				return s, s != ""
			case c == 0x7f || c == 0x08:
				if len(r) > 0 {
					r = r[:len(r)-1]
				}
			case c == 0x15:
				r = nil
			case c >= 0x20:
				r = append(r, c)
			}
		}
		draw()
	}
}

func cmdManage(args []string) error {
	// The dashboard (Office: dashboard) is this view in a tab of its own:
	// it stays open when it focuses an agent.
	dash := os.Getenv("SB_DASHBOARD") != ""
	// The hire-review popup (opened by the router when an agent files a
	// hire request): the same view, closing once the queue is empty.
	hiresMode := os.Getenv("SB_HIRES") != ""
	started := time.Now()
	var inflight atomic.Int32
	// --plain (or SB_PLAIN): the line view below, kept for one release.
	plainView := os.Getenv("SB_PLAIN") != ""
	for _, a := range args {
		if a == "--dashboard" {
			dash = true
		}
		if a == "--hires" {
			hiresMode = true
		}
		if a == "--plain" {
			plainView = true
		}
	}
	c, h, err := openHive()
	tui := !plainView && term.IsTerminal(0) && term.IsTerminal(1)
	if tui && errors.Is(err, hive.ErrNoOffice) {
		return runOfficeTUI(c, nil, envCtx(), tuiOpts{dash: dash}) // it says how to open or create one
	}
	if errors.Is(err, hive.ErrNoOffice) && term.IsTerminal(0) {
		// No office for this workspace: pick one first.
		if !officePicker(c, bufio.NewReader(os.Stdin), os.Getenv("SB_WORKSPACE"), os.Getenv("SB_CWD"), "") {
			return nil
		}
		c, h, err = openHive()
	}
	if err != nil {
		return err
	}
	if tui {
		// The Office TUI (otui_*.go).
		return runOfficeTUI(c, h, envCtx(), tuiOpts{dash: dash, hires: hiresMode, mode: os.Getenv("SB_VIEW"), target: os.Getenv("SB_TARGET")}) // SB_VIEW: the schedules action, a deliverable link (SB_TARGET)
	}
	if !term.IsTerminal(0) {
		// No terminal (a pipe, a test): print one frame and exit.
		frame := renderManage(h.Name(), office.PendingHires(h), manageRows(c, h), manageNotes(h, 5), len(h.Pending("human")), 0, 120, 20, "")
		fmt.Print(strings.ReplaceAll(plain(frame), "\r\n", "\n"))
		fmt.Println()
		return nil
	}
	p := pluginCtx{FocusedPaneCwd: os.Getenv("SB_CWD"), WorkspaceID: os.Getenv("SB_WORKSPACE")}
	if p.FocusedPaneCwd == "" {
		p = readPluginCtx()
	}
	old, err := term.MakeRaw(0)
	if err != nil {
		return err
	}
	raw := true
	// The view lives on the alternate screen for its whole life; a dialog
	// only switches the terminal back to cooked mode on a cleared screen.
	cooked := func() {
		if raw {
			_ = term.Restore(0, old)
			raw = false
		}
		fmt.Print("\x1b[?25h\x1b[H\x1b[2J")
	}
	rawAgain := func() {
		if !raw {
			old, _ = term.MakeRaw(0)
			raw = true
		}
		fmt.Print("\x1b[?25l\x1b[H\x1b[2J")
	}
	fmt.Print("\x1b[?1049h")
	rawAgain()
	defer func() {
		cooked()
		fmt.Print("\x1b[?1049l")
	}()

	var mu sync.Mutex
	status := "ready"
	setStatus := func(s string) { mu.Lock(); status = s; mu.Unlock() }
	getStatus := func() string { mu.Lock(); defer mu.Unlock(); return status }
	session := h.Name()
	sel := 0
	var rows []manageRow
	var hires []office.PendingHire
	var notes []manageNote
	humanUnread := 0
	var loaded time.Time
	// sub runs an interactive dialog in cooked mode on a clean screen.
	sub := func(fn func(in *bufio.Reader)) {
		keyQueue = nil
		cooked()
		fn(bufio.NewReader(os.Stdin))
		rawAgain()
		loaded = time.Time{}
	}
	selected := func() *manageRow {
		if i := sel - len(hires); i >= 0 && i < len(rows) {
			r := rows[i]
			return &r
		}
		return nil
	}
	selectedHire := func() *office.PendingHire {
		if sel >= 0 && sel < len(hires) {
			p := hires[sel]
			return &p
		}
		return nil
	}
	promptRow, width := 0, 0
	ask := func(q string) (string, bool) { return readLineRaw(q, promptRow, width) }
	confirm := func(q string) bool {
		l, ok := ask(q + " Type y and Enter:")
		return ok && strings.EqualFold(l, "y")
	}
	// After a decision, route at once: the requester's answer wakes it.
	approveNow := func(name string) {
		setStatus("approving " + name + "…")
		res, err := office.ApproveHire(c, h, name, sbBin())
		if err != nil {
			setStatus("approve " + name + ": " + err.Error() + " (still waiting: e edits it, n rejects it)")
			return
		}
		_, _ = office.RouteAndWake(c, h)
		setStatus(fmt.Sprintf("%s hired: pane %s, %s, sandbox %s", name, res.Pane, displayState(res.Status), res.Sandbox))
	}
	approve := func(names ...string) {
		inflight.Add(1)
		go func() {
			defer inflight.Add(-1)
			for _, n := range names {
				approveNow(n)
			}
		}()
	}
	// The dashboard's other views and their data (dash_data.go): each is
	// reloaded on its own clock, only what the current view needs.
	v := dashView{Dashboard: dash}
	var mc mailCache
	var loadedConv, loadedTasks, loadedScreen time.Time
	screens := map[string]string{}
	doingSent := map[string]string{}
	for {
		// Reload once a second or after an action; keys that only move the
		// selection (autorepeat) redraw from what is loaded.
		if time.Since(loaded) >= time.Second {
			hires, rows = office.PendingHires(h), manageRows(c, h)
			msgs := readLogMsgs(h)
			notes, humanUnread = notesFrom(msgs, 5), len(h.Pending("human"))
			v.Now, v.Feed = loadNow(h, h.Members(), msgs, 300)
			pushDoing(c, rows, v.Now, doingSent)
			v.Icons = office.IconMode(h)
			v.Alert = office.WaitLine(office.WaitingAll(c), time.Now())
			if memory.FailingLine(h.Root) != "" {
				v.Alert = strings.TrimPrefix(v.Alert+", memory index failing", ", ")
			}
			loaded = time.Now()
		}
		if hiresMode && len(hires) == 0 && inflight.Load() == 0 {
			return nil // every request decided: the popup closes
		}
		if time.Since(loadedConv) >= 3*time.Second {
			v.Threads, loadedConv = mc.threads(h), time.Now()
		}
		if v.Tab == tabTasks && time.Since(loadedTasks) >= 5*time.Second {
			v.Tasks, v.Delivs, loadedTasks = loadTasks(h), loadDeliverables(h, 300), time.Now()
		}
		if sel >= len(hires)+len(rows) {
			sel = len(hires) + len(rows) - 1
		}
		if sel < 0 {
			sel = 0
		}
		// Engines without hooks report nothing: show the tail of the
		// selected agent's screen instead (one pane read every 2s).
		if r := selected(); v.Tab == tabAgents && r != nil && r.Live && time.Since(loadedScreen) >= 2*time.Second {
			if n := v.Now[r.Name]; n.LastReply == "" && n.Tool == "" {
				screens[r.Name] = paneTail(c, r.Pane)
			}
			loadedScreen = time.Now()
		}
		for name, s := range screens {
			if n, ok := v.Now[name]; ok {
				n.Screen = s
				v.Now[name] = n
			}
		}
		v.FeedSel = clampInt(v.FeedSel, 0, max(len(v.Feed)-1, 0))
		v.ThreadSel = clampInt(v.ThreadSel, 0, max(len(v.Threads)-1, 0))
		v.TaskSel = clampInt(v.TaskSel, 0, max(len(v.Tasks)+len(v.Delivs)-1, 0))
		w, ht, err := term.GetSize(0)
		if err != nil {
			w, ht = 100, 30
		}
		v.Session, v.Hires, v.Rows, v.Notes, v.HumanUnread, v.Sel, v.Width, v.Height, v.Status, v.Clock =
			session, hires, rows, notes, humanUnread, sel, w, ht, getStatus(), time.Now()
		nDetail := 0
		if v.Tab == tabAgents {
			nDetail = len(agentsDetail(v, max(w, 40)-1))
		}
		// Prompts go to the status line: height - help lines.
		width, promptRow = max(w, 40)-1, layoutManage(len(hires), len(rows), len(notes), nDetail, max(w, 40), max(ht, 10)).promptRow
		if v.Tab != tabAgents || v.Reader != nil {
			promptRow = max(ht, 10) - 3
		}
		fmt.Print("\x1b[H" + renderDash(v) + "\x1b[J")
		k := nextKey(time.Second)
		if k == "" {
			continue
		}
		if hiresMode && time.Since(started) < 1500*time.Millisecond {
			continue // the popup opened on its own: keys typed for the pane behind it are not decisions
		}
		if v.Reader != nil {
			if readerKey(&v, k, ht) {
				continue
			}
			if k == "r" && v.Reader.Thread != nil {
				replyInThread(c, h, *v.Reader.Thread, ask, setStatus)
				loadedConv = time.Time{}
			}
			continue
		}
		switch k {
		case "1", "2", "3", "4":
			v.Tab = int(k[0] - '1')
			continue
		case "\t":
			v.Tab = (v.Tab + 1) % nTabs
			continue
		case "\x1b[Z":
			v.Tab = (v.Tab + nTabs - 1) % nTabs
			continue
		}
		if v.Tab != tabAgents {
			if k == "q" || k == "\x1b" || k == "\x03" {
				return nil
			}
			if dashKey(&v, k, dashEnv{c: c, h: h, ask: ask, setStatus: setStatus, dash: dash, focus: func(name string) bool {
				for _, r := range rows {
					if r.Name == name {
						return focusRow(c, r, setStatus)
					}
				}
				setStatus(name + " is not on the roster")
				return false
			}}) {
				return nil
			}
			loadedConv = time.Time{}
			continue
		}
		if k != "k" && k != "j" && k != "\x1b[A" && k != "\x1b[B" && k != "\x1bOA" && k != "\x1bOB" {
			loaded = time.Time{} // an action: reload after it
		}
		if ph := selectedHire(); ph != nil {
			name := ph.Name
			handled := true
			switch k {
			case "y":
				approve(name)
			case "Y":
				if confirm(fmt.Sprintf("Approve all %d hire request(s)?", len(hires))) {
					var names []string
					for _, p := range hires {
						names = append(names, p.Name)
					}
					approve(names...)
				}
			case "n":
				reason, ok := ask("Reject " + hive.Clean(name, 32) + ": reason for the requester (optional), Enter rejects, Esc cancels:")
				if !ok && reason == "" {
					// Esc cancels; an empty Enter rejects with no reason.
					if !confirm("Reject " + hive.Clean(name, 32) + " with no reason?") {
						continue
					}
				}
				if err := office.RejectHire(h, name, reason); err != nil {
					setStatus("reject: " + err.Error())
				} else {
					_, _ = office.RouteAndWake(c, h)
					setStatus(name + " rejected; " + hive.Clean(ph.From, 32) + " was told")
				}
			case "e":
				role, _ := ask("Role [" + hive.Clean(orDefaultStr(ph.Role, "agent"), 60) + "] (Enter keeps):")
				kind, _ := ask("Engine [" + hive.Clean(orDefaultStr(ph.Kind, "claude"), 32) + "] (Enter keeps):")
				cwd, _ := ask("Folder [" + hive.Clean(orDefaultStr(ph.Cwd, "office project"), 120) + "] (Enter keeps):")
				if cwd != "" {
					cwd = expandPath(cwd, p.cwd())
				}
				p2, err := office.EditHire(h, name, role, kind, cwd)
				if err == nil && office.IsGitRepo(orDefaultStr(p2.Cwd, h.Office().Project)) {
					if wt, _ := ask("Own git worktree [" + map[bool]string{true: "y", false: "n"}[p2.Worktree] + "] y/n (Enter keeps):"); wt != "" {
						_, err = office.SetHireWorktree(h, name, strings.EqualFold(wt, "y"))
					}
				}
				if err != nil {
					setStatus("edit: " + err.Error())
				} else {
					setStatus(name + " updated: y approves it")
				}
			default:
				handled = false
			}
			if handled {
				continue
			}
		}
		r := selected()
		need := func() bool {
			if r == nil {
				setStatus("no agent selected")
				return false
			}
			return true
		}
		switch k {
		case "q", "\x1b", "\x03":
			return nil
		case "\x1b[A", "\x1bOA", "k":
			if sel > 0 {
				sel--
			}
		case "\x1b[B", "\x1bOB", "j":
			if sel < len(hires)+len(rows)-1 {
				sel++
			}
		case "\r", "\n":
			if !need() {
				continue
			}
			if focusRow(c, *r, setStatus) && !dash {
				return nil
			}
		case "m":
			if !need() {
				continue
			}
			text, ok := ask("Message to " + hive.Clean(r.Name, 32) + " (Enter sends, Esc cancels):")
			if !ok {
				continue
			}
			name := r.Name
			setStatus("sending to " + name + "…")
			go func() {
				res, err := office.Chat(c, h, name, text, func(n string) { setStatus(n + " is offline: starting it (resumed)…") })
				switch {
				case err != nil:
					setStatus("message: " + err.Error())
				case res.Truncated:
					setStatus("sent to " + name + ", cut to 4000 characters")
				case res.Delivered:
					setStatus("typed into " + name + "'s session; it answers there (Enter focuses it)")
				default:
					setStatus(name + " is busy: your message is typed in when it is idle")
				}
			}()
		case "h":
			if !need() {
				continue
			}
			setStatus(toggleHalt(c, h, *r))
		case "t":
			if !need() {
				continue
			}
			text, ok := ask("Note for " + hive.Clean(r.Name, 32) + ", mid-turn (Enter sends, Esc cancels):")
			if !ok {
				continue
			}
			name := r.Name
			setStatus("steering " + name + "…")
			go func() {
				msg, err := office.Steer(c, h, name, text)
				if err != nil {
					msg = "steer: " + err.Error()
				}
				setStatus(msg)
			}()
		case "i":
			if !need() {
				continue
			}
			name := r.Name
			sub(func(in *bufio.Reader) { _ = inboxPopup(h, name, in) })
		case "r":
			if !need() {
				continue
			}
			name := r.Name
			if !r.Live {
				setStatus("restarting " + name + " (resumed)…")
				go func() {
					res, err := office.Restart(c, h, name, 60*time.Second)
					if err != nil {
						setStatus("restart: " + err.Error())
						return
					}
					msg := name + " is back in pane " + res.Pane + ", session resumed"
					if res.Note != "" {
						msg += " (" + res.Note + ")"
					}
					setStatus(msg)
				}()
				continue
			}
			if _, err := office.LoadSpec(h, name); err != nil {
				setStatus(name + " is not supervised: type /exit in its pane, then r here")
				continue
			}
			if r.State != "idle" && r.State != "done" {
				setStatus(name + " is " + r.State + ": restart it when it is idle")
				continue
			}
			if !confirm("Restart " + hive.Clean(name, 32) + " and continue its session?") {
				continue
			}
			// Its supervisor ends the CLI (any engine) and starts it again, resumed.
			if err := office.Recycle(h, name); err != nil {
				setStatus("restart: " + err.Error())
			} else {
				setStatus(name + " is restarting, resuming its session")
			}
		case "f":
			if !need() {
				continue
			}
			if !confirm("Fire " + hive.Clean(r.Name, 32) + "? Closes its pane and archives its folder.") {
				continue
			}
			if dst, err := office.Fire(c, h, r.Name); err != nil {
				setStatus("fire: " + err.Error())
			} else {
				setStatus(r.Name + " fired, archived in " + dst)
				if office.Worktree(h, r.Name) != "" && confirm("Remove worktree "+office.WorktreeBranch(h, r.Name)+"? Its branch stays.") {
					if err := office.RemoveWorktree(h, r.Name, false); err != nil {
						setStatus("worktree kept: " + err.Error())
					} else {
						setStatus(r.Name + " fired; worktree removed (branch kept)")
					}
				}
			}
		case "x":
			if !confirm("Stop every hive agent? Panes close; folders, mail and memory stay.") {
				continue
			}
			if stopped, err := office.StopAll(c, h); err != nil {
				setStatus("stop all: " + err.Error())
			} else {
				setStatus(fmt.Sprintf("stopped %d agent(s): %s", len(stopped), strings.Join(stopped, ", ")))
			}
		case "a":
			sub(func(*bufio.Reader) { _ = interactiveHire() })
		case "o":
			setStatus("starting the orchestrator…")
			go func() {
				if err := runAction(c, h, "orchestrator", p); err != nil {
					setStatus("orchestrator: " + err.Error())
				} else {
					setStatus("orchestrator is up")
				}
			}()
		case "O":
			ws := p.WorkspaceID
			sub(func(in *bufio.Reader) { officePicker(c, in, ws, p.cwd(), "") })
			if c2, h2, err := openHive(); err == nil {
				c, h, session = c2, h2, h2.Name()
				sel = 0
				setStatus("office " + session)
			}
		case "s":
			sub(func(*bufio.Reader) { _ = cmdMemory(nil) })
		case "c":
			sub(func(in *bufio.Reader) { _ = connectorsPopup(h, in) })
		}
	}
}

// col is a fixed-width column: cut to w-1 cells and one space of gutter.
func col(s string, w int) string {
	if w <= 0 {
		return "" // a hidden column
	}
	return pad(s, w-1) + " "
}

// rowState is the STATE cell: offline wins (nothing runs); then the
// human's halt (HALTED, until h again), unless the agent is working (it
// got a message from you); then the cost breaker's halt and a usage
// limit; else herdr's state.
func rowState(r manageRow) string {
	st := displayState(hive.Clean(r.State, 12))
	switch {
	case r.Crashed:
		return "crashed"
	case st == "offline":
		return st
	case r.Asking > 0:
		return "approval"
	case r.HumanHalted && st != "working" && st != "starting":
		return "HALTED"
	case r.Paused:
		return "paused"
	case r.CostState == "halted":
		return "breaker"
	case r.CostState == "limited":
		return "limited"
	}
	return st
}

// toggleHalt is h in Office: manage (and the halt action): halt the
// agent, or lift the human's halt. The cost breaker's halt is untouched.
func toggleHalt(c *herdr.Client, h *hive.Hive, r manageRow) string {
	if r.HumanHalted {
		msg, err := office.Unhalt(h, r.Name)
		if err != nil {
			return "unhalt: " + err.Error()
		}
		if c != nil {
			go func() { _, _ = office.RouteAndWake(c, h) }() // its waiting mail
		}
		return msg
	}
	msg, err := office.Halt(h, r.Name)
	if err != nil {
		return "halt: " + err.Error()
	}
	return msg + " (h again unhalts)"
}
