package main

// The Deliverables list as an office keeps it: a group for each topic
// folder with its main document first, the pinned files on top, the working
// files (data, logs, scripts) out of the way, what is new or changed since
// the human last opened it, and what is known of each document: its status,
// who wrote it, its task or ticket and its merge request.

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

const pinnedTopic = "Pinned"

// docsView is the list's own state.
type docsView struct {
	all    bool // the working files too
	st     *office.Docs
	stMod  time.Time
	opened string           // path and version last noted as opened
	folded map[string]bool  // without an office (no file to keep it in)
	meta   map[string]docFM // front matter, by path and version
}

// delivRow is a line of the list: a topic's head or a file.
type delivRow struct {
	topic  string // the group it is in ("": none)
	head   bool
	folded bool
	n      int // a head's files
	fresh  int // of them, new or changed
	d      deliverable
}

// ---- Topics ----

// workingExts: what agents make on the way, not what they hand over.
var workingExts = map[string]bool{".json": true, ".jsonl": true, ".ndjson": true, ".log": true, ".tmp": true, ".bak": true, ".lock": true, ".out": true, ".err": true,
	".sh": true, ".bash": true, ".zsh": true, ".ps1": true, ".bat": true, ".py": true, ".js": true, ".mjs": true, ".cjs": true, ".ts": true, ".tsx": true, ".jsx": true,
	".go": true, ".rb": true, ".rs": true, ".java": true, ".c": true, ".h": true, ".cpp": true, ".php": true, ".sql": true, ".css": true, ".map": true,
	".yaml": true, ".yml": true, ".toml": true, ".ini": true, ".env": true, ".xml": true, ".db": true, ".sqlite": true, ".pyc": true}

func isWorkingFile(d deliverable) bool { return workingExts[strings.ToLower(fileExt(d.Rel))] }

// topicOfDeliv: the folder a file is grouped in ("": right under research/).
func topicOfDeliv(d deliverable) string {
	t, _, ok := strings.Cut(filepath.ToSlash(d.Rel), "/")
	if !ok {
		return ""
	}
	return t
}

