package main

// The Office TUI's frame: a maroon header (office, workspace, who works,
// today's cost, your unread), a sidebar of views, the current view in
// bordered panels, and a footer (status and the view's keys). Every
// string an agent could have written goes through hive.Clean. View also
// records the click zones of what it drew (zones), so a click acts on
// exactly what is on screen.

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"scranton-branch-herdr/internal/avatar"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/memory"
)

// panel is a rounded box of exactly w x h cells with a title; body
// lines are cut or padded to the inside width (w-2-2*padX).
func panel(title string, w, h int, body []string, active bool, padX int) []string {
	if w < 4 || h < 2 {
		out := make([]string, max(h, 0))
		for i := range out {
			out[i] = strings.Repeat(" ", max(w, 0))
		}
		return out
	}
	edge := fg(colPanelEdge)
	if active {
		edge = fg(colGold)
	}
	inner := w - 2
	t := ""
	if title != "" {
		t = clip(" "+title+" ", inner-2)
	}
	top := edge.Render("╭─") + stGold.Render(t) + edge.Render(strings.Repeat("─", max(inner-1-vw(t), 0))+"╮")
	if title == "" {
		top = edge.Render("╭" + strings.Repeat("─", inner) + "╮")
	}
	out := []string{top}
	cw := inner - 2*padX
	padS := strings.Repeat(" ", padX)
	for i := 0; i < h-2; i++ {
		l := ""
		if i < len(body) {
			l = body[i]
		}
		out = append(out, edge.Render("│")+padS+fit(l, cw)+padS+edge.Render("│"))
	}
	out = append(out, edge.Render("╰"+strings.Repeat("─", inner)+"╯"))
	return out
}

// bz is a clickable span in a block of lines.
type bz struct {
	line, x0, x1 int
	id           string
}

type btnSpec struct {
	key, label, id string
	primary        bool
}

// flowButtons lays buttons out in lines of at most w cells.
func flowButtons(btns []btnSpec, w int) ([]string, []bz) {
	var lines []string
	var zs []bz
	cur, x := "", 0
	for _, b := range btns {
		s := button(b.key, b.label, b.primary)
		bw := vw(s)
		if x > 0 && x+1+bw > w {
			lines = append(lines, cur)
			cur, x = "", 0
		}
		if x > 0 {
			cur += " "
			x++
		}
		zs = append(zs, bz{len(lines), x, x + bw, b.id})
		cur += s
		x += bw
	}
	if cur != "" {
		lines = append(lines, cur)
	}
	return lines, zs
}

func (m *tuiModel) addZones(x0, y0 int, zs []bz) {
	for _, z := range zs {
		m.z.add(x0+z.x0, y0+z.line, z.x1-z.x0, 1, z.id)
	}
}

// av is an agent's avatar.
func (m *tuiModel) av(name, role, engine string) avatar.Avatar {
	mode := m.d.Icons
	if mode == "" {
		mode = avatar.Resolve("")
	}
	return avatar.Of(name, role, engine, mode)
}

// glyph is the avatar's icon in its color, 2 cells wide.
func (m *tuiModel) glyph(name, role, engine string) string {
	a := m.av(name, role, engine)
	ic := a.Icon
	if ic == "" {
		ic = "•"
	}
	return fit(avatarFg(a.Color).Render(ic), 2)
}

func (m *tuiModel) roleOf(name string) (string, string) {
	if r := m.rowByName(name); r != nil {
		return r.Role, r.Engine
	}
	return "", ""
}

// sidebarW: full names when there is room, else icons only.
func sidebarW(w int) int {
	if w >= 100 {
		return 24
	}
	return 7
}

// View draws the frame: exactly ht lines of w cells.
func (m *tuiModel) View() string {
	m.z.reset()
	W, H := m.w, m.ht
	if m.solo {
		return m.viewSolo(max(W, 20), max(H, 5))
	}
	if W < 40 || H < 10 {
		out := make([]string, max(H, 1))
		out[0] = fit("Office: window too small (40x10 at least) · q quits", max(W, 1))
		for i := 1; i < len(out); i++ {
			out[i] = strings.Repeat(" ", max(W, 1))
		}
		return strings.Join(out, "\n")
	}
	var lines []string
	if m.rd.on {
		lines = m.viewReader(W, H)
	} else {
		lines = append(lines, m.header(W))
		sw := sidebarW(W)
		bh := H - 3
		side := m.sidebar(0, 1, sw, bh)
		main := m.mainView(sw, 1, W-sw, bh)
		for i := 0; i < bh; i++ {
			lines = append(lines, side[i]+main[i])
		}
		lines = append(lines, m.footer(W)...)
	}
	if m.modal != nil {
		box, x0, y0 := m.renderModal(W, H)
		for i, b := range box {
			y := y0 + i
			if y >= len(lines) {
				break
			}
			l := lines[y]
			left := fit(ansi.Truncate(l, x0, ""), x0)
			right := ansi.TruncateLeft(l, x0+vw(b), "")
			if vw(right) > W-x0-vw(b) { // the box ends on half a wide character
				right = " " + ansi.TruncateLeft(l, x0+vw(b)+1, "")
			}
			reset := ""
			if !noColor() {
				reset = "\x1b[0m"
			}
			lines[y] = fit(left+reset+b+reset+right, W)
		}
	}
	return strings.Join(lines, "\n")
}

// header is line 1.
func (m *tuiModel) header(W int) string {
	on := func(c lipgloss.TerminalColor) lipgloss.Style { return stHeader.Foreground(c).Bold(true) }
	brand := stHeadKey.Render(" ▣ SCRANTON BRANCH ")
	off := "Office " + hive.Clean(m.d.Session, 24)
	if m.d.Session == "" {
		off = "no office open"
	}
	if ws := m.ctx.WorkspaceID; ws != "" {
		off += " · ws " + hive.Clean(ws, 12)
	}
	if m.dash {
		off += " · live"
	}
	if m.d.Paused {
		off = "‖ PAUSED · " + off
	}
	working, idle, halted, offline := m.d.counts()
	stats := []string{on(colWorking).Render(fmt.Sprintf("● %d working", working)), on(colSuccess).Render(fmt.Sprintf("○ %d idle", idle))}
	if halted > 0 {
		stats = append(stats, on(colBlocked).Render(fmt.Sprintf("■ %d halted", halted)))
	}
	if offline > 0 {
		stats = append(stats, stHeader.Render(fmt.Sprintf("◌ %d offline", offline)))
	}
	cost := stHeadKey.Render(fmt.Sprintf("$%.2f", m.d.todayUSD())) + stHeader.Render(" today")
	inbox := stHeader.Render(fmt.Sprintf("✉ %d for you", m.d.HumanUnread))
	if m.d.HumanUnread > 0 {
		inbox = stHeadKey.Render(fmt.Sprintf("✉ %d for you", m.d.HumanUnread))
	}
	sep := stHeader.Render("  ")
	left := brand + stHeader.Render(" "+off+"  ")
	mid := strings.Join(stats, sep) + sep + cost + sep + inbox
	pal, hlp := stHeadKey.Render(" : ")+stHeader.Render("actions "), stHeadKey.Render(" ? ")+stHeader.Render("help ")
	right := pal + hlp
	if use := m.usageBadge(); use != "" && vw(left)+vw(mid)+vw(use)+vw(sep)+vw(right) <= W {
		mid = strings.Join(stats, sep) + sep + use + sep + cost + sep + inbox // the plan's windows, when they fit
	}
	if m.d.Session == "" { // nothing to count yet
		mid, inbox, right, pal = "", "", hlp, hlp
	}
	// Drop parts that do not fit: help, then the counts.
	if m.d.Session != "" && vw(left)+vw(mid)+vw(right) > W {
		right = pal
	}
	if m.d.Session != "" && vw(left)+vw(mid)+vw(right) > W {
		mid = on(colWorking).Render(fmt.Sprintf("●%d", working)) + stHeader.Render(" ") + on(colSuccess).Render(fmt.Sprintf("○%d", idle)) + sep + cost + sep + inbox
	}
	if m.d.Session != "" && vw(left)+vw(mid)+vw(right) > W {
		mid = cost + sep + inbox
	}
	if vw(left)+vw(mid)+vw(right) > W {
		left = brand
	}
	// What waits for the human goes first and stays: the counts give way.
	alert, memAt := m.waitBadge(), -1
	if m.d.MemFail != "" {
		memAt = vw(alert)
		alert += on(colBlocked).Render("✖ memory ")
	}
	if alert != "" {
		if vw(left)+vw(alert)+vw(mid)+vw(right) > W {
			left = brand
		}
		if vw(left)+vw(alert)+vw(mid)+vw(right) > W {
			mid = inbox
		}
		if vw(left)+vw(alert)+vw(mid)+vw(right) > W {
			mid, inbox = "", ""
		}
		if vw(left)+vw(alert)+vw(mid)+vw(right) > W {
			left = ""
		}
		aw := vw(alert)
		if memAt >= 0 {
			m.z.add(vw(left)+memAt, 0, aw-memAt, 1, "hdr:memory")
			aw = memAt
		}
		if aw > 0 {
			m.z.add(vw(left), 0, aw, 1, "hdr:waiting")
		}
		left += alert
	}
	gap := max(W-vw(left)-vw(mid)-vw(right), 0)
	line := left + mid + stHeader.Render(strings.Repeat(" ", gap)) + right
	x := vw(left) + vw(mid) + gap
	m.z.add(vw(left)+vw(mid)-vw(inbox), 0, vw(inbox), 1, "hdr:inbox")
	if m.d.Session == "" {
		m.z.add(x, 0, vw(hlp), 1, "hdr:help")
		return fit(line, W)
	}
	m.z.add(x, 0, vw(pal), 1, "hdr:palette")
	if right != pal {
		m.z.add(x+vw(pal), 0, vw(hlp), 1, "hdr:help")
	}
	return fit(line, W)
}

