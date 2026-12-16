package main

// Search and filters for the Tasks and Deliverables views, the agents
// graph's toggle, and a deliverable's git history: the commits that
// touched the file (when its folder is in a git repository, as the hive
// is) and any older version of it in the preview.

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"scranton-branch-herdr/internal/hive"
)

// Deliverables' orders (v cycles them).
var delivSorts = []string{"newest", "name", "size"}

// viewFilters is what the human narrowed the views to.
type viewFilters struct {
	graph bool // Agents: the graph instead of the list

	taskIn     textinput.Model
	taskFocus  bool
	taskStatus string // "": every status

	delivIn    textinput.Model
	delivFocus bool
	delivType  string // an extension; "": all
	delivAgent string // whose folder ("research" for research/); "": all
	delivSort  int

	hist *fileHist
}

func newViewFilters() viewFilters {
	v := viewFilters{taskIn: textinput.New(), delivIn: textinput.New()}
	v.taskIn.Prompt, v.delivIn.Prompt = "⌕ ", "⌕ "
	v.taskIn.Placeholder = "title, who or status"
	v.delivIn.Placeholder = "path or name"
	return v
}

// ---- Tasks ----

// normTaskStatus folds a status's spellings into the board's words.
func normTaskStatus(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	switch s {
	case "in_progress", "in-progress", "active", "working":
		return "doing"
	case "complete", "completed":
		return "done"
	case "canceled":
		return "cancelled"
	case "pending", "":
		return "todo"
	}
	return s
}

// taskShown: the card passes the search and the status filter.
func (m *tuiModel) taskShown(c taskCard) bool {
	if f := m.vf.taskStatus; f != "" && normTaskStatus(c.Status) != f {
		return false
	}
	q := strings.ToLower(strings.TrimSpace(m.vf.taskIn.Value()))
	if q == "" {
		return true
	}
	hay := strings.ToLower(strings.Join([]string{c.ID, c.Title, c.Assignee, c.Status, statusWord(c.Status), c.Priority}, " "))
	for _, w := range strings.Fields(q) {
		if !strings.Contains(hay, w) {
			return false
		}
	}
	return true
}

func (m *tuiModel) taskFiltered() bool {
	return m.vf.taskStatus != "" || strings.TrimSpace(m.vf.taskIn.Value()) != ""
}

// cycleStatus: the next status of the filter ("" is all).
func cycleStatus(now string) string {
	all := append([]string{""}, hive.TaskStatuses...)
	for i, s := range all {
		if s == now {
			return all[(i+1)%len(all)]
		}
	}
	return ""
}

// taskFilterKey: / searches, f cycles the status filter.
func (m *tuiModel) taskFilterKey(k string) bool {
	switch k {
	case "/":
		m.vf.taskFocus = true
		m.vf.taskIn.Focus()
	case "f":
		m.vf.taskStatus = cycleStatus(m.vf.taskStatus)
		m.status = "tasks: " + orDefaultStr(statusWordOrAll(m.vf.taskStatus), "every status")
		m.clampSel()
	default:
		return false
	}
	return true
}

func statusWordOrAll(s string) string {
	if s == "" {
		return "every status"
	}
	return statusWord(s)
}

// taskSearchLine: the search box and the filter, over the board.
func (m *tuiModel) taskSearchLine(x0, y0, w int) string {
	right := "  f " + statusWordOrAll(m.vf.taskStatus)
	n := 0
	for _, c := range m.d.Tasks {
		if m.taskShown(c) {
			n++
		}
	}
	right += " · " + itoa(n) + " of " + itoa(len(m.d.Tasks))
	m.vf.taskIn.Width = max(w-vw(right)-6, 8)
	m.z.add(x0, y0, w, 1, "fin:tasks")
	return fit(" "+m.vf.taskIn.View(), w-vw(right)) + stFaint.Render(right)
}

// ---- Deliverables ----

