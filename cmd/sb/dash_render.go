package main

// The Office dashboard's views: Agents (the roster, what each agent is
// doing now, the selected agent's detail), Activity (every agent's events
// and mail, newest first), Conversations (hive mail threads) and Tasks &
// Deliverables, plus a full-screen reader for one thread, card or file.
// Pure functions of a dashView: exactly height lines of at most width-1
// cells (tested at 80x24 and 200x50). Agent-written text goes through
// hive.Clean.

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"scranton-branch-herdr/internal/avatar"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

const (
	tabAgents = iota
	tabActivity
	tabConvs
	tabTasks
	nTabs
)

var tabNames = [nTabs][2]string{{"Agents", "Agents"}, {"Activity", "Activity"}, {"Conversations", "Convs"}, {"Tasks & Deliverables", "Tasks"}}

// reader is a full-screen text view (a thread, a card).
type reader struct {
	Title string
	Lines []string
	Top   int
	// Thread: the conversation shown (r replies in it).
	Thread *thread
}

// dashView is everything one frame shows.
type dashView struct {
	Session     string
	Hires       []office.PendingHire
	Rows        []manageRow
	Notes       []manageNote
	HumanUnread int
	Sel         int // Agents: over the hire requests, then the roster
	Width       int
	Height      int
	Status      string

	Tab       int
	Clock     time.Time
	Now       map[string]agentNow
	Feed      []feedItem
	FeedSel   int
	Threads   []thread
	ThreadSel int
	Tasks     []taskCard
	Delivs    []deliverable
	TaskSel   int // over the cards, then the deliverables
	Reader    *reader
	Dashboard bool        // a tab of its own: Enter focuses and stays open
	Icons     avatar.Mode // the avatar icon set
	Alert     string      // what waits for the human anywhere, a failing index
}

// tabHelp: each view's keys, full and short.
var tabHelp = [nTabs][2][]string{
	{manageHelp[0], manageHelp[1]},
	{{"1-4/Tab view", "↑↓/jk select", "Enter focus that agent", "m message it", "q/Esc close"},
		{"1-4/Tab", "↑↓ sel", "⏎ focus", "m msg", "q quit"}},
	{{"1-4/Tab view", "↑↓/jk select", "Enter read the thread", "r reply as you", "q/Esc close"},
		{"1-4/Tab", "↑↓ sel", "⏎ read", "r reply", "q quit"}},
	{{"1-4/Tab view", "↑↓/jk select", "Enter open card or file (a pane)", "o open with the system app", "q/Esc close"},
		{"1-4/Tab", "↑↓ sel", "⏎ open", "o system app", "q quit"}},
}

var readerHelp = [2][]string{{"↑↓/jk scroll", "PgUp/PgDn page", "r reply as you", "Esc/q back"}, {"↑↓ scroll", "r reply", "Esc back"}}

func wrapHelp(h [2][]string, w int) []string {
	l := wrapItems(h[0], w)
	if len(l) > 2 {
		l = wrapItems(h[1], w)
	}
	if len(l) > 3 {
		l = l[:3]
	}
	return l
}

// tabBar is the second line: the four views, the current one marked.
func tabBar(v dashView, w int) string {
	open := 0
	for _, t := range v.Threads {
		if t.Status == "open" {
			open++
		}
	}
	build := func(short bool) string {
		var parts []string
		for i := 0; i < nTabs; i++ {
			name := tabNames[i][0]
			if short {
				name = tabNames[i][1]
			}
			if i == tabConvs && open > 0 {
				name += fmt.Sprintf(" (%d open)", open)
			}
			s := fmt.Sprintf("%d %s", i+1, name)
			if i == v.Tab {
				s = "\x1b[7m " + s + " \x1b[0m"
			} else {
				s = "\x1b[2m " + s + " \x1b[0m"
			}
			parts = append(parts, s)
		}
		return strings.Join(parts, "│")
	}
	s := build(false)
	if strWidth(csiRe.ReplaceAllString(s, "")) > w {
		s = build(true)
	}
	if strWidth(csiRe.ReplaceAllString(s, "")) > w {
		return cutWidth(fmt.Sprintf("view %d/4: %s (1-4/Tab)", v.Tab+1, tabNames[v.Tab][1]), w)
	}
	return s
}

// renderDash draws the current view.
func renderDash(v dashView) string {
	v.Width, v.Height = max(v.Width, 40), max(v.Height, 10)
	if v.Clock.IsZero() {
		v.Clock = time.Now()
	}
	if v.Reader != nil {
		return renderReader(v)
	}
	switch v.Tab {
	case tabActivity:
		return renderActivity(v)
	case tabConvs:
		return renderConvs(v)
	case tabTasks:
		return renderTasks(v)
	}
	return renderAgents(v)
}

