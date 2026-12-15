package office

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"scranton-branch-herdr/internal/hive"
)

func commitT(t *testing.T, dir, file, body, msg string) {
	t.Helper()
	writeT(t, filepath.Join(dir, file), body)
	gitT(t, dir, "add", "-A")
	gitT(t, dir, "commit", "-q", "-m", msg)
}

func TestMergeConflictsDryRun(t *testing.T) {
	h, proj, wt := reviewRepo(t)
	commitT(t, wt, "a.txt", "one\nJIM\nthree\n", "jim edits two")
	commitT(t, proj, "a.txt", "one\nMAIN\nthree\n", "main edits two")
	before := gitT(t, proj, "rev-parse", "main")
	r, err := Merge(h, MergeOpts{Agent: "jim"})
	if !errors.Is(err, ErrConflicts) || len(r.Conflicts) != 1 || r.Conflicts[0] != "a.txt" {
		t.Fatalf("%v %+v", err, r)
	}
	if gitT(t, proj, "rev-parse", "main") != before || gitT(t, proj, "status", "--porcelain") != "" {
		t.Fatal("a conflict moved or dirtied the base")
	}
	if strings.Contains(gitT(t, proj, "worktree", "list"), "sb-merge-") {
		t.Fatal("the temporary worktree stayed")
	}
	if s := strings.Join(MergeSummary(r, err), "\n"); !strings.Contains(s, "1 file(s) conflict with main") {
		t.Fatal(s)
	}
	// Different lines of the same file merge.
	c, err := MergeConflicts(proj, "main", "sb/jim/work")
	if err != nil || len(c) != 1 {
		t.Fatal(c, err)
	}
	gitT(t, wt, "reset", "-q", "--hard", "HEAD~1")
	commitT(t, wt, "a.txt", "one\ntwo\nthree\nfour\n", "jim adds four")
	if c, err := MergeConflicts(proj, "main", "sb/jim/work"); err != nil || len(c) != 0 {
		t.Fatalf("clean merge seen as conflict %v %v", c, err)
	}
}

func TestMergeModesAndTests(t *testing.T) {
	h, proj, wt := reviewRepo(t)
	commitT(t, wt, "b.txt", "b\n", "add b")
	commitT(t, wt, "c.txt", "c\n", "add c")
	commitT(t, proj, "d.txt", "d\n", "main moves on")

	fail := func(dir string) (bool, string, error) { return false, "FAIL: TestX", nil }
	before := gitT(t, proj, "rev-parse", "main")
	r, err := Merge(h, MergeOpts{Agent: "jim", Test: fail})
	if !errors.Is(err, ErrTestsFailed) || r.Landed || gitT(t, proj, "rev-parse", "main") != before {
		t.Fatalf("failed tests landed: %v %+v", err, r)
	}
	seen := ""
	pass := func(dir string) (bool, string, error) {
		_, e1 := os.Stat(filepath.Join(dir, "b.txt"))
		_, e2 := os.Stat(filepath.Join(dir, "d.txt"))
		seen = map[bool]string{true: "merged", false: "not merged"}[e1 == nil && e2 == nil]
		return true, "ok", nil
	}
	if r, err := Merge(h, MergeOpts{Agent: "jim", Test: pass, DryRun: true}); err != nil || r.Landed || seen != "merged" || gitT(t, proj, "rev-parse", "main") != before {
		t.Fatalf("dry run: %v %+v %s", err, r, seen)
	}

	// squash: one commit on main, the work in the human's checkout.
	r, err = Merge(h, MergeOpts{Agent: "jim", Mode: MergeSquash, Test: pass})
	if err != nil || !r.Landed {
		t.Fatalf("%v %+v", err, r)
	}
	if gitT(t, proj, "rev-list", "--count", before+"..main") != "1" {
		t.Fatal("squash is not one commit")
	}
	if _, err := os.Stat(filepath.Join(proj, "c.txt")); err != nil {
		t.Fatal("the checkout of main did not move")
	}
	if msg := gitT(t, proj, "log", "-1", "--format=%B"); !strings.Contains(msg, "- add b") {
		t.Fatalf("squash message %q", msg)
	}
}

func TestMergeRebaseAndMergeCommit(t *testing.T) {
	h, proj, wt := reviewRepo(t)
	commitT(t, wt, "b.txt", "b\n", "add b")
	commitT(t, proj, "d.txt", "d\n", "main moves on")
	// The base checked out nowhere: the ref moves.
	gitT(t, proj, "checkout", "-q", "--detach")
	r, err := Merge(h, MergeOpts{Agent: "jim", Mode: MergeRebase})
	if err != nil || !r.Landed {
		t.Fatalf("%v %+v", err, r)
	}
	if n := gitT(t, proj, "rev-list", "--merges", "--count", "main"); n != "0" {
		t.Fatal("rebase made a merge commit")
	}
	if gitT(t, proj, "log", "-1", "--format=%s", "main") != "add b" {
		t.Fatal("rebased commit not on main")
	}
	gitT(t, proj, "checkout", "-q", "main")
	commitT(t, wt, "e.txt", "e\n", "add e")
	if r, err = Merge(h, MergeOpts{Agent: "jim"}); err != nil || !r.Landed {
		t.Fatalf("%v %+v", err, r)
	}
	if !strings.HasPrefix(gitT(t, proj, "log", "-1", "--format=%s", "main"), "Merge sb/jim/work (jim)") {
		t.Fatal("no merge commit")
	}
	if _, err := Merge(h, MergeOpts{Agent: "jim"}); err == nil {
		t.Fatal("nothing left to merge, yet it merged")
	}
}