var reTopicDate = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}[-_ ]*`)

// mainRank says how likely a file is its folder's main document (0: the
// most). Agents are told to leave one per folder; it is not always named
// the same.
func mainRank(d deliverable) int {
	rel := filepath.ToSlash(d.Rel)
	depth := max(strings.Count(rel, "/")-1, 0)
	base := strings.ToLower(filepath.Base(rel))
	ext := fileExt(base)
	name := strings.TrimSuffix(base, ext)
	topic := strings.ToLower(reTopicDate.ReplaceAllString(topicOfDeliv(d), ""))
	r := 6
	switch ext {
	case ".md", ".markdown", ".html", ".htm", ".pdf", ".docx":
		r = 4
		switch {
		case name == "readme" || name == "index" || name == "main":
			r = 0
		case topic != "" && (name == topic || name == strings.ToLower(topicOfDeliv(d))):
			r = 1
		case name == "report" || name == "summary" || name == "overview":
			r = 2
		case strings.HasPrefix(name, "report") || strings.HasPrefix(name, "summary") || strings.HasSuffix(name, "-report") || strings.HasSuffix(name, "-summary"):
			r = 3
		}
	}
	return r + 10*depth
}

// delivRows: the list as drawn. In topics order: the pinned files, then a
// group per folder (its newest file says where it goes); a folder with one
// file is that file alone. The other orders are flat.
func (m *tuiModel) delivRows() []delivRow {
	l := m.delivs()
	if delivSorts[m.vf.delivSort%len(delivSorts)] != "topics" {
		out := make([]delivRow, len(l))
		for i, d := range l {
			out[i] = delivRow{d: d}
		}
		return out
	}
	st := m.docsState()
	groups := map[string][]deliverable{}
	var order []string
	add := func(t string, d deliverable) {
		if len(groups[t]) == 0 {
			order = append(order, t)
		}
		groups[t] = append(groups[t], d)
	}
	for _, d := range l {
		if st != nil && st.Docs[m.docKey(d)].Pin {
			add("\x00pin", d)
		}
	}
	n := 0
	for _, d := range l {
		if st != nil && st.Docs[m.docKey(d)].Pin {
			continue
		}
		t := topicOfDeliv(d)
		if t == "" { // a loose file: a line of its own, where its time puts it
			n++
			t = "\x00loose" + strconv.Itoa(n)
		}
		add(t, d)
	}
	var out []delivRow
	for _, t := range order {
		g := groups[t]
		name := t
		switch {
		case t == "\x00pin":
			name = pinnedTopic
		case len(g) == 1:
			out = append(out, delivRow{d: g[0]})
			continue
		default:
			best := 0
			for i := range g {
				if mainRank(g[i]) < mainRank(g[best]) {
					best = i
				}
			}
			first := g[best]
			g = append([]deliverable{first}, append(append([]deliverable{}, g[:best]...), g[best+1:]...)...)
		}
		h := delivRow{topic: name, head: true, n: len(g), d: g[0], folded: m.topicFolded(name) && !m.delivFiltered()}
		for _, d := range g {
			if m.docNews(d) != "" {
				h.fresh++
			}
		}
		out = append(out, h)
		if h.folded {
			continue
		}
		for _, d := range g {
			out = append(out, delivRow{topic: name, d: d})
		}
	}
	return out
}

// delivHidden: the working files left out of the list.
func (m *tuiModel) delivHidden() int {
	if m.dl.all || m.delivFiltered() {
		return 0
	}
	n := 0
	for _, d := range m.d.Delivs {
		if m.workingHidden(d) {
			n++
		}
	}
	return n
}

// workingHidden: a working file, unless the human pinned it.
func (m *tuiModel) workingHidden(d deliverable) bool {
	if !isWorkingFile(d) {
		return false
	}
	st := m.docsState()
	return st == nil || !st.Docs[m.docKey(d)].Pin
}

func (m *tuiModel) delivRow() *delivRow {
	l := m.delivRows()
	if i := m.sel[navDelivs]; i >= 0 && i < len(l) {
		return &l[i]
	}
	return nil
}

// rowKey names a row, to find it again when the list changes.
func (r delivRow) rowKey() string {
	if r.head {
		return "\x00" + r.topic
	}
	return r.d.Path
}

// ---- State ----

func (m *tuiModel) docKey(d deliverable) string {
	if m.h == nil {
		return d.Rel
	}
	return office.DocKey(m.h, d.Path)
}

// docsState is what the human did with the files, read again when another
// pane wrote it (nil without an office).
func (m *tuiModel) docsState() *office.Docs {
	if m.h == nil {
		return nil
	}
	if m.dl.st != nil && !m.dl.stMod.IsZero() && m.clock.Equal(m.dl.stMod) {
		return m.dl.st // read this tick
	}
	m.dl.st, m.dl.stMod = office.LoadDocs(m.h), m.clock
	return m.dl.st
}

func (m *tuiModel) updateDocs(fn func(d *office.Docs)) {
	if m.h == nil {
		return
	}
	st, err := office.UpdateDocs(m.h, fn)
	if err != nil {
		m.status, m.bad = "not saved: "+err.Error(), true
	}
	m.dl.st, m.dl.stMod = st, m.clock
}

// docNews: "new", "changed" since the human last opened it, or "".
func (m *tuiModel) docNews(d deliverable) string {
	if st := m.docsState(); st != nil {
		return st.News(m.docKey(d), d.ModTime, d.Size)
	}
	return ""
}

// noteOpened: the file in the focused preview counts as opened, this
// version of it.
func (m *tuiModel) noteOpened() {
	if m.h == nil || m.nav != navDelivs || !m.prevOpen {
		return
	}
	d := m.delivSelected()
	if d == nil {
		return
	}
	m.markOpened(*d)
}

func (m *tuiModel) markOpened(d deliverable) {
	key := d.Path + "\x00" + d.ModTime.String()
	if m.h == nil || m.dl.opened == key {
		return
	}
	m.dl.opened = key
	if st, err := office.OpenedDoc(m.h, d.Path); err == nil {
		m.dl.st, m.dl.stMod = st, m.clock
	}
}

func (m *tuiModel) topicFolded(t string) bool {
	if st := m.docsState(); st != nil {
		return slices.Contains(st.Folded, t)
	}
	return m.dl.folded[t]
}

// foldTopic opens or closes a topic, and leaves its head selected.
func (m *tuiModel) foldTopic(t string, folded bool) {
	if m.h == nil {
		if m.dl.folded == nil {
			m.dl.folded = map[string]bool{}
		}
		m.dl.folded[t] = folded
	}
	m.updateDocs(func(d *office.Docs) {
		d.Folded = slices.DeleteFunc(d.Folded, func(s string) bool { return s == t })
		if folded {
			d.Folded = append(d.Folded, t)
		}
	})
	m.selDelivRow("\x00" + t)
}

func (m *tuiModel) selDelivRow(key string) bool {
	for i, r := range m.delivRows() {
		if r.rowKey() == key {
			m.sel[navDelivs] = i
			return true
		}
	}
	m.clampSel()
	return false
}

// ---- What a document says of itself ----

// docFM is a document's own fields: a Markdown file's front matter, an HTML
// page's <meta name="…">.
type docFM struct{ status, author, task, ticket, mr string }

var (
	reFMField = regexp.MustCompile(`^([A-Za-z_ -]{2,20}):\s*(.*?)\s*$`)
	reFMMeta  = regexp.MustCompile(`(?i)<meta\s+name="(status|author|task|ticket|mr|pr)"\s+content="([^"]*)"`)
	reTicket  = regexp.MustCompile(`\b[A-Z][A-Z0-9]{1,9}-\d+\b`)
	reMRURL   = regexp.MustCompile(`https?://[^\s<>()\[\]"'` + "`" + `]+/(?:pull|merge_requests|pull-requests)/\d+`)
)

