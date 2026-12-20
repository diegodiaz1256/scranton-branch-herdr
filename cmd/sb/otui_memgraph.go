package main

// Memory without a search: the top of what the office knows (the concepts
// that recur most and the notes that tie them together) and the concept
// map, a port of Scranton Branch's MemoryView overview and ConceptGraph
// (src/renderer/src/pro/MemoryView.tsx, src/shared/memoryGraph.ts).

import (
	"fmt"
	"math"
	"sort"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/memory"
)

// Memory views, cycled by v. A search shows its results in any of them
// but the map, which marks the concepts the words name.
const (
	memTop = iota
	memMap
	memNewest
	nMemViews
)

var memViewNames = [nMemViews]string{"Top", "Map", "Newest"}

const (
	memTopConcepts = 12 // concepts in the top view
	memTopNotes    = 30 // notes in the top view
	memMapDocs     = 14 // agents and documents on the map
)

// memGraphState is the corpus as concepts, laid out once per load.
type memGraphState struct {
	view    int
	asked   bool // a load was started
	loaded  bool // one has arrived
	graph   memory.Graph
	docs    map[string]memory.Doc // id → doc, for labels
	top     []memory.TopNote
	nodes   []mapNode // concepts first (graph.Concepts order), then docs
	canvasW int       // the last map's size in cells (the arrows' aspect)
	canvasH int
}

type mapNode struct {
	kind  int // 0 concept, 1 agent, 2 document
	id    string
	label string
	x, y  float64 // 0..1
}

type mapLink struct {
	a, b    int
	w       int
	mention bool
}

// memGraphMsg is a corpus load's result.
type memGraphMsg struct {
	docs  []memory.Doc
	graph memory.Graph
	top   []memory.TopNote
	nodes []mapNode
}

// memGraphCmd reads the office's notes and builds the graph off the UI.
func memGraphCmd(h *hive.Hive) tea.Cmd {
	if h == nil {
		return nil
	}
	return func() tea.Msg {
		docs := memory.LoadCorpus(h)
		return newMemGraphMsg(docs)
	}
}

func newMemGraphMsg(docs []memory.Doc) memGraphMsg {
	g := memory.BuildGraph(docs, memory.GraphOpts{})
	return memGraphMsg{docs: docs, graph: g, top: memory.TopNotes(docs, g, memTopNotes), nodes: layoutMap(g, docs)}
}

func (m *tuiModel) setMemGraph(msg memGraphMsg) {
	m.mg.loaded, m.mg.graph, m.mg.top, m.mg.nodes = true, msg.graph, msg.top, msg.nodes
	m.mg.docs = map[string]memory.Doc{}
	for _, d := range msg.docs {
		m.mg.docs[d.ID] = d
	}
	m.clampSel()
}

// memEffView is the view drawn: a search's results replace Top and
// Newest; Top falls back to Newest when there is nothing to rank.
func (m *tuiModel) memEffView() int {
	if strings.TrimSpace(m.memIn.Value()) != "" && m.mg.view != memMap {
		return memNewest
	}
	if m.mg.view == memTop && m.mg.loaded && len(m.mg.graph.Concepts) == 0 && len(m.mg.top) == 0 {
		return memNewest
	}
	return m.mg.view
}

func (m *tuiModel) memTopN() int { return min(len(m.mg.graph.Concepts), memTopConcepts) }

// memLen is the Memory view's selectable length.
func (m *tuiModel) memLen() int {
	switch m.memEffView() {
	case memTop:
		return m.memTopN() + len(m.mg.top)
	case memMap:
		return len(m.mg.graph.Concepts)
	}
	return len(m.memItems)
}

// memCycle is v: Top → Map → Newest. A concept picked in Top stays
// picked on the map.
func (m *tuiModel) memCycle() tea.Cmd {
	from := m.memEffView()
	m.mg.view = (m.mg.view + 1) % nMemViews
	if strings.TrimSpace(m.memIn.Value()) != "" && m.mg.view == memNewest {
		m.mg.view = memTop // the results are already showing
	}
	keep := from == memTop && m.mg.view == memMap && m.sel[navMemory] < m.memTopN()
	if !keep {
		m.sel[navMemory] = 0
	}
	m.clampSel()
	if !m.mg.asked && m.h != nil {
		m.mg.asked = true
		return memGraphCmd(m.h)
	}
	return nil
}

