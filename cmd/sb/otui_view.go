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

	"github.com/charmbracelet/bubbles/help"
	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"scranton-branch-herdr/internal/avatar"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/memory"
	"scranton-branch-herdr/internal/office"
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
	if W < 40 || H < 10 {
		out := make([]string, max(H, 1))
		out[0] = fit("Office: window too small (40x10 at least) · q quits", max(W, 1))
		for i := 1; i < len(out); i++ {
			out[i] = strings.Repeat(" ", max(W, 1))
		}
		return strings.Join(out, "\n")
	}
	lines := []string{m.header(W)}
	sw := sidebarW(W)
	bh := H - 3
	side := m.sidebar(0, 1, sw, bh)
	main := m.mainView(sw, 1, W-sw, bh)
	for i := 0; i < bh; i++ {
		lines = append(lines, side[i]+main[i])
	}
	lines = append(lines, m.footer(W)...)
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
	off := "Office " + hive.Clean(orDefaultStr(m.d.Session, "?"), 24)
	if ws := m.ctx.WorkspaceID; ws != "" {
		off += " · ws " + hive.Clean(ws, 12)
	}
	if m.dash {
		off += " · live"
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
	// Drop parts that do not fit: help, then the counts.
	if vw(left)+vw(mid)+vw(right) > W {
		right = pal
	}
	if vw(left)+vw(mid)+vw(right) > W {
		mid = on(colWorking).Render(fmt.Sprintf("●%d", working)) + stHeader.Render(" ") + on(colSuccess).Render(fmt.Sprintf("○%d", idle)) + sep + cost + sep + inbox
	}
	if vw(left)+vw(mid)+vw(right) > W {
		mid = cost + sep + inbox
	}
	if vw(left)+vw(mid)+vw(right) > W {
		left = brand
	}
	gap := max(W-vw(left)-vw(mid)-vw(right), 0)
	line := left + mid + stHeader.Render(strings.Repeat(" ", gap)) + right
	x := vw(left) + vw(mid) + gap
	m.z.add(vw(left)+vw(mid)-vw(inbox), 0, vw(inbox), 1, "hdr:inbox")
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
		open := 0
		for _, t := range m.d.Threads {
			if t.Status == "open" {
				open++
			}
		}
		if open > 0 {
			return itoa(open), true
		}
	case navHires:
		if len(m.d.Hires) > 0 {
			return itoa(len(m.d.Hires)), true
		}
	case navTasks:
		if len(m.d.Tasks) > 0 {
			return itoa(len(m.d.Tasks)), false
		}
	}
	return "", false
}

