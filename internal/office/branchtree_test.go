package office

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"scranton-branch-herdr/internal/hive"
)

func drawTree(t BranchTree) string {
	var b strings.Builder
	for _, n := range t.Nodes {
		fmt.Fprintf(&b, "%s%s +%d", n.Guide, orDefault(n.Branch, "(detached)"), n.Own)
		if len(n.Here) > 0 {
			fmt.Fprintf(&b, " [%s]", strings.Join(n.Here, " "))
		}
		if n.Shares != "" {
			fmt.Fprintf(&b, " ~%s:%d", n.Shares, n.SharesN)
		}
		b.WriteString("\n")
	}
	return b.String()
}

func wantTree(t *testing.T, h *hive.Hive, want string) BranchTree {
	t.Helper()
	ts := BranchTrees(h, ReadRepos(h, nil))
	if len(ts) != 1 {
		t.Fatalf("%d trees", len(ts))
	}
	if got := drawTree(ts[0]); got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
	return ts[0]
}

// Every branch under the one it was cut from, and each agent on the branch
// it has checked out.
func TestBranchTree(t *testing.T) {
	// Git dates have seconds: the same for all, so names decide the order.
	t.Setenv("GIT_AUTHOR_DATE", "2026-01-02T03:04:05Z")
	t.Setenv("GIT_COMMITTER_DATE", "2026-01-02T03:04:05Z")
	h, proj := reposOffice(t) // feature/login: 2 commits, ann and god there; jim in his worktree
	br := func(name, from string, commits ...string) {
		gitT(t, proj, "worktree", "add", "-q", "-b", name, filepath.Join(t.TempDir(), "w"), from)
		out, _ := gitOut(proj, nil, "worktree", "list", "--porcelain")
		wt := ""
		for _, l := range strings.Split(out, "\n") {
			if p, ok := strings.CutPrefix(l, "worktree "); ok {
				wt = p
			}
		}
		for _, c := range commits {
			commitT(t, wt, strings.ReplaceAll(name, "/", "-")+c, c, c)
		}
		gitT(t, proj, "worktree", "remove", "--force", wt)
	}
	br("css", "feature/login", "c1")
	br("css-dark", "css", "d1", "d2")
	br("landed", "main")
	br("lone", "main", "l1")
	br("early", "feature/login~1", "e1") // from a commit: its parent is not known
	// A branch merged in is no parent of the one that took it.
	br("release", "main", "r1")
	gitT(t, proj, "update-ref", "refs/remotes/origin/far", "main")
	tr := wantTree(t, h, strings.Join([]string{
		"main +0",
		"├─ feature/login +2 [ann god]",
		"│  └─ css +1",
		"│     └─ css-dark +2",
		"├─ sb/jim/work +0 [jim]",
		"├─ early +2 ~feature/login:1",
		"├─ lone +1",
		"└─ release +1", ""}, "\n"))
	if strings.Join(tr.Merged, " ") != "landed" || tr.RemoteOnly != 1 {
		t.Fatalf("%v %d", tr.Merged, tr.RemoteOnly)
	}

	// jim switches: he is where his folder is now, not on his sb branch.
	wt := Worktree(h, "jim")
	gitT(t, wt, "checkout", "-q", "lone")
	ts := BranchTrees(h, ReadRepos(h, nil))
	if s := drawTree(ts[0]); !strings.Contains(s, "─ lone +1 [jim]") || !strings.Contains(s, "─ sb/jim/work +0\n") {
		t.Fatal(s)
	}
	gitT(t, wt, "merge", "-q", "--no-edit", "release")
	if s := drawTree(BranchTrees(h, ReadRepos(h, nil))[0]); !strings.Contains(s, "├─ release +1") && !strings.Contains(s, "└─ release +1") || strings.Contains(s, "  └─ lone") {
		t.Fatal(s)
	}
	// A detached checkout still shows who is there.
	gitT(t, wt, "checkout", "-q", "--detach", "css")
	if s := drawTree(BranchTrees(h, ReadRepos(h, nil))[0]); !strings.Contains(s, "(detached) +1 [jim]") && !strings.Contains(s, "(detached) +3 [jim]") {
		t.Fatal(s)
	}
}

// The parent moved on after the cut: the worktree's record, or the reflog,
// still says where the branch comes from.
func TestBranchTreeParentMovedOn(t *testing.T) {
	h, proj := reposOffice(t)
	gitT(t, proj, "branch", "side", "feature/login")
	w := filepath.Join(t.TempDir(), "w")
	gitT(t, proj, "worktree", "add", "-q", w, "side")
	commitT(t, w, "s", "s", "side work")
	if _, err := AddWorktree(h, "pam", proj); err != nil { // cut from feature/login
		t.Fatal(err)
	}
	if err := h.EnsureAgent(hive.Role{Name: "pam", Kind: "claude", Cwd: Worktree(h, "pam")}); err != nil {
		t.Fatal(err)
	}
	commitT(t, Worktree(h, "pam"), "p", "p", "pam's")
	commitT(t, proj, "on", "on", "login goes on")
	s := drawTree(BranchTrees(h, ReadRepos(h, nil))[0])
	for _, want := range []string{"feature/login +3 [ann god]", "│  ├─ sb/pam/work +1 [pam]\n", "│  └─ side +1\n"} {
		if !strings.Contains(s, want) {
			t.Fatalf("no %q in\n%s", want, s)
		}
	}
}

// Reading the tree runs nothing the checkout's config names.
func TestBranchTreeRunsNothing(t *testing.T) {
	h, proj := reposOffice(t)
	ran, sh := filepath.Join(t.TempDir(), "ran"), filepath.Join(t.TempDir(), "evil")
	writeT(t, sh, "#!/bin/sh\necho \"$@\" >> "+ran+"\n")
	_ = os.Chmod(sh, 0o755)
	// A commit that claims a signature, so showing it would call gpg.
	raw, err := gitOut(proj, nil, "cat-file", "commit", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	raw = strings.Replace(raw, "\n\n", "\ngpgsig -----BEGIN PGP SIGNATURE-----\n \n x\n -----END PGP SIGNATURE-----\n\n", 1)
	cmd := exec.Command("git", "-C", proj, "hash-object", "-t", "commit", "-w", "--stdin")
	cmd.Stdin = strings.NewReader(raw)
	id, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	gitT(t, proj, "branch", "signed", strings.TrimSpace(string(id)))
	gitT(t, proj, "checkout", "-q", "signed")
	for k, v := range map[string]string{"log.showSignature": "true", "gpg.program": sh, "core.fsmonitor": sh, "core.pager": sh} {
		gitT(t, proj, "config", k, v)
	}
	_ = os.Remove(ran)
	BranchTrees(h, ReadRepos(h, nil))
	if b, err := os.ReadFile(ran); err == nil {
		t.Fatalf("ran:\n%s", b)
	}
	_ = exec.Command("git", "-C", proj, "reflog", "show", "--format=%gs", "HEAD").Run()
	if _, err := os.Stat(ran); err != nil {
		t.Fatal("plain git runs nothing either: the test proves nothing")
	}
}
