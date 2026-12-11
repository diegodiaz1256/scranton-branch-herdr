package office

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"scranton-branch-herdr/internal/sandbox"
)

// A sandboxed agent in its worktree can commit on sb/<name>, and cannot
// write the repository's hooks or config (bwrap, as the pane runs it).
func TestWorktreeCommitInsideBwrap(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	if sandbox.Probe() != nil {
		t.Skip("no usable bwrap here")
	}
	h, _ := testHive(t)
	t.Setenv("SB_HOME", t.TempDir())
	// The repository and worktree outside /tmp: the sandbox mounts an
	// empty /tmp of its own.
	home, _ := os.UserHomeDir()
	base, err := os.MkdirTemp(home, ".sb-gitscope-")
	if err != nil {
		t.Skip(err)
	}
	t.Cleanup(func() { os.RemoveAll(base) })
	t.Setenv("SB_HOME", filepath.Join(base, "state"))
	repo := filepath.Join(base, "repo")
	_ = os.MkdirAll(repo, 0o755)
	g := func(dir string, args ...string) {
		t.Helper()
		if out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.email=a@b", "-c", "user.name=a"}, args...)...).CombinedOutput(); err != nil {
			t.Fatal(args, string(out))
		}
	}
	g(repo, "init", "-q")
	g(repo, "commit", "-q", "--allow-empty", "-m", "base")
	g(repo, "branch", "keep")
	wt, err := AddWorktree(h, "jim", repo)
	if err != nil {
		t.Fatal(err)
	}
	w, ro := worktreeGitScope(wt)
	if len(w) == 0 {
		t.Fatal("no git scope for an sb worktree")
	}
	prof := sandbox.Profile{Writable: append([]string{wt}, w...), Controls: ro, Home: home}
	run := func(script string) error {
		args := append([]string{"bwrap"}, sandbox.BwrapArgs(prof, sandbox.Exists)...)
		args = append(args, "--", "sh", "-c", script)
		cmd := exec.Command(args[0], args[1:]...)
		cmd.Dir = wt
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Log(script, string(out))
		}
		return err
	}
	if err := run("echo x > f.txt && git add f.txt && git -c user.email=a@b -c user.name=a commit -q -m work"); err != nil {
		t.Fatal("commit inside the sandbox failed")
	}
	if out, _ := exec.Command("git", "-C", repo, "rev-list", "--count", "sb/jim").Output(); string(out) != "2\n" {
		t.Fatalf("no commit on sb/jim: %q", out)
	}
	common := filepath.Join(repo, ".git")
	if run("echo evil > "+filepath.Join(common, "hooks", "pre-commit")) == nil {
		t.Fatal("wrote the repository's hooks")
	}
	if run("echo evil >> "+filepath.Join(common, "config")) == nil {
		t.Fatal("wrote the repository's config")
	}
	if run("git update-ref refs/heads/keep HEAD") == nil {
		t.Fatal("moved another branch")
	}
}