// frame collects exactly height lines.
type frame struct {
	b strings.Builder
	n int
	w int
}

func (f *frame) line(s string) {
	if f.n > 0 {
		f.b.WriteString("\r\n")
	}
	f.b.WriteString(s + "\x1b[K")
	f.n++
}

// title is line 1: the office, the counts.
func dashTitle(v dashView, extra string) string {
	mode := ""
	if v.Dashboard {
		mode = " · live"
	}
	if v.Alert != "" {
		extra = v.Alert + " · " + extra
	}
	return "\x1b[1m" + cutWidth(fmt.Sprintf("Scranton Branch · Office %s%s · %s · your inbox %d", hive.Clean(v.Session, 24), mode, extra, v.HumanUnread), v.Width-1) + "\x1b[0m"
}

// listPage renders a selectable list (cells already cut to w-2) between a
// header and a detail block, then the status and the help: the generic
// body of the Activity, Conversations and Tasks views.
func listPage(v dashView, count, header string, items []string, sel int, detail []string, help [2][]string) string {
	w := v.Width - 1
	hl := wrapHelp(help, w)
	var f frame
	f.line(dashTitle(v, count))
	f.line(tabBar(v, w))
	if header != "" {
		f.line("\x1b[2m" + cutWidth("  "+header, w) + "\x1b[0m")
	}
	// Room: everything but the title, tab bar, header, detail, blank,
	// status and help goes to the list (at least 3 rows; detail shrinks).
	fixed := func() int {
		n := f.n + 2 + len(hl)
		if len(detail) > 0 {
			n += len(detail) + 1
		}
		return n
	}
	for v.Height-fixed() < 3 && len(detail) > 0 {
		detail = detail[:len(detail)-1]
	}
	avail := max(v.Height-fixed(), 1)
	top := manageTop(sel, len(items), avail)
	shown := 0
	for i := top; i < min(top+avail, len(items)); i++ {
		if i == sel {
			f.line("\x1b[7m▶ " + pad(items[i], w-2) + "\x1b[0m")
		} else {
			f.line("  " + items[i])
		}
		shown++
	}
	for ; shown < avail; shown++ {
		f.line("")
	}
	if len(detail) > 0 {
		f.line("")
		for _, d := range detail {
			f.line(d)
		}
	}
	f.line("")
	for f.n < v.Height-len(hl)-1 {
		f.line("")
	}
	f.line(cutWidth(hive.Clean(v.Status, 300), w))
	for _, h := range hl {
		f.line("\x1b[2m" + cutWidth(h, w) + "\x1b[0m")
	}
	return f.b.String()
}

// rangeCount: "12 events" or "events 3–20 of 40".
func rangeCount(n int, what string) string {
	return fmt.Sprintf("%d %s", n, what)
}

func kindMark(k string) string {
	switch k {
	case "prompt":
		return "▶ turn"
	case "tool":
		return "› tool"
	case "denied":
		return "✗ refused"
	case "stop":
		return "■ done"
	case "msg":
		return "✉ mail"
	case "start":
		return "○ start"
	case "runner":
		return "⚙ runner"
	}
	return k
}

func renderActivity(v dashView) string {
	w := v.Width - 1
	nameW := clampInt(w*14/100, 8, 20)
	var items []string
	for _, it := range v.Feed {
		when := it.At.Local().Format("15:04:05")
		if v.Clock.Sub(it.At) > 20*time.Hour {
			when = it.At.Local().Format("01-02 15:04")
		}
		items = append(items, cutWidth(pad(when, 12)+pad(hive.Clean(it.Agent, 32), nameW)+pad(kindMark(it.Kind), 10)+hive.Clean(it.Detail, 400), w-2))
	}
	if len(items) == 0 {
		items = []string{"(no activity yet: agents report here as they work)"}
	}
	var detail []string
	if v.FeedSel < len(v.Feed) {
		it := v.Feed[v.FeedSel]
		detail = wrapText(hive.Clean(it.Agent, 32)+" · "+kindMark(it.Kind)+" · "+ago(it.At, v.Clock)+": "+hive.Clean(it.Detail, 600), w, 2)
	}
	return listPage(v, rangeCount(len(v.Feed), "events"), pad("WHEN", 12)+pad("AGENT", nameW)+pad("WHAT", 10)+"DETAIL", items, v.FeedSel, detail, tabHelp[tabActivity])
}

func statusColor(s string) string {
	switch s {
	case "open":
		return "\x1b[33m"
	case "answered":
		return "\x1b[32m"
	}
	return "\x1b[2m"
}

