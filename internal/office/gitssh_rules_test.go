package office

import (
	"os"
	"os/exec"
	"strings"
	"testing"

	"scranton-branch-herdr/internal/hive"
)

// gitAgent: jim, git over SSH on, its project's origin at origin.
func gitAgent(t *testing.T, origin string) *hive.Hive {
	t.Helper()
	t.Setenv("SB_HOME", t.TempDir())
	h, proj := testHive(t)
	if out, err := exec.Command("git", "-C", proj, "init", "-q").CombinedOutput(); err != nil {
		t.Skip("no git:", string(out))
	}
	if origin != "" {
		_ = exec.Command("git", "-C", proj, "remote", "add", "origin", origin).Run()
	}
	if err := h.EnsureAgent(hive.Role{Name: "jim", Kind: "claude", Cwd: proj}); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(h.AgentDir("jim"), 0o755); err != nil {
		t.Fatal(err)
	}
	s := &LaunchSpec{Name: "jim", Cwd: proj}
	s.Opts.GitSSH = true
	if err := SaveSpec(h, s); err != nil {
		t.Skip("spec:", err)
	}
	return h
}

// A rule typed without --port takes the port of the project's remote.
func TestGitRulePortFromRemote(t *testing.T) {
	h := gitAgent(t, "ssh://git@git.example.org:7999/team/proj.git")
	p, note, err := GitRulePort(h, "jim", "git.example.org", "team/proj")
	if err != nil || p != 7999 || !strings.Contains(note, "7999") {
		t.Fatalf("port %d %q %v", p, note, err)
	}
	if p, _, _ := GitRulePort(h, "jim", "git.example.org", "team/*"); p != 7999 {
		t.Errorf("a glob covering the remote: %d", p)
	}
	// No remote for it: 22, with a note when a rule is on another port.
	if _, err := AddGitRule(h, "jim", GitRule{Host: "other.org", Port: 2222, Repo: "a/b", Mode: GitRead}); err != nil {
		t.Fatal(err)
	}
	p, note, err = GitRulePort(h, "jim", "other.org", "a/b")
	if err != nil || p != 22 || !strings.Contains(note, "port 2222") {
		t.Fatalf("other port: %d %q %v", p, note, err)
	}
	// The gateway says why a rule on 22 does not cover the 7999 remote.
	pol := GitPolicy{Rules: []GitRule{{Host: "git.example.org", Repo: "team/proj", Mode: GitWrite}}}
	if _, ok, why := pol.Match("git.example.org", 7999, "team/proj", GitWrite); ok || !strings.Contains(why, "port 22") || !strings.Contains(why, "7999") {
		t.Errorf("why: %q", why)
	}
}

func TestGitRulePortAmbiguous(t *testing.T) {
	h := gitAgent(t, "ssh://git@git.example.org:7999/team/proj.git")
	_ = exec.Command("git", "-C", GitCwd(h, "jim"), "remote", "add", "alt", "git@git.example.org:team/proj.git").Run()
	if _, _, err := GitRulePort(h, "jim", "git.example.org", "team/proj"); err == nil || !strings.Contains(err.Error(), "--port") {
		t.Fatalf("two ports: %v", err)
	}
}