// navBadge is a view's count in the sidebar ("" for none).
func (m *tuiModel) navBadge(i int) (string, bool) {
	switch i {
	case navAgents:
		return itoa(len(m.d.Rows)), false
	case navConvs:
		if m.d.HumanUnread > 0 {
			return itoa(m.d.HumanUnread), true
		}
		open := 0
		for _, t := range m.d.Threads {
			if t.Status == "open" {
				open++
			}
		}
		if open > 0 {
			return itoa(open), false
		}
	case navHires:
		if n := len(m.d.Hires) + len(m.d.Asks); n > 0 {
			return itoa(n), true
		}
	case navTasks:
		if len(m.d.Tasks) > 0 {
			return itoa(len(m.d.Tasks)), false
		}
	case navSchedules:
		on := 0
		for _, s := range m.d.Schedules {
			if s.Enabled {
				on++
			}
		}
		if on > 0 {
			return itoa(on), false
		}
	case navSecrets:
		return m.vaultBadge()
	case navSetup:
		if n := m.setupMissing(); n > 0 {
			return itoa(n), true
		}
	case navChanges:
		if n := len(m.d.Rev.Requests); n > 0 {
			return itoa(n), true
		}
	}
	return "", false
}

func (m *tuiModel) sidebar(x0, y0, w, h int) []string {
	inner := w - 2
	step, heads := 1, false
	switch { // with room: the groups' names, else a blank between entries
	case h-2 >= nNav+2*len(navGroups)+2 && inner >= 14:
		heads = true
	case h-2 >= 2*nNav+2:
		step = 2
	}
	var body []string
	var order []int
	for gi, g := range navGroups {
		for j, n := range g.navs {
			if j == 0 && heads {
				n += (gi + 1) * 100 // a heading comes first
			}
			order = append(order, n)
		}
	}
	for _, i := range order {
		if i >= 100 {
			if len(body) > 0 {
				body = append(body, "")
			}
			body = append(body, stFaint.Render(" "+navGroups[i/100-1].name))
			i %= 100
		}
		it := navItems[i]
		badge, hot := m.navBadge(i)
		var s string
		if inner >= 14 {
			left := fmt.Sprintf(" %s %s %s", navKey(i), it.icon, it.name)
			b := ""
			if badge != "" {
				b = " " + badge + " "
				if hot && !noColor() {
					b = stBadge.Render(b)
				}
			}
			s = fit(left, inner-vw(b)) + b
		} else {
			s = navKey(i) + it.icon
			if badge != "" && inner-2 >= vw(badge) {
				st := stDim
				if hot {
					st = stBadge
				}
				s = fit(s, inner-vw(badge)) + st.Render(badge)
			}
		}
		if i == m.nav {
			s = stNavOn.Render(fit(ansiStrip(s), inner))
			if noColor() {
				s = fit("▶"+ansiStrip(s)[1:], inner)
			}
		} else {
			s = stNav.Render(fit(s, inner))
		}
		m.z.add(x0+1, y0+1+len(body), inner, step, "nav:"+itoa(i))
		body = append(body, s)
		if step == 2 {
			body = append(body, "")
		}
	}
	if h-2-len(body) >= 3 && inner >= 14 {
		for len(body) < h-2-2 {
			body = append(body, "")
		}
		body = append(body, stFaint.Render(" : actions  ? help"), stFaint.Render(" q close"))
	}
	title := "Office"
	if inner < 14 {
		title = ""
	}
	return panel(title, w, h, body, false, 0)
}

// footer is the status line (an error in red) and the view's keys: those
// of the view first, cut where they end, then the ones that always work.
func (m *tuiModel) footer(W int) []string {
	text := hive.Clean(m.status, 400)
	st := stCream
	switch {
	case m.bad:
		st, text = fg(colBlocked).Bold(true), "✗ "+text
	case text != "" && m.clock.Sub(m.statusAt) > 20*time.Second:
		st = stFaint // old news
	}
	one := func(b key.Binding) string {
		return stGold.Render(b.Help().Key) + stDim.Render(" "+b.Help().Desc)
	}
	sep := stFaint.Render(" · ")
	own, always := m.bindings()
	tail := ""
	for _, b := range always {
		tail += sep + one(b)
	}
	line := ""
	for _, b := range own {
		next := one(b)
		if line != "" {
			next = line + sep + next
		}
		if vw(next)+vw(tail)+2 > W {
			break
		}
		line = next
	}
	if line == "" {
		tail = strings.TrimPrefix(tail, sep)
	}
	return []string{fit(" "+st.Render(clip(text, W-2)), W), fit(" "+line+tail, W)}
}

func kb(k, desc string) key.Binding { return key.NewBinding(key.WithKeys(k), key.WithHelp(k, desc)) }