// memViewKey: the Top and Map views' keys. false: not one of them.
func (m *tuiModel) memViewKey(k string) (tea.Cmd, bool) {
	if k == "v" {
		return m.memCycle(), true
	}
	i := m.sel[navMemory]
	switch m.memEffView() {
	case memMap:
		switch k {
		case "enter":
			if i < len(m.mg.graph.Concepts) {
				m.openConcept(m.mg.graph.Concepts[i].ID)
			}
			return nil, true
		case "left", "right", "up", "down", "h", "l":
			m.mapMove(k)
			return nil, true
		}
	case memTop:
		if k == "enter" {
			if n := m.memTopN(); i < n {
				m.openConcept(m.mg.graph.Concepts[i].ID)
			} else if i-n < len(m.mg.top) {
				m.openTopNote(m.mg.top[i-n])
			}
			return nil, true
		}
	}
	return nil, false
}

func (m *tuiModel) docLabel(id string) string {
	if d, ok := m.mg.docs[id]; ok {
		return d.Label
	}
	return strings.TrimPrefix(strings.TrimPrefix(id, "agent:"), "doc:")
}

func (m *tuiModel) conceptLabel(id string) string {
	if c, ok := m.mg.graph.ConceptByID(id); ok {
		return c.Label
	}
	return id
}

// knownBy: the agents and documents that mention a concept.
func (m *tuiModel) knownBy(id string) []string {
	var out []string
	for doc, ks := range m.mg.graph.Mentions {
		for _, k := range ks {
			if k == id {
				out = append(out, m.docLabel(doc))
				break
			}
		}
	}
	sort.Strings(out)
	return out
}

// openConcept: a concept's notes, the concepts it is linked to and who
// knows about it.
func (m *tuiModel) openConcept(id string) {
	c, _ := m.mg.graph.ConceptByID(id)
	notes := m.mg.graph.Notes[id]
	rel := m.mg.graph.Related(id)
	by := m.knownBy(id)
	m.modal = newText(fmt.Sprintf("Concept · %s · in %s", hive.Clean(c.Label, 60), plural(c.Count, "note")), nil)
	m.modal.draw = func(_ *tuiModel, w int) []string {
		var out []string
		if len(rel) > 0 {
			var rs []string
			for _, e := range rel {
				rs = append(rs, fmt.Sprintf("%s (%d)", hive.Clean(m.conceptLabel(e.Other(id)), 60), e.Weight))
			}
			out = append(out, stGold.Render("Related"))
			for _, l := range wrapText(strings.Join(rs, " · "), w-2, 0) {
				out = append(out, "  "+stCream.Render(l))
			}
		}
		if len(by) > 0 {
			out = append(out, stGold.Render("Known by"))
			for _, l := range wrapText(hive.Clean(strings.Join(by, " · "), 600), w-2, 0) {
				out = append(out, "  "+stDim.Render(l))
			}
		}
		out = append(out, "", stGold.Render("Notes"))
		for _, n := range notes {
			for j, l := range wrapText(hive.Clean(n.Text, 400), w-4, 0) {
				p := "    "
				if j == 0 {
					p = "  • "
				}
				out = append(out, p+l)
			}
			out = append(out, stFaint.Render(clip("    "+hive.Clean(m.docLabel(n.DocID), 80), w)))
		}
		return out
	}
}

func (m *tuiModel) openTopNote(n memory.TopNote) {
	title := "Memory · " + hive.Clean(m.docLabel(n.DocID), 60)
	if n.Pinned {
		title += " · pinned"
	}
	m.modal = newText(title, nil)
	m.modal.draw = func(_ *tuiModel, w int) []string {
		out := mdMail(n.Text, w)
		var cs []string
		for _, k := range n.Concepts {
			cs = append(cs, m.conceptLabel(k))
		}
		out = append(out, "", stFaint.Render(clip("source: "+hive.Clean(n.DocID, 300), w)))
		if len(cs) > 0 {
			for _, l := range wrapText("about: "+hive.Clean(strings.Join(cs, ", "), 400), w, 0) {
				out = append(out, stFaint.Render(l))
			}
		}
		return out
	}
}

// ---- Top ----