// delivAgentOf: whose folder a deliverable is in ("research" for research/).
func (m *tuiModel) delivAgentOf(d deliverable) string {
	if a, _, ok := strings.Cut(d.Rel, "/"); ok && m.rowByName(a) != nil {
		return a
	}
	return "research"
}

func delivTypeOf(d deliverable) string {
	if e := strings.ToLower(fileExt(d.Rel)); e != "" {
		return e
	}
	return "(none)"
}

// delivs: the deliverables shown, searched, filtered and in order.
func (m *tuiModel) delivs() []deliverable {
	q := strings.ToLower(strings.TrimSpace(m.vf.delivIn.Value()))
	if q == "" && m.vf.delivType == "" && m.vf.delivAgent == "" && m.vf.delivSort == 0 {
		return m.d.Delivs
	}
	var out []deliverable
	for _, d := range m.d.Delivs {
		if m.vf.delivType != "" && delivTypeOf(d) != m.vf.delivType {
			continue
		}
		if m.vf.delivAgent != "" && m.delivAgentOf(d) != m.vf.delivAgent {
			continue
		}
		if q != "" {
			// The path, or else the text of the file (cached by time).
			hay, ok := strings.ToLower(d.Rel), true
			for _, w := range strings.Fields(q) {
				ok = ok && strings.Contains(hay, w)
			}
			if !ok && !m.delivContentHas(d, strings.Fields(q)) {
				continue
			}
		}
		out = append(out, d)
	}
	switch delivSorts[m.vf.delivSort%len(delivSorts)] {
	case "name":
		sort.SliceStable(out, func(i, j int) bool { return strings.ToLower(out[i].Rel) < strings.ToLower(out[j].Rel) })
	case "size":
		sort.SliceStable(out, func(i, j int) bool { return out[i].Size > out[j].Size })
	}
	return out
}

func (m *tuiModel) delivFiltered() bool {
	return m.vf.delivType != "" || m.vf.delivAgent != "" || strings.TrimSpace(m.vf.delivIn.Value()) != ""
}

// cycleValue: the next of the values found ("" is all).
func cycleValue(now string, vals []string) string {
	all := append([]string{""}, vals...)
	for i, s := range all {
		if s == now {
			return all[(i+1)%len(all)]
		}
	}
	return ""
}

func (m *tuiModel) delivValues(of func(deliverable) string) []string {
	seen := map[string]string{}
	for _, d := range m.d.Delivs {
		seen[of(d)] = ""
	}
	return sortedMapKeys(seen)
}

// delivSelected: the selected deliverable, if any.
func (m *tuiModel) delivSelected() *deliverable {
	l := m.delivs()
	if i := m.sel[navDelivs]; i >= 0 && i < len(l) {
		return &l[i]
	}
	return nil
}

// histOpen: the history is open, for the selected file.
func (m *tuiModel) histOpen() bool {
	d := m.delivSelected()
	return m.vf.hist != nil && d != nil && m.vf.hist.path == d.Path
}

// delivFilterKey: / search, f type, F folder, v order, H history; in the
// history ⏎ shows the selected version, ← H close it.
func (m *tuiModel) delivFilterKey(k string) (tea.Cmd, bool) {
	if m.histOpen() {
		switch k {
		case "enter":
			return m.showVersion(), true
		case "H", "left", "h":
			m.vf.hist, m.prevTop = nil, 0
			return nil, true
		}
	}
	reset := func() {
		m.sel[navDelivs], m.prevTop, m.vf.hist = 0, 0, nil
		m.clampSel()
	}
	switch k {
	case "/":
		m.vf.delivFocus = true
		m.vf.delivIn.Focus()
	case "f":
		m.vf.delivType = cycleValue(m.vf.delivType, m.delivValues(delivTypeOf))
		m.status = "deliverables: " + orDefaultStr(m.vf.delivType, "every type")
		reset()
	case "F":
		m.vf.delivAgent = cycleValue(m.vf.delivAgent, m.delivValues(m.delivAgentOf))
		m.status = "deliverables: " + orDefaultStr(m.vf.delivAgent, "every folder")
		reset()
	case "v":
		m.vf.delivSort = (m.vf.delivSort + 1) % len(delivSorts)
		m.status = "deliverables by " + delivSorts[m.vf.delivSort]
		reset()
	case "H":
		d := m.delivSelected()
		if d == nil {
			return nil, true
		}
		m.vf.hist = &fileHist{path: d.Path, loading: true, shown: -1}
		m.prevTop = 0
		return histCmd(d.Path), true
	default:
		return nil, false
	}
	return nil, true
}