// bindings: the footer's keys of the current view, the most used first,
// and the ones of every view.
func (m *tuiModel) bindings() (own, always []key.Binding) {
	if m.modal != nil {
		return []key.Binding{kb("esc", "back")}, nil
	}
	if m.typing() {
		if m.nav == navMemory {
			return []key.Binding{kb("⏎", "search"), kb("esc", "back")}, nil
		}
		if m.nav == navTasks || m.nav == navDelivs {
			return []key.Binding{kb("⏎", "keep"), kb("esc", "clear")}, nil
		}
		return []key.Binding{kb("⏎", "send"), kb("ctrl+j", "new line"), kb("esc", "cancel")}, nil
	}
	if m.h == nil && m.d.Session == "" {
		return []key.Binding{kb("n", "create an office"), kb("O", "open one"), kb("i", "import")}, []key.Binding{kb("?", "help"), kb("q", "close")}
	}
	var b []key.Binding
	switch m.nav {
	case navAgents:
		if len(m.d.Rows) == 0 {
			b = []key.Binding{kb("o", "start the orchestrator"), kb("a", "hire")}
			break
		}
		b = []key.Binding{kb("⏎", "go there"), kb("e", "edit"), kb("w", "all screens"), kb("v", "graph"), kb("←→", "screen/info/prompt"), kb("z", "full size"), kb("m", "message"), kb("a", "hire"), kb("r", "restart"), kb("h", "halt"), kb("i", "inbox"), kb("f", "fire")}
		if m.vf.graph {
			b = []key.Binding{kb("←→↑↓", "agent"), kb("⏎", "go there"), kb("T", "hand over a task"), kb("v", "list"), kb("m", "message"), kb("e", "edit")}
		} else if m.wall {
			b = []key.Binding{kb("←→↑↓", "agent"), kb("⏎", "go there"), kb("w", "list"), kb("z", "full size"), kb("m", "message"), kb("e", "edit")}
		} else if m.zoom {
			b = []key.Binding{kb("←→", "screen/info/prompt"), kb("↑↓", "agent"), kb("z", "back"), kb("⏎", "go there"), kb("m", "message"), kb("e", "edit")}
		}
	case navActivity:
		b = []key.Binding{kb("⏎", "focus agent"), kb("m", "message it")}
	case navConvs:
		b = []key.Binding{kb("⏎", "read"), kb("r", "reply"), kb("n", "new"), kb("u", "next unread"), kb("M", "mark all read")}
		if m.convOpen {
			b = []key.Binding{kb("↑↓", "scroll"), kb("r", "reply"), kb("←", "back"), kb("u", "next unread"), kb("n", "new")}
		}
	case navTasks:
		b = []key.Binding{kb("←→↑↓", "card"), kb("⏎", "open"), kb("/", "search"), kb("f", "status"), kb("n", "new"), kb("e", "edit"), kb("w", "assign"), kb("< >", "move"), kb("t", "move to"), kb("d", "cancel")}
	case navDelivs:
		b = []key.Binding{kb("⏎", "open"), kb("w", "open with"), kb("z", "full screen"), kb("→", "read"), kb("/", "search"), kb("t", "status"), kb("D", "changes"), kb("*", "pin"), kb(".", "all files"), kb("f", "type"), kb("F", "folder"), kb("v", "sort"), kb("H", "history")}
		if m.histOpen() {
			b = []key.Binding{kb("↑↓", "commit"), kb("⏎", "show version"), kb("H", "close"), kb("space", "scroll")}
		} else if m.prevOpen {
			b = []key.Binding{kb("↑↓", "scroll"), kb("←", "back"), kb("z", "full screen"), kb("r", "source"), kb("T", "contents"), kb("c", "comment"), kb("w", "open with"), kb("D", "changes")}
		}
		if m.rd.on && !m.histOpen() {
			b = []key.Binding{kb("q", "close"), kb("/", "find"), kb("n N", "next"), kb("r", "source"), kb("T", "contents"), kb("c", "comment"), kb("R", "send"), kb("t", "status"), kb("D", "changes"), kb("w", "open with"), kb("H", "history")}
			if m.dv.raw {
				b[3] = kb("r", "formatted")
			}
		}
		if m.rd.on {
			return b, []key.Binding{kb("?", "help")}
		}
	case navHires:
		if len(m.d.Hires) > 0 {
			b = []key.Binding{kb("y", "approve"), kb("n", "reject"), kb("e", "edit"), kb("Y", "approve all")}
		}
		if len(m.d.Asks) > 0 {
			b = append([]key.Binding{kb("l", "allow"), kb("L", "always"), kb("d", "deny"), kb("v", "full request")}, b...)
		}
		b = append(b, kb("a", "hire"))
	case navCost:
		b = []key.Binding{kb("⏎", "go to agent"), kb("h", "halt"), kb("l", "clear limit"), kb("L", "clear all limits")}
	case navMemory:
		b = []key.Binding{kb("/", "search"), kb("⏎", "read"), kb("v", "top/map/newest"), kb("n", "remember")}
		if m.memEffView() == memMap {
			b = []key.Binding{kb("←→↑↓", "concept"), kb("⏎", "its notes"), kb("v", "list"), kb("/", "search")}
		}
	case navConns:
		b = []key.Binding{kb("n", "add"), kb("e", "edit"), kb("g", "grants"), kb("t", "test"), kb("d", "remove"), kb("v", "catalog")}
	case navSkills:
		b = []key.Binding{kb("n", "add"), kb("e", "agents"), kb("d", "remove"), kb("⏎", "read")}
	case navSetup:
		b = []key.Binding{kb("⏎", "edit or install"), kb("R", "look again")}
	case navSchedules:
		b = []key.Binding{kb("n", "new"), kb("e", "edit"), kb("p", "pause"), kb("r", "run now"), kb("d", "remove"), kb("⏎", "details"), kb("v", "triggers")}
		if m.trig.on {
			b = []key.Binding{kb("n", "new"), kb("p", "on/off"), kb("t", "test"), kb("d", "remove"), kb("⏎", "details"), kb("v", "schedules")}
		}
	case navSecrets:
		switch m.sv.tab {
		case vtSecrets:
			b = []key.Binding{kb("v", "section"), kb("n", "add"), kb("e", "edit"), kb("r", "new value"), kb("w", "who"), kb("t", "test"), kb("/", "search")}
		case vtRunners:
			b = []key.Binding{kb("v", "section"), kb("n", "add"), kb("e", "edit"), kb("r", "run"), kb("p", "off/on"), kb("m", "approval"), kb("/", "search")}
		case vtRequests:
			b = []key.Binding{kb("v", "section"), kb("y", "approve"), kb("a", "always"), kb("n", "decline"), kb("⏎", "details")}
		case vtGrants:
			b = []key.Binding{kb("v", "section"), kb("d", "revoke"), kb("D", "all of agent"), kb("r", "all for runner")}
		}
	case navChanges:
		b = m.changesBindings()
	}
	return b, []key.Binding{kb(":", "actions"), kb("?", "help"), kb("q", "close")}
}

func (m *tuiModel) mainView(x0, y0, w, h int) []string {
	var out []string
	nav := m.nav
	if m.h == nil && m.d.Session == "" || nav == navAgents && m.loadedOnce && len(m.d.Rows) == 0 && len(m.d.Hires) == 0 {
		nav = -1
	}
	switch nav {
	case -1:
		out = m.viewWelcome(x0, y0, w, h)
	case navActivity:
		out = m.viewActivity(x0, y0, w, h)
	case navConvs:
		out = m.viewConvs(x0, y0, w, h)
	case navSchedules:
		out = m.viewSchedules(x0, y0, w, h)
	case navSecrets:
		out = m.viewSecrets(x0, y0, w, h)
	case navChanges:
		out = m.viewChanges(x0, y0, w, h)
	case navTasks:
		out = m.viewTasks(x0, y0, w, h)
	case navDelivs:
		out = m.viewDelivs(x0, y0, w, h)
	case navHires:
		out = m.viewHiresAsks(x0, y0, w, h)
	case navCost:
		out = m.viewCost(x0, y0, w, h)
	case navMemory:
		out = m.viewMemory(x0, y0, w, h)
	case navConns:
		out = m.viewConns(x0, y0, w, h)
	case navSkills:
		out = m.viewSkills(x0, y0, w, h)
	case navSetup:
		out = m.viewSetup(x0, y0, w, h)
	default:
		out = m.viewAgents(x0, y0, w, h)
	}
	for len(out) < h {
		out = append(out, strings.Repeat(" ", w))
	}
	for i := range out {
		out[i] = fit(out[i], w)
	}
	return out[:h]
}

