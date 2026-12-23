package main

// Deliverables, the reading side beyond the plain preview: line comments
// on the preview (sent to the file's author as one message), "ask about
// this", @-mentions of deliverables in the message forms, and a search
// that also looks inside the files.

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

const (
	contentMaxFile  = 1 << 20  // only the first MiB of a file is searched
	contentMaxTotal = 48 << 20 // text + lowercase copy of every cached file
	quoteMaxLines   = 8
)

// delivComment is a note on lines of a deliverable's preview.
type delivComment struct {
	Path     string
	From, To int // preview lines, 1-based
	Src0     int // source lines they map to (0: unknown)
	Src1     int
	Quote    []string // what the human marked (source text when mapped)
	Text     string
}

type contentEntry struct {
	mod         time.Time
	text, lower string
	ok          bool // readable text
}

type mentionState struct {
	on  bool
	sel int
}

// delivState is the Deliverables view's own state (line cursor, pending
// comments, searched contents).
// viewPos is a cursor line and the first line shown.
type viewPos struct{ cur, top int }

type delivState struct {
	cur, mark int
	marked    bool
	follow    bool // keep the cursor in view at the next draw
	n         int  // lines of the preview, as last drawn
	ok        bool // the preview can be commented on
	path      string
	lines     []string // the preview, without styles
	src       []int    // source line of each (0: unknown)
	rendered  bool     // the preview is not the source (Markdown, HTML)
	comments  map[string][]delivComment

	content map[string]contentEntry
	bytes   int
	jump    string // path + query the preview last jumped for

	links []string // the preview's hyperlinks as drawn (zones plink:N)
	back  []string // files a link was followed from (Backspace)

	raw              bool // the source instead of the formatted text
	wantSrc, wantOff int  // after r: the source line to show, and how far down
	// Where r left the view, and where the other view was: r again without
	// moving goes back to exactly there.
	at, was viewPos
	restore bool
	synced  *string
	syncedN int
}

// ---- Author ----

// delivAuthor: who made a deliverable. A file in an agent's own folder
// (or in research/<agent>/…) is that agent's; anything else goes to the
// orchestrator, which hands out the work.
func (m *tuiModel) delivAuthor(d deliverable) string {
	segs := strings.Split(filepath.ToSlash(d.Rel), "/")
	for _, s := range segs[:max(len(segs)-1, 0)] {
		if r := m.rowByName(s); r != nil {
			return r.Name
		}
	}
	// Who the document, or its task's card, says; only an agent of the office.
	if r := m.rowByName(m.docWriter(d)); r != nil {
		return r.Name
	}
	if o := m.h.Office().Orchestrator; o != "" {
		return o
	}
	for _, r := range m.d.Rows {
		if r.God {
			return r.Name
		}
	}
	if len(m.d.Rows) > 0 {
		return m.d.Rows[0].Name
	}
	return ""
}

// ---- Line mapping ----

// alnum keeps letters and digits, lowercase: a rendered line and its
// source line compare equal once bullets, emphasis marks and spacing go.
func alnum(s string) string {
	var b strings.Builder
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(unicode.ToLower(r))
		}
	}
	return b.String()
}

// previewSourceMap finds the source line (1-based) behind each preview
// line, going forward through the source. 0: not found (a tiny line, or
// text the renderer changed too much).
func previewSourceMap(prev []string, src string) []int {
	sl := strings.Split(strings.ReplaceAll(src, "\r\n", "\n"), "\n")
	norm := make([]string, len(sl))
	for i, l := range sl {
		norm[i] = alnum(l)
	}
	out := make([]int, len(prev))
	cur := 0
	for i, p := range prev {
		n := alnum(ansi.Strip(p))
		if len(n) < 3 {
			continue
		}
		for j := cur; j < len(sl); j++ {
			if strings.Contains(norm[j], n) {
				out[i], cur = j+1, j
				break
			}
		}
	}
	return out
}

// delivCommentable: a text file the preview shows as text.
func (m *tuiModel) delivCommentable(d deliverable) bool {
	switch strings.ToLower(fileExt(d.Path)) {
	case ".png", ".jpg", ".jpeg", ".gif":
		return false
	}
	e := m.delivText(d)
	return e.ok && d.Size > 0
}

