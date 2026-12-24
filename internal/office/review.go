package office

// Reviewing an agent's work: what its worktree branch changed against the
// base it was cut from (commits ahead and behind, the files, what is not
// committed yet), the diff of one file, and the human's line comments sent
// back as one message. Read only: nothing here changes the worktree, the
// branch or the base.

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"scranton-branch-herdr/internal/hive"
)

// FileStat is one changed file: lines added and deleted (-1: binary), its
// status letter (M A D, ? untracked) and whether the change is only in the
// working tree (not committed).
type FileStat struct {
	Path   string `json:"path"`
	Add    int    `json:"add"`
	Del    int    `json:"del"`
	Status string `json:"status,omitempty"`
	Dirty  bool   `json:"dirty,omitempty"`
}

// BranchStatus is an agent's branch against its base.
type BranchStatus struct {
	Agent     string     `json:"agent"`
	Repo      string     `json:"repo"`
	Worktree  string     `json:"worktree"`
	Branch    string     `json:"branch"`
	Base      string     `json:"base"` // the base branch, or the commit when it had none
	MergeBase string     `json:"merge_base,omitempty"`
	Head      string     `json:"head,omitempty"`
	BaseHead  string     `json:"base_head,omitempty"`
	Ahead     int        `json:"ahead"`
	Behind    int        `json:"behind"`
	Committed []FileStat `json:"committed,omitempty"` // merge-base..branch
	Dirty     []FileStat `json:"dirty,omitempty"`     // the working tree against HEAD, untracked too
	Err       string     `json:"error,omitempty"`

	// Set by ReadRepos: rows that are not an agent's own sb worktree too.
	Kind     string    `json:"kind,omitempty"`     // "" an sb worktree, KindCheckout, KindBranch
	Group    string    `json:"group,omitempty"`    // its RepoGroup's Key
	Agents   []string  `json:"agents,omitempty"`   // who works there, or pushed it (Agent is the first)
	Here     []string  `json:"here,omitempty"`     // the agents whose folder has this branch checked out now
	Remote   string    `json:"remote,omitempty"`   // the remote's copy (origin/x), as last fetched
	Unpushed int       `json:"unpushed,omitempty"` // commits Remote lacks
	PushedAt time.Time `json:"pushed_at,omitzero"` // the last push through the office's git access
	PushedBy string    `json:"pushed_by,omitempty"`
	MR       *MR       `json:"mr,omitempty"`
}

// The rows of ReadRepos that are not an agent's sb worktree.
const (
	KindCheckout = "checkout" // a project folder, or the folder an agent works in
	KindBranch   = "branch"   // a branch not checked out: pushed, worked on lately or with a merge request
)

// Key names the row: the agent for its worktree, else the repository and
// branch.
func (s BranchStatus) Key() string {
	if s.Kind == "" {
		return s.Agent
	}
	return s.Kind + "\x00" + s.Group + "\x00" + orDefault(s.Worktree, s.Branch)
}