// hjoin puts blocks of lines side by side (each already its width).
func hjoin(blocks ...[]string) []string {
	n := 0
	for _, b := range blocks {
		n = max(n, len(b))
	}
	out := make([]string, n)
	for _, b := range blocks {
		bw := 0
		if len(b) > 0 {
			bw = vw(b[0])
		}
		for i := 0; i < n; i++ {
			if i < len(b) {
				out[i] += b[i]
			} else {
				out[i] += strings.Repeat(" ", bw)
			}
		}
	}
	return out
}

// selLine is a selected list line: highlighted, its own colors dropped
// so the highlight reads on any palette.
func selLine(s string, w int) string {
	plain := ansiStrip(s)
	if strings.HasPrefix(plain, "  ") {
		plain = "▶ " + plain[2:]
	}
	return stSel.Render(fit(plain, w))
}

// listTop keeps sel visible in a list of n items shown room at a time.
func listTop(sel, n, room int) int { return manageTop(sel, n, max(room, 1)) }

// ---- Agents ----

type rosterCols struct{ name, role, engine, state, cost, unread, doing int }

func rosterColumns(cw int) rosterCols {
	c := rosterCols{state: 11}
	switch {
	case cw >= 110:
		c.name, c.role, c.engine, c.cost, c.unread = 16, 20, 14, 10, 5
	case cw >= 76:
		c.name, c.role, c.engine, c.cost, c.unread = 14, 14, 11, 8, 4
	case cw >= 56:
		c.name, c.engine, c.unread = 13, 10, 4
	default:
		c.name = 12
	}
	c.doing = max(cw-4-(c.name+c.role+c.engine+c.state+c.cost+c.unread), 0)
	return c
}

func (m *tuiModel) rosterRow(r manageRow, c rosterCols) string {
	name := hive.Clean(orDefaultStr(r.Display, r.Name), 32)
	a := m.av(r.Name, r.Role, r.Engine)
	if r.God {
		name += " ★"
	}
	nameS := avatarFg(a.Color).Bold(true).Render(clip(name, c.name-1))
	state := rowState(r)
	doing := stDim.Render(hive.Clean(r.Task, 200))
	if d := m.d.Now[r.Name].doing(m.clock); d != "" && r.Live {
		doing = fg(colWorking).Render("▸ " + hive.Clean(d, 200))
	} else if r.Why != "" {
		doing = stGold.Render("◷ " + hive.Clean(r.Why, 100))
		if r.Task != "" {
			doing += stDim.Render(" · " + hive.Clean(r.Task, 200))
		}
	} else if r.Task == "" {
		if n := m.d.Now[r.Name]; n.LastReply != "" {
			doing = stFaint.Render("“" + hive.Clean(n.LastReply, 200) + "”")
		}
	}
	unread := ""
	if r.Unread > 0 || r.Queued > 0 {
		unread = fmt.Sprintf("✉%d", r.Unread)
		if r.Queued > 0 {
			unread += fmt.Sprintf("+%d", r.Queued)
		}
	}
	engine := hive.Clean(r.Engine, 40)
	if a.Badge != "" {
		engine = a.Badge + " " + engine
	}
	if pl := m.d.Policy.clearancePill(r.Name); pl != "" {
		engine = pl + " " + engine
	}
	s := "  " + m.glyph(r.Name, r.Role, r.Engine) + fit(nameS, c.name)
	if c.role > 0 {
		s += fit(stDim.Render(hive.Clean(r.Role, 80)), c.role-1) + " "
	}
	if c.engine > 0 {
		s += fit(fg(colThinking).Render(engine), c.engine-1) + " "
	}
	s += fit(pill(state), c.state)
	if c.cost > 0 {
		s += fit(stGold.Render(hive.Clean(r.Cost, 40)), c.cost-1) + " "
	}
	if c.unread > 0 {
		s += fit(fg(colGold).Render(unread), c.unread-1) + " "
	}
	return s + fit(doing, c.doing)
}

func (m *tuiModel) viewAgents(x0, y0, w, h int) []string {
	var out []string
	if n := len(m.d.Hires); n > 0 {
		b := stBadge.Render(fmt.Sprintf(" ✚ %d hire request(s) waiting ", n))
		if noColor() {
			b = fmt.Sprintf("[✚ %d hire request(s) waiting]", n)
		}
		r1, r2 := button("6", "Review", false), button("Y", "Approve all", false)
		line := " " + b + "  " + r1 + " " + r2
		x := x0 + 1 + vw(b) + 2
		m.z.add(x0, y0, x-x0, 1, "nav:5")
		m.z.add(x, y0, vw(r1), 1, "nav:5")
		m.z.add(x+vw(r1)+1, y0, vw(r2), 1, "hdr:approveall")
		out = append(out, fit(line, w))
		y0++
		h--
	}
	if l := m.askBanner(x0, y0, w); l != "" {
		out = append(out, l)
		y0++
		h--
	}
	rows := m.d.Rows
	if m.vf.graph && len(rows) > 0 {
		return append(out, m.viewGraph(x0, y0, w, h)...)
	}
	if m.wall && len(rows) > 0 {
		return append(out, m.viewWall(x0, y0, w, h)...)
	}
	if m.zoom && m.selRow() != nil {
		return append(out, m.agentDetailPanel(x0, y0, w, h)...)
	}
	rw, dw, rh, dh := w, 0, h, 0
	side := w >= 104
	if side {
		dw = clampInt(w*50/100, 42, 100)
		rw = w - dw
	} else {
		rh = min(len(rows)+4, max(h*45/100, 7))
		dh = h - rh
		if dh < 9 {
			rh, dh = h, 0
		}
	}
	cw := rw - 4
	c := rosterColumns(cw)
	hdr := "    " + fit("AGENT", c.name)
	if c.role > 0 {
		hdr += fit("ROLE", c.role)
	}
	if c.engine > 0 {
		hdr += fit("ENGINE", c.engine)
	}
	hdr += fit("STATE", c.state)
	if c.cost > 0 {
		hdr += fit("TODAY", c.cost)
	}
	if c.unread > 0 {
		hdr += fit("✉", c.unread)
	}
	hdr += "NOW"
	body := []string{stFaint.Render(hdr)}
	room := rh - 3
	sel := m.sel[navAgents]
	top := listTop(sel, len(rows), room)
	if len(rows) == 0 {
		body = append(body, "", stDim.Render("  Nobody works here yet."))
	}
	for i := top; i < min(top+room, len(rows)); i++ {
		line := m.rosterRow(rows[i], c)
		if i == sel {
			line = selLine(line, cw)
		}
		m.z.add(x0+1, y0+1+len(body), rw-2, 1, "agent:"+itoa(i))
		body = append(body, line)
	}
	// Spare room under the roster: the latest notes for the human.
	if spare := room - len(rows); len(rows) > 0 && spare >= 5 {
		for len(body) < 1+len(rows)+1 {
			body = append(body, "")
		}
		body = append(body, stFaint.Render(strings.Repeat("─", cw)))
		m.z.add(x0+1, y0+1+len(body), rw-2, 1, "nav:2")
		body = append(body, stGold.Render("Latest for you")+stFaint.Render("  i opens the next unread"))
		if len(m.d.Notes) == 0 {
			body = append(body, stDim.Render("  nothing yet; the agents answer your chat in their own pane"))
		}
		for i := len(m.d.Notes) - 1; i >= 0 && len(body) < rh-2; i-- {
			nt := m.d.Notes[i]
			role, eng := m.roleOf(nt.From)
			id := "nav:2"
			if nt.ID != "" {
				id = "note:" + nt.ID
			}
			m.z.add(x0+1, y0+1+len(body), rw-2, 1, id)
			body = append(body, "  "+stFaint.Render(fit(hive.Clean(nt.When, 5), 6))+m.glyph(nt.From, role, eng)+
				avatarFg(m.av(nt.From, role, eng).Color).Render(fit(hive.Clean(nt.From, 32), 12))+hive.Clean(nt.Subject, 300))
		}
	}
	title := fmt.Sprintf("Agents · %d", len(rows))
	if top > 0 || top+room < len(rows) {
		title += fmt.Sprintf(" · %d–%d", top+1, min(top+room, len(rows)))
	}
	m.z.add(x0, y0, rw, rh, "scroll:list")
	roster := panel(title, rw, rh, body, true, 1)
	if side {
		det := m.agentDetailPanel(x0+rw, y0, dw, h)
		return append(out, hjoin(roster, det)...)
	}
	out = append(out, roster...)
	if dh > 0 {
		out = append(out, m.agentDetailPanel(x0, y0+rh, w, dh)...)
	}
	return out
}

