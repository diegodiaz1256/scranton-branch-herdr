package office

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"scranton-branch-herdr/internal/hive"
)

// reviewRepo: a repo on main with a.txt, and agent jim's worktree.
func reviewRepo(t *testing.T) (h *hive.Hive, proj, wt string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	h, proj = testHive(t)
	t.Setenv("SB_HOME", t.TempDir())
	t.Setenv("GIT_AUTHOR_NAME", "t")
	t.Setenv("GIT_AUTHOR_EMAIL", "t@t")
	t.Setenv("GIT_COMMITTER_NAME", "t")
	t.Setenv("GIT_COMMITTER_EMAIL", "t@t")
	gitT(t, proj, "init", "-q", "-b", "main")
	writeT(t, filepath.Join(proj, "a.txt"), "one\ntwo\nthree\n")
	gitT(t, proj, "add", "-A")
	gitT(t, proj, "commit", "-q", "-m", "base")
	var err error
	if wt, err = AddWorktree(h, "jim", proj); err != nil {
		t.Fatal(err)
	}
	return h, proj, wt
}

func writeT(t *testing.T, p, s string) {
	t.Helper()
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestBranchStatusAndDiff(t *testing.T) {
	h, proj, wt := reviewRepo(t)
	writeT(t, filepath.Join(wt, "a.txt"), "one\nTWO\nthree\nfour\n")
	gitT(t, wt, "commit", "-q", "-am", "jim's change")
	writeT(t, filepath.Join(wt, "new.txt"), "x\ny\n")
	writeT(t, filepath.Join(proj, "base.txt"), "b\n")
	gitT(t, proj, "add", "-A")
	gitT(t, proj, "commit", "-q", "-m", "moved on")

	s := BranchStatusOf(h, "jim", "")
	if s.Err != "" || s.Ahead != 1 || s.Behind != 1 || s.Base != "main" {
		t.Fatalf("status %+v", s)
	}
	if len(s.Committed) != 1 || s.Committed[0].Path != "a.txt" || s.Committed[0].Add != 2 || s.Committed[0].Del != 1 {
		t.Fatalf("committed %+v", s.Committed)
	}
	if len(s.Dirty) != 1 || s.Dirty[0].Path != "new.txt" || s.Dirty[0].Status != "?" || s.Dirty[0].Add != 2 {
		t.Fatalf("dirty %+v", s.Dirty)
	}
	if fs := s.Files(); len(fs) != 2 || fs[0].Path != "a.txt" || !fs[1].Dirty {
		t.Fatalf("files %+v", fs)
	}

	d, err := FileDiff(h, "jim", "", "a.txt")
	if err != nil {
		t.Fatal(err)
	}
	files := ParseDiff(d)
	if len(files) != 1 || files[0].Path() != "a.txt" || len(files[0].Hunks) != 1 {
		t.Fatalf("parsed %+v", files)
	}
	var plus []DiffLine
	for _, l := range files[0].Hunks[0].Lines {
		if l.Kind == '+' {
			plus = append(plus, l)
		}
	}
	if len(plus) != 2 || plus[0].Text != "TWO" || plus[0].New != 2 || plus[1].New != 4 {
		t.Fatalf("added lines %+v", plus)
	}
	if d, err := FileDiff(h, "jim", "", "new.txt"); err != nil || !strings.Contains(d, "+x") {
		t.Fatalf("untracked diff %q %v", d, err)
	}
	if _, err := FileDiff(h, "jim", "", "../etc/passwd"); err == nil {
		t.Fatal("a path outside the worktree")
	}

	full, err := BranchDiffText(h, "jim", "", false, 0)
	if err != nil || !strings.Contains(full, "1 commit(s) ahead of main, 1 behind") || !strings.Contains(full, "+TWO") || !strings.Contains(full, "+++ b/new.txt") {
		t.Fatalf("branch diff %q %v", full, err)
	}
	stat, _ := BranchDiffText(h, "jim", "", true, 0)
	if strings.Contains(stat, "+TWO") || !strings.Contains(stat, "new.txt +2 -0 (not committed)") {
		t.Fatalf("stat only %q", stat)
	}
	cut, _ := BranchDiffText(h, "jim", "", false, 200)
	if !strings.Contains(cut, "[cut:") {
		t.Fatalf("not capped %q", cut)
	}
	if s := BranchStatusOf(h, "nobody", ""); s.Err == "" {
		t.Fatal("an agent without a worktree")
	}
}

func TestParseDiffShapes(t *testing.T) {
	d := "diff --git a/x.go b/x.go\nindex 1..2 100644\n--- a/x.go\n+++ b/x.go\n@@ -10,3 +10,2 @@ func f()\n a\n-b\n-c\n+C\n\\ No newline at end of file\n" +
		"diff --git a/img.png b/img.png\nBinary files a/img.png and b/img.png differ\n" +
		"diff --git a/gone.txt b/gone.txt\ndeleted file mode 100644\n--- a/gone.txt\n+++ /dev/null\n@@ -1 +0,0 @@\n-bye\n"
	fs := ParseDiff(d)
	if len(fs) != 3 {
		t.Fatalf("%d files", len(fs))
	}
	h := fs[0].Hunks[0]
	if h.OldStart != 10 || h.NewStart != 10 || len(h.Lines) != 4 || h.Lines[1].Old != 11 || h.Lines[3].New != 11 || h.Lines[3].Text != "C" {
		t.Fatalf("hunk %+v", h)
	}
	if !fs[1].Binary || fs[2].Path() != "gone.txt" || fs[2].Hunks[0].Lines[0].Old != 1 {
		t.Fatalf("binary/deleted %+v %+v", fs[1], fs[2])
	}
}

func TestReviewMessage(t *testing.T) {
	cs := []LineComment{
		{Path: "b.go", Line: 3, Quote: []string{"x := 1"}, Text: "name it"},
		{Path: "a.go", Line: 10, End: 12, Quote: []string{"for {", "}"}, Text: "this never ends"},
		{Path: "a.go", Line: 4, Old: true, Quote: []string{"check()"}, Text: "keep this check"},
	}
	subj, body := ReviewMessage("sb/jim/work", cs)
	if subj != "Review: 3 comment(s) on sb/jim/work" {
		t.Fatal(subj)
	}
	ia, ib, ic := strings.Index(body, "a.go:4 (old)"), strings.Index(body, "a.go:10-12"), strings.Index(body, "b.go:3")
	if ia < 0 || ib < ia || ic < ib || !strings.Contains(body, "   > for {\n   > }\n   this never ends") {
		t.Fatalf("body %q", body)
	}
	if s := ReviewSteer("sb/jim/work", cs, 4000); !strings.Contains(s, "b.go:3 «x := 1»: name it;") || strings.Contains(s, "\n") {
		t.Fatalf("steer %q", s)
	}
	if ReviewSteer("sb/jim/work", cs, 20) != "" {
		t.Fatal("a steer too long must go as mail")
	}
}