// Files is every file the agent changed: committed or not (a file in both
// shows once, marked dirty, with the committed counts).
func (s BranchStatus) Files() []FileStat {
	seen := map[string]int{}
	var out []FileStat
	for _, f := range s.Committed {
		seen[f.Path] = len(out)
		out = append(out, f)
	}
	for _, f := range s.Dirty {
		if i, ok := seen[f.Path]; ok {
			out[i].Dirty = true
			continue
		}
		out = append(out, f)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

// Totals: lines added and deleted in the committed work.
func (s BranchStatus) Totals() (add, del int) {
	for _, f := range s.Committed {
		add += max(f.Add, 0)
		del += max(f.Del, 0)
	}
	return
}

// gitOut runs git in dir; exit codes listed in ok are not errors (git diff
// --no-index exits 1 when the files differ).
//
// dir may be a checkout an agent works in, whose .git/config it can write,
// and this runs outside its sandbox: nothing that config names is executed
// (fsmonitor, hooks, diff drivers, clean filters, a transport to fetch what
// a partial clone lacks, gpg to show a signature).
func gitOut(dir string, ok []int, args ...string) (string, error) {
	pre := []string{"-C", dir, "--no-optional-locks", "-c", "core.fsmonitor=false", "-c", "core.hooksPath=" + os.DevNull, "-c", "log.showSignature=false"}
	if args[0] == "diff" || args[0] == "status" {
		pre = append(pre, noLocalFilters(dir)...)
		safe := []string{args[0], "--ignore-submodules=dirty"} // a submodule has a config of its own
		if args[0] == "diff" {
			safe = append(safe, "--no-ext-diff", "--no-textconv")
		}
		args = append(safe, args[1:]...)
	}
	cmd := exec.Command("git", append(pre, args...)...)
	cmd.Env = append(os.Environ(), "GIT_ALLOW_PROTOCOL=none", "GIT_NO_LAZY_FETCH=1")
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		for _, c := range ok {
			if ee.ExitCode() == c {
				return out.String(), nil
			}
		}
	}
	if err != nil {
		return out.String(), fmt.Errorf("git %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(errb.String()))
	}
	return out.String(), nil
}

// noLocalFilters turns off the filters the repository's own config defines;
// the human's (git lfs, in the global config) stay.
func noLocalFilters(dir string) []string {
	const which = `^filter\..*\.(clean|smudge|process)$`
	out, err := exec.Command("git", "-C", dir, "config", "--includes", "--show-scope", "--name-only", "--get-regexp", which).Output()
	var ee *exec.ExitError
	if errors.As(err, &ee) && ee.ExitCode() != 1 { // 1: none. A git before 2.26 has no --show-scope
		out, _ = exec.Command("git", "-C", dir, "config", "--local", "--includes", "--name-only", "--get-regexp", which).Output()
		out = []byte("local\t" + strings.ReplaceAll(strings.TrimSpace(string(out)), "\n", "\nlocal\t"))
	}
	var off []string
	for _, l := range strings.Split(string(out), "\n") {
		scope, key, _ := strings.Cut(l, "\t")
		if i := strings.LastIndexByte(key, '.'); i > 0 && (scope == "local" || scope == "worktree") {
			off = append(off, "-c", key+"=", "-c", key[:i]+".required=false")
		}
	}
	return off
}

// AgentBranches are the agents with a worktree, sorted.
func AgentBranches(h *hive.Hive) []string {
	var out []string
	for _, n := range h.Members() {
		if Worktree(h, n) != "" {
			out = append(out, n)
		}
	}
	return out
}

// baseRef is what an agent's branch is compared with: base when given, else
// the branch the worktree was cut from (while it exists), else that commit.
func baseRef(m *WorktreeMeta, base string) string {
	if base != "" {
		return base
	}
	if m.BaseBranch != "" {
		if _, err := git(m.Repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+m.BaseBranch); err == nil {
			return m.BaseBranch
		}
	}
	return m.BaseSHA
}

// BranchStatusOf reads an agent's branch against base ("": its own base).
// A problem is in Err, so a list shows every agent.
func BranchStatusOf(h *hive.Hive, name, base string) BranchStatus {
	s := BranchStatus{Agent: name, Worktree: Worktree(h, name)}
	m, err := ReadWorktreeMeta(h, name)
	if err != nil || s.Worktree == "" {
		s.Err = "no worktree"
		return s
	}
	s.Repo, s.Branch, s.Base = m.Repo, m.Branch, baseRef(m, base)
	if s.Base == "" {
		s.Err = "its base is unknown"
		return s
	}
	if s.Head, err = git(m.Repo, "rev-parse", "--verify", "refs/heads/"+m.Branch); err != nil {
		s.Err = "its branch " + m.Branch + " is gone"
		return s
	}
	if s.BaseHead, err = git(m.Repo, "rev-parse", "--verify", s.Base+"^{commit}"); err != nil {
		s.Err = "base " + s.Base + " is not a commit"
		return s
	}
	s.compare(m.Repo)
	if s.Err != "" {
		return s
	}
	s.Dirty = dirtyFiles(s.Worktree)
	return s
}

// compared are the comparisons of two commits already made (they never
// change), so a list read every few seconds costs little.
var compared = struct {
	sync.Mutex
	m map[string]BranchStatus
}{m: map[string]BranchStatus{}}

// compare fills in what Head has over BaseHead: the merge base, ahead and
// behind, the files.
func (s *BranchStatus) compare(repo string) {
	key := repo + "\x00" + s.BaseHead + "\x00" + s.Head
	compared.Lock()
	c, ok := compared.m[key]
	compared.Unlock()
	if !ok {
		mb, err := gitOut(repo, nil, "merge-base", s.BaseHead, s.Head)
		if c.MergeBase = strings.TrimSpace(mb); err != nil {
			s.Err = "no common history with " + s.Base
			return
		}
		c.Behind, c.Ahead = leftRight(repo, s.BaseHead, s.Head)
		out, err1 := gitOut(repo, nil, "diff", "--numstat", "-z", "--no-renames", c.MergeBase, s.Head)
		names, err2 := gitOut(repo, nil, "diff", "--name-status", "-z", "--no-renames", c.MergeBase, s.Head)
		if err1 == nil {
			c.Committed = parseNumstat(out)
			setStatus(c.Committed, names)
		}
		if err1 == nil && err2 == nil {
			compared.Lock()
			if len(compared.m) > 1000 {
				clear(compared.m)
			}
			compared.m[key] = c
			compared.Unlock()
		}
	}
	s.MergeBase, s.Ahead, s.Behind, s.Committed = c.MergeBase, c.Ahead, c.Behind, slices.Clone(c.Committed)
}

// leftRight counts the commits only a has and those only b has.
// The answer for two commits never changes, and is kept.
func leftRight(repo, a, b string) (left, right int) {
	key := repo + "\x00" + a + "\x00" + b
	counted.Lock()
	c, ok := counted.m[key]
	counted.Unlock()
	if ok {
		return c[0], c[1]
	}
	if out, err := gitOut(repo, nil, "rev-list", "--left-right", "--count", a+"..."+b); err == nil {
		if f := strings.Fields(out); len(f) == 2 {
			left, _ = strconv.Atoi(f[0])
			right, _ = strconv.Atoi(f[1])
			counted.Lock()
			if len(counted.m) > 2000 {
				clear(counted.m)
			}
			counted.m[key] = [2]int{left, right}
			counted.Unlock()
		}
	}
	return
}

var counted = struct {
	sync.Mutex
	m map[string][2]int
}{m: map[string][2]int{}}

// parseNumstat reads `git diff --numstat -z --no-renames`.
func parseNumstat(out string) []FileStat {
	var fs []FileStat
	for _, rec := range strings.Split(out, "\x00") {
		f := strings.SplitN(rec, "\t", 3)
		if len(f) != 3 || f[2] == "" {
			continue
		}
		a, errA := strconv.Atoi(f[0])
		d, errD := strconv.Atoi(f[1])
		if errA != nil || errD != nil { // "-\t-": binary
			a, d = -1, -1
		}
		fs = append(fs, FileStat{Path: f[2], Add: a, Del: d, Status: "M"})
	}
	return fs
}

// setStatus takes the letters of `git diff --name-status -z`.
func setStatus(fs []FileStat, out string) {
	parts := strings.Split(out, "\x00")
	st := map[string]string{}
	for i := 0; i+1 < len(parts); i += 2 {
		st[parts[i+1]] = parts[i][:min(1, len(parts[i]))]
	}
	for i := range fs {
		if l := st[fs[i].Path]; l != "" {
			fs[i].Status = l
		}
	}
}

// dirtyFiles: what is not committed in the worktree (untracked files too,
// ignored ones not), with line counts against HEAD.
func dirtyFiles(wt string) []FileStat {
	out, err := gitOut(wt, nil, "status", "--porcelain=v1", "-z", "--untracked-files=all", "--no-renames")
	if err != nil {
		return nil
	}
	counts := map[string]FileStat{}
	if ns, err := gitOut(wt, nil, "diff", "HEAD", "--numstat", "-z", "--no-renames"); err == nil {
		for _, f := range parseNumstat(ns) {
			counts[f.Path] = f
		}
	}
	var fs []FileStat
	untracked := 0
	for _, rec := range strings.Split(out, "\x00") {
		if len(rec) < 4 {
			continue
		}
		xy, p := rec[:2], rec[3:]
		f := FileStat{Path: p, Dirty: true, Status: strings.TrimSpace(xy)[:1]}
		if xy == "??" {
			f.Status = "?"
			if untracked++; untracked <= 200 { // a folder of output nobody ignores: not read
				f.Add = countLines(filepath.Join(wt, p))
			}
		} else if c, ok := counts[p]; ok {
			f.Add, f.Del = c.Add, c.Del
		}
		fs = append(fs, f)
	}
	return fs
}

func countLines(p string) int {
	b, err := readCapped(p, 4<<20)
	if err != nil {
		return 0
	}
	if bytes.IndexByte(b, 0) >= 0 {
		return -1
	}
	n := bytes.Count(b, []byte{'\n'})
	if len(b) > 0 && b[len(b)-1] != '\n' {
		n++
	}
	return n
}

// FileDiff is the unified diff of one file of the agent's work: the working
// tree (committed and not) against the merge base with base. An untracked
// file is shown as new.
func FileDiff(h *hive.Hive, name, base, path string) (string, error) {
	return RowDiff(BranchStatusOf(h, name, base), path)
}

// RowDiff is FileDiff of any row; a branch that is not checked out has
// commits only.
func RowDiff(s BranchStatus, path string) (string, error) {
	if s.Err != "" {
		return "", errors.New(s.Err)
	}
	if path == "" || strings.HasPrefix(path, "-") || filepath.IsAbs(path) || strings.Contains("/"+filepath.ToSlash(path)+"/", "/../") {
		return "", fmt.Errorf("bad path %q", path)
	}
	if s.Worktree == "" {
		return gitOut(s.Repo, nil, "diff", s.MergeBase, s.Head, "--", path)
	}
	for _, f := range s.Dirty {
		if f.Path == path && f.Status == "?" {
			return gitOut(s.Worktree, []int{1}, "diff", "--no-index", "--", "/dev/null", path)
		}
	}
	return gitOut(s.Worktree, nil, "diff", s.MergeBase, "--", path)
}

// BranchDiffText is the agent's work as text for the orchestrator
// (branch_diff): the summary, the files and, unless statOnly, the diff,
// cut at limit bytes.
func BranchDiffText(h *hive.Hive, name, base string, statOnly bool, limit int) (string, error) {
	s := BranchStatusOf(h, name, base)
	if s.Err != "" {
		return "", fmt.Errorf("%s: %s", name, s.Err)
	}
	var b strings.Builder
	add, del := s.Totals()
	fmt.Fprintf(&b, "%s on %s: %d commit(s) ahead of %s, %d behind; +%d -%d in %d file(s) committed, %d not committed\n",
		name, s.Branch, s.Ahead, s.Base, s.Behind, add, del, len(s.Committed), len(s.Dirty))
	for _, f := range s.Files() {
		mark := ""
		if f.Dirty {
			mark = " (not committed)"
		}
		if f.Add < 0 {
			fmt.Fprintf(&b, "  %s %s binary%s\n", f.Status, f.Path, mark)
		} else {
			fmt.Fprintf(&b, "  %s %s +%d -%d%s\n", f.Status, f.Path, f.Add, f.Del, mark)
		}
	}
	if statOnly {
		return b.String(), nil
	}
	b.WriteString("\n")
	if limit <= 0 {
		limit = 60000
	}
	d, err := gitOut(s.Worktree, nil, "diff", s.MergeBase)
	if err != nil {
		return "", err
	}
	for _, f := range s.Dirty { // untracked files: shown as new
		if f.Status == "?" && len(d) <= limit {
			if nd, err := gitOut(s.Worktree, []int{1}, "diff", "--no-index", "--", "/dev/null", f.Path); err == nil {
				d += nd
			}
		}
	}
	room := limit - b.Len()
	if room < 0 {
		room = 0
	}
	if len(d) > room {
		cut := strings.LastIndexByte(d[:room], '\n') + 1
		fmt.Fprintf(&b, "%s\n[cut: %d more bytes; ask for one file or stat_only]\n", d[:cut], len(d)-cut)
	} else {
		b.WriteString(d)
	}
	return b.String(), nil
}

// DiffLine is one line of a hunk: ' ' context, '+' added, '-' deleted;
// Old and New are its line numbers (0: none on that side).
type DiffLine struct {
	Kind     byte
	Old, New int
	Text     string
}

// DiffHunk is one @@ block.
type DiffHunk struct {
	Header             string
	OldStart, NewStart int
	Lines              []DiffLine
}

// DiffFile is one file of a unified diff.
type DiffFile struct {
	Old, New string
	Binary   bool
	Hunks    []DiffHunk
}

// Path is the file's name (its new one, or the old one when deleted).
func (f DiffFile) Path() string {
	if f.New != "" && f.New != "/dev/null" {
		return f.New
	}
	return f.Old
}

// ParseDiff reads a unified git diff.
func ParseDiff(text string) []DiffFile {
	var files []DiffFile
	var cur *DiffFile
	var hunk *DiffHunk
	oldN, newN := 0, 0
	strip := func(p string) string {
		p = strings.TrimSpace(p)
		if i := strings.IndexByte(p, '\t'); i >= 0 {
			p = p[:i]
		}
		if p == "/dev/null" {
			return p
		}
		if len(p) > 2 && (p[:2] == "a/" || p[:2] == "b/") {
			return p[2:]
		}
		return p
	}
	for _, l := range strings.Split(strings.TrimSuffix(text, "\n"), "\n") {
		switch {
		case strings.HasPrefix(l, "diff --git "):
			files = append(files, DiffFile{})
			cur, hunk = &files[len(files)-1], nil
			if f := strings.Fields(strings.TrimPrefix(l, "diff --git ")); len(f) == 2 {
				cur.Old, cur.New = strip(f[0]), strip(f[1])
			}
		case cur == nil:
			continue
		case hunk == nil && strings.HasPrefix(l, "--- "):
			cur.Old = strip(l[4:])
		case hunk == nil && strings.HasPrefix(l, "+++ "):
			cur.New = strip(l[4:])
		case strings.HasPrefix(l, "Binary files ") || strings.HasPrefix(l, "GIT binary patch"):
			cur.Binary = true
		case strings.HasPrefix(l, "@@ "):
			o, n := parseHunkHeader(l)
			cur.Hunks = append(cur.Hunks, DiffHunk{Header: l, OldStart: o, NewStart: n})
			hunk = &cur.Hunks[len(cur.Hunks)-1]
			oldN, newN = o, n
		case hunk == nil || strings.HasPrefix(l, `\ `):
			continue
		case strings.HasPrefix(l, "+"):
			hunk.Lines = append(hunk.Lines, DiffLine{Kind: '+', New: newN, Text: l[1:]})
			newN++
		case strings.HasPrefix(l, "-"):
			hunk.Lines = append(hunk.Lines, DiffLine{Kind: '-', Old: oldN, Text: l[1:]})
			oldN++
		default:
			hunk.Lines = append(hunk.Lines, DiffLine{Kind: ' ', Old: oldN, New: newN, Text: strings.TrimPrefix(l, " ")})
			oldN++
			newN++
		}
	}
	return files
}

// parseHunkHeader reads "@@ -a,b +c,d @@".
func parseHunkHeader(l string) (old, new int) {
	f := strings.Fields(l)
	num := func(s string) int {
		s = strings.TrimLeft(s, "-+")
		if i := strings.IndexByte(s, ','); i >= 0 {
			s = s[:i]
		}
		n, _ := strconv.Atoi(s)
		return n
	}
	if len(f) >= 3 {
		return num(f[1]), num(f[2])
	}
	return 0, 0
}

// LineComment is the human's note on lines of a file: Line is the first
// line's number (in the new file; Old: in the old one, a deleted line),
// Quote the lines it is about.
type LineComment struct {
	Path  string   `json:"path"`
	Line  int      `json:"line"`
	End   int      `json:"end,omitempty"`
	Old   bool     `json:"old,omitempty"`
	Quote []string `json:"quote,omitempty"`
	Text  string   `json:"text"`
}

// Where is "path:line" (or "path:line-end", "(old)" for deleted lines).
func (c LineComment) Where() string {
	w := c.Path + ":" + strconv.Itoa(c.Line)
	if c.End > c.Line {
		w += "-" + strconv.Itoa(c.End)
	}
	if c.Old {
		w += " (old)"
	}
	return w
}

// ReviewMessage is every comment as one message: file:line, the quoted
// lines and the comment, in file and line order.
func ReviewMessage(branch string, cs []LineComment) (subject, body string) {
	cs = append([]LineComment{}, cs...)
	sort.SliceStable(cs, func(i, j int) bool {
		if cs[i].Path != cs[j].Path {
			return cs[i].Path < cs[j].Path
		}
		return cs[i].Line < cs[j].Line
	})
	var b strings.Builder
	fmt.Fprintf(&b, "The human reviewed your work on %s and left %d comment(s). Address each one in your worktree, commit, and answer when done.\n", branch, len(cs))
	for i, c := range cs {
		fmt.Fprintf(&b, "\n%d. %s\n", i+1, c.Where())
		for j, q := range c.Quote {
			if j == 8 {
				fmt.Fprintf(&b, "   > … (%d more lines)\n", len(c.Quote)-8)
				break
			}
			fmt.Fprintf(&b, "   > %s\n", strings.TrimRight(q, " \t\r"))
		}
		fmt.Fprintf(&b, "   %s\n", strings.TrimSpace(c.Text))
	}
	return fmt.Sprintf("Review: %d comment(s) on %s", len(cs), branch), b.String()
}

// ReviewSteer is the same in one line, for a note mid-turn ("" when it
// does not fit in max runes: then it goes as mail).
func ReviewSteer(branch string, cs []LineComment, max int) string {
	parts := []string{fmt.Sprintf("Review of %s from the human:", branch)}
	for _, c := range cs {
		q := ""
		if len(c.Quote) > 0 {
			q = " «" + strings.TrimSpace(c.Quote[0]) + "»"
		}
		parts = append(parts, c.Where()+q+": "+strings.TrimSpace(c.Text)+";")
	}
	s := hive.Clean(strings.Join(parts, " "), 0)
	if len([]rune(s)) > max {
		return ""
	}
	return s
}

// readCapped reads at most n bytes of a file.
func readCapped(p string, n int64) ([]byte, error) {
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, n))
}