// sync notes the drawn preview of d, for the cursor and the comments.
func (m *tuiModel) delivSync(d deliverable, lines []string) {
	dv := &m.dv
	if dv.path != d.Path {
		dv.cur, dv.marked, dv.at, dv.was, dv.restore = 0, false, viewPos{-1, -1}, viewPos{}, false
	}
	dv.path = d.Path
	dv.ok = m.delivCommentable(d)
	dv.n = len(lines)
	dv.cur = clampInt(dv.cur, 0, max(len(lines)-1, 0))
	if !dv.ok {
		dv.lines, dv.src = nil, nil
		return
	}
	defer func() {
		if dv.wantSrc > 0 { // r: the same place in the other view
			dv.cur = lineOf(dv.src, dv.wantSrc)
			m.prevTop = max(dv.cur-dv.wantOff, 0)
			if dv.restore {
				dv.cur, m.prevTop, dv.restore = clampInt(dv.at.cur, 0, max(len(lines)-1, 0)), dv.at.top, false
			}
			dv.at, dv.wantSrc = viewPos{dv.cur, m.prevTop}, 0
		}
	}()
	if len(lines) > 0 && dv.synced == &lines[0] && dv.syncedN == len(lines) {
		return // the same drawing as before
	}
	dv.synced, dv.syncedN = nil, 0
	if len(lines) > 0 {
		dv.synced, dv.syncedN = &lines[0], len(lines)
	}
	dv.lines = make([]string, len(lines))
	for i, l := range lines {
		dv.lines[i] = ansi.Strip(l)
	}
	switch strings.ToLower(fileExt(d.Path)) {
	case ".md", ".markdown", ".html", ".htm":
		dv.rendered = !dv.raw
	default:
		dv.rendered = false
	}
	dv.src = nil
	for _, p := range m.previews { // a text shown as it is knows its lines
		if p.src != nil && len(p.lines) == len(lines) && len(lines) > 0 && &p.lines[0] == &lines[0] {
			dv.src = p.src
		}
	}
	if dv.src == nil {
		dv.src = previewSourceMap(lines, m.delivText(d).text)
	}
}

// delivRange: the marked lines (or the cursor line), first and last.
func (dv *delivState) rangeLines() (int, int) {
	if !dv.marked {
		return dv.cur, dv.cur
	}
	return min(dv.cur, dv.mark), max(dv.cur, dv.mark)
}

// delivMove: the text scrolls d lines and the cursor with it, so that every
// key moves what is read; at the top and the end the cursor goes on alone.
func (m *tuiModel) delivMove(d int) {
	was := m.dv.cur
	m.dv.cur = clampInt(was+d, 0, max(m.dv.n-1, 0))
	m.prevTop = clampInt(clampInt(m.prevTop, 0, m.prevMax)+m.dv.cur-was, 0, m.prevMax)
	m.dv.follow = true
}

// delivCommentAt makes the comment for preview lines a..b (0-based).
func (m *tuiModel) delivCommentAt(d deliverable, a, b int) delivComment {
	dv := &m.dv
	c := delivComment{Path: d.Path, From: a + 1, To: b + 1}
	lo, hi := 0, 0
	known := true
	for i := a; i <= b && i < len(dv.src); i++ {
		s := dv.src[i]
		if s == 0 {
			if strings.TrimSpace(dv.lines[i]) != "" {
				known = false
			}
			continue
		}
		if lo == 0 || s < lo {
			lo = s
		}
		hi = max(hi, s)
	}
	if known && lo > 0 {
		c.Src0, c.Src1 = lo, hi
		sl := strings.Split(strings.ReplaceAll(m.delivText(d).text, "\r\n", "\n"), "\n")
		for j := lo - 1; j < min(hi, len(sl)) && len(c.Quote) < quoteMaxLines; j++ {
			c.Quote = append(c.Quote, hive.Clean(strings.TrimRight(sl[j], " \t"), 200))
		}
		return c
	}
	for i := a; i <= b && i < len(dv.lines) && len(c.Quote) < quoteMaxLines; i++ {
		if t := strings.TrimSpace(dv.lines[i]); t != "" {
			c.Quote = append(c.Quote, hive.Clean(t, 200))
		}
	}
	return c
}

// delivMarkedText: with a range marked in the preview, its text (the
// source lines it maps to, whole; else the preview's own text) and true.
func (m *tuiModel) delivMarkedText(d deliverable) (string, bool) {
	dv := &m.dv
	if !m.prevOpen || !dv.marked || dv.path != d.Path {
		return "", false
	}
	a, b := dv.rangeLines()
	c := m.delivCommentAt(d, a, b)
	if c.Src0 > 0 {
		sl := strings.Split(strings.ReplaceAll(m.delivText(d).text, "\r\n", "\n"), "\n")
		return strings.Join(sl[c.Src0-1:min(c.Src1, len(sl))], "\n") + "\n", true
	}
	var out []string
	for i := a; i <= b && i < len(dv.lines); i++ {
		out = append(out, strings.TrimRight(ansi.Strip(dv.lines[i]), " "))
	}
	return strings.Join(out, "\n") + "\n", true
}

