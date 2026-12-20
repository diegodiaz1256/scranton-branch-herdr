package main

// The Agents view's graph (v): every agent a node on a canvas, the
// orchestrator in the middle and the rest on a ring around it; an edge
// for the mail between two of them, its arrows saying who wrote to whom
// and how often. Each node shows the agent's name, state and task; the
// selected one's mail fills the panel beside.

import (
	"fmt"
	"sort"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"scranton-branch-herdr/internal/hive"
)

// mailPair counts the messages between two nodes, each way (a < b).
type mailPair struct {
	a, b   string
	ab, ba int
}

// mailRecipients: who a message went to among the nodes (its To, or
// whoever it was delivered to when it went to many).
func mailRecipients(mm logMsg, nodes map[string]bool) []string {
	if nodes[mm.To] {
		return []string{mm.To}
	}
	var out []string
	for _, d := range mm.Delivered {
		if nodes[d] && d != mm.From {
			out = append(out, d)
		}
	}
	return out
}

// mailPairs: the edges of the graph, from the routed mail.
func mailPairs(msgs []logMsg, nodes map[string]bool) []mailPair {
	idx := map[[2]string]int{}
	var out []mailPair
	for _, mm := range msgs {
		if !nodes[mm.From] {
			continue
		}
		for _, to := range mailRecipients(mm, nodes) {
			if to == mm.From {
				continue
			}
			a, b := mm.From, to
			if b < a {
				a, b = b, a
			}
			k := [2]string{a, b}
			i, ok := idx[k]
			if !ok {
				i = len(out)
				idx[k] = i
				out = append(out, mailPair{a: a, b: b})
			}
			if mm.From == a {
				out[i].ab++
			} else {
				out[i].ba++
			}
		}
	}
	return out
}

type graphNode struct {
	name, label, state, task string
	row                      int // index in m.d.Rows; -1 for the human
	god                      bool
	rank                     int // you 0, god 1, agents 2, temps under their boss
	tasks                    int // open tasks it has
}

// graphNodes: the agents, and the human when it has mail with them.
func (m *tuiModel) graphNodes() ([]graphNode, []mailPair) {
	set := map[string]bool{}
	boss := map[string]string{}
	for _, t := range m.d.Temps {
		boss[t.Name] = t.Boss
	}
	open := map[string]int{}
	for _, c := range m.d.Tasks {
		if kanbanCol(c.Status) != 3 && c.Assignee != "" {
			open[c.Assignee]++
		}
	}
	var nodes []graphNode
	for i, r := range m.d.Rows {
		set[r.Name] = true
		task := r.Task
		if d := m.d.Now[r.Name].doing(m.clock); d != "" && r.Live && task == "" {
			task = d
		}
		rank := 2
		if r.God {
			rank = 1
		}
		nodes = append(nodes, graphNode{name: r.Name, label: orDefaultStr(r.Display, r.Name), state: rowState(r), task: task, row: i, god: r.God, rank: rank, tasks: open[r.Name]})
	}
	// A temp hangs under its boss (one level down).
	for i := range nodes {
		if b, ok := boss[nodes[i].name]; ok {
			nodes[i].rank = 3
			for _, o := range nodes {
				if o.name == b {
					nodes[i].rank = o.rank + 1
				}
			}
		}
	}
	set["human"] = true
	pairs := mailPairs(m.d.Mail, set)
	for _, p := range pairs {
		if p.a == "human" || p.b == "human" {
			nodes = append(nodes, graphNode{name: "human", label: "you", state: "human", row: -1, rank: 0})
			break
		}
	}
	sort.SliceStable(pairs, func(i, j int) bool { return pairs[i].ab+pairs[i].ba < pairs[j].ab+pairs[j].ba })
	return nodes, pairs
}

// edgeStyle: the more mail, the brighter; the selected node's in gold.
func edgeStyle(n int, sel bool) lipgloss.Style {
	switch {
	case sel:
		return fg(colGold).Bold(true)
	case n >= 10:
		return stCream
	case n >= 3:
		return fg(colInk300)
	}
	return fg(colInk500)
}

