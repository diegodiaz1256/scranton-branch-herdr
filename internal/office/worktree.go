package office

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"scranton-branch-herdr/internal/hive"
)

// WorktreeRoot: where this office's agent worktrees live (outside the hive
// and outside the project, so neither sees the other's files).
func WorktreeRoot(h *hive.Hive) string {
	sum := sha256.Sum256([]byte(filepath.Clean(h.Root)))
	return filepath.Join(hive.StateBase(), "worktrees", hex.EncodeToString(sum[:8]))
}

// branchFor is an agent's branch, in a ref folder of its own (worktreeGitScope).
func branchFor(name string) string { return "sb/" + name + "/work" }

func worktreeMeta(h *hive.Hive, name string) string {
	return filepath.Join(WorktreeRoot(h), "."+name+".repo")
}

func git(dir string, args ...string) (string, error) {
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}

// WorktreeMeta is what sb records about an agent's worktree (beside it,
// .<name>.repo): its repository and the commit it started from.
type WorktreeMeta struct {
	Repo       string `json:"repo"`
	Branch     string `json:"branch"`
	BaseBranch string `json:"base_branch,omitempty"` // "" when the project was on a detached HEAD
	BaseSHA    string `json:"base_sha,omitempty"`
}

// ReadWorktreeMeta reads the record (the first version wrote the repo path only).
func ReadWorktreeMeta(h *hive.Hive, name string) (*WorktreeMeta, error) {
	b, err := os.ReadFile(worktreeMeta(h, name))
	if err != nil {
		return nil, err
	}
	m := &WorktreeMeta{Branch: branchFor(name)}
	if t := strings.TrimSpace(string(b)); !strings.HasPrefix(t, "{") {
		m.Repo = t
	} else if err := json.Unmarshal(b, m); err != nil {
		return nil, err
	}
	return m, nil
}

// resolveWorktreeBase: the project's current branch ("" if detached) and
// HEAD commit, the new worktree's base (the original app's resolveWorktreeBase).
func resolveWorktreeBase(repo string) (branch, sha string, err error) {
	if sha, err = git(repo, "rev-parse", "--verify", "HEAD^{commit}"); err != nil {
		return "", "", fmt.Errorf("%s has no commit yet: a worktree needs one", repo)
	}
	branch, _ = git(repo, "symbolic-ref", "--short", "-q", "HEAD")
	return branch, sha, nil
}

func canonPath(p string) string {
	p = filepath.Clean(p)
	if r, err := filepath.EvalSymlinks(p); err == nil {
		p = r
	}
	return p
}

// registeredBranch: the branch checked out in the repository's worktree at
// path ("" detached), and whether path is a registered worktree at all.
func registeredBranch(repo, path string) (string, bool) {
	out, err := git(repo, "worktree", "list", "--porcelain")
	if err != nil {
		return "", false
	}
	want, cur, found := canonPath(path), "", false
	for _, line := range strings.Split(out+"\n", "\n") {
		switch {
		case strings.HasPrefix(line, "worktree "):
			found = canonPath(strings.TrimPrefix(line, "worktree ")) == want
			cur = ""
		case strings.HasPrefix(line, "branch ") && found:
			cur = strings.TrimPrefix(strings.TrimPrefix(line, "branch "), "refs/heads/")
		case line == "" && found:
			return cur, true
		}
	}
	return "", false
}

// AddWorktree gives agent name its own worktree of the repository at base
// on branch sb/<name>/work (reused when it exists); its path.
func AddWorktree(h *hive.Hive, name, base string) (string, error) {
	p, _, err := addWorktree(h, name, base)
	return p, err
}