// filterTypingKey: a search box of Tasks or Deliverables has the keys;
// the view follows each one. ⏎ keeps the search, Esc clears it.
func (m *tuiModel) filterTypingKey(msg tea.KeyMsg) tea.Cmd {
	in, focus := &m.vf.taskIn, &m.vf.taskFocus
	if m.nav == navDelivs {
		in, focus = &m.vf.delivIn, &m.vf.delivFocus
	}
	switch msg.String() {
	case "esc":
		in.SetValue("")
		fallthrough
	case "enter", "tab", "down", "up":
		*focus = false
		in.Blur()
		m.clampSel()
		return nil
	}
	before := in.Value()
	var cmd tea.Cmd
	*in, cmd = in.Update(msg)
	if in.Value() != before {
		if m.nav == navDelivs {
			m.sel[navDelivs], m.prevTop, m.vf.hist = 0, 0, nil
		}
		m.clampSel()
	}
	return cmd
}

// escFilters: Esc leaves the graph, closes a history, then clears the
// view's search and filters. false: nothing to undo.
func (m *tuiModel) escFilters() bool {
	switch {
	case m.nav == navAgents && m.vf.graph:
		m.vf.graph = false
	case m.nav == navDelivs && m.histOpen():
		m.vf.hist, m.prevTop = nil, 0
	case m.nav == navDelivs && m.delivFiltered():
		m.vf.delivIn.SetValue("")
		m.vf.delivType, m.vf.delivAgent, m.sel[navDelivs] = "", "", 0
		m.status = "deliverables: every file"
	case m.nav == navSecrets && strings.TrimSpace(m.sv.in.Value()) != "":
		m.sv.in.SetValue("")
		m.sel[navSecrets] = 0
	case m.nav == navTasks && m.taskFiltered():
		m.vf.taskIn.SetValue("")
		m.vf.taskStatus = ""
		m.status = "tasks: every card"
	default:
		return false
	}
	m.clampSel()
	return true
}

// blurFilters: a click elsewhere leaves the search boxes.
func (m *tuiModel) blurFilters() {
	m.vf.taskFocus, m.vf.delivFocus, m.sv.focus = false, false, false
	m.sv.in.Blur()
	m.vf.taskIn.Blur()
	m.vf.delivIn.Blur()
}

// filterClick: the search boxes, a commit in a history.
func (m *tuiModel) filterClick(kind string, i int, double bool) tea.Cmd {
	switch kind {
	case "fin":
		if m.nav == navDelivs {
			m.vf.delivFocus = true
			m.vf.delivIn.Focus()
		} else {
			m.vf.taskFocus = true
			m.vf.taskIn.Focus()
		}
	case "hist":
		if m.vf.hist != nil {
			again := m.vf.hist.sel == i
			m.vf.hist.sel = clampInt(i, 0, max(len(m.vf.hist.commits)-1, 0))
			if again || double {
				return m.showVersion()
			}
		}
	}
	return nil
}