// memTopBody draws the top of what the office knows: the concepts it
// knows most about and the notes that tie the most of them together.
func (m *tuiModel) memTopBody(x0, y0, cw, room int) []string {
	g := m.mg.graph
	nc := m.memTopN()
	sel := m.sel[navMemory]
	maxCount := 1
	if nc > 0 {
		maxCount = max(g.Concepts[0].Count, 1)
	}
	byCount := map[string]int{}
	for _, ks := range g.Mentions {
		for _, k := range ks {
			byCount[k]++
		}
	}
	concept := func(i, w int) string {
		c := g.Concepts[i]
		bar := max(1, c.Count*8/maxCount)
		line := "  " + stFaint.Render(fit(itoa(i+1), 3)) + stGold.Render(fit(strings.Repeat("█", bar), 9)) +
			stCream.Render(fit(hive.Clean(c.Label, 60), max(w-34, 7))+" ") + stDim.Render(fit(plural(c.Count, "note"), 10))
		if n := byCount[c.ID]; n > 1 {
			line += stFaint.Render(fit(fmt.Sprintf("%d srcs", n), 8))
		}
		if i == sel {
			line = selLine(line, w)
		}
		return line
	}
	note := func(j, w int) string {
		n := m.mg.top[j]
		mark := stFaint.Render(fit("•", 3))
		if n.Pinned {
			mark = stGold.Render(fit("📌", 3))
		}
		src := m.docLabel(n.DocID)
		line := "  " + mark + avatarFg(m.av(src, "", "").Color).Render(fit(hive.Clean(src, 32), 12)) +
			hive.Clean(strings.ReplaceAll(n.Text, "\n", " "), 400)
		if nc+j == sel {
			line = selLine(line, w)
		}
		return line
	}
	head := func(s string) string { return stFaint.Render(strings.ToUpper(s)) }
	var body []string
	if cw >= 100 {
		lw := min(56, cw/2-1)
		rw := cw - lw - 2
		left := []string{head("knows most about")}
		ltop := 0
		if sel < nc {
			ltop = listTop(sel, nc, room-1)
		}
		for i := ltop; i < min(nc, ltop+room-1); i++ {
			m.z.add(x0, y0+len(left), lw, 1, "memitem:"+itoa(i))
			left = append(left, concept(i, lw))
		}
		right := []string{head("most important memories")}
		rtop := 0
		if sel >= nc {
			rtop = listTop(sel-nc, len(m.mg.top), room-1)
		}
		for j := rtop; j < min(len(m.mg.top), rtop+room-1); j++ {
			m.z.add(x0+lw+2, y0+len(right), rw, 1, "memitem:"+itoa(nc+j))
			right = append(right, note(j, rw))
		}
		for r := 0; r < max(len(left), len(right)); r++ {
			l, rr := "", ""
			if r < len(left) {
				l = left[r]
			}
			if r < len(right) {
				rr = right[r]
			}
			body = append(body, fit(l, lw)+"  "+fit(rr, rw))
		}
		return body
	}
	// One column: the concepts, then the notes, scrolled as one list.
	n := nc + len(m.mg.top)
	top := listTop(sel, n, room-2)
	for i := top; i < min(n, top+room-2); i++ {
		if i < nc && i == top {
			body = append(body, head("knows most about"))
		}
		if i >= nc && (i == nc || i == top) {
			body = append(body, head("most important memories"))
		}
		m.z.add(x0, y0+len(body), cw, 1, "memitem:"+itoa(i))
		if i < nc {
			body = append(body, concept(i, cw))
		} else {
			body = append(body, note(i-nc, cw))
		}
	}
	return body
}

// ---- Map ----