func (m *tuiModel) sidebar(x0, y0, w, h int) []string {
	inner := w - 2
	step := 1
	if h-2 >= 2*nNav+2 {
		step = 2
	}
	var body []string
	for i := 0; i < nNav; i++ {
		it := navItems[i]
		badge, hot := m.navBadge(i)
		var s string
		if inner >= 14 {
			left := fmt.Sprintf(" %d %s %s", i+1, it.icon, it.name)
			b := ""
			if badge != "" {
				b = " " + badge + " "
				if hot && !noColor() {
					b = stBadge.Render(b)
				}
			}
			s = fit(left, inner-vw(b)) + b
		} else {
			s = fmt.Sprintf("%d%s", (i+1)%10, it.icon)
			if hot && badge != "" {
				s += stBadge.Render(clip(badge, inner-2))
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

// footer is the status line and the current view's keys.
func (m *tuiModel) footer(W int) []string {
	st := stCream.Render(" " + hive.Clean(m.status, 400))
	hm := help.New()
	hm.Width = W - 1
	hm.ShortSeparator = " · "
	hm.Styles.ShortKey = stGold
	hm.Styles.ShortDesc = stDim
	hm.Styles.ShortSeparator = stFaint
	hm.Ellipsis = "…"
	return []string{fit(st, W), fit(" "+hm.ShortHelpView(m.bindings()), W)}
}

func kb(k, desc string) key.Binding { return key.NewBinding(key.WithKeys(k), key.WithHelp(k, desc)) }

// bindings: the footer's keys for the current view.
func (m *tuiModel) bindings() []key.Binding {
	if m.modal != nil {
		return []key.Binding{kb("⏎", "ok"), kb("esc", "cancel"), kb("tab", "next field")}
	}
	if m.typing() {
		return []key.Binding{kb("⏎", "send"), kb("esc", "cancel")}
	}
	tail := []key.Binding{kb("a", "hire"), kb(":", "actions"), kb("?", "help"), kb("q", "close")}
	var b []key.Binding
	switch m.nav {
	case navAgents:
		b = []key.Binding{kb("⏎", "focus"), kb("m", "message"), kb("t", "steer"), kb("h", "halt"), kb("r", "restart"), kb("i", "inbox"), kb("f", "fire")}
	case navActivity:
		b = []key.Binding{kb("⏎", "focus agent"), kb("m", "message it")}
	case navConvs:
		b = []key.Binding{kb("⏎", "read"), kb("r", "reply"), kb("←", "back")}
	case navTasks:
		b = []key.Binding{kb("←→", "column"), kb("↑↓", "card"), kb("⏎", "details")}
	case navDelivs:
		b = []key.Binding{kb("⏎", "open"), kb("o", "system app"), kb("d", "folder")}
	case navHires:
		b = []key.Binding{kb("y", "approve"), kb("n", "reject"), kb("e", "edit"), kb("Y", "approve all")}
	case navCost:
		b = []key.Binding{kb("⏎", "go to agent"), kb("h", "halt")}
	case navMemory:
		b = []key.Binding{kb("/", "search"), kb("⏎", "read")}
	case navConns:
		b = []key.Binding{kb("n", "add"), kb("d", "remove")}
	case navSkills:
		b = []key.Binding{kb("n", "add"), kb("e", "agents"), kb("d", "remove"), kb("⏎", "read")}
	}
	return append(append([]key.Binding{kb("1-9", "views")}, b...), tail...)
}

func (m *tuiModel) mainView(x0, y0, w, h int) []string {
	var out []string
	switch m.nav {
	case navActivity:
		out = m.viewActivity(x0, y0, w, h)
	case navConvs:
		out = m.viewConvs(x0, y0, w, h)
	case navTasks:
		out = m.viewTasks(x0, y0, w, h)
	case navDelivs:
		out = m.viewDelivs(x0, y0, w, h)
	case navHires:
		out = m.viewHires(x0, y0, w, h)
	case navCost:
		out = m.viewCost(x0, y0, w, h)
	case navMemory:
		out = m.viewMemory(x0, y0, w, h)
	case navConns:
		out = m.viewConns(x0, y0, w, h)
	case navSkills:
		out = m.viewSkills(x0, y0, w, h)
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
	name := hive.Clean(r.Name, 32)
	a := m.av(r.Name, r.Role, r.Engine)
	if r.God {
		name += " ★"
	}
	nameS := avatarFg(a.Color).Bold(true).Render(clip(name, c.name-1))
	state := rowState(r)
	doing := stDim.Render(hive.Clean(r.Task, 200))
	if d := m.d.Now[r.Name].doing(m.clock); d != "" && r.Live {
		doing = fg(colWorking).Render("▸ " + hive.Clean(d, 200))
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
	rows := m.d.Rows
	rw, dw, rh, dh := w, 0, h, 0
	side := w >= 104
	if side {
		dw = clampInt(w*40/100, 42, 64)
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
		body = append(body, "", stDim.Render("  No agents yet."), stDim.Render("  o starts the orchestrator · a hires an agent"))
		bl, zs := flowButtons([]btnSpec{{"o", "Orchestrator", "g:o", true}, {"a", "Hire", "g:a", false}}, cw)
		m.addZones(x0+2, y0+1+len(body), zs)
		body = append(body, bl...)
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
		body = append(body, stGold.Render("Latest for you")+stFaint.Render("  (click: Conversations)"))
		if len(m.d.Notes) == 0 {
			body = append(body, stDim.Render("  nothing yet; the agents answer your chat in their own pane"))
		}
		for i := len(m.d.Notes) - 1; i >= 0 && len(body) < rh-2; i-- {
			nt := m.d.Notes[i]
			role, eng := m.roleOf(nt.From)
			m.z.add(x0+1, y0+1+len(body), rw-2, 1, "nav:2")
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
	name := hive.Clean(r.Name, 32)
	if r.God {
		name += " ★ orchestrator"
	}
	doing := ""
	if d := n.doing(m.clock); d != "" {
		doing = fg(colWorking).Render("▸ " + hive.Clean(d, 200))
	} else if !n.ToolAt.IsZero() && n.Tool != "" {
		doing = stDim.Render("last " + hive.Clean(n.Tool, 40) + " " + ago(n.ToolAt, m.clock))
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
	}
	ci := m.d.Costs[r.Name]
	cost := stGold.Render(fmt.Sprintf("$%.2f", ci.Today)) + stDim.Render(fmt.Sprintf(" today · $%.2f total", ci.Total))
	if ci.State != "" {
		cost += " " + fg(colBlocked).Render(ci.State+" "+hive.Clean(ci.Reason, 80))
	}
	body = append(body, kv("Cost", cost, lw))
	inbox := fmt.Sprintf("%d unread", r.Unread)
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
			return fg(colPeach).Render("→ "+hive.Clean(mm.To, 32)) + " " + hive.Clean(mm.Subject, 200) + stFaint.Render(" · "+ago(mm.At, m.clock))
		}
		return fg(colThinking).Render("← "+hive.Clean(mm.From, 32)) + " " + hive.Clean(mm.Subject, 200) + stFaint.Render(" · "+ago(mm.At, m.clock))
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
		{"h", halt, "btn:h", false}, {"r", "Restart", "btn:r", false}, {"i", "Inbox", "btn:i", false}, {"f", "Fire", "btn:f", false}}, cw)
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
		for _, l := range wrapText(hive.Clean(it.Agent, 32)+" · "+kindMark(it.Kind)+" · "+ago(it.At, m.clock)+": "+hive.Clean(it.Detail, 600), cw, 2) {
			body = append(body, l)
		}
	}
	m.z.add(x0, y0, w, h, "scroll:list")
	return panel(fmt.Sprintf("Activity · %d events", len(m.d.Feed)), w, h, body, true, 1)
}

// ---- Conversations ----

func threadPill(s string) string {
	c := colInk500
	switch s {
	case "open":
		c = colWorking
	case "answered":
		c = colSuccess
	}
	if noColor() {
		return "[" + s + "]"
	}
	return lipgloss.NewStyle().Foreground(c).Bold(true).Render("● " + s)
}

func (m *tuiModel) viewConvs(x0, y0, w, h int) []string {
	wide := w >= 90
	lw := w
	if wide {
		lw = clampInt(w*38/100, 32, 60)
	}
	if !wide && m.convOpen {
		return m.threadPanel(x0, y0, w, h, true)
	}
	cw := lw - 4
	var body []string
	room := (h - 2) / 2
	sel := m.sel[navConvs]
	top := listTop(sel, len(m.d.Threads), room)
	if len(m.d.Threads) == 0 {
		body = append(body, stDim.Render("(no conversations yet)"))
	}
	for i := top; i < min(top+room, len(m.d.Threads)); i++ {
		t := m.d.Threads[i]
		star := " "
		if t.WithUser {
			star = stGold.Render("★")
		}
		l1 := star + " " + stBold.Render(hive.Clean(orDefaultStr(t.Subject, "(no subject)"), 200))
		l2 := "  " + fit(threadPill(t.Status), 11) + stDim.Render(hive.Clean(t.who(), 80)+fmt.Sprintf(" · %d · %s", len(t.Msgs), ago(t.Last, m.clock)))
		if i == sel {
			l1, l2 = selLine("  "+hive.Clean(orDefaultStr(t.Subject, "(no subject)"), 200), cw), stSel.Render(fit(ansiStrip(l2), cw))
		}
		m.z.add(x0+1, y0+1+len(body), lw-2, 2, "thread:"+itoa(i))
		body = append(body, l1, l2)
	}
	m.z.add(x0, y0, lw, h, "scroll:list")
	open := 0
	for _, t := range m.d.Threads {
		if t.Status == "open" {
			open++
		}
	}
	list := panel(fmt.Sprintf("Conversations · %d · %d open", len(m.d.Threads), open), lw, h, body, !m.convOpen || !wide, 1)
	if !wide {
		return list
	}
	return hjoin(list, m.threadPanel(x0+lw, y0, w-lw, h, m.convOpen))
}

// threadLines are a thread's message bubbles.
func (m *tuiModel) threadLines(t thread, cw int) []string {
	var lines []string
	for i, msg := range t.Msgs {
		if i > 0 {
			lines = append(lines, "")
		}
		at, _ := time.Parse(time.RFC3339Nano, msg.CreatedAt)
		role, eng := m.roleOf(msg.From)
		a := m.av(msg.From, role, eng)
		col := avatarFg(a.Color)
		from := hive.Clean(msg.From, 32)
		indent := ""
		if msg.From == "human" {
			from, col, indent = "you", fg(colGold), "    "
		}
		head := indent + m.glyph(msg.From, role, eng) + col.Bold(true).Render(from) + stDim.Render(" → "+hive.Clean(msg.To, 32)) + "  " +
			fg(colThinking).Render(hive.Clean(msg.Act, 12)) + stFaint.Render(" · "+ago(at, m.clock))
		if msg.RequiresReply {
			head += stGold.Render(" · expects a reply")
		}
		lines = append(lines, head)
		bar := indent + col.Render("┃ ")
		if s := hive.Clean(msg.Subject, 400); s != "" && (i == 0 || msg.Subject != t.Msgs[i-1].Subject) {
			for _, l := range wrapText(s, cw-2-len(indent), 0) {
				lines = append(lines, bar+stBold.Render(l))
			}
		}
		for _, bl := range strings.Split(msg.Body, "\n") {
			for _, l := range wrapText(hive.Clean(bl, 4000), cw-2-len(indent), 0) {
				lines = append(lines, bar+l)
			}
		}
	}
	return lines
}

func (m *tuiModel) threadPanel(x0, y0, w, h int, active bool) []string {
	cw := w - 4
	sel := m.sel[navConvs]
	if sel >= len(m.d.Threads) {
		return panel("Thread", w, h, []string{stDim.Render("Pick a conversation.")}, false, 1)
	}
	t := m.d.Threads[sel]
	lines := m.threadLines(t, cw)
	btns, zs := flowButtons([]btnSpec{{"r", "Reply", "rbtn:r", true}, {"←", "Back", "rbtn:back", false}}, cw)
	foot := []string{stFaint.Render(strings.Repeat("─", cw))}
	if m.replying {
		m.reply.Width = cw - 4
		foot = append(foot, m.reply.View())
	} else {
		foot = append(foot, btns...)
	}
	room := h - 2 - len(foot)
	top := m.convTop
	if top < 0 || top > max(len(lines)-room, 0) {
		top = max(len(lines)-room, 0)
	}
	var body []string
	for i := top; i < min(top+room, len(lines)); i++ {
		body = append(body, lines[i])
	}
	for len(body) < room {
		body = append(body, "")
	}
	fy := y0 + 1 + len(body) + 1
	if m.replying {
		m.z.add(x0+1, fy, w-2, 1, "reply")
	} else {
		m.addZones(x0+2, fy, zs)
	}
	m.z.add(x0, y0, w, h-len(foot)-1, "scroll:reader")
	body = append(body, foot...)
	title := hive.Clean(orDefaultStr(t.Subject, t.ID), 120) + " · " + t.Status
	return panel(title, w, h, body, active, 1)
}

// ---- Tasks ----

var kanbanColors = [4]lipgloss.TerminalColor{colWorking, colBlocked, colThinking, colSuccess}

func (m *tuiModel) viewTasks(x0, y0, w, h int) []string {
	cols := m.kanban()
	if len(m.d.Tasks) == 0 {
		return panel("Tasks", w, h, []string{stDim.Render("(no task cards in tasks.json: the orchestrator writes them)")}, true, 1)
	}
	var blocks [][]string
	x := x0
	for ci := 0; ci < 4; ci++ {
		cwid := w / 4
		if ci == 3 {
			cwid = w - 3*(w/4)
		}
		inner := cwid - 4
		cards := cols[ci]
		per := 4
		room := max((h-2+1)/per, 1)
		top := listTop(m.taskRow[ci], len(cards), room)
		var body []string
		for i := top; i < min(top+room, len(cards)); i++ {
			c := cards[i]
			bar := lipgloss.NewStyle().Foreground(kanbanColors[ci]).Render("▌")
			tl := wrapText(hive.Clean(orDefaultStr(c.Title, c.ID), 300), inner-1, 2)
			for len(tl) < 2 {
				tl = append(tl, "")
			}
			meta := "@" + hive.Clean(orDefaultStr(c.Assignee, "nobody"), 32)
			if c.Priority != "" {
				meta += " · " + hive.Clean(c.Priority, 8)
			}
			if c.ID != "" {
				meta += " · #" + hive.Clean(c.ID, 12)
			}
			card := []string{bar + stBold.Render(tl[0]), bar + tl[1], bar + stFaint.Render(meta)}
			if ci == m.taskCol && i == m.taskRow[ci] {
				for j := range card {
					plain := ansiStrip(card[j])
					if noColor() {
						plain = "▶" + strings.TrimPrefix(plain, "▌")
					}
					card[j] = stSel.Render(fit(plain, inner))
				}
			}
			m.z.add(x+1, y0+1+len(body), cwid-2, 3, "card:"+itoa(ci)+":"+itoa(i))
			body = append(body, card...)
			body = append(body, "")
		}
		if len(cards) == 0 {
			body = append(body, stFaint.Render("(none)"))
		}
		m.z.add(x, y0, cwid, h, "scroll:col:"+itoa(ci))
		blocks = append(blocks, panel(fmt.Sprintf("%s · %d", kanbanNames[ci], len(cards)), cwid, h, body, ci == m.taskCol, 1))
		x += cwid
	}
	return hjoin(blocks...)
}

// ---- Deliverables ----

func (m *tuiModel) viewDelivs(x0, y0, w, h int) []string {
	side := w >= 90
	lw, lh := w, h
	if side {
		lw = clampInt(w*42/100, 30, 64)
	} else {
		lh = max(min(len(m.d.Delivs)+2, h/2), 4)
	}
	cw := lw - 4
	sel := m.sel[navDelivs]
	room := lh - 2
	top := listTop(sel, len(m.d.Delivs), room)
	var body []string
	if len(m.d.Delivs) == 0 {
		body = append(body, stDim.Render("(nothing in research/ yet)"))
	}
	for i := top; i < min(top+room, len(m.d.Delivs)); i++ {
		d := m.d.Delivs[i]
		line := "  " + stFaint.Render(fit(ago(d.ModTime, m.clock), 10)) + stDim.Render(fit(humanSize(d.Size), 7)) + hive.Clean(d.Rel, 400)
		if i == sel {
			line = selLine(line, cw)
		}
		m.z.add(x0+1, y0+1+len(body), lw-2, 1, "deliv:"+itoa(i))
		body = append(body, line)
	}
	m.z.add(x0, y0, lw, lh, "scroll:list")
	list := panel(fmt.Sprintf("Deliverables · %d (research/)", len(m.d.Delivs)), lw, lh, body, true, 1)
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
	sel := m.sel[navDelivs]
	if sel >= len(m.d.Delivs) || h < 3 {
		return panel("Preview", w, h, nil, false, 1)
	}
	cw := w - 4
	d := m.d.Delivs[sel]
	btns, zs := flowButtons([]btnSpec{{"⏎", "Open", "dbtn:enter", true}, {"o", "System app", "dbtn:o", false}, {"d", "Folder", "dbtn:d", false}}, cw)
	body := []string{stDim.Render(clip(humanSize(d.Size)+" · "+ago(d.ModTime, m.clock)+" · "+hive.Clean(d.Path, 400), cw)), ""}
	room := h - 2 - len(btns) - 1
	for _, l := range m.previews[d.Path] {
		if len(body) >= room {
			break
		}
		body = append(body, l)
	}
	for len(body) < room {
		body = append(body, "")
	}
	body = body[:max(room, 0)]
	body = append(body, "")
	m.addZones(x0+2, y0+1+len(body), zs)
	body = append(body, btns...)
	return panel(hive.Clean(d.Rel, 200), w, h, body, false, 1)
}

// ---- Hires ----

func (m *tuiModel) viewHires(x0, y0, w, h int) []string {
	cw := w - 4
	var body []string
	foot, fzs := flowButtons([]btnSpec{{"Y", "Approve all", "hdr:approveall", true}, {"a", "Hire someone", "g:a", false}}, cw)
	if len(m.d.Hires) == 0 {
		body = append(body, stDim.Render("No hire requests waiting. Agents ask through hire_request; you approve them here."))
	}
	sel := m.sel[navHires]
	per := 5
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
		m.z.add(x0+1, y, w-2, 3, "hire:"+itoa(i))
		body = append(body,
			mark+m.glyph(p.Name, p.Role, engine)+stBold.Render(hive.Clean(p.Name, 32))+stDim.Render("  requested by "+hive.Clean(p.From, 32)+" "+hive.Clean(p.RequestedAt, 20)),
			"    "+kv("Role", hive.Clean(orDefaultStr(p.Role, "agent"), 200), 8)+stFaint.Render("  ·  ")+kv("Engine ", fg(colThinking).Render(hive.Clean(engine, 40)), 0),
			"    "+kv("Folder", hive.Clean(orDefaultStr(p.Cwd, "(office project)"), 300), 8)+stFaint.Render("  ·  worktree "+wt))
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
	barW := max(cw-4-nameW-10-10-22, 4)
	body := []string{
		stGold.Render(fmt.Sprintf("$%.2f", m.d.todayUSD())) + stDim.Render(fmt.Sprintf(" today across %d agent(s) · the breaker halts an agent over its budget; a usage limit waits for its reset", len(m.d.Rows))),
		"",
		stFaint.Render("  " + fit("AGENT", nameW+2) + fit("TODAY", 10) + fit("TOTAL", 10) + fit("", barW+2) + "STATE"),
	}
	sel := m.sel[navCost]
	room := h - 2 - len(body)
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
	m.z.add(x0, y0, w, h, "scroll:list")
	return panel("Cost / Limits", w, h, body, true, 1)
}

// ---- Memory ----

func (m *tuiModel) viewMemory(x0, y0, w, h int) []string {
	cw := w - 4
	m.memIn.Width = cw - 4
	body := []string{m.memIn.View(), stFaint.Render(strings.Repeat("─", cw))}
	m.z.add(x0+1, y0+1, w-2, 1, "mem:input")
	switch {
	case m.memErr != "":
		body = append(body, fg(colBlocked).Render(hive.Clean(m.memErr, 300)))
	case !m.memLoaded:
		body = append(body, stDim.Render("loading…"))
	default:
		q := strings.TrimSpace(m.memIn.Value())
		what := fmt.Sprintf("newest %d of %d memories", len(m.memItems), m.memTotal)
		if q != "" {
			what = fmt.Sprintf("%d match(es) for “%s”", len(m.memItems), hive.Clean(q, 60))
		}
		body = append(body, memBadge(m.memMode)+" "+stDim.Render(clip(what+" · "+m.memLabel, max(cw-12, 10))))
		if m.memNote != "" {
			body = append(body, fg(colBlocked).Render(clip("semantic search failed: "+hive.Clean(m.memNote, 200), cw)))
		}
		if len(m.memItems) == 0 {
			body = append(body, stDim.Render("(nothing remembered matches)"))
		}
	}
	sel := m.sel[navMemory]
	room := h - 2 - len(body)
	top := listTop(sel, len(m.memItems), room)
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
			stDim.Render(fit(hive.Clean(src, 120), 22)) + hive.Clean(txt, 400)
		if i == sel {
			line = selLine(line, cw)
		}
		m.z.add(x0+1, y0+1+len(body), w-2, 1, "memitem:"+itoa(i))
		body = append(body, line)
	}
	m.z.add(x0, y0+2, w, h-2, "scroll:list")
	title := "Shared memory"
	if m.memMode != "" {
		title += " · " + m.memMode
	}
	return panel(title, w, h, body, true, 1)
}

// memBadge is the search mode: semantic (MemPalace) or keyword (FTS5).
func memBadge(mode string) string {
	if mode == memory.ModeSemantic {
		return stGold.Render("[semantic]")
	}
	return stDim.Render("[keyword]")
}

// ---- Connectors ----

func (m *tuiModel) viewConns(x0, y0, w, h int) []string {
	cw := w - 4
	ids := office.ConnectorIDs(m.d.Conns)
	btns, zs := flowButtons([]btnSpec{{"n", "Add", "cbtn:n", true}, {"d", "Remove", "cbtn:d", false}}, cw)
	body := []string{stDim.Render(clip("External MCP servers for the agents; they get them on their next start.", cw)), ""}
	if len(ids) == 0 {
		body = append(body, stDim.Render("No connectors yet: n adds one (a command or an https URL)."))
	}
	sel := m.sel[navConns]
	room := h - 2 - len(body) - len(btns) - 1
	top := listTop(sel, len(ids), room)
	for i := top; i < min(top+room, len(ids)); i++ {
		c := m.d.Conns[ids[i]]
		who := "everyone"
		if len(c.Agents) > 0 {
			who = strings.Join(c.Agents, ",")
		}
		target := c.URL
		if target == "" {
			target = strings.Join(append([]string{c.Command}, c.Args...), " ")
		}
		line := "  " + stGold.Render(fit(hive.Clean(ids[i], 32), 16)) + stDim.Render(fit(hive.Clean(who, 60), 16)) + hive.Clean(target, 300)
		if i == sel {
			line = selLine(line, cw)
		}
		m.z.add(x0+1, y0+1+len(body), w-2, 1, "conn:"+itoa(i))
		body = append(body, line)
	}
	for len(body) < h-2-len(btns)-1 {
		body = append(body, "")
	}
	body = append(body, "")
	m.addZones(x0+2, y0+1+len(body), zs)
	body = append(body, btns...)
	return panel(fmt.Sprintf("Connectors · %d", len(ids)), w, h, body, true, 1)
}