func parseDocFM(text string) docFM {
	var f docFM
	set := func(k, v string) {
		v = hive.Clean(strings.Trim(v, `"'`), 200)
		switch strings.ToLower(k) {
		case "status":
			f.status = office.ParseDocStatus(v)
		case "author", "by":
			f.author = v
		case "task":
			f.task = v
		case "ticket", "issue":
			f.ticket = v
		case "mr", "pr", "merge request", "pull request":
			f.mr = v
		}
	}
	for _, g := range reFMMeta.FindAllStringSubmatch(text[:min(len(text), 8192)], -1) {
		set(g[1], g[2])
	}
	if ls := strings.SplitN(text, "\n", 42); strings.TrimSpace(ls[0]) == "---" {
		for _, l := range ls[1:min(len(ls), 41)] {
			l = strings.TrimRight(l, "\r")
			if strings.TrimSpace(l) == "---" {
				break
			}
			if g := reFMField.FindStringSubmatch(l); g != nil {
				set(g[1], g[2])
			}
		}
	}
	return f
}

func (m *tuiModel) docFM(d deliverable) docFM {
	switch strings.ToLower(fileExt(d.Path)) {
	case ".md", ".markdown", ".html", ".htm":
	default:
		return docFM{}
	}
	key := d.Path + "\x00" + d.ModTime.String()
	if f, ok := m.dl.meta[key]; ok {
		return f
	}
	f := parseDocFM(m.delivText(d).text)
	if m.dl.meta == nil || len(m.dl.meta) > 600 {
		m.dl.meta = map[string]docFM{}
	}
	m.dl.meta[key] = f
	return f
}

// docStatus: the human's word, else the document's own. note says that it
// was given to an older version.
func (m *tuiModel) docStatus(d deliverable) (status, note string) {
	if st := m.docsState(); st != nil {
		s, stale := st.StatusOfDoc(m.docKey(d), d.ModTime)
		switch {
		case s != "" && !stale:
			return s, ""
		case s == office.DocApproved:
			return office.DocReview, "changed since you approved it"
		case s == office.DocOutdated:
			return office.DocReview, "rewritten since you called it outdated"
		}
	}
	return m.docFM(d).status, ""
}

func docStatusStyle(s string) lipgloss.Style {
	switch s {
	case office.DocApproved:
		return fg(colWorking)
	case office.DocReview:
		return stGold
	case office.DocOutdated:
		return fg(colBlocked)
	}
	return stFaint
}