// layoutMap places the concepts and the agents and documents that know
// most about them: a deterministic force layout (Fruchterman–Reingold)
// in the unit square, the most noted concepts starting near the middle.
func layoutMap(g memory.Graph, docs []memory.Doc) []mapNode {
	var nodes []mapNode
	idx := map[string]int{}
	for i, c := range g.Concepts {
		idx[c.ID] = i
		nodes = append(nodes, mapNode{kind: 0, id: c.ID, label: c.Label})
	}
	type dm struct {
		d memory.Doc
		n int
	}
	var ds []dm
	for _, d := range docs {
		if n := len(g.Mentions[d.ID]); n > 0 {
			ds = append(ds, dm{d, n})
		}
	}
	sort.SliceStable(ds, func(i, j int) bool { return ds[i].n > ds[j].n })
	if len(ds) > memMapDocs {
		ds = ds[:memMapDocs]
	}
	for _, x := range ds {
		kind := 2
		if x.d.Kind == memory.DocAgent {
			kind = 1
		}
		nodes = append(nodes, mapNode{kind: kind, id: x.d.ID, label: x.d.Label})
	}
	links := mapLinks(g, nodes)
	n := len(nodes)
	if n == 0 {
		return nil
	}
	nc := len(g.Concepts)
	golden := math.Pi * (3 - math.Sqrt(5))
	for i := range nodes {
		if i < nc {
			r := 0.42 * math.Sqrt((float64(i)+0.5)/float64(max(nc, 1)))
			a := float64(i) * golden
			nodes[i].x, nodes[i].y = 0.5+r*math.Cos(a), 0.5+r*math.Sin(a)
		} else {
			a := 2 * math.Pi * float64(i-nc) / float64(max(n-nc, 1))
			nodes[i].x, nodes[i].y = 0.5+0.47*math.Cos(a), 0.5+0.47*math.Sin(a)
		}
	}
	k := 0.75 * math.Sqrt(1/float64(n))
	dx, dy := make([]float64, n), make([]float64, n)
	const iters = 300
	for it := 0; it < iters; it++ {
		for i := range dx {
			dx[i], dy[i] = 0, 0
		}
		for i := 0; i < n; i++ {
			for j := i + 1; j < n; j++ {
				ex, ey := nodes[i].x-nodes[j].x, nodes[i].y-nodes[j].y
				d2 := math.Max(ex*ex+ey*ey, 1e-6)
				f := k * k / d2
				dx[i] += ex * f
				dy[i] += ey * f
				dx[j] -= ex * f
				dy[j] -= ey * f
			}
		}
		for _, l := range links {
			ex, ey := nodes[l.a].x-nodes[l.b].x, nodes[l.a].y-nodes[l.b].y
			d := math.Max(math.Hypot(ex, ey), 1e-3)
			f := d / k * math.Min(1+float64(l.w)/3, 2)
			if l.mention {
				f *= 0.5
			}
			dx[l.a] -= ex * f
			dy[l.a] -= ey * f
			dx[l.b] += ex * f
			dy[l.b] += ey * f
		}
		t := 0.08 * (1 - float64(it)/iters)
		for i := range nodes {
			dx[i] += (0.5 - nodes[i].x) * 0.6 // gravity: nothing drifts off
			dy[i] += (0.5 - nodes[i].y) * 0.6
			d := math.Max(math.Hypot(dx[i], dy[i]), 1e-9)
			s := math.Min(d, t) / d
			nodes[i].x = math.Min(math.Max(nodes[i].x+dx[i]*s, 0), 1)
			nodes[i].y = math.Min(math.Max(nodes[i].y+dy[i]*s, 0), 1)
		}
	}
	// Fill the square: the memCanvas is what is shown, not the layout's margin.
	x0, y0, x1, y1 := 1.0, 1.0, 0.0, 0.0
	for _, p := range nodes {
		x0, y0, x1, y1 = math.Min(x0, p.x), math.Min(y0, p.y), math.Max(x1, p.x), math.Max(y1, p.y)
	}
	for i := range nodes {
		if x1 > x0 {
			nodes[i].x = (nodes[i].x - x0) / (x1 - x0)
		} else {
			nodes[i].x = 0.5
		}
		if y1 > y0 {
			nodes[i].y = (nodes[i].y - y0) / (y1 - y0)
		} else {
			nodes[i].y = 0.5
		}
	}
	return nodes
}

// mapLinks: the concept edges, and each agent or document to the (at
// most three) most noted concepts it mentions.
func mapLinks(g memory.Graph, nodes []mapNode) []mapLink {
	idx := map[string]int{}
	for i, n := range nodes {
		idx[n.id] = i
	}
	var out []mapLink
	for _, e := range g.Edges {
		a, oka := idx[e.A]
		b, okb := idx[e.B]
		if oka && okb {
			out = append(out, mapLink{a, b, e.Weight, false})
		}
	}
	for i, n := range nodes {
		if n.kind == 0 {
			continue
		}
		var cs []int
		for _, k := range g.Mentions[n.id] {
			if j, ok := idx[k]; ok {
				cs = append(cs, j)
			}
		}
		sort.Ints(cs) // concepts are by count: the first are the most noted
		for _, j := range cs[:min(len(cs), 3)] {
			out = append(out, mapLink{i, j, 1, true})
		}
	}
	return out
}