// kv is a "Label  value" line.
func kv(label, val string, lw int) string {
	return stFaint.Render(fit(label, lw)) + val
}

func (m *tuiModel) agentDetailPanel(x0, y0, w, h int) []string {
	r := m.selRow()
	cw := w - 4
	if r == nil {
		return panel("Detail", w, h, []string{stDim.Render("Select an agent: ↑↓ or a click.")}, false, 1)
	}
	n := m.d.Now[r.Name]
	a := m.av(r.Name, r.Role, r.Engine)
	col := avatarFg(a.Color)
	state := rowState(*r)
	name := hive.Clean(orDefaultStr(r.Display, r.Name), 32)
	if r.God {
		name += " ★ orchestrator"
	}
	doing := ""
	if d := n.doing(m.clock); d != "" {
		doing = fg(colWorking).Render("▸ " + hive.Clean(d, 200))
	} else if !n.ToolAt.IsZero() && n.Tool != "" {
		doing = stDim.Render("last " + hive.Clean(n.Tool, 40) + " " + since(n.ToolAt, m.clock))
	}
	engine := hive.Clean(r.Engine, 40)
	if a.Badge != "" {
		engine = a.Badge + " " + engine
	}
	id := []string{col.Bold(true).Render(name), stDim.Render(hive.Clean(orDefaultStr(r.Role, "agent"), 120)), fg(colThinking).Render(engine), pill(state) + " " + doing}
	var body []string
	if pw, ph := avatar.PortraitSize(a.Mode); pw > 0 && cw >= pw+30 && h >= ph+12 {
		// The portrait, the name block beside its middle.
		p, off := a.Tinted(), (ph-len(id))/2
		for i := range p {
			t := ""
			if j := i - off; j >= 0 && j < len(id) {
				t = id[j]
			}
			body = append(body, p[i]+"  "+t)
		}
	} else {
		body = append(body, a.Prefix()+id[0], id[1], id[2], id[3])
	}
	body = append(body, "")
	lw := 9
	if g := m.d.Goals[r.Name]; g != "" {
		for i, l := range wrapText(hive.Clean(g, 600), cw-lw, 2) {
			lab := ""
			if i == 0 {
				lab = "Goal"
			}
			body = append(body, kv(lab, l, lw))
		}
	}
	if b := m.d.Branches[r.Name]; b != "" {
		body = append(body, kv("Branch", fg(colSuccess).Render("⎇ "+hive.Clean(b, 80)), lw))
	}
	if r.Sandbox != "" {
		body = append(body, kv("Sandbox", hive.Clean(r.Sandbox, 30), lw))
		if pl := m.d.Policy.clearancePill(r.Name); pl != "" {
			body = append(body, kv("Clearance", fg(colGold).Render(pl), lw))
		}
	}
	ci := m.d.Costs[r.Name]
	cost := stGold.Render(fmt.Sprintf("$%.2f", ci.Today)) + stDim.Render(fmt.Sprintf(" today · $%.2f total", ci.Total))
	if ci.State != "" {
		cost += " " + fg(colBlocked).Render(ci.State+" "+hive.Clean(ci.Reason, 80))
	}
	body = append(body, kv("Cost", cost, lw))
	if r.Why != "" {
		body = append(body, kv("Why", stGold.Render(hive.Clean(r.Why, 100)), lw))
	}
	inbox := orDefaultStr(r.Mail.Detail(), "empty")
	if r.Queued > 0 {
		inbox += fmt.Sprintf(", %d typed in when idle", r.Queued)
	}
	body = append(body, kv("Inbox", inbox, lw))
	if n.Denied != "" && n.InTurn {
		body = append(body, kv("Refused", fg(colBlocked).Render(hive.Clean(n.Denied, 200)), lw))
	}
	said := ""
	switch {
	case n.LastReply != "":
		said = hive.Clean(n.LastReply, 600)
	case n.Screen != "":
		said = "screen: " + hive.Clean(n.Screen, 400)
	}
	if said != "" {
		body = append(body, "", stGold.Render("Said"))
		for _, l := range wrapText(said, cw-2, 3) {
			body = append(body, col.Render("┃ ")+l)
		}
	}
	mail := func(mm *logMsg, out bool) string {
		if mm == nil {
			return ""
		}
		if out {
			return fg(colPeach).Render("→ "+hive.Clean(mm.To, 32)) + " " + hive.Clean(mm.Subject, 200) + stFaint.Render(" · "+since(mm.At, m.clock))
		}
		return fg(colThinking).Render("← "+hive.Clean(mm.From, 32)) + " " + hive.Clean(mm.Subject, 200) + stFaint.Render(" · "+since(mm.At, m.clock))
	}
	if n.LastIn != nil || n.LastOut != nil {
		body = append(body, "", stGold.Render("Mail"))
		if s := mail(n.LastIn, false); s != "" {
			body = append(body, s)
		}
		if s := mail(n.LastOut, true); s != "" {
			body = append(body, s)
		}
	}
	halt := "Halt"
	if r.HumanHalted {
		halt = "Unhalt"
	}
	btns, zs := flowButtons([]btnSpec{{"⏎", "Focus", "btn:enter", true}, {"m", "Message", "btn:m", false}, {"t", "Steer", "btn:t", false},
		{"h", halt, "btn:h", false}, {"e", "Edit", "btn:e", false}, {"A", "May use", "btn:A", false}, {"r", "Restart", "btn:r", false}, {"i", "Inbox", "btn:i", false}, {"f", "Fire", "btn:f", false}}, cw)
	if h < 16 && len(btns) > 1 { // a short panel is for the screen: : has the rest
		btns = btns[:1]
		for len(zs) > 0 && zs[len(zs)-1].line > 0 {
			zs = zs[:len(zs)-1]
		}
	}
	room := h - 2 - len(btns) - 1
	// Recent activity fills what is left.
	var recent []string
	for _, it := range m.d.Feed {
		if it.Agent != r.Name {
			continue
		}
		recent = append(recent, stFaint.Render(fit(it.At.Local().Format("15:04"), 6))+kindStyle(it.Kind).Render(fit(kindMark(it.Kind), 10))+hive.Clean(it.Detail, 300))
		if len(recent) >= 12 {
			break
		}
	}
	if len(recent) > 0 && room-len(body) >= 3 {
		body = append(body, "", stGold.Render("Recent"))
		for _, l := range recent {
			if len(body) >= room {
				break
			}
			body = append(body, l)
		}
	}
	// Its tabs; the screen when it runs, unless another was asked for.
	scr := m.d.Live[r.Name]
	head := m.tabLine(x0+2, y0+1)
	if cw-vw(head) > 14 {
		head += fit(pill(state)+" "+doing, cw-vw(head))
	}
	switch {
	case m.tab == tabPrompt:
		body = m.promptLines(r.Name, cw)
		m.promptTop = clampInt(m.promptTop, 0, max(len(body)-max(room-1, 1), 0))
		body = body[m.promptTop:]
	case m.tab == tabScreen && len(scr) > 0:
		body = screenTail(scr, cw, max(room-1, 1))
	case m.tab == tabScreen && !r.Live:
		body = append([]string{stDim.Render("Stopped: r starts it, session resumed.")}, body...)
	}
	body = append([]string{head}, body...)
	if len(body) > room {
		body = body[:max(room, 0)]
	}
	for len(body) < room {
		body = append(body, "")
	}
	body = append(body, "")
	m.addZones(x0+2, y0+1+len(body), zs)
	body = append(body, btns...)
	return panel(hive.Clean(r.Name, 32), w, h, body, false, 1)
}

