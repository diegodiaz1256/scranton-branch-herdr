package main

// A small node diagram for the terminal, after rataflow's ideas (layered
// layout, orthogonal "step" edges with rounded corners and sharp
// crossings, handles on the node's border) but only what the views need:
// no zoom, no editing of the graph, nothing kept between frames but the
// scroll. Nodes are boxes in layers (top to bottom); an edge that skips
// layers goes through one-cell "dummy" nodes so it never crosses a box;
// each gap between layers holds the edges' horizontal runs, one track per
// run that would overlap another.

import (
	"sort"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

type flowNode struct {
	id     string
	rank   int // the layer asked for; wide layers are split in rows
	w, h   int
	lines  []styledText // inside the border
	border lipgloss.Style
	zone   string

	layer, x, y int
	pos         float64 // order within the layer
	dummy       bool
}

type flowEdge struct {
	a, b     string
	inA, inB int // messages into a and into b: the count by each end
	st       lipgloss.Style
	prio     int // the higher is drawn over the lower
}

func (s *flowSeg) setPort(n *flowNode, top bool, x int) {
	if s.u == n && !top {
		s.pu = x
	} else {
		s.pv = x
	}
}

// flowSeg is one leg of an edge between two nodes of adjacent layers, or
// of the same layer (looped through the gap below).
type flowSeg struct {
	u, v       *flowNode // u above v, or same layer
	e          *flowEdge
	pu, pv     int // the ports' x
	track      int // -1: a straight drop
	labU, labV int // counts to show by u and by v (0: none)
}

type flowCell struct {
	bits  uint8 // up 1, down 2, left 4, right 8
	prio  int
	st    int // index in the frame's styles
	edges []flowPart
	r     rune // text over the lines (0: none)
	rst   int
}

type flowPart struct {
	e    *flowEdge
	bits uint8
}

const (
	fUp, fDown, fLeft, fRight = 1, 2, 4, 8
	flowWide                  = -1 // the right half of a wide rune
)

var flowRunes = map[uint8]rune{
	fUp: '│', fDown: '│', fUp | fDown: '│',
	fLeft: '─', fRight: '─', fLeft | fRight: '─',
	fDown | fRight: '╭', fDown | fLeft: '╮', fUp | fRight: '╰', fUp | fLeft: '╯',
	fUp | fDown | fRight: '├', fUp | fDown | fLeft: '┤', fDown | fLeft | fRight: '┬', fUp | fLeft | fRight: '┴',
	fUp | fDown | fLeft | fRight: '┼',
}

// flowDiagram is a laid-out graph: its size and what to draw.
type flowDiagram struct {
	W, H  int
	nodes []*flowNode
	segs  []*flowSeg
	gapY  []int // the first row of each gap (below layer i)
}

// layoutFlow places the nodes (rank is the wanted layer) within maxW
// columns: a layer wider than that is split into rows.
func layoutFlow(nodes []*flowNode, edges []*flowEdge, maxW int) *flowDiagram {
	const gapX = 3
	byID := map[string]*flowNode{}
	ranks := map[int][]*flowNode{}
	var rankList []int
	for _, n := range nodes {
		byID[n.id] = n
		if _, ok := ranks[n.rank]; !ok {
			rankList = append(rankList, n.rank)
		}
		ranks[n.rank] = append(ranks[n.rank], n)
	}
	sort.Ints(rankList)
	// Split wide layers: as many boxes per row as fit, with room for the
	// trunks of edges that go through a row to the ones below.
	maxW -= gapX + 1
	var layers [][]*flowNode
	for _, r := range rankList {
		row, width := []*flowNode{}, 0
		for _, n := range ranks[r] {
			if len(row) > 0 && width+gapX+n.w > maxW {
				layers = append(layers, row)
				row, width = nil, 0
			}
			if len(row) > 0 {
				width += gapX
			}
			row = append(row, n)
			width += n.w
		}
		if len(row) > 0 {
			layers = append(layers, row)
		}
	}
	for li, l := range layers {
		for i, n := range l {
			n.layer, n.pos = li, float64(i)
		}
	}
	// Edges: upper end first; long ones through dummies.
	type chain struct {
		e     *flowEdge
		nodes []*flowNode
		flip  bool // a is below b
	}
	var chains []chain
	trunk := map[string]*flowNode{}
	for _, e := range edges {
		a, b := byID[e.a], byID[e.b]
		if a == nil || b == nil || a == b {
			continue
		}
		c := chain{e: e}
		if a.layer > b.layer {
			a, b, c.flip = b, a, true
		}
		c.nodes = []*flowNode{a}
		for li := a.layer + 1; li < b.layer; li++ {
			// One trunk per upper node: its long edges share the dummies.
			k := a.id + "@" + itoa(li)
			d := trunk[k]
			if d == nil {
				d = &flowNode{id: "·" + k, w: 1, layer: li, dummy: true, pos: float64(len(layers[li]))}
				trunk[k] = d
				layers[li] = append(layers[li], d)
			}
			c.nodes = append(c.nodes, d)
		}
		c.nodes = append(c.nodes, b)
		chains = append(chains, c)
	}
	// Order: barycenter sweeps, down then up.
	nb := map[*flowNode][]*flowNode{}
	for _, c := range chains {
		for i := 0; i+1 < len(c.nodes); i++ {
			u, v := c.nodes[i], c.nodes[i+1]
			if u.layer != v.layer {
				nb[u] = append(nb[u], v)
				nb[v] = append(nb[v], u)
			}
		}
	}
	reorder := func(li, from int) {
		l := layers[li]
		bc := map[*flowNode]float64{}
		for _, n := range l {
			s, k := 0.0, 0
			for _, o := range nb[n] {
				if o.layer == from {
					s += o.pos
					k++
				}
			}
			if k > 0 {
				bc[n] = s / float64(k)
			} else {
				bc[n] = n.pos
			}
		}
		sort.SliceStable(l, func(i, j int) bool { return bc[l[i]] < bc[l[j]] })
		for i, n := range l {
			n.pos = float64(i)
		}
	}
	for it := 0; it < 3; it++ {
		for li := 1; li < len(layers); li++ {
			reorder(li, li-1)
		}
		for li := len(layers) - 2; li >= 0; li-- {
			reorder(li, li+1)
		}
	}
	// X: each layer centred on the widest.
	W := 1
	widths := make([]int, len(layers))
	for li, l := range layers {
		for i, n := range l {
			if i > 0 {
				widths[li] += gapX
			}
			widths[li] += n.w
		}
		W = max(W, widths[li])
	}
	for li, l := range layers {
		x := (W - widths[li]) / 2
		for _, n := range l {
			n.x = x
			x += n.w + gapX
		}
	}
	// Ports: spread along each side, ordered by where the other end is.
	type side struct {
		n   *flowNode
		top bool
	}
	ports := map[side][]*flowSeg{}
	var segs []*flowSeg
	for _, c := range chains {
		for i := 0; i+1 < len(c.nodes); i++ {
			s := &flowSeg{u: c.nodes[i], v: c.nodes[i+1], e: c.e, track: -1}
			// The counts, by the real ends only.
			intoUpper, intoLower := c.e.inA, c.e.inB
			if c.flip {
				intoUpper, intoLower = c.e.inB, c.e.inA
			}
			if i == 0 {
				s.labU = intoUpper
			}
			if i+1 == len(c.nodes)-1 {
				s.labV = intoLower
			}
			segs = append(segs, s)
			if s.u.layer == s.v.layer { // same layer: both from the bottom
				ports[side{s.u, false}] = append(ports[side{s.u, false}], s)
				ports[side{s.v, false}] = append(ports[side{s.v, false}], s)
			} else {
				ports[side{s.u, false}] = append(ports[side{s.u, false}], s)
				ports[side{s.v, true}] = append(ports[side{s.v, true}], s)
			}
		}
	}
	other := func(s *flowSeg, n *flowNode) *flowNode {
		if s.u == n {
			return s.v
		}
		return s.u
	}
	for sd, ss := range ports {
		n := sd.n
		sort.SliceStable(ss, func(i, j int) bool {
			oi, oj := other(ss[i], n), other(ss[j], n)
			return oi.x+oi.w/2 < oj.x+oj.w/2
		})
		// Ports along the side: one for all the edges going down (they
		// share a bus in the gap), one per other end for the rest.
		var down, rest []*flowSeg
		for _, s := range ss {
			if !sd.top && s.u.layer != s.v.layer {
				down = append(down, s)
			} else {
				rest = append(rest, s)
			}
		}
		k := len(rest)
		if len(down) > 0 {
			k++
		}
		slot := func(i int) int {
			if n.dummy || k <= 1 {
				return n.x + n.w/2
			}
			inner := max(n.w-4, 1)
			return n.x + 2 + (inner-1)*i/(k-1)
		}
		i := 0
		if len(down) > 0 {
			// The bus sits in the middle of the other ports.
			mid := len(rest) / 2
			for j, s := range rest {
				at := j
				if j >= mid {
					at++
				}
				s.setPort(n, sd.top, slot(at))
			}
			for _, s := range down {
				s.pu = slot(mid)
			}
			continue
		}
		for _, s := range rest {
			s.setPort(n, sd.top, slot(i))
			i++
		}
	}
	// Tracks: in each gap, a run gets the first track it does not overlap.
	gaps := make([][]*flowSeg, len(layers))
	for _, s := range segs {
		gaps[s.u.layer] = append(gaps[s.u.layer], s)
	}
	nTracks := make([]int, len(layers))
	for li, g := range gaps {
		// Runs: a bus (every segment from one node down) or one segment.
		type run struct {
			lo, hi int
			ss     []*flowSeg
		}
		var runs []*run
		bus := map[*flowNode]*run{}
		for _, s := range g {
			lo, hi := min(s.pu, s.pv), max(s.pu, s.pv)
			if s.u.layer != s.v.layer {
				if r := bus[s.u]; r != nil {
					r.lo, r.hi, r.ss = min(r.lo, lo), max(r.hi, hi), append(r.ss, s)
					continue
				}
				bus[s.u] = &run{lo, hi, []*flowSeg{s}}
				runs = append(runs, bus[s.u])
				continue
			}
			runs = append(runs, &run{lo, hi, []*flowSeg{s}})
		}
		sort.SliceStable(runs, func(i, j int) bool { return runs[i].lo < runs[j].lo })
		var ends []int
		for _, r := range runs {
			lo, hi := r.lo, r.hi
			t := -1
			for k, e := range ends {
				if e+1 < lo {
					t = k
					break
				}
			}
			if t < 0 {
				t = len(ends)
				ends = append(ends, 0)
			}
			ends[t] = hi
			for _, s := range r.ss {
				s.track = t
			}
		}
		nTracks[li] = len(ends)
	}
	crossing := make([]bool, len(layers)) // an edge goes through the gap below
	for _, s := range segs {
		crossing[s.u.layer] = true
	}
	// Y: bands of boxes, gaps for the tracks (a label row on each side).
	d := &flowDiagram{W: W}
	y := 0
	for li, l := range layers {
		band := 1
		for _, n := range l {
			if !n.dummy {
				band = max(band, n.h)
			}
		}
		for _, n := range l {
			n.y = y
			if n.dummy {
				n.h = band
			}
		}
		y += band
		d.gapY = append(d.gapY, y)
		switch {
		case crossing[li] || nTracks[li] > 0:
			y += max(nTracks[li], 1) + 2 // a label row each side of the tracks
		case li < len(layers)-1:
			y++ // nothing goes through: one blank row
		}
	}
	d.H = y
	for _, l := range layers {
		d.nodes = append(d.nodes, l...)
	}
	d.segs = segs
	return d
}

// render draws the diagram into lines of W cells.
func (d *flowDiagram) render() []string {
	cells := make([]flowCell, d.W*d.H)
	// Styles by index, so a run of cells is compared without rendering.
	var styles []lipgloss.Style
	seen := map[string]int{}
	reg := func(st lipgloss.Style) int {
		k := st.Render("x")
		if i, ok := seen[k]; ok {
			return i
		}
		styles = append(styles, st)
		seen[k] = len(styles)
		return len(styles)
	}
	estyle := map[*flowEdge]int{}
	for _, s := range d.segs {
		if _, ok := estyle[s.e]; !ok {
			estyle[s.e] = reg(s.e.st)
		}
	}
	at := func(x, y int) *flowCell {
		if x < 0 || y < 0 || x >= d.W || y >= d.H {
			return nil
		}
		return &cells[y*d.W+x]
	}
	mark := func(e *flowEdge, x, y int, b uint8) {
		c := at(x, y)
		if c == nil {
			return
		}
		c.bits |= b
		for i := range c.edges {
			if c.edges[i].e == e {
				c.edges[i].bits |= b
				goto styled
			}
		}
		c.edges = append(c.edges, flowPart{e, b})
	styled:
		if len(c.edges) == 1 || e.prio >= c.prio {
			c.prio, c.st = e.prio, estyle[e]
		}
	}
	vline := func(e *flowEdge, x, y0, y1 int) {
		if y0 > y1 {
			y0, y1 = y1, y0
		}
		for y := y0; y < y1; y++ {
			mark(e, x, y, fDown)
			mark(e, x, y+1, fUp)
		}
	}
	hline := func(e *flowEdge, x0, x1, y int) {
		if x0 > x1 {
			x0, x1 = x1, x0
		}
		for x := x0; x < x1; x++ {
			mark(e, x, y, fRight)
			mark(e, x+1, y, fLeft)
		}
	}
	label := func(x, y int, s string, st lipgloss.Style) {
		si := reg(st)
		for i, r := range []rune(s) {
			if c := at(x+i, y); c != nil {
				c.r, c.rst = r, si
			}
		}
	}
	// The order of segs puts the selected edge's cells on top (prio).
	segs := append([]*flowSeg(nil), d.segs...)
	sort.SliceStable(segs, func(i, j int) bool { return segs[i].e.prio < segs[j].e.prio })
	for _, s := range segs {
		e, u, v := s.e, s.u, s.v
		ub := u.y + u.h // the row below u
		gap := d.gapY[u.layer]
		yt := gap + 1 + max(s.track, 0)
		if u.dummy {
			vline(e, s.pu, u.y, ub)
		}
		if u.layer == v.layer {
			vline(e, s.pu, ub, yt)
			hline(e, s.pu, s.pv, yt)
			vline(e, s.pv, yt, ub)
			if !u.dummy {
				mark(e, s.pu, ub-1, fDown)
			}
			mark(e, s.pv, ub-1, fDown)
		} else {
			vt := v.y - 1 // the row above v
			if s.track < 0 {
				vline(e, s.pu, ub, vt)
			} else {
				vline(e, s.pu, ub, yt)
				hline(e, s.pu, s.pv, yt)
				vline(e, s.pv, yt, vt)
			}
			if !u.dummy {
				mark(e, s.pu, ub-1, fDown) // the handle on the border
			}
			if !v.dummy {
				mark(e, s.pv, v.y, fUp)
			}
		}
	}
	// Counts: ▼n above a box (mail into it), ▲n below a box (into it).
	// Edges sharing a port (a bus) add up.
	type labKey struct {
		x, y  int
		arrow string
	}
	type lab struct {
		n  int
		st lipgloss.Style
		p  int
	}
	labs := map[labKey]*lab{}
	var order []labKey
	add := func(n, x, y int, arrow string, e *flowEdge) {
		if n <= 0 {
			return
		}
		k := labKey{x, y, arrow}
		l := labs[k]
		if l == nil {
			l = &lab{p: -1}
			labs[k] = l
			order = append(order, k)
		}
		l.n += n
		if e.prio > l.p {
			l.st, l.p = e.st, e.prio
		}
	}
	for _, s := range segs {
		if s.u.layer == s.v.layer {
			add(s.labU, s.pu, s.u.y+s.u.h, "▲", s.e)
			add(s.labV, s.pv, s.v.y+s.v.h, "▲", s.e)
			continue
		}
		add(s.labU, s.pu, s.u.y+s.u.h, "▲", s.e)
		add(s.labV, s.pv, s.v.y-1, "▼", s.e)
	}
	for _, k := range order {
		label(k.x, k.y, k.arrow+itoa(labs[k].n), labs[k].st.Bold(true))
	}
	// Boxes over the lines; a handle stays as ┬ ┴ on the border.
	for _, n := range d.nodes {
		if n.dummy {
			continue
		}
		bs := reg(n.border)
		for y := n.y; y < n.y+n.h; y++ {
			for x := n.x; x < n.x+n.w; x++ {
				c := at(x, y)
				if c == nil {
					continue
				}
				edge := c.bits
				var r rune
				switch {
				case y == n.y && x == n.x:
					r = '╭'
				case y == n.y && x == n.x+n.w-1:
					r = '╮'
				case y == n.y+n.h-1 && x == n.x:
					r = '╰'
				case y == n.y+n.h-1 && x == n.x+n.w-1:
					r = '╯'
				case y == n.y:
					r = '─'
					if edge&fUp != 0 {
						r = '┴'
					}
				case y == n.y+n.h-1:
					r = '─'
					if edge&fDown != 0 {
						r = '┬'
					}
				case x == n.x || x == n.x+n.w-1:
					r = '│'
				default:
					r = ' '
				}
				st := bs
				if (r == '┴' || r == '┬') && len(c.edges) > 0 {
					st = c.st
				}
				*c = flowCell{r: r, rst: st}
			}
		}
		for i, l := range n.lines {
			if i >= n.h-2 {
				break
			}
			li := reg(l.st)
			s := fit(l.text, n.w-2)
			x := n.x + 1
			for _, r := range ansi.Strip(s) {
				rw := ansi.StringWidth(string(r))
				if rw == 0 {
					continue
				}
				if x+rw > n.x+n.w-1 {
					break
				}
				if c := at(x, n.y+1+i); c != nil {
					c.r, c.rst = r, li
				}
				if rw == 2 {
					if c := at(x+1, n.y+1+i); c != nil {
						c.r, c.rst = flowWide, li // drawn by the rune before it
					}
				}
				x += rw
			}
		}
	}
	out := make([]string, d.H)
	for y := 0; y < d.H; y++ {
		var b strings.Builder
		run, runSt := []rune{}, -1
		flush := func() {
			if len(run) > 0 {
				if runSt > 0 {
					b.WriteString(styles[runSt-1].Render(string(run)))
				} else {
					b.WriteString(string(run))
				}
				run = run[:0]
			}
		}
		for x := 0; x < d.W; x++ {
			c := &cells[y*d.W+x]
			r, st := ' ', 0
			switch {
			case c.r != 0:
				r, st = c.r, c.rst
			case c.bits != 0:
				r, st = flowRune(c), c.st
			}
			if r == flowWide {
				continue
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

// flowRune: a junction for one edge's turns, a straight line where two
// edges only cross (the higher one goes over).
func flowRune(c *flowCell) rune {
	if len(c.edges) > 1 {
		cross := true
		for _, p := range c.edges {
			if p.bits&(fUp|fDown) != 0 && p.bits&(fLeft|fRight) != 0 {
				cross = false
			}
		}
		if cross {
			top := c.edges[0]
			for _, p := range c.edges {
				if p.e.prio >= top.e.prio {
					top = p
				}
			}
			if top.bits&(fUp|fDown) != 0 {
				return '│'
			}
			return '─'
		}
	}
	if r, ok := flowRunes[c.bits]; ok {
		return r
	}
	return '┼'
}

// node finds a laid-out node by id.
func (d *flowDiagram) node(id string) *flowNode {
	for _, n := range d.nodes {
		if n.id == id {
			return n
		}
	}
	return nil
}
