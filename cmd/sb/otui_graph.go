package main

// The Agents view's graph (v): every agent a node on a canvas, the
// orchestrator in the middle and the rest on a ring around it; an edge
// for the mail between two of them, its arrows saying who wrote to whom
// and how often. Each node shows the agent's name, state and task; the
// selected one's mail fills the panel beside.

import (
	"fmt"
	"math"
	"sort"
	"strings"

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

// canvas is a grid of cells: braille dots for the edges, text over them.
type canvas struct {
	w, h   int
	dots   [][]uint8
	dotSt  [][]int
	txt    [][]rune // 0: none; -1: the right half of a wide rune
	txtSt  [][]int
	styles []lipgloss.Style
}

func newCanvas(w, h int) *canvas {
	c := &canvas{w: w, h: h, styles: []lipgloss.Style{lipgloss.NewStyle()}}
	for y := 0; y < h; y++ {
		c.dots = append(c.dots, make([]uint8, w))
		c.dotSt = append(c.dotSt, make([]int, w))
		c.txt = append(c.txt, make([]rune, w))
		c.txtSt = append(c.txtSt, make([]int, w))
	}
	return c
}

// style registers a style; its index is what cells carry.
func (c *canvas) style(s lipgloss.Style) int {
	c.styles = append(c.styles, s)
	return len(c.styles) - 1
}

var brailleBit = [2][4]uint8{{0x01, 0x02, 0x04, 0x40}, {0x08, 0x10, 0x20, 0x80}}

// dot sets one braille dot (2 x 4 per cell).
func (c *canvas) dot(px, py, st int) {
	x, y := px/2, py/4
	if px < 0 || py < 0 || x >= c.w || y >= c.h {
		return
	}
	c.dots[y][x] |= brailleBit[px%2][py%4]
	c.dotSt[y][x] = st
}

// line draws dots from one cell's centre to another's.
func (c *canvas) line(x0, y0, x1, y1, st int) {
	px0, py0, px1, py1 := x0*2+1, y0*4+2, x1*2+1, y1*4+2
	dx, dy := abs(px1-px0), -abs(py1-py0)
	sx, sy := 1, 1
	if px0 > px1 {
		sx = -1
	}
	if py0 > py1 {
		sy = -1
	}
	e := dx + dy
	for {
		c.dot(px0, py0, st)
		if px0 == px1 && py0 == py1 {
			return
		}
		if e2 := 2 * e; e2 >= dy {
			e += dy
			px0 += sx
		} else {
			e += dx
			py0 += sy
		}
	}
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// text writes plain text at a cell (cut at the edge).
func (c *canvas) text(x, y int, s string, st int) {
	if y < 0 || y >= c.h {
		return
	}
	for _, r := range s {
		rw := ansi.StringWidth(string(r))
		if rw < 1 {
			continue
		}
		if x >= 0 && x+rw <= c.w {
			c.txt[y][x], c.txtSt[y][x] = r, st
			if rw == 2 {
				c.txt[y][x+1], c.txtSt[y][x+1] = -1, st
			}
		}
		x += rw
	}
}

// lines renders the canvas, one styled string a row.
func (c *canvas) lines() []string {
	out := make([]string, c.h)
	for y := 0; y < c.h; y++ {
		var b strings.Builder
		run, runSt := []rune{}, 0
		flush := func() {
			if len(run) > 0 {
				if runSt == 0 {
					b.WriteString(string(run))
				} else {
					b.WriteString(c.styles[runSt].Render(string(run)))
				}
			}
			run = run[:0]
		}
		for x := 0; x < c.w; x++ {
			r, st := ' ', 0
			switch {
			case c.txt[y][x] == -1:
				continue
			case c.txt[y][x] != 0:
				r, st = c.txt[y][x], c.txtSt[y][x]
			case c.dots[y][x] != 0:
				r, st = rune(0x2800+int(c.dots[y][x])), c.dotSt[y][x]
			}
			if st != runSt {
				flush()
				runSt = st
			}
			run = append(run, r)
		}
		flush()
		out[y] = b.String()
	}
	return out
}

// arrowFor is the arrow pointing along a direction in cells (a cell is
// about twice as tall as wide).
func arrowFor(dx, dy float64) string {
	a := math.Atan2(dy*2, dx) // screen y grows down
	i := int(math.Round(a/(math.Pi/4))+8) % 8
	return []string{"→", "↘", "↓", "↙", "←", "↖", "↑", "↗"}[i]
}

// graphNode is one node on the canvas.
type graphNode struct {
	name, label, state, task string
	row                      int // index in m.d.Rows; -1 for the human
	god                      bool
	x, y                     int
}

// graphNodes: the agents, and the human when it has mail with them.
func (m *tuiModel) graphNodes() ([]graphNode, []mailPair) {
	set := map[string]bool{}
	var nodes []graphNode
	for i, r := range m.d.Rows {
		set[r.Name] = true
		task := r.Task
		if d := m.d.Now[r.Name].doing(m.clock); d != "" && r.Live && task == "" {
			task = d
		}
		nodes = append(nodes, graphNode{name: r.Name, label: orDefaultStr(r.Display, r.Name), state: rowState(r), task: task, row: i, god: r.God})
	}
	set["human"] = true
	pairs := mailPairs(m.d.Mail, set)
	for _, p := range pairs {
		if p.a == "human" || p.b == "human" {
			nodes = append(nodes, graphNode{name: "human", label: "you", state: "human", row: -1})
			break
		}
	}
	sort.SliceStable(pairs, func(i, j int) bool { return pairs[i].ab+pairs[i].ba < pairs[j].ab+pairs[j].ba })
	return nodes, pairs
}

// layoutGraph places the nodes: the orchestrator in the middle, the rest
// on an ellipse; lw and lh are a label's size.
func layoutGraph(nodes []graphNode, w, h, lw, lh int) {
	cx, cy := w/2, h/2
	var ring []int
	centre := -1
	for i, n := range nodes {
		if n.god && centre < 0 && len(nodes) > 1 {
			centre = i
			continue
		}
		ring = append(ring, i)
	}
	if centre >= 0 {
		nodes[centre].x, nodes[centre].y = cx, cy
	}
	if len(ring) == 1 && centre < 0 {
		nodes[ring[0]].x, nodes[ring[0]].y = cx, cy
		return
	}
	rx := float64(max(w/2-lw/2-1, 1))
	ry := float64(max(h/2-(lh+1)/2, 1))
	for k, i := range ring {
		a := -math.Pi/2 + 2*math.Pi*float64(k)/float64(len(ring))
		nodes[i].x = cx + int(math.Round(rx*math.Cos(a)))
		nodes[i].y = cy + int(math.Round(ry*math.Sin(a)))
	}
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

// viewGraph draws the graph and the selected agent's mail.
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
	lh := 3
	if ch < 14 || len(nodes) > 12 {
		lh = 1
	}
	lw := clampInt(cw/6, 8, 22) // room for the task too
	for _, n := range nodes {
		lw = max(lw, min(vw(hive.Clean(n.label, 32))+3, 22))
	}
	lw = min(lw, max(cw/3, 8))
	var body []string
	if cw >= 10 && ch >= 3 {
		layoutGraph(nodes, cw, ch, lw+2, lh)
		cv := newCanvas(cw, ch)
		pos := map[string]*graphNode{}
		for i := range nodes {
			pos[nodes[i].name] = &nodes[i]
		}
		total := 0
		for _, p := range pairs {
			a, b := pos[p.a], pos[p.b]
			total += p.ab + p.ba
			isSel := p.a == sel || p.b == sel
			st := cv.style(edgeStyle(p.ab+p.ba, isSel))
			cv.line(a.x, a.y, b.x, b.y, st)
			mark := func(from, to *graphNode, n int) {
				if n == 0 {
					return
				}
				dx, dy := float64(to.x-from.x), float64(to.y-from.y)
				t := 0.62
				s := arrowFor(dx, dy) + itoa(n)
				cv.text(from.x+int(math.Round(dx*t))-vw(s)/2, from.y+int(math.Round(dy*t)), s, st)
			}
			mark(a, b, p.ab)
			mark(b, a, p.ba)
		}
		for _, n := range nodes {
			ls := m.nodeLabel(n, lw, lh, n.name == sel)
			lx, ly := n.x-(lw+2)/2, n.y-lh/2
			for i, l := range ls {
				cv.text(lx, ly+i, l.text, cv.style(l.st))
			}
			if n.row >= 0 {
				m.z.add(x0+1+max(lx, 0), y0+1+max(ly, 0), lw+2, lh, "agent:"+itoa(n.row))
			}
		}
		body = cv.lines()
		legend := fmt.Sprintf("%d messages · arrows: who wrote to whom, how many · gold: the selected agent's", total)
		if len(pairs) == 0 {
			legend = "no mail between agents yet: edges appear as they write to each other"
		}
		body = append(body, stFaint.Render(clip(legend, cw)))
	}
	g := panel(fmt.Sprintf("Graph · %d agents", len(m.d.Rows)), gw, gh, body, true, 0)
	if sw == 0 && sh == 0 {
		return g
	}
	if side {
		return hjoin(g, m.graphMailPanel(sel, sw, h))
	}
	return append(g, m.graphMailPanel(sel, w, sh)...)
}

type styledText struct {
	text string
	st   lipgloss.Style
}

// nodeLabel: name, state and task, each padded to the label's width.
func (m *tuiModel) nodeLabel(n graphNode, lw, lh int, sel bool) []styledText {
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
	pad := func(s string) string { return " " + ansi.Strip(fit(s, lw)) + " " }
	out := []styledText{{pad("● " + name), nameSt}}
	if lh >= 3 {
		task := hive.Clean(n.task, 200)
		if task == "" {
			task = "no task"
		}
		out = append(out, styledText{pad(n.state), fg(stateCol)}, styledText{pad("▸ " + task), stDim})
	}
	if sel {
		for i := range out {
			out[i].st = stSel
			if noColor() && i == 0 {
				out[i].text = "▶" + out[i].text[1:]
			}
		}
	} else if lh < 3 {
		out[0].st = nameSt
	}
	return out
}

// graphMailPanel: the selected agent's mail, with whom and the newest.
func (m *tuiModel) graphMailPanel(name string, w, h int) []string {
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