// delivSearchLine: the search box and the filters, atop the list.
func (m *tuiModel) delivSearchLine(x0, y0, w int) string {
	var f []string
	if m.vf.delivType != "" {
		f = append(f, "f "+m.vf.delivType)
	}
	if m.vf.delivAgent != "" {
		f = append(f, "F "+m.vf.delivAgent)
	}
	right := ""
	if len(f) > 0 {
		right = "  " + hive.Clean(strings.Join(f, " · "), 60)
	}
	if strings.TrimSpace(m.vf.delivIn.Value()) != "" {
		right += "  ¶ in the text"
	}
	m.vf.delivIn.Width = max(w-vw(right)-4, 6)
	m.z.add(x0, y0, w, 1, "fin:delivs")
	return fit(m.vf.delivIn.View(), w-vw(right)) + stGold.Render(right)
}

// ---- History ----

// histCommit is one commit that touched a file.
type histCommit struct {
	SHA, Author, Subject, Path string // Path: the file there, from the repository's top
	At                         time.Time
}

// fileHist is a file's history, and the version the preview shows.
type fileHist struct {
	path    string
	top     string // the repository
	commits []histCommit
	err     string
	loading bool
	sel     int
	shown   int          // the commit shown; -1: the file as it is now
	ver     *deliverable // that version, in a temporary file
}

type histMsg struct {
	path, top string
	commits   []histCommit
	err       error
}

type verMsg struct {
	path string
	idx  int
	ver  deliverable
	err  error
}

// runGit runs git in dir with explicit arguments; it takes no lock, so
// the main process's commits to the hive go on undisturbed.
func runGit(dir string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir, "-c", "core.quotepath=off"}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.Output()
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok && len(ee.Stderr) > 0 {
			return nil, &gitErr{strings.TrimSpace(string(ee.Stderr))}
		}
		return nil, err
	}
	return out, nil
}

type gitErr struct{ s string }

func (e *gitErr) Error() string { return e.s }

// fileHistory: the commits that touched a file, newest first (50 at most).
func fileHistory(path string) (string, []histCommit, error) {
	dir := filepath.Dir(path)
	top, err := runGit(dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", nil, &gitErr{"not in a git repository"}
	}
	out, err := runGit(dir, "log", "--follow", "-n", "50", "--format=%x1e%H%x1f%aI%x1f%an%x1f%s", "--name-only", "--", filepath.Base(path))
	if err != nil {
		return "", nil, err
	}
	return strings.TrimSpace(string(top)), parseHistory(string(out)), nil
}

// parseHistory reads git log's records (\x1e) of fields (\x1f), each
// followed by the file's path at that commit.
func parseHistory(out string) []histCommit {
	var cs []histCommit
	for _, rec := range strings.Split(out, "\x1e") {
		lines := strings.Split(strings.TrimSpace(rec), "\n")
		f := strings.Split(lines[0], "\x1f")
		if len(f) < 4 || len(f[0]) < 7 {
			continue
		}
		c := histCommit{SHA: f[0], Author: f[2], Subject: f[3]}
		c.At, _ = time.Parse(time.RFC3339, f[1])
		for _, l := range lines[1:] {
			if l = strings.TrimSpace(l); l != "" {
				c.Path = l
				break
			}
		}
		cs = append(cs, c)
	}
	return cs
}

func histCmd(path string) tea.Cmd {
	return func() tea.Msg {
		top, cs, err := fileHistory(path)
		return histMsg{path: path, top: top, commits: cs, err: err}
	}
}

// versionFile writes a file as it was at a commit to a temporary file
// (same extension, so the preview draws it the same way).
func versionFile(top string, c histCommit, base string) (deliverable, error) {
	b, err := runGit(top, "show", c.SHA+":"+c.Path)
	if err != nil {
		return deliverable{}, err
	}
	if len(b) > previewMaxBytes*4 {
		b = b[:previewMaxBytes*4]
	}
	dir := filepath.Join(os.TempDir(), "sb-history")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return deliverable{}, err
	}
	p := filepath.Join(dir, c.SHA[:12]+"-"+filepath.Base(base))
	if err := os.WriteFile(p, b, 0o600); err != nil {
		return deliverable{}, err
	}
	return deliverable{Rel: base, Path: p, ModTime: c.At, Size: int64(len(b))}, nil
}

