package office

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"scranton-branch-herdr/internal/sandbox"
)

// A sandboxed agent in its worktree can commit on sb/<name>/work, and cannot
// write the repository's hooks or config, or another agent's branch (bwrap or seatbelt, as the pane runs it).
func TestWorktreeCommitInsideSandbox(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	kind, _ := sandbox.Available()
	if kind == sandbox.None || sandbox.Probe() != nil {
		t.Skip("no usable OS sandbox here")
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
	pam, err := AddWorktree(h, "pam", repo)
	if err != nil {
		t.Fatal(err)
	}
	if w, _ := worktreeGitScope(h, "pam", pam); len(w) == 0 {
		t.Fatal("no git scope for pam")
	}
	w, ro := worktreeGitScope(h, "jim", wt)
	if len(w) == 0 {
		t.Fatal("no git scope for an sb worktree")
	}
	if w, _ := worktreeGitScope(h, "jim", pam); len(w) != 0 {
		t.Fatal("jim got a scope in pam's worktree")
	}
	prof := sandbox.Profile{Writable: append([]string{wt}, w...), Controls: ro, Home: home}
	run := func(script string) error {
		args := append([]string{"bwrap"}, sandbox.BwrapArgs(prof, sandbox.Exists)...)
		args = append(args, "--")
		if kind == sandbox.Seatbelt {
			args = []string{"sandbox-exec", "-p", sandbox.SeatbeltProfile(prof)}
		}
		args = append(args, "sh", "-c", script)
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
	if out, _ := exec.Command("git", "-C", repo, "rev-list", "--count", "sb/jim/work").Output(); string(out) != "2\n" {
		t.Fatalf("no commit on sb/jim/work: %q", out)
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
	if run("git update-ref refs/heads/sb/pam/work HEAD") == nil || run("git branch -D sb/pam/work") == nil {
		t.Fatal("moved another agent's branch")
	}
	// The human's gc packs the refs while the agent runs: it can still commit.
	inBox := "git -c user.email=a@b -c user.name=a commit -q --allow-empty -m "
	ready, packed := filepath.Join(wt, "ready"), filepath.Join(wt, "packed")
	done := make(chan error, 1)
	go func() {
		done <- run("touch ready; for i in $(seq 200); do [ -e packed ] && break; sleep .05; done; " + inBox + "after-gc")
	}()
	for i := 0; i < 200; i++ {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	g(repo, "pack-refs", "--all", "--prune")
	_ = os.WriteFile(packed, nil, 0o644)
	if err := <-done; err != nil {
		t.Fatal("no commit after the refs were packed")
	}
	if out, _ := exec.Command("git", "-C", repo, "for-each-ref", "--format=%(refname)", "refs/heads/sb").CombinedOutput(); string(out) != "refs/heads/sb/jim/work\nrefs/heads/sb/pam/work\n" {
		t.Fatalf("refs: %q", out)
	}
	g(repo, "fsck")
	// What the agent can write does not choose what is opened: its HEAD on
	// pam's branch, or its .git file on pam's git folder.
	_ = os.WriteFile(filepath.Join(common, "worktrees", "jim", "HEAD"), []byte("ref: refs/heads/sb/pam/work\n"), 0o644)
	w2, _ := worktreeGitScope(h, "jim", wt)
	for _, d := range w2 {
		if strings.Contains(d, "pam") {
			t.Fatal("a HEAD opened another agent's refs: ", w2)
		}
	}
	_ = os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: "+filepath.Join(common, "worktrees", "pam")+"\n"), 0o644)
	if w2, _ := worktreeGitScope(h, "jim", wt); len(w2) != 0 {
		t.Fatal("a .git file opened another agent's git folder: ", w2)
	}
}
