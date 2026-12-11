package office

import (
	"os"
	"os/exec"
	"path/filepath"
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
	if out, _ := exec.Command("git", "-C", wt, "branch", "--show-current").Output(); string(out) != "sb/jim\n" {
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
