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
	m := &WorktreeMeta{Branch: "sb/" + name}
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
// on branch sb/<name> (reused when it exists); its path.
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
	branch := "sb/" + name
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
	if tip, _ := git(m.Repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+m.Branch); made == "branch" && tip == m.BaseSHA {
		_, _ = git(m.Repo, "branch", "-D", m.Branch)
	}
	_ = os.Remove(worktreeMeta(h, name))
}

// Worktree is the agent's worktree path, "" when it has none.
func Worktree(h *hive.Hive, name string) string {
	path := filepath.Join(WorktreeRoot(h), name)
	if _, err := os.Stat(filepath.Join(path, ".git")); err != nil {
		return ""
	}
	return path
}

// RemoveWorktree removes an agent's worktree (its branch sb/<name> stays,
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
	args := []string{"worktree", "remove", path}
	if force {
		args = []string{"worktree", "remove", "--force", path}
	}
	if _, err := git(m.Repo, args...); err != nil {
		return err
	}
	_ = os.Remove(worktreeMeta(h, name))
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
	return "sb/" + name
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

// worktreeGitScope: what a sandboxed agent working in a linked worktree on
// branch sb/<name> must write for `git add` and `git commit` there, and
// what in its worktree's git folder stays read-only. Everything else in
// the repository's common git folder (hooks, config, info, other refs,
// packed-refs) stays read-only, as the sandbox's read-only root leaves it.
//
// refs/heads/sb/ is open as a whole, so an agent in a worktree could move
// another sb/ branch (never one outside sb/). It cannot be narrowed to the
// agent's own ref while the branch is called sb/<name>; each way was tried
// under bwrap (git 2.34):
//   - only the file refs/heads/sb/<name>: git creates <name>.lock beside it
//     and renames it over the ref, so it needs the folder ("Unable to create
//     …lock: Read-only file system"); opening the lock file too needs it to
//     exist, and then git takes the ref for locked;
//   - the folder open and the other agents' refs bound read-only on top: the
//     kernel drops such a bind when the other agent's next commit renames its
//     own ref, and from then on the ref is open again.
//
// A folder per agent (branch sb/<name>/work) does hold, but renames every
// agent's branch. A moved branch can be put back from the other worktree's
// own reflog (its HEAD), which only that agent writes.
func worktreeGitScope(cwd string) (writable, readOnly []string) {
	out, err := exec.Command("git", "-C", cwd, "rev-parse", "--absolute-git-dir", "--git-common-dir", "--abbrev-ref", "HEAD").Output()
	if err != nil {
		return nil, nil
	}
	f := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(f) != 3 {
		return nil, nil
	}
	gitDir, common, branch := f[0], f[1], f[2]
	if !filepath.IsAbs(common) {
		common = filepath.Join(cwd, common)
	}
	gitDir, common = canonPath(gitDir), canonPath(common)
	if gitDir == common || !strings.HasPrefix(branch, "sb/") {
		return nil, nil // the main checkout, or not an sb branch: nothing opened
	}
	refs := filepath.Join(common, "refs", "heads", "sb")
	logs := filepath.Join(common, "logs", "refs", "heads", "sb")
	for _, d := range []string{refs, logs} {
		_ = os.MkdirAll(d, 0o755) // a bind needs it there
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