// mapMove: the arrows go to the nearest concept that way on the map.
func (m *tuiModel) mapMove(k string) {
	nc := len(m.mg.graph.Concepts)
	cur := m.sel[navMemory]
	if cur >= nc || cur >= len(m.mg.nodes) {
		return
	}
	ax := float64(max(m.mg.canvasW, 2))
	ay := float64(max(m.mg.canvasH, 1))
	px, py := m.mg.nodes[cur].x*ax, m.mg.nodes[cur].y*ay*2 // a cell is about twice as tall as wide
	ux, uy := 0.0, 0.0
	switch k {
	case "left", "h":
		ux = -1
	case "right", "l":
		ux = 1
	case "up":
		uy = -1
	case "down":
		uy = 1
	}
	best, bestScore := -1, math.Inf(1)
	for i := 0; i < nc && i < len(m.mg.nodes); i++ {
		if i == cur {
			continue
		}
		ex, ey := m.mg.nodes[i].x*ax-px, m.mg.nodes[i].y*ay*2-py
		along := ex*ux + ey*uy
		if along <= 0.01 {
			continue
		}
		across := math.Abs(ex*uy - ey*ux)
		if s := along + 2*across; s < bestScore {
			best, bestScore = i, s
		}
	}
	if best >= 0 {
		m.sel[navMemory] = best
	}
}

// braille dots: bit of the sub-pixel (x 0..1, y 0..3) in a cell.
var memBraille = [2][4]rune{{0x01, 0x02, 0x04, 0x40}, {0x08, 0x10, 0x20, 0x80}}

// memCanvas is a grid of cells: braille dots for the links, text on top.
type memCanvas struct {
	w, h  int
	dots  []rune // braille bits per cell
	dotSt []int  // the link style of a cell's dots (higher wins)
	text  []rune // a mark or a label's letter (0: none)
	txtSt []lipgloss.Style
	used  []bool // a mark or a label is there
}

func newMemCanvas(w, h int) *memCanvas {
	n := w * h
	return &memCanvas{w: w, h: h, dots: make([]rune, n), dotSt: make([]int, n), text: make([]rune, n), txtSt: make([]lipgloss.Style, n), used: make([]bool, n)}
}

// line draws a link between two cells' centers in sub-pixels.
func (c *memCanvas) line(x0, y0, x1, y1, st int) {
	ax, ay := x0*2+1, y0*4+2
	bx, by := x1*2+1, y1*4+2
	dx, dy := memAbs(bx-ax), -memAbs(by-ay)
	sx, sy := 1, 1
	if ax > bx {
		sx = -1
	}
	if ay > by {
		sy = -1
	}
	e := dx + dy
	for {
		cx, cy := ax/2, ay/4
		if cx >= 0 && cy >= 0 && cx < c.w && cy < c.h {
			i := cy*c.w + cx
			c.dots[i] |= memBraille[ax%2][ay%4]
			c.dotSt[i] = max(c.dotSt[i], st)
		}
		if ax == bx && ay == by {
			break
		}
		e2 := 2 * e
		if e2 >= dy {
			e += dy
			ax += sx
		}
		if e2 <= dx {
			e += dx
			ay += sy
		}
	}
}

func memAbs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// put writes s at (x, y) if every cell is free (or force); false if not.
// clearDots takes the lines' dots out of w cells of a row.
func (c *memCanvas) clearDots(x, y, w int) {
	if y < 0 || y >= c.h {
		return
	}
	for i := max(x, 0); i < min(x+w, c.w); i++ {
		c.dots[y*c.w+i] = 0
	}
}

func (c *memCanvas) put(x, y int, s string, st lipgloss.Style, force bool) bool {
	rs := []rune(s)
	if y < 0 || y >= c.h || x < 0 || x+len(rs) > c.w {
		return false
	}
	if !force {
		for i := range rs {
			if c.used[y*c.w+x+i] {
				return false
			}
		}
	}
	for i, r := range rs {
		j := y*c.w + x + i
		c.text[j], c.txtSt[j], c.used[j] = r, st, true
	}
	return true
}

var linkStyles = []lipgloss.Style{lipgloss.NewStyle(), fg(colInk500), fg(colFaint), fg(colLilac), fg(colGold)}

