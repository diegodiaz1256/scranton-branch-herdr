package office

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"scranton-branch-herdr/internal/hive"
)

// Fired + merged + clean is pruned; a working agent's, an unmerged one and
// a dirty one stay.
func TestListAndPruneWorktrees(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	h, proj := testHive(t)
	t.Setenv("SB_HOME", t.TempDir())
	gitT(t, proj, "init", "-q", "-b", "main")
	gitT(t, proj, "commit", "-q", "--allow-empty", "-m", "base")
	_ = h.UpdateOffice(func(o *hive.Office) { o.Project = proj })
	wts := map[string]string{}
	for _, n := range []string{"amy", "bob", "cat", "dan"} {
		wt, err := AddWorktree(h, n, proj)
		if err != nil {
			t.Fatal(err)
		}
		wts[n] = wt
	}
	_ = h.EnsureAgent(hive.Role{Name: "dan", Kind: "claude", Cwd: wts["dan"]}) // still employed
	// amy: committed, merged into main. bob: committed, not merged.
	// cat: merged but dirty. dan: merged, but not fired.
	for _, n := range []string{"amy", "bob", "cat"} {
		_ = os.WriteFile(filepath.Join(wts[n], n+".txt"), []byte(n), 0o644)
		gitT(t, wts[n], "add", ".")
		gitT(t, wts[n], "commit", "-q", "-m", n)
	}
	gitT(t, proj, "merge", "-q", "--no-edit", "sb/amy/work")
	gitT(t, proj, "merge", "-q", "--no-edit", "sb/cat/work")
	_ = os.WriteFile(filepath.Join(wts["cat"], "wip.txt"), []byte("x"), 0o644)
	// A branch whose worktree is gone already.
	gitT(t, proj, "branch", "sb/eve/work")

	got := map[string]WorktreeInfo{}
	for _, w := range ListWorktrees(h) {
		got[w.Agent] = w
	}
	want := map[string][4]bool{ // fired, merged, dirty, prunable
		"amy": {true, true, false, true}, "bob": {true, false, false, false}, "cat": {true, true, true, false},
		"dan": {false, true, false, false}, "eve": {true, true, false, true}}
	for n, w := range want {
		g, ok := got[n]
		if !ok {
			t.Fatalf("%s not listed: %+v", n, got)
		}
		if [4]bool{g.Fired, g.Merged, g.Dirty, g.Prunable()} != w {
			t.Fatalf("%s: %+v", n, g)
		}
	}
	if got["bob"].Ahead != 1 || got["eve"].Path != "" || got["amy"].Path == "" || got["amy"].Base != "main" {
		t.Fatalf("details: bob %+v eve %+v amy %+v", got["bob"], got["eve"], got["amy"])
	}
	for _, n := range []string{"amy", "eve"} {
		if err := PruneWorktree(h, got[n]); err != nil {
			t.Fatal(n, err)
		}
	}
	if err := PruneWorktree(h, got["bob"]); err == nil {
		t.Fatal("unmerged branch pruned")
	}
	if Worktree(h, "amy") != "" {
		t.Fatal("amy's worktree is still there")
	}
	if out, _ := exec.Command("git", "-C", proj, "branch", "--list", "sb/amy/work", "sb/eve/work").Output(); len(out) != 0 {
		t.Fatalf("branches left: %s", out)
	}
	left := map[string]bool{}
	for _, w := range ListWorktrees(h) {
		left[w.Agent] = true
	}
	if left["amy"] || left["eve"] || !left["bob"] || !left["cat"] || !left["dan"] {
		t.Fatalf("after prune: %v", left)
	}
}
