package main

// The reader: the Deliverables preview alone, on the whole screen, a split
// or a tab (`sb view`, the viewer pane). It is the same view: formatted
// Markdown and HTML, links, line comments, history. It adds a search inside
// the document (/ n N) and its contents (T, and beside a long one). r
// switches between the formatted text and the source, in the preview too,
// and stays at the same place.

import (
	"errors"
	"html"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

// readerMax: lines the reader shows of a file (the preview: previewLines).
const (
	previewLines = 2000
	readerMax    = 40000
	readerWidth  = 120 // formatted text is not drawn wider
)

type readerView struct {
	on    bool
	alone bool   // a pane of its own: q closes it, there is no list behind
	path  string // the file being read
	// The search in the document.
	in      textinput.Model
	finding bool
	q       string
}

func newReaderView() readerView {
	r := readerView{in: textinput.New()}
	r.in.Prompt, r.in.Placeholder = "/ ", "find in the document"
	return r
}

// deliverableAt is a file as the list would have it, for one that is not in
// it (a link to an agent's notes, a file deeper than the list goes).
func deliverableAt(h *hive.Hive, p string) (deliverable, error) {
	st, err := os.Stat(p)
	if err != nil {
		return deliverable{}, err
	}
	if st.IsDir() {
		return deliverable{}, errors.New("a folder")
	}
	rel := filepath.Base(p)
	if h != nil {
		if r, err := filepath.Rel(h.Root, p); err == nil && !strings.HasPrefix(r, "..") {
			rel = strings.TrimPrefix(strings.TrimPrefix(filepath.ToSlash(r), "research/"), "agents/")
		}
	}
	return deliverable{Rel: rel, Path: p, ModTime: st.ModTime(), Size: st.Size()}, nil
}

// readerDoc is the file being read, as it is on disk now.
func (m *tuiModel) readerDoc() *deliverable {
	d, err := deliverableAt(m.h, m.rd.path)
	if err != nil {
		if d, ok := findDeliverable(m.d.Delivs, m.rd.path); ok {
			return &d
		}
		return nil
	}
	return &d
}

// openReader shows d alone, where the preview was.
func (m *tuiModel) openReader(d deliverable) {
	m.rd.on, m.rd.path, m.prevOpen = true, d.Path, true
	m.rd.q = strings.TrimSpace(m.vf.delivIn.Value())
}

// closeReader goes back to the list, on the file last read.
func (m *tuiModel) closeReader() {
	p := m.rd.path
	m.rd.on, m.rd.finding, m.rd.q = false, false, ""
	m.rd.in.Blur()
	top := m.prevTop
	if m.showDeliv(p) {
		m.prevTop = top
	} else {
		m.prevOpen = false
	}
	m.status, m.bad = "", false
}

// unsent: comments nobody was sent yet.
func (m *tuiModel) unsent() int {
	n := 0
	for _, c := range m.dv.comments {
		n += len(c)
	}
	return n
}

// readerKey has the keys while the reader is open: the document's, never the
// office's. nil, false: a move, which goes on as in the preview.
func (m *tuiModel) readerKey(k string) (tea.Cmd, bool) {
	leave := func() (tea.Cmd, bool) {
		if !m.rd.alone {
			m.closeReader()
			return nil, true
		}
		if n := m.unsent(); n > 0 {
			m.modal = newConfirm("Close", itoa(n)+" comment(s) were not sent (R sends them). Close and lose them?", func(m *tuiModel) tea.Cmd { return tea.Quit })
			m.modal.ok = "Close"
			return nil, true
		}
		return tea.Quit, true
	}
	switch k {
	case "ctrl+c":
		return tea.Quit, true
	case "up", "k", "down", "j", "pgup", "pgdown", "home", "g", "end", "G", "?":
		return nil, false
	case "q", "z":
		if m.histOpen() {
			m.vf.hist, m.prevTop = nil, 0
			return nil, true
		}
		return leave()
	case "esc":
		switch {
		case m.dv.marked:
			m.dv.marked = false
		case m.histOpen():
			m.vf.hist, m.prevTop = nil, 0
		case m.rd.q != "":
			m.rd.q = ""
		case !m.rd.alone:
			m.closeReader()
		default:
			m.status = "q closes it"
		}
		return nil, true
	case "left", "h":
		if !m.histOpen() {
			if !m.rd.alone {
				m.closeReader()
			}
			return nil, true
		}
	case "/":
		m.rd.finding = true
		m.rd.in.SetValue("")
		m.rd.in.Focus()
		return nil, true
	case "n", "N":
		m.findNext(map[string]int{"n": 1, "N": -1}[k], false)
		return nil, true
	case "enter":
		if !m.histOpen() {
			k = "w"
		}
	case "f", "F", "v", "right", "l":
		return nil, true // the list's
	}
	cmd, _ := m.viewKey(k)
	return cmd, true
}

// findTypingKey: the reader's search box; the view follows it.
func (m *tuiModel) findTypingKey(msg tea.KeyMsg) tea.Cmd {
	switch msg.String() {
	case "esc":
		m.rd.q = ""
		fallthrough
	case "enter":
		m.rd.finding = false
		m.rd.in.Blur()
		return nil
	}
	var cmd tea.Cmd
	was := m.rd.in.Value()
	m.rd.in, cmd = m.rd.in.Update(msg)
	if m.rd.in.Value() != was {
		m.rd.q = m.rd.in.Value()
		m.findNext(1, true)
	}
	return cmd
}

// findNext goes to the next (d 1) or previous (-1) line that has the
// search; here: the current line counts too.
func (m *tuiModel) findNext(d int, here bool) {
	if strings.TrimSpace(m.rd.q) == "" {
		m.status = "/ searches the document"
		return
	}
	n := len(m.dv.lines)
	for i := 0; i < n; i++ {
		step := i + 1
		if here {
			step = i
		}
		at := ((m.dv.cur+d*step)%n + n) % n
		if len(findCells(m.dv.lines[at], m.rd.q)) > 0 {
			m.dv.cur, m.dv.follow = at, true
			m.status, m.bad = "", false
			return
		}
	}
	m.status = "not found: " + hive.Clean(m.rd.q, 80)
}

// findCells: where q is on a line without styles, in cells, any case.
func findCells(line, q string) [][2]int {
	fold := func(s string) []rune {
		r := []rune(s)
		for i := range r {
			r[i] = unicode.ToLower(r[i])
		}
		return r
	}
	l, w := fold(line), fold(q)
	if len(w) == 0 || len(l) < len(w) {
		return nil
	}
	var out [][2]int
	orig, x := []rune(line), 0
	for i := 0; i < len(l); {
		if i+len(w) <= len(l) && string(l[i:i+len(w)]) == string(w) {
			n := strWidth(string(orig[i : i+len(w)]))
			out = append(out, [2]int{x, x + n})
			x, i = x+n, i+len(w)
			continue
		}
		x += runeWidth(orig[i])
		i++
	}
	return out
}

var stFound = lipgloss.NewStyle().Background(colGold).Foreground(lipgloss.Color("#1a1a1a"))

// markFound paints the search on a styled line.
func markFound(line, q string) string {
	if q == "" {
		return line
	}
	plain := ansi.Strip(line)
	hits := findCells(plain, q)
	for i := len(hits) - 1; i >= 0; i-- {
		h := hits[i]
		line = ansi.Truncate(line, h[0], "") + stFound.Render(ansi.Cut(plain, h[0], h[1])) + ansi.TruncateLeft(line, h[1], "")
	}
	return line
}

// ---- Formatted or source ----

// hasSource: r has two views of it to switch between.
func hasSource(p string) bool {
	switch strings.ToLower(fileExt(p)) {
	case ".md", ".markdown", ".html", ".htm", ".svg":
		return true
	}
	return false
}

// toggleSource: r. The line under the cursor stays where it was.
func (m *tuiModel) toggleSource(d deliverable) {
	if !hasSource(d.Path) {
		m.status = "this file has one view: it is shown as it is"
		return
	}
	at := m.prevTop
	if m.dv.ok && m.prevOpen {
		at = m.dv.cur
	}
	here := viewPos{m.dv.cur, m.prevTop}
	m.dv.wantSrc, m.dv.wantOff = srcAt(m.dv.src, at), at-m.prevTop
	m.dv.restore = here == m.dv.at
	m.dv.at, m.dv.was = m.dv.was, here
	m.dv.raw, m.dv.marked = !m.dv.raw, false
	m.status = map[bool]string{true: "the source · r the formatted view", false: "formatted · r the source"}[m.dv.raw]
}

// srcAt is the source line at (or right above) a drawn line; 1 at the top.
func srcAt(src []int, i int) int {
	for i = min(i, len(src)-1); i >= 0; i-- {
		if src[i] > 0 {
			return src[i]
		}
	}
	return 1
}

// lineOf is the drawn line of a source line: the first one of it, or of
// the text after it.
func lineOf(src []int, want int) int {
	last := 0
	for i, s := range src {
		if s >= want {
			if s > want && last > 0 && src[last] > 0 && want-src[last] < s-want {
				return last
			}
			return i
		}
		if s > 0 {
			last = i
		}
	}
	return last
}

// plainLines is a text file as it is, wrapped to w cells, at most n lines,
// with the source line (1-based) of each.
func plainLines(text string, w, n int) (lines []string, src []int) {
	for i, l := range strings.Split(strings.ReplaceAll(text, "\t", "    "), "\n") {
		if len(lines) > n {
			break
		}
		l = strings.TrimRight(codeLine(l), " ")
		if l == "" {
			lines, src = append(lines, ""), append(src, i+1)
		}
		for l != "" {
			part := ansi.Truncate(l, w, "")
			if part == "" {
				break
			}
			lines, src = append(lines, part), append(src, i+1)
			l = l[len(part):]
		}
	}
	return lines, src
}

// ---- Contents ----

type docHead struct {
	level, src int // src: its source line, 1-based
	title      string
}

var reHTMLHead = regexp.MustCompile(`(?is)<h([1-6])\b[^>]*>(.*?)</h[1-6]\s*>`)

// docHeads are a document's headings.
func docHeads(p, text string) []docHead {
	var out []docHead
	switch strings.ToLower(fileExt(p)) {
	case ".md", ".markdown":
		fence := ""
		for i, l := range strings.Split(text, "\n") {
			if g := reMdFence.FindStringSubmatch(l); g != nil {
				switch {
				case fence == "":
					fence = g[1]
				case strings.HasPrefix(g[1], fence):
					fence = ""
				}
				continue
			}
			if g := reMdHead.FindStringSubmatch(strings.TrimRight(l, "\r")); g != nil && fence == "" {
				t := ""
				for _, s := range mdSpans(hive.Clean(g[2], 300), lipgloss.NewStyle()) {
					t += s.s
				}
				out = append(out, docHead{len(g[1]), i + 1, t})
			}
		}
	case ".html", ".htm":
		for _, g := range reHTMLHead.FindAllStringSubmatchIndex(text, 500) {
			t := hive.Clean(html.UnescapeString(reTag.ReplaceAllString(text[g[4]:g[5]], " ")), 300)
			if t = strings.TrimSpace(t); t != "" {
				out = append(out, docHead{int(text[g[2]] - '0'), strings.Count(text[:g[0]], "\n") + 1, t})
			}
		}
	}
	return out
}

// headLine is the drawn line of a heading.
func (m *tuiModel) headLine(h docHead) int {
	return lineOf(m.dv.src, h.src)
}

func (m *tuiModel) goHead(h docHead) {
	i := m.headLine(h)
	m.prevOpen, m.dv.cur, m.prevTop = true, i, max(i-1, 0)
	m.dv.marked = false
}

// openContents: T, the document's headings to pick from.
func (m *tuiModel) openContents(d deliverable) {
	hs := docHeads(d.Path, m.delivText(d).text)
	if len(hs) == 0 {
		m.status = "this document has no headings"
		return
	}
	low := 6
	for _, h := range hs {
		low = min(low, h.level)
	}
	var items []menuItem
	for _, h := range hs {
		items = append(items, menuItem{strings.Repeat("  ", h.level-low) + h.title, "", func(m *tuiModel) tea.Cmd { m.goHead(h); return nil }})
	}
	m.modal = newMenu("Contents · "+hive.Clean(filepath.Base(d.Rel), 60), items)
}

// tocPanel: the contents beside a long document, the section on screen lit.
func (m *tuiModel) tocPanel(hs []docHead, x0, y0, w, h int) []string {
	at := srcAt(m.dv.src, max(m.prevTop+1, m.dv.cur))
	cur, low := 0, 6
	for i, x := range hs {
		low = min(low, x.level)
		if x.src <= at {
			cur = i
		}
	}
	room := h - 2
	top := listTop(cur, len(hs), room)
	var body []string
	for i := top; i < min(top+room, len(hs)); i++ {
		st := stDim
		if i == cur {
			st = stGold
		}
		m.z.add(x0+1, y0+1+len(body), w-2, 1, "toc:"+itoa(i))
		body = append(body, st.Render(clip(strings.Repeat("  ", min(hs[i].level-low, 3))+hs[i].title, w-4)))
	}
	return panel("Contents", w, h, body, false, 1)
}

// ---- Drawing ----

// viewReader is the whole screen: the document, its contents beside it when
// it is long and there is room, and the keys.
func (m *tuiModel) viewReader(w, h int) []string {
	d := m.readerDoc()
	if d == nil {
		return append(panel("Reader", w, h-2, []string{"", stDim.Render("The file is gone: " + hive.Clean(tilde(m.rd.path), 300))}, true, 1), m.footer(w)...)
	}
	bh := h - 2
	hs := docHeads(d.Path, m.delivText(*d).text)
	tw := 0
	if w >= 110 && len(hs) >= 4 && m.dv.n > bh && !m.histOpen() {
		tw = 32
	}
	out := m.previewPanel(0, 0, w-tw, bh)
	if tw > 0 {
		out = hjoin(out, m.tocPanel(hs, w-tw, 0, tw, bh))
	}
	foot := m.footer(w)
	if m.rd.finding {
		m.rd.in.Width = max(w-10, 8)
		foot[0] = fit(" "+m.rd.in.View(), w)
	}
	return append(out, foot...)
}

// ---- Open with ----

// openDefault: Enter. The human's choice for the type; without one, a text
// opens in a split and a page, a PDF or a picture in its app.
func (m *tuiModel) openDefault(d deliverable) tea.Cmd {
	return m.openAs(d, orDefaultStr(openPref(d.Path), defaultHow(d.Path)))
}

func defaultHow(p string) string {
	if isRich(p) {
		return howApp
	}
	return howRight
}

func (m *tuiModel) openAs(d deliverable, how string) tea.Cmd {
	switch {
	case how == howPreview && !m.rd.alone:
		if m.rd.on {
			m.closeReader()
		}
		m.prevOpen = true
		return nil
	case how == howFull && m.rd.on:
		m.status = "this is the full screen"
		return nil
	case how == howFull && (m.dash || os.Getenv("SB_CWD") == ""): // a popup is too small: a tab
		m.openReader(d)
		return nil
	}
	m.markOpened(d)
	c, h, ctx := m.c, m.h, m.ctx
	return m.run(func() statusMsg {
		msg, err := openWith(c, h, d.Path, how, ctx)
		if err != nil {
			return failed("open: " + err.Error() + " · " + d.Path)
		}
		return statusMsg{text: msg}
	})
}

// openWithMenu: w. Always keeps the choice for the file's type.
func (m *tuiModel) openWithMenu(d deliverable) {
	typ, cur := openType(d.Path), openPref(d.Path)
	sel, always := 0, false
	for i, o := range openHows {
		if o.how == orDefaultStr(cur, defaultHow(d.Path)) {
			sel = i
		}
	}
	md := &modal{kind: mCustom, title: "Open " + hive.Clean(filepath.Base(d.Rel), 60) + " with", wide: 70, tag: "open-with"}
	pick := func(m *tuiModel, i int) tea.Cmd {
		how := openHows[i].how
		m.modal = nil
		if always {
			if err := setOpenPref(typ, how); err != nil {
				m.status, m.bad = "not saved: "+err.Error(), true
				return nil
			}
			m.status = typ + " files open with: " + openHowTitle(how) + " (links too)"
		}
		return m.openAs(d, how)
	}
	md.body = func(m *tuiModel, cw, room int) ([]string, []bz) {
		var body []string
		var zs []bz
		for i, o := range openHows {
			l := "  " + stGold.Render(fit(o.key, 3)) + o.title
			switch {
			case o.how == cur:
				l += stFaint.Render("  always for " + typ)
			case cur == "" && o.how == defaultHow(d.Path):
				l += stFaint.Render("  default")
			}
			if i == sel {
				l = selLine(l, cw)
			}
			zs = append(zs, bz{len(body), 0, cw, "ow:" + itoa(i)})
			body = append(body, l)
		}
		body = append(body, "")
		box := "[ ]"
		if always {
			box = "[x]"
		}
		specs := []btnSpec{{"⏎", "Open", "ow:go", true}, {"a", box + " Always for " + typ, "ow:always", false}}
		if cur != "" {
			specs = append(specs, btnSpec{"x", "Forget the choice", "ow:forget", false})
		}
		btns, bzs := flowButtons(append(specs, btnSpec{"Esc", "Cancel", "cancel", false}), cw)
		for _, z := range bzs {
			z.line += len(body)
			zs = append(zs, z)
		}
		return append(body, btns...), zs
	}
	md.onKey = func(m *tuiModel, k string) tea.Cmd {
		switch k {
		case "up", "k":
			sel = max(sel-1, 0)
		case "down", "j":
			sel = min(sel+1, len(openHows)-1)
		case "enter":
			return pick(m, sel)
		case "a", " ":
			always = !always
		case "x":
			if cur != "" {
				if err := setOpenPref(typ, ""); err == nil {
					m.status = typ + " files open the usual way again"
				}
				m.modal = nil
			}
		case "esc", "q":
			m.closeModal()
		default:
			for i, o := range openHows {
				if o.key == k {
					return pick(m, i)
				}
			}
		}
		return nil
	}
	md.onHit = func(m *tuiModel, id string, _ bool) tea.Cmd {
		switch id = strings.TrimPrefix(id, "ow:"); id {
		case "go":
			return pick(m, sel)
		case "always":
			always = !always
		case "forget":
			return md.onKey(m, "x")
		case "cancel":
			m.closeModal()
		default:
			return pick(m, clampInt(atoiSafe(id), 0, len(openHows)-1))
		}
		return nil
	}
	m.modal = md
}

// ---- sb view ----

// readerFor: the office a file is in, when the reader can show it (nil: the
// pager does).
func readerFor(p string) *hive.Hive {
	st, err := os.Stat(p)
	if err != nil || !st.Mode().IsRegular() || st.Size() > contentMaxFile && !isRich(p) {
		return nil
	}
	root := ""
	if r := os.Getenv("SB_HIVE"); r != "" {
		if rel, err := filepath.Rel(r, p); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			root = r
		}
	}
	if root == "" {
		if r, _, ok := hiveRootOf(hive.StateBase(), p); ok {
			root = r
		}
	}
	if root == "" || !isHiveRoot(root) {
		return nil
	}
	h, err := hive.Open(root)
	if err != nil {
		return nil
	}
	return h
}

func runReader(h *hive.Hive, p string) error {
	office.HireBin = sbBin()
	return runOfficeTUI(herdr.New(), h, envCtx(), tuiOpts{mode: "read", target: p})
}