// docTask: the card a document belongs to: the one it names, else the one
// that names it as its deliverable (the file, or its folder).
func (m *tuiModel) docTask(d deliverable) *taskCard {
	if t := m.docFM(d).task; t != "" {
		for i, c := range m.d.Tasks {
			if strings.EqualFold(c.ID, t) {
				return &m.d.Tasks[i]
			}
		}
	}
	rel, topic := filepath.ToSlash(d.Rel), topicOfDeliv(d)
	folder := -1
	for i, c := range m.d.Tasks {
		del := strings.TrimRight(filepath.ToSlash(c.Deliverable), "/")
		switch {
		case del == "":
		case strings.HasSuffix(del, "/"+rel) || del == rel:
			return &m.d.Tasks[i]
		case topic != "" && folder < 0 && (del == topic || strings.HasSuffix(del, "research/"+topic) || strings.Contains(del, "research/"+topic+"/")):
			folder = i
		}
	}
	if folder >= 0 {
		return &m.d.Tasks[folder]
	}
	return nil
}

// docWriter: who wrote it, when something says so ("": unknown).
func (m *tuiModel) docWriter(d deliverable) string {
	if a := m.docFM(d).author; a != "" {
		return a
	}
	segs := strings.Split(filepath.ToSlash(d.Rel), "/")
	for _, s := range segs[:max(len(segs)-1, 0)] {
		if r := m.rowByName(s); r != nil {
			return r.Name
		}
	}
	if c := m.docTask(d); c != nil {
		return c.Assignee
	}
	return ""
}

// docTicket: the ticket it names, or the one its folder is called after.
func (m *tuiModel) docTicket(d deliverable) string {
	if t := m.docFM(d).ticket; t != "" {
		return t
	}
	return reTicket.FindString(topicOfDeliv(d))
}

// docMR: the merge request it names, the first one it links to, else its
// writer's when the branch carries the document's ticket.
func (m *tuiModel) docMR(d deliverable) string {
	if v := m.docFM(d).mr; v != "" {
		return v
	}
	if u := reMRURL.FindString(m.delivText(d).text); u != "" {
		return u
	}
	if t := m.docTicket(d); t != "" && m.h != nil {
		if w := m.docWriter(d); hive.NameRe.MatchString(w) {
			if pr := office.LoadPR(m.h, w); pr != nil && strings.Contains(strings.ToLower(pr.Branch), strings.ToLower(t)) {
				return pr.URL
			}
		}
	}
	return ""
}

// shortMR: "MR !12", "PR #12" from its address.
func shortMR(u string) string {
	i := strings.LastIndexByte(u, '/')
	if i < 0 || i+1 == len(u) {
		return "MR " + u
	}
	if strings.Contains(u, "/merge_requests/") {
		return "MR !" + u[i+1:]
	}
	return "PR #" + u[i+1:]
}

// docMetaLine is the preview's line on the document ("": nothing known).
func (m *tuiModel) docMetaLine(d deliverable) string {
	var p []string
	if s, note := m.docStatus(d); s != "" {
		s = docStatusStyle(s).Render(s)
		if note != "" {
			s += stDim.Render(" (" + note + ")")
		}
		p = append(p, s)
	}
	if w := m.docWriter(d); w != "" {
		p = append(p, stDim.Render("by "+hive.Clean(w, 40)))
	}
	if c := m.docTask(d); c != nil {
		p = append(p, stDim.Render(strings.TrimSpace("task "+hive.Clean(c.ID, 20))+" ("+statusWord(c.Status)+")"))
	}
	if t := m.docTicket(d); t != "" {
		p = append(p, stDim.Render(hive.Clean(t, 40)))
	}
	if u := m.docMR(d); u != "" {
		s := stDim.Render(hive.Clean(shortMR(u), 60))
		if isWebURL(u) && safeURL(u) {
			s = osc8(u, s)
		}
		p = append(p, s)
	}
	if s := m.docChangeNote(d); s != "" {
		p = append(p, s)
	}
	return strings.Join(p, stFaint.Render(" · "))
}

func (m *tuiModel) docChangeNote(d deliverable) string {
	st := m.docsState()
	if st == nil {
		return ""
	}
	_, seen := st.DocBefore(m.h, m.docKey(d), d.ModTime, d.Size)
	switch {
	case st.News(m.docKey(d), d.ModTime, d.Size) == "new":
		return fg(colWorking).Render("new")
	case seen.IsZero():
		return ""
	}
	return fg(colWorking).Render("changed since " + since(seen, m.clock) + ": D shows it")
}