func kindStyle(k string) lipgloss.Style {
	switch k {
	case "tool":
		return fg(colThinking)
	case "prompt":
		return fg(colWorking)
	case "stop":
		return fg(colSuccess)
	case "denied":
		return fg(colBlocked)
	case "msg":
		return fg(colGold)
	case "runner":
		return fg(colWorking)
	}
	return stDim
}

// ---- Activity ----

func (m *tuiModel) viewActivity(x0, y0, w, h int) []string {
	cw := w - 4
	nameW := clampInt(cw*14/100, 8, 18)
	body := []string{stFaint.Render("  " + fit("WHEN", 9) + "  " + fit("AGENT", nameW) + fit("WHAT", 11) + "DETAIL")}
	room := h - 2 - 1 - 3
	sel := m.sel[navActivity]
	top := listTop(sel, len(m.d.Feed), room)
	if len(m.d.Feed) == 0 {
		body = append(body, stDim.Render("  (no activity yet: agents report here as they work)"))
	}
	for i := top; i < min(top+room, len(m.d.Feed)); i++ {
		it := m.d.Feed[i]
		when := it.At.Local().Format("15:04:05")
		if m.clock.Sub(it.At) > 20*time.Hour {
			when = it.At.Local().Format("01-02 15:04")
		}
		role, eng := m.roleOf(it.Agent)
		a := m.av(it.Agent, role, eng)
		line := "  " + stFaint.Render(fit(when, 9)) + m.glyph(it.Agent, role, eng) + avatarFg(a.Color).Render(fit(hive.Clean(it.Agent, 32), nameW)) +
			kindStyle(it.Kind).Render(fit(kindMark(it.Kind), 11)) + hive.Clean(it.Detail, 400)
		if i == sel {
			line = selLine(line, cw)
		}
		m.z.add(x0+1, y0+1+len(body), w-2, 1, "feed:"+itoa(i))
		body = append(body, line)
	}
	for len(body) < h-2-3 {
		body = append(body, "")
	}
	body = append(body, stFaint.Render(strings.Repeat("─", cw)))
	if sel < len(m.d.Feed) {
		it := m.d.Feed[sel]
		for _, l := range wrapText(hive.Clean(it.Agent, 32)+" · "+kindMark(it.Kind)+" · "+since(it.At, m.clock)+": "+hive.Clean(it.Detail, 600), cw, 2) {
			body = append(body, l)
		}
	}
	m.z.add(x0, y0, w, h, "scroll:list")
	return panel(fmt.Sprintf("Activity · %d events", len(m.d.Feed)), w, h, body, true, 1)
}

// ---- Deliverables ----

// preview is a file's text drawn for a width; a newer file is read again.
type preview struct {
	mod   time.Time
	w     int
	lines []string
	src   []int // the source line of each, when it is known exactly
}

// filePreview draws the first lines of a file: Markdown and HTML as text,
// an image as pixels, the rest as it is.
func (m *tuiModel) filePreview(d deliverable, w, h int) []string {
	key, most := d.Path, previewLines
	if m.rd.on {
		key, most = key+"\x00read", readerMax
	}
	raw := m.dv.raw && hasSource(d.Path)
	if raw {
		key += "\x00raw"
	}
	if p, ok := m.previews[key]; ok && p.mod.Equal(d.ModTime) && p.w == w {
		return p.lines
	}
	var lines []string
	var src []int
	ext := strings.ToLower(fileExt(d.Path))
	if raw {
		ext = ""
	}
	switch ext {
	case ".html", ".htm":
		for _, l := range htmlPreview(d.Path, most) {
			lines = append(lines, wrapText(hive.Clean(l, 4000), w, 0)...)
		}
	case ".png", ".jpg", ".jpeg", ".gif":
		lines = imagePreview(d.Path, w, max(h, 4))
	default:
		b, err := readCapped(d.Path)
		switch {
		case err != nil && d.Size == 0:
			lines = []string{stDim.Render("(empty file)")}
		case err != nil:
			lines = []string{fg(colBlocked).Render(clip("cannot read it: "+err.Error(), w))}
		case strings.ContainsRune(string(b[:min(len(b), 4096)]), 0):
			lines = []string{stDim.Render("Not a text file: o opens it with the system's app.")}
		case ext == ".md" || ext == ".markdown":
			lines = mdDoc(string(b), w, m.delivLinker(d))
		default:
			lines, src = plainLines(string(b), w, most)
		}
	}
	if len(lines) > most {
		lines = append(lines[:most], stFaint.Render("… z reads the whole file"))
		if src != nil {
			src = append(src[:most], 0)
		}
	}
	if len(m.previews) > 40 {
		m.previews = map[string]preview{}
	}
	m.previews[key] = preview{d.ModTime, w, lines, src}
	return lines
}

func (m *tuiModel) viewDelivs(x0, y0, w, h int) []string {
	if len(m.d.Delivs) == 0 {
		body := []string{"", stCream.Bold(true).Render("No deliverables yet."), ""}
		for _, l := range wrapText("The files agents make for you (reports, pages, images) go to the office's research folder and show up here, with a preview.", w-4, 0) {
			body = append(body, stDim.Render(l))
		}
		return panel("Deliverables", w, h, body, true, 1)
	}
	ds, files := m.delivRows(), len(m.delivs())
	searching := m.vf.delivFocus || m.delivFiltered()
	side := w >= 90
	lw, lh := w, h
	if side {
		lw = clampInt(w*38/100, 34, 60)
	} else {
		extra := 0
		if searching {
			extra = 1
		}
		lh = clampInt(len(ds)+2+extra, 4, max(h*35/100, 5))
	}
	cw := lw - 4
	sel := m.sel[navDelivs]
	room := lh - 2
	var body []string
	if searching {
		body = append(body, m.delivSearchLine(x0+2, y0+1, cw))
		room--
		if len(ds) == 0 {
			body = append(body, stDim.Render("  nothing matches: Esc clears"))
		}
	} else if len(ds) == 0 {
		body = append(body, stDim.Render("  only working files: . shows them"))
	}
	top := listTop(sel, len(ds), room)
	for i := top; i < min(top+room, len(ds)); i++ {
		line := m.delivLine(ds[i], cw, searching)
		if i == sel {
			line = selLine(line, cw)
		}
		m.z.add(x0+1, y0+1+len(body), lw-2, 1, "deliv:"+itoa(i))
		body = append(body, line)
	}
	m.z.add(x0, y0, lw, lh, "scroll:list")
	title := fmt.Sprintf("Deliverables · %d", len(m.d.Delivs))
	if n := m.delivHidden(); n > 0 {
		title = fmt.Sprintf("Deliverables · %d · %d hidden (.)", files, n)
	} else if files != len(m.d.Delivs) {
		title = fmt.Sprintf("Deliverables · %d of %d", files, len(m.d.Delivs))
	}
	if m.vf.delivSort != 0 {
		title += " · by " + delivSorts[m.vf.delivSort]
	}
	list := panel(title, lw, lh, body, !m.prevOpen, 1)
	px, py, pw, ph := x0+lw, y0, w-lw, h
	if !side {
		px, py, pw, ph = x0, y0+lh, w, h-lh
	}
	prev := m.previewPanel(px, py, pw, ph)
	if side {
		return hjoin(list, prev)
	}
	return append(list, prev...)
}