func (c *memCanvas) render() []string {
	out := make([]string, c.h)
	for y := 0; y < c.h; y++ {
		var b strings.Builder
		var run strings.Builder
		var runSt *lipgloss.Style
		flush := func() {
			if run.Len() > 0 {
				if runSt == nil {
					b.WriteString(run.String())
				} else {
					b.WriteString(runSt.Render(run.String()))
				}
				run.Reset()
			}
		}
		for x := 0; x < c.w; x++ {
			i := y*c.w + x
			var st *lipgloss.Style
			r := ' '
			switch {
			case c.text[i] != 0:
				r, st = c.text[i], &c.txtSt[i]
			case c.dots[i] != 0:
				r, st = 0x2800+c.dots[i], &linkStyles[c.dotSt[i]]
			}
			if st != runSt {
				flush()
				runSt = st
			}
			run.WriteRune(r)
		}
		flush()
		out[y] = b.String()
	}
	return out
}

// memMapBody draws the concept map with the picked concept's card beside
// it (or under it on narrow screens).
func (m *tuiModel) memMapBody(x0, y0, cw, room int) []string {
	g := m.mg.graph
	nc := len(g.Concepts)
	sel := m.sel[navMemory]
	if nc == 0 {
		return []string{stDim.Render("Nothing to map yet: concepts are the names that recur in agents' memory.md, what they remember and research/.")}
	}
	sideW := 0
	if cw >= 90 {
		sideW = min(36, cw/3)
	}
	mw := cw - sideW
	if sideW > 0 {
		mw -= 2
	}
	mh := room
	if sideW == 0 {
		mh = room - 2
	}
	mw, mh = max(mw, 8), max(mh, 3)
	m.mg.canvasW, m.mg.canvasH = mw, mh
	c := newMemCanvas(mw, mh)
	pos := func(i int) (int, int) {
		n := m.mg.nodes[i]
		return int(math.Round(n.x * float64(mw-1))), int(math.Round(n.y * float64(mh-1)))
	}
	words := strings.Fields(strings.ToLower(m.memIn.Value()))
	matched := func(id string) bool {
		for _, w := range words {
			if len(w) >= 3 && strings.Contains(id, w) {
				return true
			}
		}
		return false
	}
	near := map[int]bool{}
	links := mapLinks(g, m.mg.nodes)
	for _, l := range links {
		st := 2
		if l.mention {
			st = 1
		}
		mine := l.a == sel || l.b == sel
		// With a concept picked, the rest of the map is only its strong
		// ties: the picked one's links stand out instead of a tangle.
		if sel < nc && !mine && (l.mention || l.w < 2) {
			continue
		}
		if mine {
			st = 4
			near[l.a], near[l.b] = true, true
			if l.mention {
				st = 3
			}
		}
		ax, ay := pos(l.a)
		bx, by := pos(l.b)
		c.line(ax, ay, bx, by, st)
	}
	// Marks first (they win over labels), then labels by importance.
	for i, n := range m.mg.nodes {
		x, y := pos(i)
		var mark string
		var st lipgloss.Style
		switch {
		case n.kind == 1:
			mark, st = "◆", avatarFg(m.av(n.label, "", "").Color)
		case n.kind == 2:
			mark, st = "▪", fg(colPeach)
		case i == sel:
			mark, st = "◉", stGold
		case i < 5:
			mark, st = "●", stGold
		case g.Concepts[i].Count >= 3:
			mark, st = "•", stCream
		default:
			mark, st = "·", stDim
		}
		if n.kind == 0 && matched(n.id) && i != sel {
			st = fg(colSuccess).Bold(true)
		}
		c.put(x, y, mark, st, true)
		if n.kind == 0 {
			m.z.add(x0+x, y0+y, 1, 1, "memc:"+itoa(i))
		}
	}
	order := make([]int, 0, len(m.mg.nodes))
	if sel < nc {
		order = append(order, sel)
	}
	for i := range m.mg.nodes {
		if near[i] && i != sel {
			order = append(order, i)
		}
	}
	for i := range m.mg.nodes {
		if !near[i] && i != sel && (m.mg.nodes[i].kind == 0 && matched(m.mg.nodes[i].id)) {
			order = append(order, i)
		}
	}
	for i := range m.mg.nodes {
		if !near[i] && i != sel && m.mg.nodes[i].kind == 1 {
			order = append(order, i)
		}
	}
	for i := range m.mg.nodes {
		if !near[i] && i != sel && m.mg.nodes[i].kind != 1 {
			order = append(order, i)
		}
	}
	seen := map[int]bool{}
	for _, i := range order {
		if seen[i] {
			continue
		}
		seen[i] = true
		n := m.mg.nodes[i]
		x, y := pos(i)
		lab := clip(hive.Clean(n.label, 60), 18)
		var st lipgloss.Style
		switch {
		case i == sel:
			st = stBadge
		case n.kind == 1:
			st = avatarFg(m.av(n.label, "", "").Color)
		case n.kind == 2:
			st = stFaint
		case matched(n.id):
			st = fg(colSuccess).Bold(true)
		case near[i]:
			st = stGold
		case i < 8:
			st = stCream
		default:
			st = stDim
		}
		lw := vw(lab)
		at := -1
		switch {
		case c.put(x+2, y, lab, st, false):
			at = x + 2
		case c.put(x-1-lw, y, lab, st, false):
			at = x - 1 - lw
		case i == sel && c.put(max(0, min(x-lw/2, mw-lw)), y+1, lab, st, true):
			at = max(0, min(x-lw/2, mw-lw))
			y++
		}
		if at >= 0 {
			c.clearDots(at-1, y, lw+2) // a blank cell each side: lines stop short of the words
		}
		if at >= 0 && n.kind == 0 {
			m.z.add(x0+at, y0+y, lw, 1, "memc:"+itoa(i))
		}
	}
	lines := c.render()
	if sideW == 0 {
		info := ""
		if sel < nc {
			cc := g.Concepts[sel]
			var rs []string
			for _, e := range g.Related(cc.ID) {
				rs = append(rs, m.conceptLabel(e.Other(cc.ID)))
			}
			info = stGold.Render("◉ "+hive.Clean(cc.Label, 40)) + stDim.Render(" · "+plural(cc.Count, "note"))
			if len(rs) > 0 {
				info += stFaint.Render(" · related: " + hive.Clean(strings.Join(rs, ", "), 300))
			}
		}
		return append(lines, stFaint.Render(strings.Repeat("─", cw)), clip(info, cw))
	}
	side := m.mapCard(x0+mw+2, y0, sideW, room)
	var out []string
	for r := 0; r < max(len(lines), len(side)); r++ {
		l, s := "", ""
		if r < len(lines) {
			l = lines[r]
		}
		if r < len(side) {
			s = side[r]
		}
		out = append(out, fit(l, mw)+"  "+fit(s, sideW))
	}
	return out
}

