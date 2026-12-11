package office

import (
	"crypto/sha256"
	"encoding/hex"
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

// AddWorktree gives agent name its own worktree of the repository at base
// on branch sb/<name> (reused when it exists); its path.
func AddWorktree(h *hive.Hive, name, base string) (string, error) {
	repo, err := git(base, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", fmt.Errorf("%s is not in a git repository: %w", base, err)
	}
	path := filepath.Join(WorktreeRoot(h), name)
	if _, err := os.Stat(filepath.Join(path, ".git")); err == nil {
		return path, nil // an earlier hire's: keep its work
	}
	if err := os.MkdirAll(WorktreeRoot(h), 0o755); err != nil {
		return "", err
	}
	branch := "sb/" + name
	if _, err := git(repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch); err == nil {
		_, err = git(repo, "worktree", "add", path, branch)
		if err != nil {
			return "", err
		}
	} else if _, err := git(repo, "worktree", "add", "-b", branch, path); err != nil {
		return "", err
	}
	_ = os.WriteFile(worktreeMeta(h, name), []byte(repo+"\n"), 0o644)
	// The same folder inside the repo the agent was asked to work in.
	if rel, err := filepath.Rel(repo, base); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
		if st, err := os.Stat(filepath.Join(path, rel)); err == nil && st.IsDir() {
			return filepath.Join(path, rel), nil
		}
	}
	return path, nil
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
	b, err := os.ReadFile(worktreeMeta(h, name))
	if err != nil {
		return fmt.Errorf("worktree %s: its repository is unknown", path)
	}
	args := []string{"worktree", "remove", path}
	if force {
		args = []string{"worktree", "remove", "--force", path}
	}
	if _, err := git(strings.TrimSpace(string(b)), args...); err != nil {
		return err
	}
	_ = os.Remove(worktreeMeta(h, name))
	return nil
}

func hasWorktreeCwd(h *hive.Hive, o HireOpts) bool {
	wt := Worktree(h, o.Name)
	return wt != "" && o.Cwd != "" && (o.Cwd == wt || strings.HasPrefix(o.Cwd, wt+string(filepath.Separator)))
}