func (m *tuiModel) previewPanel(x0, y0, w, h int) []string {
	sd := m.delivSelected()
	if sd == nil || h < 3 {
		return panel("Preview", w, h, nil, false, 1)
	}
	d := *sd
	if m.histOpen() {
		return m.histPanel(d, x0, y0, w, h)
	}
	cw := w - 4
	var btns []string
	var zs []bz
	if !m.rd.on { // the reader's keys are in the footer
		btns, zs = flowButtons([]btnSpec{{"⏎", "Open", "dbtn:enter", true}, {"w", "Open with", "dbtn:w", false}, {"z", "Full screen", "dbtn:z", false}, {"t", "Status", "dbtn:t", false}, {"H", "History", "dbtn:H", false}, {"A", "Ask", "dbtn:A", false}}, cw)
	}

	head := humanSize(d.Size) + " · " + since(d.ModTime, m.clock) + " · "
	body := []string{stDim.Render(head + clipLeft(hive.Clean(tilde(d.Path), 400), cw-vw(head))), ""}
	if q := strings.TrimSpace(m.vf.delivIn.Value()); q != "" {
		body[1] = stFaint.Render(clip(m.delivMatchNote(d), cw))
	} else if n := len(m.dv.comments[d.Path]); n > 0 {
		body[1] = stGold.Render(clip(fmt.Sprintf("✎ %d comment(s) waiting: R sends them to %s", n, m.delivAuthor(d)), cw))
	}
	if l := m.docMetaLine(d); l != "" {
		l = ansi.Truncate(l, cw, "…")
		if body[1] == "" {
			body[1] = l
		} else if h > 14 {
			body = append(body[:1:1], l, body[1])
		}
	}
	room := max(h-2-len(btns)-1-len(body), 1)
	m.prevRoom = room
	gut := 0
	if m.delivCommentable(d) {
		gut = 2 // the cursor and comment marks
	}
	pw := cw - gut
	if hasSource(d.Path) && !m.dv.raw {
		pw = min(pw, readerWidth)
	}
	lines := m.filePreview(d, pw, room)
	m.delivSync(d, lines)
	m.delivJump(d, lines)
	m.prevMax = max(len(lines)-room, 0)
	if m.dv.follow && m.prevOpen {
		m.dv.follow = false
		m.prevTop = clampInt(m.prevTop, m.dv.cur-room+1, m.dv.cur)
	}
	top := clampInt(m.prevTop, 0, m.prevMax)
	shown := append([]string{}, lines[top:min(top+room, len(lines))]...)
	ly := len(body)
	for i := range shown {
		if m.rd.on {
			shown[i] = markFound(shown[i], m.rd.q)
		}
		if gut > 0 {
			body = append(body, m.delivGutter(d, top+i)+shown[i])
			continue
		}
		body = append(body, shown[i])
	}
	for len(body) < room+ly {
		body = append(body, "")
	}
	rule := ""
	if m.prevMax > 0 {
		how := "→ or the wheel scrolls"
		if m.prevOpen {
			how = "↑↓ PgDn scroll · ← back"
			if m.dv.ok {
				how = "↑↓ line · space mark · c comment · R send · ← back"
			}
		}
		if len(m.dv.back) > 0 && m.prevOpen {
			how = "⌫ back to the last file · " + how
		}
		rule = fmt.Sprintf("── %d–%d of %d · %s ", top+1, min(top+room, len(lines)), len(lines), how)
	}
	body = append(body, stFaint.Render(clip(rule+strings.Repeat("─", max(cw-vw(rule), 0)), cw)))
	m.z.add(x0, y0, w, h, "scroll:preview")
	m.z.add(x0, y0, w, h, "preview")
	m.dv.links = m.dv.links[:0]
	m.linkZones(x0+2+gut, y0+1+ly, shown) // after "preview": a click on a link wins
	m.addZones(x0+2, y0+1+len(body), zs)
	body = append(body, btns...)
	title := hive.Clean(d.Rel, 200)
	if m.dv.raw && hasSource(d.Path) {
		title += " · source"
	}
	return panel(title, w, h, body, m.prevOpen, 1)
}

// ---- Hires ----

func (m *tuiModel) viewHires(x0, y0, w, h int) []string {
	cw := w - 4
	if len(m.d.Hires) == 0 {
		body := []string{"", stCream.Bold(true).Render("No hire requests waiting."), ""}
		for _, l := range wrapText("The orchestrator asks here when it needs another agent, with its role, engine and folder. You can also hire one yourself.", cw, 0) {
			body = append(body, stDim.Render(l))
		}
		body = append(body, "")
		bl, zs := flowButtons([]btnSpec{{"a", "Hire an agent", "g:a", true}}, cw)
		m.addZones(x0+2, y0+1+len(body), zs)
		return panel("Hire requests", w, h, append(body, bl...), true, 1)
	}
	var body []string
	foot, fzs := flowButtons([]btnSpec{{"Y", "Approve all", "hdr:approveall", true}, {"a", "Hire someone", "g:a", false}}, cw)
	sel := m.sel[navHires]
	per := 6
	room := max((h-2-len(foot)-1)/per, 1)
	top := listTop(sel, len(m.d.Hires), room)
	for i := top; i < min(top+room, len(m.d.Hires)); i++ {
		p := m.d.Hires[i]
		engine := orDefaultStr(p.Kind, "claude")
		if p.Model != "" {
			engine += "/" + p.Model
		}
		mark := "  "
		if i == sel {
			mark = stGold.Render("▶ ")
		}
		wt := "no"
		if p.Worktree {
			wt = "yes"
		}
		y := y0 + 1 + len(body)
		m.z.add(x0+1, y, w-2, 4, "hire:"+itoa(i))
		asked := hive.Clean(p.RequestedAt, 20)
		if at, err := time.Parse(time.RFC3339Nano, p.RequestedAt); err == nil {
			asked = since(at, m.clock)
		}
		body = append(body,
			mark+m.glyph(p.Name, p.Role, engine)+stBold.Render(hive.Clean(p.Name, 32))+stDim.Render("  asked by "+hive.Clean(p.From, 32)+" · "+asked),
			"    "+kv("Role", hive.Clean(orDefaultStr(p.Role, "agent"), 200), 8)+stFaint.Render("  ·  ")+kv("Engine", fg(colThinking).Render(hive.Clean(engine, 40)), 8),
			"    "+kv("Goal", hive.Clean(orDefaultStr(p.Goal, map[bool]string{true: "(an agent to archive, not to hire)", false: "(none given)"}[p.Archive]), 400), 8),
			"    "+kv("Folder", hive.Clean(orDefaultStr(p.Cwd, "(office project)"), 300), 8)+stFaint.Render("  ·  worktree "+wt)+accessNote(p.HireRequest))
		bl, zs := flowButtons([]btnSpec{{"y", "Approve", "hbtn:y:" + itoa(i), true}, {"e", "Edit", "hbtn:e:" + itoa(i), false}, {"n", "Reject", "hbtn:n:" + itoa(i), false}}, cw-4)
		m.addZones(x0+2+4, y0+1+len(body), zs)
		body = append(body, "    "+bl[0], "")
	}
	for len(body) < h-2-len(foot) {
		body = append(body, "")
	}
	body = body[:h-2-len(foot)]
	m.addZones(x0+2, y0+1+len(body), fzs)
	body = append(body, foot...)
	m.z.add(x0, y0, w, h, "scroll:list")
	return panel(fmt.Sprintf("Hire requests · %d", len(m.d.Hires)), w, h, body, true, 1)
}

// ---- Cost ----

