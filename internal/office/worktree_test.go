package office

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorktreePerAgent(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	h, proj := testHive(t)
	t.Setenv("SB_HOME", t.TempDir())
	for _, a := range [][]string{{"init", "-q"}, {"-c", "user.email=a@b", "-c", "user.name=a", "commit", "-q", "--allow-empty", "-m", "x"}} {
		if out, err := exec.Command("git", append([]string{"-C", proj}, a...)...).CombinedOutput(); err != nil {
			t.Fatal(string(out))
		}
	}
	wt, err := AddWorktree(h, "jim", proj)
	if err != nil {
		t.Fatal(err)
	}
	if Worktree(h, "jim") != wt || CheckCwd(h, wt, "jim") != nil {
		t.Fatalf("worktree %s", wt)
	}
	if out, _ := exec.Command("git", "-C", wt, "branch", "--show-current").Output(); string(out) != "sb/jim/work\n" {
		t.Fatalf("branch %q", out)
	}
	if again, err := AddWorktree(h, "jim", proj); err != nil || again != wt {
		t.Fatal("a second hire does not reuse the worktree", again, err)
	}
	_ = os.WriteFile(filepath.Join(wt, "dirty.txt"), []byte("x"), 0o644)
	if RemoveWorktree(h, "jim", false) == nil {
		t.Fatal("uncommitted work removed without force")
	}
	if err := RemoveWorktree(h, "jim", true); err != nil || Worktree(h, "jim") != "" {
		t.Fatal(err)
	}
}

func gitT(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.email=a@b", "-c", "user.name=a"}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %s", args, out)
	}
	return strings.TrimSpace(string(out))
}

func TestWorktreeBaseRollbackAndForeignBranch(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	h, proj := testHive(t)
	t.Setenv("SB_HOME", t.TempDir())
	if IsGitRepo(proj) {
		t.Fatal("a plain folder is not a repo")
	}
	gitT(t, proj, "init", "-q", "-b", "main")
	if IsGitRepo(proj) {
		t.Fatal("a repo without a commit cannot give a worktree")
	}
	if _, err := AddWorktree(h, "pam", proj); err == nil {
		t.Fatal("worktree from an empty repo")
	}
	gitT(t, proj, "commit", "-q", "--allow-empty", "-m", "one")
	sha := gitT(t, proj, "rev-parse", "HEAD")

	// A new worktree records its base; a failed start rolls it all back.
	wt, made, err := addWorktree(h, "pam", proj)
	if err != nil || made != "branch" {
		t.Fatal(made, err)
	}
	m, err := ReadWorktreeMeta(h, "pam")
	if err != nil || m.BaseSHA != sha || m.BaseBranch != "main" || m.Branch != "sb/pam/work" {
		t.Fatalf("meta %+v %v", m, err)
	}
	if WorktreeBranch(h, "pam") != "sb/pam/work" {
		t.Fatal("branch")
	}
	rollbackWorktree(h, "pam", made)
	if _, err := os.Stat(wt); err == nil || Worktree(h, "pam") != "" {
		t.Fatal("rollback left the worktree")
	}
	if out, _ := exec.Command("git", "-C", proj, "branch", "--list", "sb/pam/work").Output(); len(out) != 0 {
		t.Fatal("rollback left the new branch")
	}

	// Committed work on the branch survives removal and a re-hire.
	wt, _, _ = addWorktree(h, "pam", proj)
	gitT(t, wt, "commit", "-q", "--allow-empty", "-m", "work")
	if err := RemoveWorktree(h, "pam", false); err != nil {
		t.Fatal(err)
	}
	wt2, made, err := addWorktree(h, "pam", proj)
	if err != nil || made != "worktree" || wt2 != wt || gitT(t, wt2, "log", "-1", "--format=%s") != "work" {
		t.Fatal("re-hire did not reuse the branch", made, err)
	}
	// A rollback of that re-hire keeps the branch (it has commits).
	rollbackWorktree(h, "pam", "branch")
	if gitT(t, proj, "branch", "--list", "sb/pam/work") == "" {
		t.Fatal("rollback deleted a branch with commits")
	}

	// The worktree path checked out on another branch is refused.
	wt, _, _ = addWorktree(h, "pam", proj)
	gitT(t, wt, "checkout", "-q", "-b", "other")
	if _, err := AddWorktree(h, "pam", proj); err == nil || !strings.Contains(err.Error(), "other") {
		t.Fatal("foreign branch accepted:", err)
	}
	// A folder that is not a registered worktree is refused, not clobbered.
	gitT(t, wt, "checkout", "-q", "sb/pam/work")
	if err := RemoveWorktree(h, "pam", true); err != nil {
		t.Fatal(err)
	}
	_ = os.MkdirAll(filepath.Join(WorktreeRoot(h), "pam"), 0o755)
	if _, err := AddWorktree(h, "pam", proj); err == nil {
		t.Fatal("a stray folder was used as a worktree")
	}
}