// addWorktree also says what it made (for the rollback of a failed start):
// "" reused, "worktree" a new checkout of an existing branch, "branch" both.
func addWorktree(h *hive.Hive, name, base string) (string, string, error) {
	repo, err := git(base, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", "", fmt.Errorf("%s is not in a git repository: %w", base, err)
	}
	path := filepath.Join(WorktreeRoot(h), name)
	branch := branchFor(name)
	made := ""
	if br, ok := registeredBranch(repo, path); ok {
		// An earlier hire's: keep its work, but only on the agent's branch.
		if br != branch {
			return "", "", fmt.Errorf("worktree %s is checked out on %q, not %s: refusing to use it", path, br, branch)
		}
	} else {
		if _, err := os.Stat(path); err == nil {
			return "", "", fmt.Errorf("%s exists but is not a worktree of %s: move it away first", path, repo)
		}
		bBranch, sha, err := resolveWorktreeBase(repo)
		if err != nil {
			return "", "", err
		}
		if err := os.MkdirAll(WorktreeRoot(h), 0o755); err != nil {
			return "", "", err
		}
		_, _ = git(repo, "worktree", "prune") // a deleted checkout still registered
		if _, err := git(repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch); err == nil {
			if _, err := git(repo, "worktree", "add", path, branch); err != nil {
				return "", "", err
			}
			made = "worktree"
		} else {
			if _, err := git(repo, "worktree", "add", "-b", branch, path, sha); err != nil {
				return "", "", err
			}
			made = "branch"
		}
		m, _ := json.Marshal(WorktreeMeta{Repo: repo, Branch: branch, BaseBranch: bBranch, BaseSHA: sha})
		_ = os.WriteFile(worktreeMeta(h, name), append(m, '\n'), 0o644)
	}
	// The same folder inside the repo the agent was asked to work in.
	if rel, err := filepath.Rel(repo, base); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
		if st, err := os.Stat(filepath.Join(path, rel)); err == nil && st.IsDir() {
			return filepath.Join(path, rel), made, nil
		}
	}
	return path, made, nil
}

// rollbackWorktree undoes what addWorktree made for a hire that did not
// start: the checkout, and the branch when it was new (it has no commits).
func rollbackWorktree(h *hive.Hive, name, made string) {
	if made == "" {
		return
	}
	m, err := ReadWorktreeMeta(h, name)
	if err != nil {
		return
	}
	_, _ = git(m.Repo, "worktree", "remove", "--force", filepath.Join(WorktreeRoot(h), name))
	dropRefsKeep(m.Repo, name)
	if tip, _ := git(m.Repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+m.Branch); made == "branch" && tip == m.BaseSHA {
		_, _ = git(m.Repo, "branch", "-D", m.Branch)
	}
	_ = os.Remove(worktreeMeta(h, name))
	releasePorts(h, name)
}

// Worktree is the agent's worktree path, "" when it has none.
func Worktree(h *hive.Hive, name string) string {
	path := filepath.Join(WorktreeRoot(h), name)
	if _, err := os.Stat(filepath.Join(path, ".git")); err != nil {
		return ""
	}
	return path
}

// RemoveWorktree removes an agent's worktree (its branch sb/<name>/work stays,
// so committed work is never lost; uncommitted changes refuse unless force).
func RemoveWorktree(h *hive.Hive, name string, force bool) error {
	path := Worktree(h, name)
	if path == "" {
		return nil
	}
	m, err := ReadWorktreeMeta(h, name)
	if err != nil {
		return fmt.Errorf("worktree %s: its repository is unknown", path)
	}
	if !force && len(dirtyFiles(path)) > 0 {
		return fmt.Errorf("worktree %s has changes that are not committed: commit them, or remove it with force", path)
	}
	if _, err := RunWorktreeHook(h, name, "teardown", true); err != nil {
		h.Log(map[string]any{"kind": "worktree-teardown-failed", "agent": name, "error": err.Error()})
	}
	args := []string{"worktree", "remove", path}
	if force {
		args = []string{"worktree", "remove", "--force", path}
	}
	if _, err := git(m.Repo, args...); err != nil {
		return err
	}
	dropRefsKeep(m.Repo, name)
	_ = os.Remove(worktreeMeta(h, name))
	_ = os.Remove(setupDonePath(h, name))
	releasePorts(h, name)
	return nil
}

func hasWorktreeCwd(h *hive.Hive, o HireOpts) bool {
	wt := Worktree(h, o.Name)
	return wt != "" && o.Cwd != "" && (o.Cwd == wt || strings.HasPrefix(o.Cwd, wt+string(filepath.Separator)))
}

// WorktreeBranch is the branch of the agent's worktree, "" when it has none.
func WorktreeBranch(h *hive.Hive, name string) string {
	if Worktree(h, name) == "" {
		return ""
	}
	if m, err := ReadWorktreeMeta(h, name); err == nil {
		return m.Branch
	}
	return branchFor(name)
}

// IsGitRepo: is dir inside a git repository with at least one commit (so a
// worktree can be made from it)?
func IsGitRepo(dir string) bool {
	if dir == "" {
		return false
	}
	_, err := git(dir, "rev-parse", "--verify", "HEAD^{commit}")
	return err == nil
}

// SetHireWorktree turns the worktree option of a waiting hire request on
// or off (the hire review's edit).
func SetHireWorktree(h *hive.Hive, name string, on bool) (*PendingHire, error) {
	p, err := loadPending(h, name)
	if err != nil {
		return nil, err
	}
	p.Worktree = on
	if err := hive.WriteJSONAtomic(pendingPath(h, name), p); err != nil {
		return nil, err
	}
	return p, nil
}