// showVersion: the preview shows the selected commit's version.
func (m *tuiModel) showVersion() tea.Cmd {
	hs := m.vf.hist
	if hs == nil || hs.sel >= len(hs.commits) {
		return nil
	}
	c, top, path, idx := hs.commits[hs.sel], hs.top, hs.path, hs.sel
	return func() tea.Msg {
		v, err := versionFile(top, c, path)
		return verMsg{path: path, idx: idx, ver: v, err: err}
	}
}

// filterMsg takes a history's results; false: not one of them.
func (m *tuiModel) filterMsg(msg tea.Msg) bool {
	switch msg := msg.(type) {
	case histMsg:
		if hs := m.vf.hist; hs != nil && hs.path == msg.path {
			hs.loading, hs.top, hs.commits = false, msg.top, msg.commits
			if msg.err != nil {
				hs.err = msg.err.Error()
			}
		}
	case verMsg:
		if hs := m.vf.hist; hs != nil && hs.path == msg.path {
			if msg.err != nil {
				m.status, m.bad = "history: "+msg.err.Error(), true
				return true
			}
			hs.shown, hs.ver, m.prevTop = msg.idx, &msg.ver, 0
		}
	default:
		return false
	}
	return true
}

// histPanel: the commits that touched the file, and the version shown.
func (m *tuiModel) histPanel(d deliverable, x0, y0, w, h int) []string {
	hs := m.vf.hist
	cw := w - 4
	var body []string
	switch {
	case hs.loading:
		body = append(body, stDim.Render("reading the history…"))
	case hs.err != "":
		body = append(body, fg(colBlocked).Render(clip("no history: "+hive.Clean(hs.err, 200), cw)))
		for _, l := range wrapText("History comes from git: the file's folder must be in a git repository.", cw, 0) {
			body = append(body, stDim.Render(l))
		}
	case len(hs.commits) == 0:
		body = append(body, stDim.Render("No commit touched this file yet."))
	}
	room := clampInt(len(hs.commits), 1, max((h-2)/3, 3))
	top := listTop(hs.sel, len(hs.commits), room)
	for i := top; i < min(top+room, len(hs.commits)); i++ {
		c := hs.commits[i]
		mark := "  "
		if i == hs.shown {
			mark = "◆ "
		}
		line := mark + fg(colGold).Render(c.SHA[:7]) + " " + stFaint.Render(c.At.Local().Format("2006-01-02 15:04")) + " " +
			fg(colThinking).Render(fit(hive.Clean(c.Author, 40), 12)) + " " + hive.Clean(c.Subject, 300)
		if i == hs.sel {
			line = selLine(line, cw)
		}
		m.z.add(x0+1, y0+1+len(body), w-2, 1, "hist:"+itoa(i))
		body = append(body, clip(line, cw))
	}
	shown, what := d, "the file now"
	if hs.ver != nil && hs.shown >= 0 && hs.shown < len(hs.commits) {
		c := hs.commits[hs.shown]
		shown, what = *hs.ver, c.SHA[:7]+" · "+c.At.Local().Format("2006-01-02 15:04")+" · "+hive.Clean(c.Author, 40)
	}
	rule := "── " + what + " · ⏎ shows the selected version "
	body = append(body, stFaint.Render(clip(rule+strings.Repeat("─", max(cw-vw(rule), 0)), cw)))
	prow := max(h-2-len(body), 1)
	lines := m.filePreview(shown, cw, prow)
	m.prevMax = max(len(lines)-prow, 0)
	pt := clampInt(m.prevTop, 0, m.prevMax)
	for i := pt; i < min(pt+prow, len(lines)); i++ {
		body = append(body, lines[i])
	}
	m.z.add(x0, y0, w, h, "scroll:preview")
	return panel("History · "+hive.Clean(d.Rel, 160), w, h, body, true, 1)
}