// --pr: the branch goes to the base's remote (a local bare repo here) and
// gh (a fake on PATH) opens the pull request; its checks are read back.
func TestMergePRWithFakeGh(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a shell script stands in for gh")
	}
	h, proj, wt := reviewRepo(t)
	remote := filepath.Join(t.TempDir(), "remote.git")
	gitT(t, proj, "init", "-q", "--bare", remote)
	gitT(t, proj, "remote", "add", "origin", remote)
	gitT(t, proj, "push", "-q", "-u", "origin", "main")
	commitT(t, wt, "b.txt", "b\n", "add b")
	writeT(t, filepath.Join(h.AgentDir("jim"), "PR.md"), "# Add b\n\nIt adds b.\n")
	bin := t.TempDir()
	log := filepath.Join(bin, "gh.log")
	writeT(t, filepath.Join(bin, "gh"), "#!/bin/sh\necho \"$@\" >> "+log+"\n"+
		"case \"$2\" in create) echo https://example.invalid/pr/7;; checks) echo '[{\"name\":\"ci\",\"bucket\":\"pass\"},{\"name\":\"lint\",\"bucket\":\"fail\"}]'; exit 1;; esac\n")
	_ = os.Chmod(filepath.Join(bin, "gh"), 0o755)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	before := gitT(t, proj, "rev-parse", "main")
	r, err := Merge(h, MergeOpts{Agent: "jim", Mode: MergePR})
	if err != nil || r.PR == nil || r.PR.URL != "https://example.invalid/pr/7" || r.Landed {
		t.Fatalf("%v %+v", err, r)
	}
	if gitT(t, proj, "rev-parse", "main") != before {
		t.Fatal("a PR moved the base")
	}
	if gitT(t, remote, "rev-parse", "sb/jim/work") != gitT(t, proj, "rev-parse", "sb/jim/work") {
		t.Fatal("the branch was not pushed")
	}
	b, _ := os.ReadFile(log)
	if !strings.Contains(string(b), "pr create --base main --head sb/jim/work --title Add b --body-file") {
		t.Fatalf("gh called with %q", b)
	}
	p := PollPR(h, "jim")
	if p == nil || p.Checks != "failing" || p.Detail != "lint" || LoadPR(h, "jim").Checks != "failing" {
		t.Fatalf("checks %+v", p)
	}
}

func TestLinkedTasksAndRequests(t *testing.T) {
	h, _, _ := reviewRepo(t)
	writeT(t, filepath.Join(h.Root, "tasks.json"), `[{"id":"t1","title":"a","status":"doing","assignee":"jim"},
{"id":"t2","title":"b","status":"todo","assignee":"jim"},
{"id":"t3","title":"c","status":"todo","branch":"sb/jim/work"},
{"id":"t4","title":"d","status":"doing","assignee":"pam"}]`)
	if got := strings.Join(LinkedTasks(h, "jim", "sb/jim/work"), ","); got != "t1,t3" {
		t.Fatal(got)
	}
	if got := strings.Join(FinishTasks(h, "jim", "sb/jim/work"), ","); got != "t1,t3" || len(LinkedTasks(h, "jim", "sb/jim/work")) != 0 {
		t.Fatal(got)
	}

	o := h.Office()
	o.Orchestrator = "god"
	_ = h.SetOffice(o)
	_ = h.EnsureAgent(hive.Role{Name: "god", Kind: "claude", Orchestrator: true, Cwd: h.Root})
	if FileMergeRequest(h, "god", MergeRequest{Agent: "jim", Mode: "yolo"}) == nil {
		t.Fatal("a bad mode was filed")
	}
	if err := FileMergeRequest(h, "god", MergeRequest{Agent: "jim", Mode: MergeSquash, Note: "tests pass"}); err != nil {
		t.Fatal(err)
	}
	rs := MergeRequests(h)
	if len(rs) != 1 || rs[0].Mode != MergeSquash || rs[0].By != "god" {
		t.Fatalf("%+v", rs)
	}
	CloseMergeRequest(h, "jim", "merged")
	if len(MergeRequests(h)) != 0 || len(h.Pending("god")) != 1 {
		t.Fatal("request not closed, or god not told")
	}
}
