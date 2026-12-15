package office

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"scranton-branch-herdr/internal/hive"
)

func TestCheckpointsAndRollback(t *testing.T) {
	h, proj, wt := reviewRepo(t)
	_ = h.EnsureAgent(hive.Role{Name: "jim", Kind: "claude", Cwd: wt})
	head := gitT(t, wt, "rev-parse", "HEAD")

	writeT(t, filepath.Join(wt, "a.txt"), "one\nTWO\nthree\n")
	writeT(t, filepath.Join(wt, "new.txt"), "fresh\n")
	status := gitT(t, wt, "status", "--porcelain")
	if n, err := CheckpointTurn(h, "jim"); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if gitT(t, wt, "status", "--porcelain") != status || gitT(t, wt, "rev-parse", "HEAD") != head || gitT(t, wt, "diff", "--cached", "--name-only") != "" {
		t.Fatal("a checkpoint changed the worktree, the index or the branch")
	}
	if n, _ := CheckpointTurn(h, "jim"); n != 0 {
		t.Fatal("a turn without changes made a checkpoint")
	}
	cs := Checkpoints(h, "jim")
	if len(cs) != 1 || cs[0].Turn != 1 {
		t.Fatalf("%+v", cs)
	}
	if got := gitT(t, proj, "show", cs[0].SHA+":new.txt"); got != "fresh" {
		t.Fatal("untracked file not in the checkpoint", got)
	}

	// Inside the sandbox refs/sb/ cannot be written: the turn is queued in
	// the worktree's git folder and filed when sb reads the checkpoints.
	common := gitT(t, proj, "rev-parse", "--git-common-dir")
	if !filepath.IsAbs(common) {
		common = filepath.Join(proj, common)
	}
	refs := filepath.Join(common, "refs", "sb", "jim")
	_ = os.RemoveAll(refs)
	writeT(t, refs, "blocked") // a file where the folder must go
	writeT(t, filepath.Join(wt, "later.txt"), "later\n")
	if n, err := CheckpointTurn(h, "jim"); err != nil || n != 1 {
		t.Fatal("queued", n, err) // the ref was gone, so this is turn 1 again
	}
	_ = os.Remove(refs)
	if cs := Checkpoints(h, "jim"); len(cs) != 1 || cs[0].Turn != 1 {
		t.Fatalf("queued turn not filed: %+v", cs)
	}
	gitDir := gitT(t, wt, "rev-parse", "--absolute-git-dir")
	if _, err := os.Stat(filepath.Join(gitDir, "sb-checkpoints")); !os.IsNotExist(err) {
		t.Fatal("queue not emptied")
	}

	// Only the last CheckpointKeep stay.
	defer func(k int) { CheckpointKeep = k }(CheckpointKeep)
	CheckpointKeep = 3
	for i := 0; i < 4; i++ {
		writeT(t, filepath.Join(wt, "a.txt"), strings.Repeat("x\n", i+1))
		if _, err := CheckpointTurn(h, "jim"); err != nil {
			t.Fatal(err)
		}
	}
	cs = Checkpoints(h, "jim")
	if len(cs) != 3 || cs[0].Turn != 5 || cs[2].Turn != 3 {
		t.Fatalf("kept %+v", cs)
	}

	// Roll back to turn 3: its files come back, later ones go, the branch
	// stays, the state before is kept, the agent is told.
	want := gitT(t, proj, "show", checkpointRef("jim", 3)+":a.txt")
	writeT(t, filepath.Join(wt, "after.txt"), "made after turn 5\n")
	safety, err := Rollback(h, "jim", 3)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(wt, "a.txt")); strings.TrimSpace(string(b)) != want {
		t.Fatalf("a.txt %q, want %q", b, want)
	}
	if _, err := os.Stat(filepath.Join(wt, "after.txt")); !os.IsNotExist(err) {
		t.Fatal("a file made after the turn stayed")
	}
	if gitT(t, wt, "rev-parse", "HEAD") != head {
		t.Fatal("rollback moved the branch")
	}
	if safety != 6 || len(h.Pending("jim")) != 1 {
		t.Fatal("no safety checkpoint or no message", safety)
	}
	if _, err := Rollback(h, "jim", 1); err == nil {
		t.Fatal("rolled back to a pruned turn")
	}
	DropCheckpoints(proj, "jim")
	if len(Checkpoints(h, "jim")) != 0 {
		t.Fatal("not dropped")
	}
}
