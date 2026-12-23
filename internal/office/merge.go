package office

// Landing an agent's branch, run by the human (outside the sandbox: an
// agent cannot move the base or push). The merge is tried in a temporary
// worktree first, the tests run there, and only a clean, tested result
// moves the base branch (a fast-forward, so the human's checkout never
// gets a half-done merge). Or the branch is pushed and a pull request
// opened with gh (GitLab: glab or a connector). Nothing here pushes unless asked for a PR.

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"scranton-branch-herdr/internal/hive"
)

// Merge modes.
const (
	MergeMerge  = "merge"  // a merge commit (--no-ff)
	MergeSquash = "squash" // one commit with all the work
	MergeRebase = "rebase" // the agent's commits replayed on the base
	MergePR     = "pr"     // push the branch and open a pull request
)

// MergeModes are the modes, in the order offered.
var MergeModes = []string{MergeMerge, MergeSquash, MergeRebase, MergePR}

// ErrConflicts: the branch does not merge cleanly into the base.
var ErrConflicts = errors.New("the branch conflicts with the base")

// ErrTestsFailed: the tests failed on the merged result.
var ErrTestsFailed = errors.New("the tests failed on the merged result")

// TestFunc runs the tests in dir (the merged result): passed, output.
type TestFunc func(dir string) (bool, string, error)

// MergeOpts is one merge.
type MergeOpts struct {
	Agent   string
	Mode    string // MergeMerge (default), MergeSquash, MergeRebase, MergePR
	Base    string // the branch to land on ("": the one the worktree was cut from)
	Test    TestFunc
	Force   bool   // land even when the tests fail
	DryRun  bool   // stop after the tests: nothing moves
	Message string // the commit message ("": drafted)
}

// MergeResult says what happened.
type MergeResult struct {
	Agent, Branch, Base, Mode string
	Head, BaseHead            string // the commits merged
	Commits                   []string
	Conflicts                 []string
	Tested, TestOK            bool
	TestOutput                string
	Landed                    bool
	NewBase                   string // the base's new commit
	PR                        *PRRecord
	Notes                     []string // what the human should know (upstream ahead, …)
}

// gitEnv: an identity for the commits sb makes when git has none set.
func gitEnv(repo string) []string {
	env := os.Environ()
	if v, _ := git(repo, "config", "user.email"); v == "" && os.Getenv("GIT_COMMITTER_EMAIL") == "" {
		env = append(env, "GIT_AUTHOR_NAME=sb", "GIT_AUTHOR_EMAIL=sb@localhost", "GIT_COMMITTER_NAME=sb", "GIT_COMMITTER_EMAIL=sb@localhost")
	}
	return env
}