// viewGraph draws the office as a diagram (you, god, its agents, their
// temps; an edge for the mail between two of them, with how many each
// way by each end) and the selected agent's tasks and mail beside.
func (m *tuiModel) viewGraph(x0, y0, w, h int) []string {
	gw, gh, sw, sh := w, h, 0, 0
	side := w >= 100
	if side {
		sw = clampInt(w*32/100, 34, 56)
		gw = w - sw
	} else if h >= 20 {
		sh = clampInt(h*35/100, 7, 14)
		gh = h - sh
	}
	nodes, pairs := m.graphNodes()
	sel := ""
	if r := m.selRow(); r != nil {
		sel = r.Name
	}
	cw, ch := gw-2, gh-3 // the last inner row is the legend
	var body []string
	if cw >= 12 && ch >= 3 {
		full := len(nodes) <= 12 && ch >= 14
		lw := 14
		for _, n := range nodes {
			room := vw(hive.Clean(n.label, 32)) + 4
			if !full {
				room += vw(n.state) + 3 // name · state on one line
			}
			lw = max(lw, min(room, 26))
		}
		lw = min(lw, max(cw-4, 8))
		var fn []*flowNode
		for _, n := range nodes {
			lines := m.nodeLabel(n, lw, full, n.name == sel)
			border := fg(colInk500)
			if n.name == sel {
				border = fg(colGold).Bold(true)
			} else if n.god {
				border = fg(colInk300)
			}
			fn = append(fn, &flowNode{id: n.name, rank: n.rank, w: lw + 2, h: len(lines) + 2, lines: lines, border: border})
		}
		var fe []*flowEdge
		total := 0
		for _, p := range pairs {
			total += p.ab + p.ba
			isSel := p.a == sel || p.b == sel
			prio := p.ab + p.ba
			if isSel {
				prio = 1 << 20
			}
			fe = append(fe, &flowEdge{a: p.a, b: p.b, inA: p.ba, inB: p.ab, st: edgeStyle(p.ab+p.ba, isSel), prio: prio})
		}
		d := layoutFlow(fn, fe, cw)
		lines := d.render()
		// Follow the selection when it changes; the wheel scrolls freely.
		if sn := d.node(sel); sn != nil && sel != m.gSel {
			if sn.y < m.gOY {
				m.gOY = max(sn.y-1, 0)
			} else if sn.y+sn.h > m.gOY+ch {
				m.gOY = sn.y + sn.h - ch + 1
			}
		}
		m.gSel = sel
		m.gOY = clampInt(m.gOY, 0, max(d.H-ch, 0))
		padL := max((cw-d.W)/2, 0)
		m.gPos = map[int][2]int{}
		for i, n := range nodes {
			if g := d.node(n.name); g != nil && n.row >= 0 {
				m.gPos[n.row] = [2]int{g.x + g.w/2, g.y + g.h/2}
				top, bot := max(g.y, m.gOY), min(g.y+g.h, m.gOY+ch)
				if bot > top {
					m.z.add(x0+1+padL+g.x, y0+1+top-m.gOY, min(g.w, cw-padL-g.x), bot-top, "agent:"+itoa(nodes[i].row))
				}
			}
		}
		m.z.add(x0+1, y0+1, cw, ch, "scroll:graph")
		for i := 0; i < ch; i++ {
			l := ""
			if y := m.gOY + i; y < len(lines) {
				l = strings.Repeat(" ", padL) + lines[y]
			}
			body = append(body, fit(l, cw))
		}
		legend := fmt.Sprintf("%d messages · ▼n ▲n: mail into that box · gold: the selected agent's", total)
		if len(pairs) == 0 {
			legend = "no mail between agents yet: edges appear as they write to each other"
		}
		if d.H > ch {
			legend = fmt.Sprintf("rows %d-%d of %d (wheel) · ", m.gOY+1, min(m.gOY+ch, d.H), d.H) + legend
		}
		body = append(body, stFaint.Render(clip(legend, cw)))
	}
	g := panel(fmt.Sprintf("Graph · %d agents", len(m.d.Rows)), gw, gh, body, true, 0)
	if sw == 0 && sh == 0 {
		return g
	}
	if side {
		return hjoin(g, m.graphMailPanel(sel, x0+gw, y0, sw, h))
	}
	return append(g, m.graphMailPanel(sel, x0, y0+gh, w, sh)...)
}