// deny removes the one rule named, never the switch.
func TestRemoveGitRuleOne(t *testing.T) {
	h := gitAgent(t, "")
	for _, r := range []GitRule{
		{Host: "git.example.org", Repo: "team/proj", Mode: GitRead},
		{Host: "git.example.org", Port: 7999, Repo: "team/proj", Mode: GitWrite, Refs: []string{"sb/<agent>/*"}},
		{Host: "github.com", Repo: "org/x", Mode: GitRead},
	} {
		if _, err := AddGitRule(h, "jim", r); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := RemoveGitRule(h, "jim", "git.example.org:team/proj", 0); err == nil || !strings.Contains(err.Error(), "22 and 7999") {
		t.Fatalf("ambiguous: %v", err)
	}
	// 22 named is port 22, not "no port".
	if r, _, err := RemoveGitRule(h, "jim", "git.example.org:team/proj", 22); err != nil || r.port() != 22 {
		t.Fatalf("explicit 22: %+v %v", r, err)
	}
	if _, err := AddGitRule(h, "jim", GitRule{Host: "git.example.org", Repo: "team/proj", Mode: GitRead}); err != nil {
		t.Fatal(err)
	}
	r, left, err := RemoveGitRule(h, "jim", "git.example.org:team/proj", 7999)
	if err != nil || r.Port != 7999 || left != 2 {
		t.Fatalf("removed %+v left %d %v", r, left, err)
	}
	if _, _, err := RemoveGitRule(h, "jim", "git.example.org:team/proj", 7999); err == nil {
		t.Fatal("removed twice")
	}
	if r, left, err = RemoveGitRule(h, "jim", "git.example.org:team/proj", 0); err != nil || r.port() != 22 || left != 1 {
		t.Fatalf("the only one left: %+v %d %v", r, left, err)
	}
	if _, left, err = RemoveGitRule(h, "jim", "github.com:org/x", 22); err != nil || left != 0 {
		t.Fatalf("last: %d %v", left, err)
	}
	if !GitSSHEnabled(h, "jim") {
		t.Fatal("removing the last rule switched git over SSH off")
	}
}

func TestGitRefsOf(t *testing.T) {
	g, sk := GitRefsOf("jim", []string{"refs/heads/feature/x", "refs/heads/sb/jim/a", "refs/heads/sb/jim/b", "refs/heads/main", "refs/tags/v1", "refs/heads/master"})
	if strings.Join(g, ",") != "feature/x,sb/<agent>/*,refs/tags/v1" || strings.Join(sk, ",") != "main,master" {
		t.Fatalf("%v %v", g, sk)
	}
	if g, _ := GitRefsOf("jim", []string{"refs/heads/sb/bob/a"}); strings.Join(g, ",") != "sb/bob/a" {
		t.Fatalf("another agent's branch is a name, not the pattern: %v", g)
	}
}

// "always" to a write question: no rule until the push; the push leaves
// one for its branches, never main, never any branch.
func TestGitAlwaysWriteLearnsRefs(t *testing.T) {
	h := gitAgent(t, "")
	a, err := FileGitAsk(h, "jim", "git.example.org", 7999, "team/proj", GitWrite)
	if err != nil {
		t.Fatal(err)
	}
	if err := AnswerRun(h, a.ID, true, true); err != nil {
		t.Fatal(err)
	}
	if rs := GitRules(h, "jim"); len(rs) != 0 {
		t.Fatalf("always made a rule before the push: %+v", rs)
	}
	if GitOnceSpend(h, "jim", "git.example.org", 7999, "team/proj", GitRead) || GitOnceSpend(h, "jim", "git.example.org", 7999, "team/proj", GitWrite) {
		t.Fatal("an always approval spent as a one-time one")
	}
	if !GitAlwaysSpend(h, "jim", "git.example.org", 7999, "team/proj") || GitAlwaysSpend(h, "jim", "git.example.org", 7999, "team/proj") {
		t.Fatal("always approval spent exactly once")
	}
	r, sk, err := GitRuleFromPush(h, "jim", "git.example.org", 7999, "team/proj", []string{"refs/heads/feature", "refs/heads/main"})
	if err != nil || r.Mode != GitWrite || r.Port != 7999 || strings.Join(r.Refs, ",") != "feature" || r.AllowDefaultBranch || len(sk) != 1 {
		t.Fatalf("rule %+v %v %v", r, sk, err)
	}
	// A later push to another branch adds it to the same rule.
	r, _, _ = GitRuleFromPush(h, "jim", "git.example.org", 7999, "team/proj", []string{"refs/heads/sb/jim/x", "refs/heads/feature"})
	if strings.Join(r.Refs, ",") != "feature,sb/<agent>/*" || len(GitRules(h, "jim")) != 1 {
		t.Fatalf("merged %+v (%d rules)", r, len(GitRules(h, "jim")))
	}
	// Only main: no rule at all.
	if r, sk, err := GitRuleFromPush(h, "jim", "x.org", 0, "a/b", []string{"refs/heads/main"}); err != nil || r.Host != "" || len(sk) != 1 {
		t.Fatalf("main only: %+v %v %v", r, sk, err)
	}
	// always to a read question is still a rule at once.
	a, _ = FileGitAsk(h, "jim", "github.com", 22, "org/r", GitRead)
	if err := AnswerRun(h, a.ID, true, true); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := (GitPolicy{Rules: GitRules(h, "jim")}).Match("github.com", 22, "org/r", GitRead); !ok {
		t.Fatal("always read: no rule")
	}
}