// ---- What changed ----

type docDiffMsg struct {
	title string
	lines []string
	err   error
}

// docDiff compares the kept copy with the file, as git shows it.
func docDiff(old, now string) ([]string, error) {
	cmd := exec.Command("git", "diff", "--no-index", "--no-color", "--no-ext-diff", "--no-textconv", "-U2", "--", old, now)
	cmd.Dir = os.TempDir()
	out, err := cmd.Output()
	var ee *exec.ExitError
	if err != nil && !(errors.As(err, &ee) && ee.ExitCode() == 1) {
		return nil, fmt.Errorf("git diff: %w", err)
	}
	_, body, ok := strings.Cut(string(out), "\n@@")
	if !ok {
		return nil, nil
	}
	return strings.Split(strings.TrimRight("@@"+body, "\n"), "\n"), nil
}

// showDocDiff: D, what changed since the human last opened the file.
func (m *tuiModel) showDocDiff(d deliverable) tea.Cmd {
	st := m.docsState()
	if st == nil {
		return nil
	}
	old, seen := st.DocBefore(m.h, m.docKey(d), d.ModTime, d.Size)
	if old == "" {
		m.status = "nothing to compare with: it has not changed since you first opened it (H: its git history)"
		return nil
	}
	title := "Changed since " + since(seen, m.clock) + " · " + hive.Clean(filepath.Base(d.Rel), 80)
	m.markOpened(d)
	return func() tea.Msg {
		l, err := docDiff(old, d.Path)
		return docDiffMsg{title, l, err}
	}
}

func (m *tuiModel) docDiffDone(msg docDiffMsg) {
	switch {
	case msg.err != nil:
		m.status, m.bad = msg.err.Error(), true
		return
	case len(msg.lines) == 0:
		m.status = "the text is the same"
		return
	}
	md := newText(msg.title, nil)
	md.wide = 160
	md.draw = func(m *tuiModel, w int) []string {
		var out []string
		for _, l := range msg.lines {
			st := lipgloss.NewStyle()
			switch {
			case strings.HasPrefix(l, "@@"):
				st = stFaint
				if len(out) > 0 {
					out = append(out, "")
				}
			case strings.HasPrefix(l, "+"):
				st = fg(colWorking)
			case strings.HasPrefix(l, "-"):
				st = fg(colBlocked)
			}
			mark := l[:min(len(l), 1)]
			if mark == "@" {
				out = append(out, st.Render(clip(hive.Clean(l, 200), w)))
				continue
			}
			parts, _ := plainLines(strings.TrimPrefix(l, mark), w-2, 200)
			for _, p := range parts {
				out = append(out, st.Render(fit(mark, 2)+p))
			}
		}
		return out
	}
	m.modal = md
}

// ---- Keys ----

// setDocStatus: t, the status menu.
func (m *tuiModel) setDocStatus(d deliverable) {
	set := func(s string, tell string) func(m *tuiModel) tea.Cmd {
		return func(m *tuiModel) tea.Cmd {
			m.updateDocs(func(st *office.Docs) {
				k := m.docKey(d)
				e := st.Docs[k]
				e.Status, e.StatusOf = s, d.ModTime
				if s == "" {
					e.StatusOf = time.Time{}
				}
				st.Docs[k] = e
			})
			m.status = hive.Clean(filepath.Base(d.Rel), 80) + ": " + orDefaultStr(s, "no status of yours")
			if tell == "" {
				return nil
			}
			c, h, text := m.c, m.h, m.status
			return m.run(func() statusMsg {
				h.Send(map[string]any{"to": tell, "act": "inform", "subject": hive.Clean(d.Rel, 120) + " is " + s,
					"body": "The human read your deliverable " + d.Path + " and marked it " + s + "."}, "human", nil)
				if c != nil {
					_, _ = office.RouteAndWake(c, h)
				}
				return statusMsg{text: text + " · " + tell + " was told", reload: true}
			})
		}
	}
	var items []menuItem
	for _, s := range office.DocStatuses {
		items = append(items, menuItem{strings.ToUpper(s[:1]) + s[1:], "", set(s, "")})
	}
	if a := m.delivAuthor(d); a != "" {
		items = append(items, menuItem{"Approved, and tell " + a, "", set(office.DocApproved, a)}, menuItem{"Outdated, and tell " + a, "", set(office.DocOutdated, a)})
	}
	items = append(items, menuItem{"No status (the document's own, if it says one)", "", set("", "")})
	m.modal = newMenu("Status of "+hive.Clean(filepath.Base(d.Rel), 60), items)
}