// graphMove: the arrows go to the nearest agent that way on the diagram.
func (m *tuiModel) graphMove(k string) bool {
	cur, ok := m.gPos[m.sel[navAgents]]
	if !ok {
		return false
	}
	ux, uy := map[string]int{"left": -1, "h": -1, "right": 1, "l": 1}[k], map[string]int{"up": -1, "k": -1, "down": 1, "j": 1}[k]
	best, bestScore := -1, 1<<30
	for row, p := range m.gPos {
		if row == m.sel[navAgents] {
			continue
		}
		ex, ey := p[0]-cur[0], (p[1]-cur[1])*2 // a cell is about twice as tall as wide
		along := ex*ux + ey*uy
		if along <= 0 {
			continue
		}
		if s := along + 2*abs(ex*uy-ey*ux); s < bestScore || (s == bestScore && row < best) {
			best, bestScore = row, s
		}
	}
	if best >= 0 {
		m.sel[navAgents] = best
	}
	return true
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

type styledText struct {
	text string
	st   lipgloss.Style
}

// nodeLabel: name, state, task and open tasks (full), or name and state.
func (m *tuiModel) nodeLabel(n graphNode, lw int, full, sel bool) []styledText {
	stateCol := stateColor(n.state)
	nameSt := stCream.Bold(true)
	if n.row >= 0 {
		r := m.d.Rows[n.row]
		nameSt = avatarFg(m.av(r.Name, r.Role, r.Engine).Color).Bold(true)
	}
	name := hive.Clean(n.label, 32)
	if n.god {
		name += " ★"
	}
	pad := func(s string) string { return " " + ansi.Strip(fit(s, lw-1)) }
	mark := "● "
	if sel && noColor() {
		mark = "▶ "
	}
	if n.row < 0 { // you
		return []styledText{{pad(mark + name), nameSt}}
	}
	if !full {
		return []styledText{{pad(mark + name + " · " + n.state), nameSt}}
	}
	task := hive.Clean(n.task, 200)
	if task == "" {
		task = "no task"
	}
	t := "≡ no tasks"
	if n.tasks > 0 {
		t = "≡ " + plural(n.tasks, "task")
	}
	return []styledText{{pad(mark + name), nameSt}, {pad(n.state), fg(stateCol)}, {pad("▸ " + task), stDim}, {pad(t), stFaint}}
}

// graphTasks: the open tasks of an agent; the orchestrator's include the
// ones nobody has.
func (m *tuiModel) graphTasks(name string, god bool) []taskCard {
	var out []taskCard
	for _, c := range m.d.Tasks {
		if kanbanCol(c.Status) == 3 {
			continue
		}
		if c.Assignee == name || (god && (c.Assignee == "" || c.Assignee == nobody)) {
			out = append(out, c)
		}
	}
	return out
}

// graphMailPanel: the selected agent's open tasks (drag one onto another
// agent to hand it over), then its mail: with whom and the newest.
func (m *tuiModel) graphMailPanel(name string, x0, y0, w, h int) []string {
	cw := w - 4
	r := m.rowByName(name)
	if r == nil {
		return panel("Mail", w, h, []string{stDim.Render("Select an agent: arrows or a click.")}, false, 1)
	}
	task := hive.Clean(r.Task, 300)
	if task == "" {
		task = "no task"
	}
	body := []string{pill(rowState(*r)) + " " + stDim.Render(clip("▸ "+task, max(cw-vw(pill(rowState(*r)))-1, 4)))}
	if ts := m.graphTasks(r.Name, r.God); len(ts) > 0 && h >= 12 {
		body = append(body, "", stGold.Render("Tasks")+stFaint.Render(clip(" · drag onto an agent, or T, to hand over", max(cw-5, 0))))
		room := clampInt(h/3, 2, 8)
		for i, c := range ts {
			if i >= room {
				body = append(body, stFaint.Render(fmt.Sprintf("  +%d more · Tasks view (4)", len(ts)-room)))
				break
			}
			who := ""
			if c.Assignee == "" || c.Assignee == nobody {
				who = " · nobody's"
			}
			st := stCream
			if m.gDrag == c.key() {
				st = stSel
			}
			line := fg(kanbanColors[kanbanCol(c.Status)]).Render("≡ ") + st.Render(clip(hive.Clean(orDefaultStr(c.Title, c.ID), 200), max(cw-14, 6))) + stFaint.Render(" "+statusWord(c.Status)+who)
			body = append(body, clip(line, cw))
			m.z.add(x0+2, y0+1+len(body)-1, cw, 1, "gtask:"+c.key())
		}
	}
	body = append(body, "")
	type peer struct {
		name     string
		out, in_ int
	}
	peers := map[string]*peer{}
	var mine []logMsg
	for _, mm := range m.d.Mail {
		switch {
		case mm.From == name:
			p := peers[mm.To]
			if p == nil {
				p = &peer{name: mm.To}
				peers[mm.To] = p
			}
			p.out++
			mine = append(mine, mm)
		case mm.To == name || containsStr(mm.Delivered, name):
			p := peers[mm.From]
			if p == nil {
				p = &peer{name: mm.From}
				peers[mm.From] = p
			}
			p.in_++
			mine = append(mine, mm)
		}
	}
	var ps []*peer
	sent, recv := 0, 0
	for _, p := range peers {
		ps = append(ps, p)
		sent += p.out
		recv += p.in_
	}
	sort.Slice(ps, func(i, j int) bool {
		if a, b := ps[i].out+ps[i].in_, ps[j].out+ps[j].in_; a != b {
			return a > b
		}
		return ps[i].name < ps[j].name
	})
	body = append(body, stDim.Render(fmt.Sprintf("%d sent · %d received", sent, recv)), "")
	if len(ps) > 0 {
		body = append(body, stGold.Render("With"))
		for i, p := range ps {
			if i >= 6 {
				break
			}
			who := orDefaultStr(p.name, "?")
			if who == "human" {
				who = "you"
			}
			body = append(body, "  "+fit(hive.Clean(who, 32), 16)+fg(colPeach).Render(fmt.Sprintf("→%d ", p.out))+fg(colThinking).Render(fmt.Sprintf("←%d", p.in_)))
		}
		body = append(body, "")
	}
	body = append(body, stGold.Render("Recent"))
	if len(mine) == 0 {
		body = append(body, stDim.Render("  no mail yet"))
	}
	for i := len(mine) - 1; i >= 0 && len(body) < h-2; i-- {
		mm := mine[i]
		var head string
		if mm.From == name {
			head = fg(colPeach).Render("→ " + hive.Clean(mm.To, 32))
		} else {
			head = fg(colThinking).Render("← " + hive.Clean(mm.From, 32))
		}
		body = append(body, clip(head+" "+hive.Clean(mm.Subject, 200)+stFaint.Render(" · "+since(mm.At, m.clock)), cw))
	}
	return panel("Mail · "+hive.Clean(orDefaultStr(r.Display, r.Name), 32), w, h, body, false, 1)
}

// rowAtZone: the agent whose box is under the pointer.
func (m *tuiModel) rowAtZone(x, y int) *manageRow {
	id, ok := strings.CutPrefix(m.z.at(x, y, "agent:"), "agent:")
	if !ok {
		return nil
	}
	if i := atoiSafe(id); i >= 0 && i < len(m.d.Rows) {
		return &m.d.Rows[i]
	}
	return nil
}

// dropTask: a task from the side panel let go over an agent is theirs
// now: the card changes, as from the Tasks view, so the old owner is told
// to stop and the orchestrator to dispatch it to the new one.
func (m *tuiModel) dropTask(x, y int) tea.Cmd {
	key := m.gDrag
	m.gDrag = ""
	r := m.rowAtZone(x, y)
	if r == nil {
		m.status = ""
		return nil
	}
	for _, c := range m.d.Tasks {
		if c.key() != key {
			continue
		}
		if c.Assignee == r.Name {
			m.status = hive.Clean(key, 40) + " is already " + r.Name + "'s"
			return nil
		}
		return m.patchCard(c, map[string]any{c.field("assignee", "owner", "agent"): r.Name}, hive.Clean(key, 40)+" is for "+r.Name)
	}
	return nil
}

// openHandOver: T on the graph: pick one of the agent's tasks, then who
// gets it.
func (m *tuiModel) openHandOver(r manageRow) {
	ts := m.graphTasks(r.Name, r.God)
	if len(ts) == 0 {
		m.status = hive.Clean(orDefaultStr(r.Display, r.Name), 32) + " has no open tasks to hand over"
		return
	}
	var items []menuItem
	for _, c := range ts {
		items = append(items, menuItem{hive.Clean(orDefaultStr(c.Title, c.ID), 60), statusWord(c.Status), func(m *tuiModel) tea.Cmd {
			m.openAssign(c)
			return nil
		}})
	}
	m.modal = newMenu("Hand over which task of "+hive.Clean(orDefaultStr(r.Display, r.Name), 32)+"?", items)
}