func renderConvs(v dashView) string {
	w := v.Width - 1
	whoW := clampInt(w*24/100, 12, 34)
	var items []string
	for _, t := range v.Threads {
		mark := " "
		if t.WithUser {
			mark = "★"
		}
		cells := pad(t.Status, 9) + pad(ago(t.Last, v.Clock), 12) + mark + " " + pad(hive.Clean(t.who(), 80), whoW) + pad(fmt.Sprintf("%d", len(t.Msgs)), 4) + hive.Clean(t.Subject, 300)
		items = append(items, cutWidth(cells, w-2))
	}
	if len(items) == 0 {
		items = []string{"(no conversations yet)"}
	}
	var detail []string
	if v.ThreadSel < len(v.Threads) {
		t := v.Threads[v.ThreadSel]
		last := t.Msgs[len(t.Msgs)-1]
		detail = wrapText("last: "+hive.Clean(last.From, 32)+" → "+hive.Clean(last.To, 32)+" "+hive.Clean(last.Act, 12)+": "+hive.Clean(orDefaultStr(last.Body, last.Subject), 600), w, 2)
	}
	return listPage(v, rangeCount(len(v.Threads), "threads (★ with you)"), pad("STATUS", 9)+pad("LAST", 12)+"  "+pad("WHO", whoW)+pad("N", 4)+"SUBJECT", items, v.ThreadSel, detail, tabHelp[tabConvs])
}

func renderTasks(v dashView) string {
	w := v.Width - 1
	ownW := clampInt(w*14/100, 8, 20)
	var items []string
	for _, c := range v.Tasks {
		items = append(items, cutWidth(pad(hive.Clean(c.Status, 12), 11)+pad(hive.Clean(orDefaultStr(c.Assignee, "-"), 32), ownW)+pad(hive.Clean(c.Priority, 8), 5)+hive.Clean(c.Title, 300), w-2))
	}
	if len(v.Tasks) == 0 {
		items = append(items, "(no task cards in tasks.json)")
	}
	head := len(items)
	items = append(items, "── Deliverables (research/, newest first) ──")
	for _, d := range v.Delivs {
		items = append(items, cutWidth(pad(ago(d.ModTime, v.Clock), 11)+pad(humanSize(d.Size), 8)+hive.Clean(d.Rel, 400), w-2))
	}
	if len(v.Delivs) == 0 {
		items = append(items, "(nothing in research/ yet)")
	}
	// The selection runs over the cards, then the files (the heading and
	// the placeholders are skipped).
	sel := v.TaskSel
	if sel >= len(v.Tasks) {
		sel = head + 1 + (sel - len(v.Tasks))
	}
	var detail []string
	switch {
	case v.TaskSel < len(v.Tasks):
		c := v.Tasks[v.TaskSel]
		s := hive.Clean(c.Title, 300)
		if c.Deliverable != "" {
			s += " · deliverable: " + hive.Clean(c.Deliverable, 200)
		}
		if c.ID != "" {
			s = hive.Clean(c.ID, 40) + ": " + s
		}
		detail = wrapText(s, w, 2)
	case v.TaskSel-len(v.Tasks) < len(v.Delivs):
		d := v.Delivs[v.TaskSel-len(v.Tasks)]
		detail = wrapText(hive.Clean(d.Path, 600), w, 2)
	}
	count := fmt.Sprintf("%d card(s) · %d file(s)", len(v.Tasks), len(v.Delivs))
	return listPage(v, count, pad("STATUS", 11)+pad("OWNER", ownW)+pad("PRI", 5)+"TITLE", items, sel, detail, tabHelp[tabTasks])
}

func renderReader(v dashView) string {
	w := v.Width - 1
	r := v.Reader
	hl := wrapHelp(readerHelp, w)
	var f frame
	f.line("\x1b[1m" + cutWidth(hive.Clean(r.Title, 300), w) + "\x1b[0m")
	f.line("")
	avail := max(v.Height-f.n-2-len(hl), 1)
	top := clampInt(r.Top, 0, max(len(r.Lines)-avail, 0))
	for i := top; i < top+avail; i++ {
		if i < len(r.Lines) {
			if b, ok := strings.CutPrefix(r.Lines[i], boldMark); ok {
				f.line("\x1b[1m" + cutWidth(b, w) + "\x1b[0m")
			} else {
				f.line(cutWidth(r.Lines[i], w))
			}
		} else {
			f.line("")
		}
	}
	f.line("")
	st := v.Status
	if len(r.Lines) > avail {
		st = fmt.Sprintf("lines %d–%d of %d  %s", top+1, min(top+avail, len(r.Lines)), len(r.Lines), st)
	}
	f.line(cutWidth(hive.Clean(st, 300), w))
	for _, h := range hl {
		f.line("\x1b[2m" + cutWidth(h, w) + "\x1b[0m")
	}
	return f.b.String()
}