// where is "lines 3-5" of the source, or of the rendered preview.
func (c delivComment) where() string {
	if c.Src0 > 0 {
		if c.Src1 > c.Src0 {
			return fmt.Sprintf("source lines %d-%d", c.Src0, c.Src1)
		}
		return fmt.Sprintf("source line %d", c.Src0)
	}
	if c.To > c.From {
		return fmt.Sprintf("rendered preview lines %d-%d (source lines unknown)", c.From, c.To)
	}
	return fmt.Sprintf("rendered preview line %d (source line unknown)", c.From)
}

// delivReviewMessage is every comment as one message, in file order.
func delivReviewMessage(rel, path string, rendered bool, cs []delivComment) (subject, body string) {
	cs = append([]delivComment{}, cs...)
	sort.SliceStable(cs, func(i, j int) bool { return cs[i].From < cs[j].From })
	subject = fmt.Sprintf("Comments on %s (%d)", hive.Clean(rel, 120), len(cs))
	var b strings.Builder
	fmt.Fprintf(&b, "The human read your deliverable %s and has %d comment(s) on it. Open the file with that path to see it in full.\n", path, len(cs))
	if rendered {
		b.WriteString("They read a rendered preview (Markdown or HTML), so line numbers are matched back to the source and may be a few lines off. Where a comment says \"rendered preview\", the quote is the text as shown, not the source.\n")
	}
	for i, c := range cs {
		fmt.Fprintf(&b, "\n%d. %s\n", i+1, c.where())
		for _, q := range c.Quote {
			b.WriteString("> " + q + "\n")
		}
		b.WriteString(c.Text + "\n")
	}
	return subject, b.String()
}

// ---- Keys ----

// delivReviewKey: the preview's line cursor and comments, and "ask about".
func (m *tuiModel) delivReviewKey(k string) (tea.Cmd, bool) {
	d := m.delivSelected()
	if d == nil || m.histOpen() {
		return nil, false
	}
	dv := &m.dv
	switch k {
	case "A":
		return m.askAbout(*d), true
	case "R":
		if len(dv.comments[d.Path]) == 0 && !(m.prevOpen && dv.ok) {
			return nil, false
		}
		return m.sendDelivComments(*d), true
	}
	if !m.prevOpen || !dv.ok {
		return nil, false
	}
	switch k {
	case " ":
		dv.marked, dv.mark = !dv.marked, dv.cur
		return nil, true
	case "c":
		m.openDelivComment(*d)
		return nil, true
	}
	return nil, false
}

// openDelivComment: c, a comment on the marked lines.
func (m *tuiModel) openDelivComment(d deliverable) {
	a, b := m.dv.rangeLines()
	if a >= len(m.dv.lines) {
		m.status = "pick a line of the preview (space marks a range)"
		return
	}
	c := m.delivCommentAt(d, a, b)
	m.modal = newForm("Comment on "+hive.Clean(d.Rel, 60)+" · "+c.where(), []field{areaField("Comment", "", "what the author should change here")}, func(m *tuiModel, v []string) tea.Cmd {
		if strings.TrimSpace(v[0]) == "" {
			m.modal.err = "Write the comment."
			return nil
		}
		c.Text = strings.TrimSpace(v[0])
		if m.dv.comments == nil {
			m.dv.comments = map[string][]delivComment{}
		}
		m.dv.comments[d.Path] = append(m.dv.comments[d.Path], c)
		m.dv.marked = false
		m.modal = nil
		m.status = fmt.Sprintf("%d comment(s) on %s waiting: R sends them to %s", len(m.dv.comments[d.Path]), d.Rel, m.delivAuthor(d))
		return nil
	})
	m.modal.ok = "Add"
}