func (m *tuiModel) viewCost(x0, y0, w, h int) []string {
	cw := w - 4
	top := 0.0
	for _, c := range m.d.Costs {
		top = max(top, c.Today)
	}
	nameW := clampInt(cw*18/100, 10, 22)
	barW := clampInt(cw-4-nameW-10-10-22, 4, 70)
	body := append(m.usageBlock(cw, h), stGold.Render(fmt.Sprintf("$%.2f", m.d.todayUSD()))+stDim.Render(fmt.Sprintf(" today across %d agent(s)", len(m.d.Rows))))
	for _, l := range wrapText("An agent over its budget is halted. One at its usage limit waits for the reset.", cw, 2) {
		body = append(body, stFaint.Render(l))
	}
	body = append(body, "",
		stFaint.Render("  "+fit("AGENT", nameW+2)+fit("TODAY", 10)+fit("TOTAL", 10)+fit("", barW+2)+"STATE"))
	sel := m.sel[navCost]
	trips := m.tripLines(cw, min(7, max(0, h-2-len(body)-len(m.d.Rows))))
	room := h - 2 - len(body) - len(trips)
	t0 := listTop(sel, len(m.d.Rows), room)
	for i := t0; i < min(t0+room, len(m.d.Rows)); i++ {
		r := m.d.Rows[i]
		ci := m.d.Costs[r.Name]
		n := 0
		if top > 0 {
			n = int(float64(barW) * ci.Today / top)
		}
		bar := stGold.Render(strings.Repeat("█", n)) + stFaint.Render(strings.Repeat("░", barW-n))
		st := pill(rowState(r))
		if ci.State == "limited" && !ci.Until.IsZero() {
			st += stDim.Render(" until " + ci.Until.Local().Format("15:04"))
		} else if ci.Reason != "" {
			st += stDim.Render(" " + hive.Clean(ci.Reason, 80))
		} else if ci.Trip != "" {
			st += fg(colBlocked).Render(" breaker " + hive.Clean(ci.Trip, 80))
		}
		a := m.av(r.Name, r.Role, r.Engine)
		line := "  " + m.glyph(r.Name, r.Role, r.Engine) + avatarFg(a.Color).Render(fit(hive.Clean(r.Name, 32), nameW)) +
			fit(fmt.Sprintf("$%.2f", ci.Today), 10) + stDim.Render(fit(fmt.Sprintf("$%.2f", ci.Total), 10)) + bar + "  " + st
		if i == sel {
			line = selLine(line, cw)
		}
		m.z.add(x0+1, y0+1+len(body), w-2, 1, "cost:"+itoa(i))
		body = append(body, line)
	}
	body = append(body, trips...)
	m.z.add(x0, y0, w, h, "scroll:list")
	return panel("Cost / Limits", w, h, body, true, 1)
}

// ---- Memory ----

func (m *tuiModel) viewMemory(x0, y0, w, h int) []string {
	cw := w - 4
	m.memIn.Width = cw - 4
	view := m.memEffView()
	next := memViewNames[(m.mg.view+1)%nMemViews]
	if strings.TrimSpace(m.memIn.Value()) != "" && m.mg.view == memMap {
		next = "Results"
	}
	btns, zs := flowButtons([]btnSpec{{"/", "Search", "mem:input", !m.memFocus}, {"v", next, "vk:v", false}, {"n", "Remember", "vk:n", false}, {"z", m.condenseLabel(), "vk:z", false}}, cw)
	h -= len(btns) // under the panel
	m.addZones(x0+1, y0+h, zs)
	for i := range btns {
		btns[i] = " " + btns[i]
	}
	body := []string{m.memIn.View(), stFaint.Render(strings.Repeat("─", cw))}
	m.z.add(x0+1, y0+1, w-2, 1, "mem:input")
	switch {
	case m.memErr != "":
		body = append(body, fg(colBlocked).Render(hive.Clean(m.memErr, 300)))
	case !m.memLoaded:
		body = append(body, stDim.Render("loading…"))
	default:
		q := strings.TrimSpace(m.memIn.Value())
		what := fmt.Sprintf("newest %d of %d", len(m.memItems), m.memTotal)
		if q != "" {
			what = fmt.Sprintf("%d match(es) for “%s”", len(m.memItems), hive.Clean(q, 60))
		}
		if m.memTotal == 0 && q == "" {
			what = "empty"
		}
		g := m.mg.graph
		switch {
		case view != memNewest && !m.mg.loaded:
			what = "reading the office's notes…"
		case view == memTop:
			what = fmt.Sprintf("top of what the office knows · %d concepts · %d remembered", len(g.Concepts), m.memTotal)
		case view == memMap:
			what = fmt.Sprintf("map · %d concepts · %d links · %d agents/documents", len(g.Concepts), len(g.Edges), max(len(m.mg.nodes)-len(g.Concepts), 0))
			if q != "" {
				what += " · green: “" + hive.Clean(q, 40) + "”"
			}
		}
		body = append(body, memBadge(m.memMode)+" "+stDim.Render(clip(what+" · "+m.memLabel, max(cw-12, 10))))
		if m.d.MemFail != "" {
			body = append(body, fg(colBlocked).Render(clip(hive.Clean(m.d.MemFail, 300), cw)))
		}
		if m.memNote != "" {
			body = append(body, fg(colBlocked).Render(clip("semantic search failed: "+hive.Clean(m.memNote, 200), cw)))
		}
		if view != memNewest && m.mg.loaded {
			room := h - 2 - len(body)
			if view == memTop {
				body = append(body, m.memTopBody(x0+2, y0+1+len(body), cw, room)...)
			} else {
				body = append(body, m.memMapBody(x0+2, y0+1+len(body), cw, room)...)
			}
			if view == memTop {
				m.z.add(x0, y0+2, w, h-2, "scroll:list")
			}
			return append(panel("Shared memory", w, h, body, true, 1), btns...)
		}
		if len(m.memItems) == 0 {
			body = append(body, "")
			text := "Nothing matches. Fewer or other words may; an empty search shows the top."
			if m.memTotal == 0 && q == "" {
				text = "Nothing is remembered yet. Agents save decisions and lessons here for each other, and n saves one of yours."
			}
			for _, l := range wrapText(text, cw, 0) {
				body = append(body, stDim.Render(l))
			}
		}
	}
	sel := m.sel[navMemory]
	room := h - 2 - len(body)
	top := listTop(sel, len(m.memItems), room)
	srcW := 22
	if cw < 90 {
		srcW = 12
	}
	for i := top; i < min(top+room, len(m.memItems)); i++ {
		it := m.memItems[i]
		txt := strings.ReplaceAll(orDefaultStr(it.Snippet, it.Text), "\n", " ")
		id := ""
		if it.ID > 0 {
			id = "#" + fmt.Sprint(it.ID)
		}
		src := orDefaultStr(it.Source, "memory.db")
		if src == "memory.db" {
			src = "remembered"
		}
		line := "  " + stGold.Render(fit(id, 6)) + stFaint.Render(fit(hive.Clean(day(it.Created), 10), 11)) +
			avatarFg(m.av(it.Agent, "", "").Color).Render(fit(hive.Clean(it.Agent, 32), 12)) +
			stDim.Render(fit(hive.Clean(src, 120), srcW)) + hive.Clean(txt, 400)
		if i == sel {
			line = selLine(line, cw)
		}
		m.z.add(x0+1, y0+1+len(body), w-2, 1, "memitem:"+itoa(i))
		body = append(body, line)
	}
	m.z.add(x0, y0+2, w, h-2, "scroll:list")
	return append(panel("Shared memory", w, h, body, true, 1), btns...)
}

// memBadge is the search mode: semantic (MemPalace) or keyword (FTS5).
func memBadge(mode string) string {
	if mode == memory.ModeSemantic {
		return stGold.Render("[semantic]")
	}
	return stDim.Render("[keyword]")
}
