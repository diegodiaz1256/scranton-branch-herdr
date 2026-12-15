package office

import (
	"path/filepath"
	"strings"
	"testing"

	"scranton-branch-herdr/internal/hive"
)

// Three agents: jim and pam change the same line of a.txt (a conflict),
// pam and kev the same file at different lines (an overlap, no conflict).
func TestOverlapsAndConflictMail(t *testing.T) {
	h, proj, jim := reviewRepo(t)
	writeT(t, filepath.Join(proj, "b.txt"), "1\n2\n3\n4\n5\n6\n")
	gitT(t, proj, "add", "-A")
	gitT(t, proj, "commit", "-q", "-m", "b")
	pam, err := AddWorktree(h, "pam", proj)
	if err != nil {
		t.Fatal(err)
	}
	kev, err := AddWorktree(h, "kev", proj)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"god", "jim", "pam", "kev"} {
		_ = h.EnsureAgent(roleT(n))
	}
	o := h.Office()
	o.Orchestrator = "god"
	_ = h.SetOffice(o)
	commitT(t, jim, "a.txt", "one\nJIM\nthree\n", "jim")
	commitT(t, pam, "a.txt", "one\nPAM\nthree\n", "pam a")
	commitT(t, pam, "b.txt", "1\nP\n3\n4\n5\n6\n", "pam b")
	commitT(t, kev, "b.txt", "1\n2\n3\n4\n5\nK\n", "kev b")

	ov, told := CheckOverlaps(h)
	got := map[string]Overlap{}
	for _, o := range ov {
		got[o.A+"|"+o.B] = o
	}
	if c := got["jim|pam"]; len(c.Conflicts) != 1 || c.Conflicts[0] != "a.txt" {
		t.Fatalf("jim|pam %+v", c)
	}
	if c := got["kev|pam"]; strings.Join(c.Files, ",") != "b.txt" || len(c.Conflicts) != 0 {
		t.Fatalf("kev|pam %+v (all %+v)", c, ov)
	}
	if _, ok := got["jim|kev"]; ok {
		t.Fatal("jim and kev share no file")
	}
	mail := h.Pending("god")
	if told != 1 || len(mail) != 1 || !strings.Contains(mail[0].Body, "Suggested merge order (smallest change first): jim, then pam") {
		t.Fatalf("told %d %+v", told, mail)
	}
	// Cached and told once: nothing new, nothing mailed.
	if _, again := CheckOverlaps(h); again != 0 {
		t.Fatal("the same conflict mailed twice")
	}
	// Resolved, then back: news again.
	gitT(t, pam, "reset", "-q", "--hard", "HEAD~2")
	if ov, _ := CheckOverlaps(h); len(ov) != 0 {
		t.Fatalf("still overlapping %+v", ov)
	}
	commitT(t, pam, "a.txt", "one\nPAM2\nthree\n", "pam again")
	if _, again := CheckOverlaps(h); again != 1 {
		t.Fatal("a conflict that came back was not mailed")
	}
}

func roleT(n string) hive.Role {
	return hive.Role{Name: n, Kind: "claude", Orchestrator: n == "god", Cwd: "/tmp"}
}