// sendDelivComments: R, every waiting comment on the file, as one message.
func (m *tuiModel) sendDelivComments(d deliverable) tea.Cmd {
	cs := m.dv.comments[d.Path]
	if len(cs) == 0 {
		m.status = "no comments waiting on this file: → focuses the preview, c comments the line"
		return nil
	}
	author := m.delivAuthor(d)
	if author == "" {
		m.status = "nobody to send the comments to yet"
		return nil
	}
	rendered := m.dv.rendered
	c, h := m.c, m.h
	m.modal = newConfirm("Send comments", fmt.Sprintf("Send %d comment(s) on %s to %s as one message?", len(cs), hive.Clean(d.Rel, 80), author), func(m *tuiModel) tea.Cmd {
		delete(m.dv.comments, d.Path)
		return m.run(func() statusMsg {
			subj, body := delivReviewMessage(d.Rel, d.Path, rendered, cs)
			msg := h.Send(map[string]any{"to": author, "act": "request", "subject": subj, "body": body}, "human", nil)
			if c != nil {
				_, _ = office.RouteAndWake(c, h)
			}
			return statusMsg{text: fmt.Sprintf("comments sent to %s (%d, %s)", author, len(cs), msg.ID), reload: true}
		})
	})
	m.modal.ok = "Send"
	return nil
}

// askAbout: A, the chat to the author with the file cited, cursor ready.
func (m *tuiModel) askAbout(d deliverable) tea.Cmd {
	author := m.delivAuthor(d)
	if author == "" {
		m.status = "nobody to ask yet: o starts the orchestrator"
		return nil
	}
	cite := "About " + d.Path + ": "
	if r := m.rowByName(author); r != nil && r.Live {
		m.openMessage(author, cite)
		return nil
	}
	// Not running: mail it instead, which it reads when it starts.
	m.openCompose(author)
	if md := m.modal; md != nil && len(md.fields) == 4 {
		md.fields[2].in.SetValue("About " + hive.Clean(d.Rel, 100))
		md.fields[3].area.SetValue(cite)
		md.focusField(3)
		md.first = strings.Join(md.values(), "\x00")
	}
	return nil
}

// ---- Drawing ----

// delivGutter: the 2-cell mark before a preview line.
func (m *tuiModel) delivGutter(d deliverable, i int) string {
	dv := &m.dv
	a, b := dv.rangeLines()
	switch {
	case m.prevOpen && i == dv.cur:
		return stGold.Render("▸ ")
	case m.prevOpen && dv.marked && i >= a && i <= b:
		return stGold.Render("▌ ")
	}
	for _, c := range dv.comments[d.Path] {
		if i+1 >= c.From && i+1 <= c.To {
			return stFaint.Render("✎ ")
		}
	}
	return "  "
}

// ---- @-mentions ----

// mentionQuery: the text after the last @ the cursor is in (the @ starts
// the text or follows a space; no space since it).
func mentionQuery(v string) (string, bool) {
	i := strings.LastIndexByte(v, '@')
	if i < 0 || (i > 0 && !unicode.IsSpace(rune(v[i-1]))) {
		return "", false
	}
	q := v[i+1:]
	if strings.IndexFunc(q, unicode.IsSpace) >= 0 {
		return "", false
	}
	return q, true
}

// mentionItems: the deliverables the text after @ asks for (every word a
// part of the path; else the letters in order), newest first, at most 6.
func (m *tuiModel) mentionItems(v string) []deliverable {
	q, ok := mentionQuery(v)
	if !ok {
		return nil
	}
	q = strings.ToLower(q)
	var subseq, out []deliverable
	for _, d := range m.d.Delivs {
		rel := strings.ToLower(d.Rel)
		if strings.Contains(rel, q) {
			out = append(out, d)
		} else if isSubseq(q, rel) {
			subseq = append(subseq, d)
		}
	}
	out = append(out, subseq...)
	return out[:min(len(out), 6)]
}

func isSubseq(q, s string) bool {
	i := 0
	for _, r := range s {
		if i < len(q) && rune(q[i]) == r {
			i++
		}
	}
	return i == len(q)
}

// mentionKey: the picker under a message box. true: the key was used.
func (m *tuiModel) mentionKey(md *modal, f *field, msg tea.KeyMsg) (tea.Cmd, bool) {
	k := msg.String()
	if md.men.on {
		items := m.mentionItems(f.area.Value())
		switch k {
		case "up", "ctrl+p":
			md.men.sel = max(md.men.sel-1, 0)
			return nil, true
		case "down", "ctrl+n":
			md.men.sel = min(md.men.sel+1, max(len(items)-1, 0))
			return nil, true
		case "enter", "tab":
			md.men.on = false
			if len(items) == 0 {
				return nil, true
			}
			v := f.area.Value()
			f.area.SetValue(v[:strings.LastIndexByte(v, '@')] + items[min(md.men.sel, len(items)-1)].Path + " ")
			return nil, true
		}
	}
	cmd, ok := areaKey(&f.area, msg)
	if !ok {
		return nil, false
	}
	_, valid := mentionQuery(f.area.Value())
	if k == "@" {
		md.men = mentionState{on: valid}
	} else {
		md.men.on = md.men.on && valid
		md.men.sel = 0
	}
	return cmd, true
}