func gitIn(dir string, env []string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err != nil {
		return strings.TrimSpace(string(out)), fmt.Errorf("git %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}

// MergeConflicts lists the files that would conflict when a and b (commits)
// are merged, without a checkout and without changing anything: a three-way
// read-tree into a throwaway index, then a content merge of each file both
// changed.
func MergeConflicts(repo, a, b string) ([]string, error) {
	mb, err := git(repo, "merge-base", a, b)
	if err != nil {
		return nil, fmt.Errorf("no common history: %w", err)
	}
	tmp, err := os.MkdirTemp("", "sb-mt-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	env := append(os.Environ(), "GIT_INDEX_FILE="+filepath.Join(tmp, "index"))
	if _, err := gitIn(repo, env, "read-tree", "-i", "-m", "--aggressive", mb, a, b); err != nil {
		return nil, err
	}
	out, err := gitIn(repo, env, "ls-files", "-u", "-z")
	if err != nil {
		return nil, err
	}
	stages := map[string]map[string]string{} // path → stage → blob
	for _, rec := range strings.Split(out, "\x00") {
		meta, path, ok := strings.Cut(rec, "\t")
		f := strings.Fields(meta)
		if !ok || len(f) != 3 {
			continue
		}
		if stages[path] == nil {
			stages[path] = map[string]string{}
		}
		stages[path][f[2]] = f[1]
	}
	var conflicts []string
	for path, st := range stages {
		base, ours, theirs := st["1"], st["2"], st["3"]
		if ours == "" || theirs == "" { // deleted on one side, changed on the other
			conflicts = append(conflicts, path)
			continue
		}
		if ours == theirs {
			continue
		}
		if !contentMerges(repo, tmp, base, ours, theirs) {
			conflicts = append(conflicts, path)
		}
	}
	sort.Strings(conflicts)
	return conflicts, nil
}

// contentMerges: do the three blobs merge without a conflict (git merge-file)?
func contentMerges(repo, tmp, base, ours, theirs string) bool {
	files := make([]string, 3)
	for i, sha := range []string{base, ours, theirs} {
		files[i] = filepath.Join(tmp, fmt.Sprintf("f%d", i))
		var b []byte
		if sha != "" {
			out, err := exec.Command("git", "-C", repo, "cat-file", "blob", sha).Output()
			if err != nil {
				return false
			}
			b = out
		}
		if os.WriteFile(files[i], b, 0o600) != nil {
			return false
		}
	}
	// exit 0: clean; >0: that many conflicts; <0: an error (binary).
	mf := exec.Command("git", "merge-file", "-q", "-p", files[1], files[0], files[2])
	mf.Dir = tmp // outside any repository
	return mf.Run() == nil
}

// RefreshBase looks at the base's upstream (when it has one): it fetches it
// and says how far the local base is behind. The local base is not moved.
func RefreshBase(repo, base string) string {
	remote, _ := git(repo, "config", "branch."+base+".remote")
	if remote == "" || remote == "." {
		return ""
	}
	if _, err := git(repo, "fetch", "--quiet", remote); err != nil {
		return "could not fetch " + remote + ": the base may be stale"
	}
	n, err := git(repo, "rev-list", "--count", base+".."+base+"@{upstream}")
	if err != nil || n == "0" {
		return ""
	}
	return fmt.Sprintf("%s is %s commit(s) behind its upstream: pull it first to merge onto the latest", base, n)
}

// mergeBase is the branch the work lands on.
func mergeBaseBranch(m *WorktreeMeta, base string) (string, error) {
	if base == "" {
		base = m.BaseBranch
	}
	if base == "" {
		return "", errors.New("the worktree was cut from a detached commit: say which branch to land on (--base)")
	}
	if _, err := git(m.Repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+base); err != nil {
		return "", fmt.Errorf("no branch %s in %s", base, m.Repo)
	}
	return base, nil
}

// Merge tries the agent's branch on the base in a temporary worktree, runs
// the tests there and, when all is well, lands it (or pushes it and opens a
// pull request). A conflict returns ErrConflicts with the files in the
// result; failed tests ErrTestsFailed (unless Force).
func Merge(h *hive.Hive, o MergeOpts) (*MergeResult, error) {
	if o.Mode == "" {
		o.Mode = MergeMerge
	}
	if !contains(MergeModes, o.Mode) {
		return nil, fmt.Errorf("mode %q: one of %s", o.Mode, strings.Join(MergeModes, ", "))
	}
	m, err := ReadWorktreeMeta(h, o.Agent)
	if err != nil {
		return nil, fmt.Errorf("%s has no worktree", o.Agent)
	}
	base, err := mergeBaseBranch(m, o.Base)
	if err != nil {
		return nil, err
	}
	r := &MergeResult{Agent: o.Agent, Branch: m.Branch, Base: base, Mode: o.Mode}
	if note := RefreshBase(m.Repo, base); note != "" {
		r.Notes = append(r.Notes, note)
	}
	if r.Head, err = git(m.Repo, "rev-parse", "--verify", "refs/heads/"+m.Branch); err != nil {
		return nil, fmt.Errorf("%s's branch %s is gone", o.Agent, m.Branch)
	}
	if r.BaseHead, err = git(m.Repo, "rev-parse", "--verify", "refs/heads/"+base); err != nil {
		return nil, err
	}
	log, _ := git(m.Repo, "log", "--reverse", "--format=%s", r.BaseHead+".."+r.Head)
	for _, l := range strings.Split(log, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			r.Commits = append(r.Commits, l)
		}
	}
	if len(r.Commits) == 0 {
		return r, fmt.Errorf("%s has nothing %s does not have (uncommitted work is not merged)", m.Branch, base)
	}
	if wt := Worktree(h, o.Agent); wt != "" {
		if d := dirtyFiles(wt); len(d) > 0 {
			r.Notes = append(r.Notes, fmt.Sprintf("%d file(s) in its worktree are not committed: they are not part of this", len(d)))
		}
	}
	if r.Conflicts, err = MergeConflicts(m.Repo, r.BaseHead, r.Head); err != nil {
		return r, err
	}
	if len(r.Conflicts) > 0 {
		return r, ErrConflicts
	}
	tmp, err := os.MkdirTemp("", "sb-merge-")
	if err != nil {
		return r, err
	}
	dir := filepath.Join(tmp, "wt")
	env := gitEnv(m.Repo)
	if _, err := gitIn(m.Repo, env, "worktree", "add", "--quiet", "--detach", dir, r.BaseHead); err != nil {
		os.RemoveAll(tmp)
		return r, err
	}
	defer func() {
		_, _ = git(m.Repo, "worktree", "remove", "--force", dir)
		os.RemoveAll(tmp)
		_, _ = git(m.Repo, "worktree", "prune")
	}()
	msg := o.Message
	if msg == "" {
		msg = draftMessage(h, o.Agent, r)
	}
	if err := applyMode(dir, env, o.Mode, r, msg); err != nil {
		return r, err
	}
	if o.Test != nil {
		r.Tested = true
		ok, out, terr := o.Test(dir)
		r.TestOK, r.TestOutput = ok && terr == nil, out
		if terr != nil {
			r.TestOutput = strings.TrimSpace(out + "\n" + terr.Error())
		}
		if !r.TestOK && !o.Force {
			return r, ErrTestsFailed
		}
	}
	if o.DryRun {
		return r, nil
	}
	if o.Mode == MergePR {
		pr, err := openPR(h, m, o.Agent, base, r)
		r.PR = pr
		return r, err
	}
	newBase, err := git(dir, "rev-parse", "HEAD")
	if err != nil {
		return r, err
	}
	if err := landBase(m.Repo, base, r.BaseHead, newBase); err != nil {
		return r, err
	}
	r.Landed, r.NewBase = true, newBase
	h.Log(map[string]any{"kind": "merged", "agent": o.Agent, "branch": m.Branch, "base": base, "mode": o.Mode, "commit": newBase})
	return r, nil
}

// applyMode makes the merged result in dir (detached at the base).
func applyMode(dir string, env []string, mode string, r *MergeResult, msg string) error {
	fail := func(err error) error {
		if u, _ := gitIn(dir, env, "diff", "--name-only", "--diff-filter=U"); u != "" {
			r.Conflicts = strings.Split(u, "\n")
			err = ErrConflicts
		}
		return err
	}
	switch mode {
	case MergeSquash:
		if _, err := gitIn(dir, env, "merge", "--squash", r.Head); err != nil {
			return fail(err)
		}
		_, err := gitIn(dir, env, "commit", "-q", "--no-verify", "-m", msg)
		return err
	case MergeRebase:
		if _, err := gitIn(dir, env, "checkout", "-q", "--detach", r.Head); err != nil {
			return err
		}
		if _, err := gitIn(dir, env, "rebase", "-q", r.BaseHead); err != nil {
			err = fail(err)
			_, _ = gitIn(dir, env, "rebase", "--abort")
			return err
		}
		return nil
	default: // merge, and a PR's test run
		if _, err := gitIn(dir, env, "merge", "-q", "--no-ff", "--no-verify", "-m", msg, r.Head); err != nil {
			return fail(err)
		}
		return nil
	}
}

// landBase moves base from old to new: a fast-forward where it is checked
// out (git refuses when that would overwrite uncommitted changes there),
// else the ref itself, only if it is still at old.
func landBase(repo, base, old, new string) error {
	if wt := checkedOutAt(repo, base); wt != "" {
		if _, err := git(wt, "merge", "-q", "--ff-only", new); err != nil {
			return fmt.Errorf("%s is checked out in %s and could not move: %w", base, wt, err)
		}
		return nil
	}
	_, err := git(repo, "update-ref", "-m", "sb merge", "refs/heads/"+base, new, old)
	return err
}

// checkedOutAt is the worktree where branch is checked out ("" none).
func checkedOutAt(repo, branch string) string {
	out, err := git(repo, "worktree", "list", "--porcelain")
	if err != nil {
		return ""
	}
	cur := ""
	for _, l := range strings.Split(out, "\n") {
		if p, ok := strings.CutPrefix(l, "worktree "); ok {
			cur = p
		}
		if l == "branch refs/heads/"+branch {
			return cur
		}
	}
	return ""
}

// draftMessage: the commit message of a merge or squash.
func draftMessage(h *hive.Hive, agent string, r *MergeResult) string {
	title, body := PRDescription(h, agent, r)
	if r.Mode == MergeMerge || r.Mode == MergePR {
		return fmt.Sprintf("Merge %s (%s): %s", r.Branch, agent, title)
	}
	return title + "\n\n" + body
}

// prFiles are where an agent may leave its pull request's description, in
// its hive folder: the first line is the title.
var prFiles = []string{"PR.md", "pr.md", "PR_DESCRIPTION.md"}

// PRDescription is a pull request's title and body: the agent's PR.md when
// it wrote one, else drafted from the commits.
func PRDescription(h *hive.Hive, agent string, r *MergeResult) (title, body string) {
	for _, f := range prFiles {
		b, err := hive.ReadNoFollow(h.Root, filepath.Join(h.AgentDir(agent), f))
		if err != nil || len(strings.TrimSpace(string(b))) == 0 {
			continue
		}
		t, rest, _ := strings.Cut(strings.TrimSpace(string(b)), "\n")
		return hive.Clean(strings.TrimLeft(t, "# "), 200), strings.TrimSpace(rest)
	}
	switch len(r.Commits) {
	case 0:
		title = agent + "'s work"
	case 1:
		title = r.Commits[0]
	default:
		title = fmt.Sprintf("%s: %s (+%d more)", agent, r.Commits[len(r.Commits)-1], len(r.Commits)-1)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Work of agent %s on %s.\n\nCommits:\n", agent, r.Branch)
	for _, c := range r.Commits {
		fmt.Fprintf(&b, "- %s\n", c)
	}
	return hive.Clean(title, 200), b.String()
}

// AskPRDescription asks the agent (hive mail) to write its PR.md.
func AskPRDescription(h *hive.Hive, agent string) string {
	p := filepath.Join(h.AgentDir(agent), "PR.md")
	m := h.Send(map[string]any{"to": agent, "act": "request", "subject": "Write the pull request description",
		"body": "The human is about to open a pull request for your branch. Write its description to " + p + ": the first line is the title, then what changed, why, and how it was tested. Answer when it is there."}, "human", nil)
	return m.ID
}

// PRRecord is an agent's open pull request and its checks.
type PRRecord struct {
	URL      string    `json:"url"`
	Branch   string    `json:"branch"`
	Base     string    `json:"base"`
	At       time.Time `json:"at"`
	Checks   string    `json:"checks,omitempty"` // passing | failing | pending | none | unknown
	Detail   string    `json:"detail,omitempty"`
	ChecksAt time.Time `json:"checks_at,omitempty"`
}

func prPath(h *hive.Hive, name string) string {
	return filepath.Join(WorktreeRoot(h), "."+name+".pr.json")
}

// LoadPR is the agent's pull request (nil: none).
func LoadPR(h *hive.Hive, name string) *PRRecord {
	b, err := os.ReadFile(prPath(h, name))
	if err != nil {
		return nil
	}
	var p PRRecord
	if json.Unmarshal(b, &p) != nil || p.URL == "" {
		return nil
	}
	return &p
}

func savePR(h *hive.Hive, name string, p *PRRecord) error {
	if err := os.MkdirAll(WorktreeRoot(h), 0o755); err != nil {
		return err
	}
	return hive.WriteJSONAtomic(prPath(h, name), p)
}

// GhBin is the gh CLI ("" when it is not installed).
func GhBin() string {
	p, _ := exec.LookPath("gh")
	return p
}

// openPR pushes the branch to the base's remote and opens a pull request.
func openPR(h *hive.Hive, m *WorktreeMeta, agent, base string, r *MergeResult) (*PRRecord, error) {
	remote, _ := git(m.Repo, "config", "branch."+base+".remote")
	if remote == "" || remote == "." {
		remote = "origin"
	}
	var at forgeHost
	repo := ""
	for _, r := range repoRemotes(m.Repo) {
		if r.Name == remote {
			at, repo = forgeHosts(h)[r.Host], r.Repo
			if at.host == "" && GhBin() == "" {
				return nil, fmt.Errorf("sb cannot open a pull request at %s: glab auth login --hostname %s (GitHub Enterprise: gh), add a GitLab connector, or merge locally", r.Host, r.Host)
			}
		}
	}
	gh := GhBin()
	if at.forge == ForgeGitLab {
		if _, _, err := gitlabOpen(h, at.host, repo); err != nil { // before anything is pushed
			return nil, err
		}
	} else if gh == "" {
		return nil, errors.New("gh is not installed: https://cli.github.com (or merge locally)")
	}
	if _, err := git(m.Repo, "push", "--quiet", remote, "refs/heads/"+m.Branch+":refs/heads/"+m.Branch); err != nil {
		return nil, err
	}
	title, body := PRDescription(h, agent, r)
	opened := func(url string) (*PRRecord, error) {
		pr := &PRRecord{URL: url, Branch: m.Branch, Base: base, At: time.Now()}
		h.Log(map[string]any{"kind": "pr-opened", "agent": agent, "url": url})
		return pr, savePR(h, agent, pr)
	}
	if at.forge == ForgeGitLab {
		url, err := createGitlabMR(h, at.host, repo, m.Branch, base, title, body)
		if err != nil {
			return nil, fmt.Errorf("%s is pushed, but no merge request was opened: %w", m.Branch, err)
		}
		return opened(url)
	}
	f, err := os.CreateTemp("", "sb-pr-*.md")
	if err != nil {
		return nil, err
	}
	defer os.Remove(f.Name())
	_, _ = f.WriteString(body)
	f.Close()
	cmd := exec.Command(gh, "pr", "create", "--base", base, "--head", m.Branch, "--title", title, "--body-file", f.Name())
	cmd.Dir = m.Repo
	out, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("gh pr create: %v: %s", err, strings.TrimSpace(string(out)))
	}
	url := ""
	for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if strings.HasPrefix(strings.TrimSpace(l), "http") {
			url = strings.TrimSpace(l)
		}
	}
	if url == "" {
		url = strings.TrimSpace(string(out))
	}
	return opened(url)
}

// PollPR reads the checks of the agent's pull request (gh) or merge request
// (glab or a connector) and records them; one opened outside sb is found by
// its branch. nil when there is none.
func PollPR(h *hive.Hive, name string) *PRRecord {
	p := LoadPR(h, name)
	if p == nil || strings.Contains(p.URL, "/-/merge_requests/") {
		m, err := ReadWorktreeMeta(h, name)
		if err != nil {
			return p
		}
		mr, err := FindMR(h, m.Repo, m.Branch)
		if mr == nil || err != nil {
			return p
		}
		p = &PRRecord{URL: mr.URL, Branch: mr.Branch, Base: mr.Base, At: orTime(p, mr.Updated), Checks: orDefault(mr.Checks, "none"), Detail: mr.Detail, ChecksAt: time.Now()}
		_ = savePR(h, name, p)
		return p
	}
	gh := GhBin()
	if gh == "" {
		return p
	}
	m, err := ReadWorktreeMeta(h, name)
	dir := ""
	if err == nil {
		dir = m.Repo
	}
	cmd := exec.Command(gh, "pr", "checks", p.URL, "--json", "name,bucket")
	cmd.Dir = dir
	out, _ := cmd.Output() // exit 8: some are pending; the JSON is there
	p.Checks, p.Detail = summarizeChecks(out)
	p.ChecksAt = time.Now()
	_ = savePR(h, name, p)
	return p
}

func orTime(p *PRRecord, t time.Time) time.Time {
	if p != nil {
		return p.At
	}
	return t
}

// summarizeChecks reads `gh pr checks --json name,bucket`.
func summarizeChecks(out []byte) (string, string) {
	var cs []struct{ Name, Bucket string }
	if json.Unmarshal(out, &cs) != nil {
		return "unknown", ""
	}
	if len(cs) == 0 {
		return "none", ""
	}
	n := map[string][]string{}
	for _, c := range cs {
		n[c.Bucket] = append(n[c.Bucket], c.Name)
	}
	switch {
	case len(n["fail"])+len(n["cancel"]) > 0:
		return "failing", strings.Join(append(n["fail"], n["cancel"]...), ", ")
	case len(n["pending"]) > 0:
		return "pending", fmt.Sprintf("%d of %d running", len(n["pending"]), len(cs))
	}
	return "passing", fmt.Sprintf("%d check(s)", len(cs))
}

// LinkedTasks are the agent's cards a landed merge finishes: those naming
// its branch ("branch"), or its own cards in progress.
func LinkedTasks(h *hive.Hive, agent, branch string) []string {
	b, err := hive.ReadNoFollow(h.Root, filepath.Join(h.Root, "tasks.json"))
	if err != nil {
		return nil
	}
	var cards []map[string]any
	if json.Unmarshal(b, &cards) != nil {
		var wrap struct {
			Tasks []map[string]any `json:"tasks"`
		}
		if json.Unmarshal(b, &wrap) != nil {
			return nil
		}
		cards = wrap.Tasks
	}
	get := func(c map[string]any, keys ...string) string {
		for _, k := range keys {
			if s, _ := c[k].(string); strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
		return ""
	}
	var ids []string
	for _, c := range cards {
		id, st := get(c, "id"), strings.ToLower(get(c, "status", "state"))
		owner, br := get(c, "assignee", "owner", "agent"), get(c, "branch")
		active := st == "doing" || st == "in_progress" || st == "in-progress" || st == "blocked"
		if id != "" && st != "done" && st != "cancelled" && (br != "" && br == branch || owner == agent && active) {
			ids = append(ids, id)
		}
	}
	return ids
}

// FinishTasks marks the agent's linked cards done; the ids changed.
func FinishTasks(h *hive.Hive, agent, branch string) []string {
	var done []string
	for _, id := range LinkedTasks(h, agent, branch) {
		if _, _, err := h.PatchTask(id, map[string]any{"status": "done"}); err == nil {
			done = append(done, id)
		}
	}
	return done
}

// DeleteAgentBranch removes the agent's worktree (force: with its
// uncommitted changes) and its branch: after its work landed.
func DeleteAgentBranch(h *hive.Hive, name string, force bool) error {
	m, err := ReadWorktreeMeta(h, name)
	if err != nil {
		return fmt.Errorf("%s has no worktree", name)
	}
	if err := RemoveWorktree(h, name, force); err != nil {
		return err
	}
	DropCheckpoints(m.Repo, name)
	_, err = git(m.Repo, "branch", "-D", m.Branch)
	_ = os.Remove(prPath(h, name))
	return err
}

// MergeRequest is the orchestrator's request that the human merge an
// agent's branch (merge_request): the human approves it in the dashboard.
type MergeRequest struct {
	Agent string    `json:"agent"`
	Mode  string    `json:"mode"`
	Note  string    `json:"note,omitempty"`
	By    string    `json:"by"`
	At    time.Time `json:"at"`
}

func mergeReqDir(h *hive.Hive, god string) string {
	return filepath.Join(h.AgentDir(god), "merge-requests")
}

// FileMergeRequest records god's request (in its own hive folder).
func FileMergeRequest(h *hive.Hive, god string, r MergeRequest) error {
	if !hive.NameRe.MatchString(r.Agent) {
		return fmt.Errorf("bad agent name %q", r.Agent)
	}
	if r.Mode == "" {
		r.Mode = MergeMerge
	}
	if !contains(MergeModes, r.Mode) {
		return fmt.Errorf("mode %q: one of %s", r.Mode, strings.Join(MergeModes, ", "))
	}
	dir := mergeReqDir(h, god)
	if err := hive.SafeDir(h.Root, dir, true); err != nil {
		return err
	}
	r.By, r.At, r.Note = god, time.Now().UTC(), hive.Clean(r.Note, 600)
	return hive.WriteJSONAtomic(filepath.Join(dir, r.Agent+".json"), r)
}

// MergeRequests are the orchestrator's waiting requests, oldest first.
func MergeRequests(h *hive.Hive) []MergeRequest {
	god := h.Office().Orchestrator
	if god == "" || !hive.NameRe.MatchString(god) {
		return nil
	}
	ents, _ := os.ReadDir(mergeReqDir(h, god))
	var out []MergeRequest
	for _, e := range ents {
		name, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok || !hive.NameRe.MatchString(name) {
			continue
		}
		b, err := hive.ReadNoFollow(h.Root, filepath.Join(mergeReqDir(h, god), e.Name()))
		var r MergeRequest
		if err != nil || json.Unmarshal(b, &r) != nil || r.Agent != name || !contains(MergeModes, r.Mode) {
			continue
		}
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].At.Before(out[j].At) })
	return out
}

// CloseMergeRequest drops the request for agent and tells god how it ended.
func CloseMergeRequest(h *hive.Hive, agent, outcome string) {
	god := h.Office().Orchestrator
	if god == "" || !hive.NameRe.MatchString(god) || !hive.NameRe.MatchString(agent) {
		return
	}
	p := filepath.Join(mergeReqDir(h, god), agent+".json")
	if _, err := os.Stat(p); err != nil {
		return
	}
	_ = os.Remove(p)
	if outcome != "" {
		h.Send(map[string]any{"to": god, "act": "inform", "requires_reply": false, "subject": "[merge] " + agent + ": " + hive.Clean(outcome, 160), "body": outcome}, "human", nil)
	}
}

// MergeSummary is a result in a few lines (the CLI and the dashboard).
func MergeSummary(r *MergeResult, err error) []string {
	if r == nil {
		if err != nil {
			return []string{"✗ " + err.Error()}
		}
		return nil
	}
	out := []string{fmt.Sprintf("%s → %s (%s): %d commit(s)", r.Branch, r.Base, r.Mode, len(r.Commits))}
	for _, n := range r.Notes {
		out = append(out, "! "+n)
	}
	if len(r.Conflicts) > 0 {
		out = append(out, fmt.Sprintf("✗ %d file(s) conflict with %s:", len(r.Conflicts), r.Base))
		for _, c := range r.Conflicts {
			out = append(out, "    "+c)
		}
		out = append(out, "  Ask the agent to merge "+r.Base+" into its branch and resolve them, then try again.")
	}
	if r.Tested {
		st := "✓ tests passed"
		if !r.TestOK {
			st = "✗ tests failed"
		}
		out = append(out, st)
		lines := strings.Split(strings.TrimRight(r.TestOutput, "\n"), "\n")
		for _, l := range lines[max(len(lines)-15, 0):] {
			if l != "" {
				out = append(out, "    "+l)
			}
		}
	}
	switch {
	case r.Landed:
		out = append(out, fmt.Sprintf("✓ %s is now at %s", r.Base, r.NewBase[:min(len(r.NewBase), 10)]))
	case r.PR != nil:
		out = append(out, "✓ pull request: "+r.PR.URL)
	case err == nil:
		out = append(out, "✓ merges cleanly (nothing moved)")
	}
	if err != nil && !errors.Is(err, ErrConflicts) && !errors.Is(err, ErrTestsFailed) {
		out = append(out, "✗ "+err.Error())
	}
	return out
}