func (m *tuiModel) pinDoc(d deliverable) {
	if m.h == nil {
		return
	}
	on := false
	m.updateDocs(func(st *office.Docs) {
		k := m.docKey(d)
		e := st.Docs[k]
		e.Pin = !e.Pin
		on = e.Pin
		st.Docs[k] = e
	})
	m.selDelivRow(d.Path)
	m.status = map[bool]string{true: "pinned ", false: "unpinned "}[on] + hive.Clean(d.Rel, 120)
}

// docsKey: the list's topics, pins, statuses and working files.
func (m *tuiModel) docsKey(k string) (tea.Cmd, bool) {
	if m.histOpen() {
		return nil, false
	}
	if r := m.delivRow(); r != nil && !m.prevOpen && !m.rd.on {
		switch {
		case r.head && k == "enter", r.head && r.folded && (k == "right" || k == "l"):
			m.foldTopic(r.topic, !r.folded)
			return nil, true
		case (k == "left" || k == "h") && r.topic != "" && !r.folded:
			m.foldTopic(r.topic, true)
			return nil, true
		}
	}
	if k == "." && !m.rd.on {
		m.dl.all = !m.dl.all
		m.status = map[bool]string{true: "every file, the working ones too", false: "working files (data, logs, scripts) hidden"}[m.dl.all]
		m.clampSel()
		return nil, true
	}
	d := m.delivSelected()
	if d == nil {
		return nil, false
	}
	switch k {
	case "*":
		m.pinDoc(*d)
	case "t":
		m.setDocStatus(*d)
	case "D":
		return m.showDocDiff(*d), true
	default:
		return nil, false
	}
	return nil, true
}

// ---- Drawing ----

// delivLine draws a row of the list in cw cells.
func (m *tuiModel) delivLine(r delivRow, cw int, searching bool) string {
	if r.head {
		mark := "▾ "
		if r.folded {
			mark = "▸ "
		}
		tail := " " + itoa(r.n)
		if r.fresh > 0 {
			tail += fmt.Sprintf(" · %d new", r.fresh)
		}
		name := r.topic
		if name == pinnedTopic {
			mark = "★ "
		}
		return "  " + stGold.Render(mark) + stCream.Bold(true).Render(clip(hive.Clean(name, 200), max(cw-4-vw(tail), 4))) + stFaint.Render(tail)
	}
	d := r.d
	lead := "  "
	switch m.docNews(d) {
	case "new":
		lead = fg(colWorking).Render("● ")
	case "changed":
		lead = fg(colWorking).Render("~ ")
	}
	if searching && m.delivContentOnly(d) {
		lead = stGold.Render("¶ ") // found by its text, not its path
	}
	meta := fit(strings.TrimSuffix(since(d.ModTime, m.clock), " ago"), 5) + fit(humanSize(d.Size), 7)
	name, in := d.Rel, ""
	if r.topic != "" {
		in = "  "
		if r.topic != pinnedTopic {
			name = strings.TrimPrefix(filepath.ToSlash(d.Rel), r.topic+"/")
		}
	}
	tag := ""
	if s, _ := m.docStatus(d); s != "" {
		if cw >= 44 {
			tag = " " + docStatusStyle(s).Render(s)
		} else {
			tag = " " + docStatusStyle(s).Render(map[string]string{office.DocApproved: "✓", office.DocReview: "?", office.DocOutdated: "✗"}[s])
		}
	}
	return lead + in + stFaint.Render(meta) + clipLeft(hive.Clean(name, 400), max(cw-14-vw(in)-vw(tag), 6)) + tag
}

// sortDelivs puts the flat orders in order.
func sortDelivs(out []deliverable, by string) {
	switch by {
	case "name":
		sort.SliceStable(out, func(i, j int) bool { return strings.ToLower(out[i].Rel) < strings.ToLower(out[j].Rel) })
	case "size":
		sort.SliceStable(out, func(i, j int) bool { return out[i].Size > out[j].Size })
	}
}