// mentionRows: the picker's lines, under the box.
func (m *tuiModel) mentionRows(v string, sel, w int) []string {
	items := m.mentionItems(v)
	q, _ := mentionQuery(v)
	rows := []string{"  " + stGold.Render(clip("@"+q+" · ↑↓ pick · Enter inserts its path · Esc closes", w-2))}
	if len(items) == 0 {
		return append(rows, "    "+stDim.Render("no deliverable matches"))
	}
	for i, d := range items {
		l := "  " + clipLeft(hive.Clean(d.Rel, 200), w-4)
		if i == min(sel, len(items)-1) {
			l = selLine(l, w-2)
		}
		rows = append(rows, "  "+l)
	}
	return rows
}

// ---- Search in the files ----

// binaryExts are never read for a search.
var binaryExts = map[string]bool{".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true, ".pdf": true, ".zip": true, ".xlsx": true, ".docx": true, ".pptx": true}

// delivText is a file's text (the first MiB), kept by path and time.
func (m *tuiModel) delivText(d deliverable) contentEntry {
	dv := &m.dv
	if e, ok := dv.content[d.Path]; ok && e.mod.Equal(d.ModTime) {
		return e
	}
	e := contentEntry{mod: d.ModTime}
	if !binaryExts[strings.ToLower(fileExt(d.Path))] {
		if b, err := readCappedN(d.Path, contentMaxFile); err == nil && !strings.ContainsRune(string(b[:min(len(b), 4096)]), 0) {
			e.text, e.ok = string(b), true
			e.lower = strings.ToLower(e.text)
		}
	}
	if dv.content == nil || dv.bytes+2*len(e.text) > contentMaxTotal {
		dv.content, dv.bytes = map[string]contentEntry{}, 0
	}
	dv.content[d.Path] = e
	dv.bytes += 2 * len(e.text)
	return e
}

// delivContentHas: the file's text holds every word.
func (m *tuiModel) delivContentHas(d deliverable, words []string) bool {
	e := m.delivText(d)
	if !e.ok {
		return false
	}
	for _, w := range words {
		if !strings.Contains(e.lower, w) {
			return false
		}
	}
	return true
}

// delivHit: the first line with the first word of the search, for the
// preview's header (line 1-based, 0: none).
func (m *tuiModel) delivHit(d deliverable) (int, string) {
	words := strings.Fields(strings.ToLower(m.vf.delivIn.Value()))
	if len(words) == 0 {
		return 0, ""
	}
	for i, l := range strings.Split(m.delivText(d).text, "\n") {
		if strings.Contains(strings.ToLower(l), words[0]) {
			return i + 1, hive.Clean(strings.TrimSpace(l), 160)
		}
	}
	return 0, ""
}

// delivContentOnly: the search found the file by its text, not its path.
func (m *tuiModel) delivContentOnly(d deliverable) bool {
	words := strings.Fields(strings.ToLower(m.vf.delivIn.Value()))
	if len(words) == 0 {
		return false
	}
	rel := strings.ToLower(d.Rel)
	for _, w := range words {
		if !strings.Contains(rel, w) {
			return true
		}
	}
	return false
}

// delivJump: a content match shows the preview at its first matching line,
// once for each file and search.
func (m *tuiModel) delivJump(d deliverable, lines []string) {
	q := strings.ToLower(strings.TrimSpace(m.vf.delivIn.Value()))
	key := d.Path + "\x00" + q
	if q == "" || m.dv.jump == key {
		return
	}
	m.dv.jump = key
	w := strings.Fields(q)[0]
	for i, l := range lines {
		if strings.Contains(strings.ToLower(ansi.Strip(l)), w) {
			m.prevTop = max(i-1, 0)
			if m.dv.ok {
				m.dv.cur = i
			}
			return
		}
	}
}

// delivMatchNote: what the search matched, under the preview's header.
func (m *tuiModel) delivMatchNote(d deliverable) string {
	if !m.delivContentOnly(d) {
		return "match: path"
	}
	if n, snip := m.delivHit(d); n > 0 {
		return fmt.Sprintf("match: text · line %d: %s", n, snip)
	}
	return "match: text"
}