// wrapText wraps one line of clean text to w cells, at most max lines
// (0: no limit); the last kept line ends in "…" when text is left.
func wrapText(s string, w, maxLines int) []string {
	w = max(w, 8)
	var out []string
	for _, para := range strings.Split(s, "\n") {
		words := strings.Fields(para)
		if len(words) == 0 {
			out = append(out, "")
			continue
		}
		cur := ""
		for _, wd := range words {
			for strWidth(wd) > w {
				// A word longer than the line: cut it.
				head := cutWidth(wd, w-1)
				head = strings.TrimSuffix(head, "…")
				if cur != "" {
					out = append(out, cur)
					cur = ""
				}
				out = append(out, head)
				wd = strings.TrimPrefix(wd, head)
			}
			switch {
			case cur == "":
				cur = wd
			case strWidth(cur)+1+strWidth(wd) <= w:
				cur += " " + wd
			default:
				out = append(out, cur)
				cur = wd
			}
		}
		out = append(out, cur)
	}
	if maxLines > 0 && len(out) > maxLines {
		out = out[:maxLines]
		out[maxLines-1] = cutWidth(out[maxLines-1]+" …", w)
	}
	return out
}

// threadReader is the full text of a conversation, oldest first.
func threadReader(t thread, w int, now time.Time) *reader {
	var lines []string
	for i, m := range t.Msgs {
		if i > 0 {
			lines = append(lines, "")
		}
		at, _ := time.Parse(time.RFC3339Nano, m.CreatedAt)
		head := fmt.Sprintf("%s → %s · %s · %s", hive.Clean(m.From, 32), hive.Clean(m.To, 32), hive.Clean(m.Act, 12), ago(at, now))
		if m.RequiresReply {
			head += " · expects a reply"
		}
		lines = append(lines, boldMark+head)
		if s := hive.Clean(m.Subject, 400); s != "" {
			lines = append(lines, wrapText("Subject: "+s, w, 0)...)
		}
		for _, bl := range strings.Split(m.Body, "\n") {
			lines = append(lines, wrapText(hive.Clean(bl, 4000), w, 0)...)
		}
	}
	return &reader{Title: fmt.Sprintf("Conversation %s · %s · %s", hive.Clean(t.ID, 40), t.Status, hive.Clean(t.Subject, 120)), Lines: lines, Thread: &t}
}

// cardReader shows every field of a task card.
func cardReader(c taskCard, w int) *reader {
	var lines []string
	keys := make([]string, 0, len(c.Raw))
	for k := range c.Raw {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		val := fmt.Sprint(c.Raw[k])
		lines = append(lines, wrapText(hive.Clean(k, 40)+": "+hive.Clean(val, 4000), w, 0)...)
	}
	return &reader{Title: "Task " + hive.Clean(orDefaultStr(c.ID, c.Title), 80), Lines: lines}
}

// agentDetail is the Agents view's block for the selected agent: what it
// is doing, its last answer (or its screen), its last mail each way.
func agentDetail(r manageRow, n agentNow, now time.Time, w int) []string {
	name := hive.Clean(r.Name, 32)
	state := rowState(r)
	l1 := "▸ " + name + " · " + state
	if d := n.doing(now); d != "" {
		l1 += " · " + hive.Clean(d, 300)
	} else if !n.ToolAt.IsZero() {
		l1 += " · last tool " + hive.Clean(n.Tool+" "+n.Target, 200) + " " + ago(n.ToolAt, now)
	}
	if n.Denied != "" && n.InTurn {
		l1 += " · refused " + hive.Clean(n.Denied, 120)
	}
	var l2 string
	switch {
	case n.LastReply != "":
		l2 = "  said: " + hive.Clean(n.LastReply, 400)
	case n.Screen != "":
		l2 = "  screen: " + hive.Clean(n.Screen, 400)
	default:
		l2 = "  said: (nothing yet)"
	}
	mail := func(m *logMsg, out bool) string {
		if m == nil {
			return ""
		}
		if out {
			return fmt.Sprintf("→ %s %s \"%s\" %s", hive.Clean(m.To, 32), hive.Clean(m.Act, 12), hive.Clean(m.Subject, 120), ago(m.At, now))
		}
		return fmt.Sprintf("← %s %s \"%s\" %s", hive.Clean(m.From, 32), hive.Clean(m.Act, 12), hive.Clean(m.Subject, 120), ago(m.At, now))
	}
	parts := []string{}
	if s := mail(n.LastOut, true); s != "" {
		parts = append(parts, s)
	}
	if s := mail(n.LastIn, false); s != "" {
		parts = append(parts, s)
	}
	l3 := "  mail: " + orDefaultStr(strings.Join(parts, " · "), "(none)")
	return []string{"\x1b[1m" + cutWidth(l1, w) + "\x1b[0m", cutWidth(l2, w), cutWidth(l3, w)}
}

// boldMark starts a reader line shown in bold (clean text never holds it).
const boldMark = "\x01"