// mapCard is the picked concept: its links and who knows about it.
func (m *tuiModel) mapCard(x0, y0, w, room int) []string {
	g := m.mg.graph
	sel := m.sel[navMemory]
	if sel >= len(g.Concepts) {
		return nil
	}
	cc := g.Concepts[sel]
	out := []string{stBadge.Render(" " + clip(hive.Clean(cc.Label, 60), w-2) + " "), stDim.Render("in " + plural(cc.Count, "note")), ""}
	idx := map[string]int{}
	for i, c := range g.Concepts {
		idx[c.ID] = i
	}
	if rel := g.Related(cc.ID); len(rel) > 0 {
		out = append(out, stFaint.Render("RELATED"))
		for _, e := range rel {
			if len(out) >= room-6 {
				break
			}
			o := e.Other(cc.ID)
			m.z.add(x0, y0+len(out), w, 1, "memc:"+itoa(idx[o]))
			out = append(out, "  "+stGold.Render(fit(hive.Clean(m.conceptLabel(o), 60), w-6))+stFaint.Render(fmt.Sprintf("×%d", e.Weight)))
		}
		out = append(out, "")
	}
	if by := m.knownBy(cc.ID); len(by) > 0 {
		out = append(out, stFaint.Render("KNOWN BY"))
		for _, l := range wrapText(hive.Clean(strings.Join(by, " · "), 600), w-2, 3) {
			out = append(out, "  "+stDim.Render(l))
		}
		out = append(out, "")
	}
	if ns := g.Notes[cc.ID]; len(ns) > 0 && len(out) < room-3 {
		out = append(out, stFaint.Render("FIRST NOTE"))
		for _, l := range wrapText(hive.Clean(ns[0].Text, 400), w-2, max(room-len(out)-2, 1)) {
			out = append(out, "  "+l)
		}
	}
	out = append(out, stFaint.Render(clip("⏎ all notes · ←→↑↓ move", w)))
	return out
}

// plural is "1 note", "2 notes".
func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return itoa(n) + " " + word + "s"
}