// SetHireModel chooses the model of a waiting hire request.
func SetHireModel(h *hive.Hive, name, model string) (*PendingHire, error) {
	p, err := loadPending(h, name)
	if err != nil {
		return nil, err
	}
	if model != "" && !modelRe.MatchString(model) {
		return nil, fmt.Errorf("model %q: a model name or alias, without spaces", model)
	}
	p.Model = model
	if err := hive.WriteJSONAtomic(pendingPath(h, name), p); err != nil {
		return nil, err
	}
	return p, nil
}

// refsKeep holds an agent's ref folder open: when `git gc` packs the refs it
// deletes folders left empty, and the running agent's sandbox would lose its
// bind. git skips a *.lock among the refs; newer git's fsck (2.47+) flags
// one whose name starts with a dot, so the name has none.
const refsKeep = "sb-keep.lock"

// oldRefsKeep is the name earlier versions used: removed when seen.
const oldRefsKeep = ".sb-keep.lock"

// agentRefs are the folders with the agent's branches and their reflogs.
func agentRefs(common, name string) (refs, logs string) {
	return filepath.Join(common, "refs", "heads", "sb", name), filepath.Join(common, "logs", "refs", "heads", "sb", name)
}

// commonDir is the git folder all worktrees of dir's repository share.
func commonDir(dir string) (string, error) {
	out, err := git(dir, "rev-parse", "--git-common-dir")
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(out) {
		out = filepath.Join(dir, out)
	}
	return canonPath(out), nil
}

// dropRefsKeep lets git clean the agent's ref folders up again.
func dropRefsKeep(repo, name string) {
	if common, err := commonDir(repo); err == nil {
		refs, logs := agentRefs(common, name)
		for _, d := range []string{refs, logs} {
			_ = os.Remove(filepath.Join(d, refsKeep))
			_ = os.Remove(filepath.Join(d, oldRefsKeep))
			_ = os.Remove(d) // only when empty
		}
	}
}

// worktreeGitScope: what sandboxed agent name, working in its own worktree,
// must write for `git add` and `git commit` there, and what in its
// worktree's git folder stays read-only. Everything else in the
// repository's common git folder (hooks, config, info, other refs,
// packed-refs) stays read-only, as the sandbox's read-only root leaves it.
//
// git locks a ref with a file beside it, so a commit needs the ref's folder.
// That is why an agent's branch is sb/<name>/work: the folder is its own and
// it can move nobody else's branch. Which folder is opened comes from the
// agent's name and sb's own record, never from what the worktree says (its
// HEAD and .git file are the agent's to write).
func worktreeGitScope(h *hive.Hive, name, cwd string) (writable, readOnly []string) {
	wt := Worktree(h, name)
	if wt == "" || !hive.NameRe.MatchString(name) {
		return nil, nil
	}
	wt = canonPath(wt)
	if c := canonPath(cwd); c != wt && !strings.HasPrefix(c, wt+string(filepath.Separator)) {
		return nil, nil // it works elsewhere: nothing opened
	}
	m, err := ReadWorktreeMeta(h, name)
	if err != nil {
		return nil, nil
	}
	common, err := commonDir(m.Repo)
	if err != nil {
		return nil, nil
	}
	gitDir, err := git(wt, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return nil, nil
	}
	gitDir = canonPath(gitDir)
	back, err := os.ReadFile(filepath.Join(gitDir, "gitdir"))
	if err != nil || filepath.Dir(gitDir) != filepath.Join(common, "worktrees") ||
		canonPath(filepath.Dir(strings.TrimSpace(string(back)))) != wt {
		return nil, nil // its .git file names another worktree's git folder
	}
	refs, logs := agentRefs(common, name)
	for _, d := range []string{refs, logs} {
		_ = os.MkdirAll(d, 0o755) // a bind needs it there
		_ = os.Remove(filepath.Join(d, oldRefsKeep))
		if f, err := os.OpenFile(filepath.Join(d, refsKeep), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644); err == nil {
			f.Close()
		}
	}
	// Files git reads from the worktree's own git folder that would point
	// it (or the human's git, later) elsewhere: never the agent's to change.
	cw := filepath.Join(gitDir, "config.worktree")
	if _, err := os.Lstat(cw); os.IsNotExist(err) {
		_ = os.WriteFile(cw, nil, 0o644) // read-only needs it to exist (bwrap)
	}
	readOnly = []string{filepath.Join(gitDir, "commondir"), filepath.Join(gitDir, "gitdir"), cw}
	return []string{filepath.Join(common, "objects"), refs, logs, gitDir}, readOnly
}
