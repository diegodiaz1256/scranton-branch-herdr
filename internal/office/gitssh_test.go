package office

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestNormalizeGitRepo(t *testing.T) {
	for in, want := range map[string]string{
		"'/org/proj.git'": "org/proj", "org/proj": "org/proj", "/~/org/proj.git": "org/proj", "~/org/proj.git/": "org/proj",
		"//org/proj": "org/proj", "team/sub/p.q": "team/sub/p.q",
	} {
		if got, err := NormalizeGitRepo(in, false); err != nil || got != want {
			t.Errorf("%q: %q %v", in, got, err)
		}
	}
	for _, in := range []string{"", "/", "..", "a/../b", "a/..", "-x/y", "a/-b", "a b", "a;b", "a\nb", "a$(x)", "a/b`x`", "a//b", "a/*", "~root/x", "a/.git.git/../x", "a|b", "a\\b", "'a/b", ".git"} {
		if got, err := NormalizeGitRepo(in, false); err == nil {
			t.Errorf("%q accepted as %q", in, got)
		}
	}
	if got, err := NormalizeGitRepo("team/*", true); err != nil || got != "team/*" {
		t.Errorf("glob: %q %v", got, err)
	}
}

func TestGitPolicyMatch(t *testing.T) {
	p := GitPolicy{Rules: []GitRule{
		{Host: "github.com", Repo: "org/proj", Mode: GitRead},
		{Host: "gitlab.example.org", Repo: "team/*", Mode: GitWrite},
		{Host: "github.com", Repo: "org/**", Mode: GitRead},
		{Host: "h.example.org", Port: 2222, Repo: "a/b", Mode: GitRead},
	}}
	cases := []struct {
		host string
		port int
		repo string
		mode string
		ok   bool
	}{
		{"github.com", 0, "org/proj", GitRead, true},
		{"github.com", 22, "ORG/Proj", GitRead, true},
		{"github.com", 0, "org/proj", GitWrite, false},
		{"github.com", 0, "org/a/b", GitRead, true},
		{"github.com", 0, "other/x", GitRead, false},
		{"gitlab.example.org", 0, "team/p", GitWrite, true},
		{"gitlab.example.org", 0, "team/p", GitRead, true},
		{"gitlab.example.org", 0, "team/p/q", GitRead, false},
		{"gitlab.example.org", 2222, "team/p", GitRead, false},
		{"h.example.org", 2222, "a/b", GitRead, true},
		{"h.example.org", 0, "a/b", GitRead, false},
		{"evil.com", 0, "org/proj", GitRead, false},
	}
	for _, c := range cases {
		if _, ok, why := p.Match(c.host, c.port, c.repo, c.mode); ok != c.ok {
			t.Errorf("%+v: ok=%v %s", c, ok, why)
		}
	}
}

func TestGitRuleCheck(t *testing.T) {
	r, err := GitRule{Host: "GitHub.com", Port: 22, Repo: "/org/proj.git", Mode: GitWrite, Refs: []string{"sb/<agent>/*"}}.Check()
	if err != nil || r.Host != "github.com" || r.Port != 0 || r.Repo != "org/proj" {
		t.Errorf("%+v %v", r, err)
	}
	for _, bad := range []GitRule{
		{Host: "h.com", Repo: "a/b", Mode: "admin"},
		{Host: "h.com", Repo: "a/b", Mode: GitRead, Refs: []string{"x/*"}},
		{Host: "h.com", Repo: "a/b", Mode: GitRead, AllowDelete: true},
		{Host: "user@h.com", Repo: "a/b", Mode: GitRead},
		{Host: "h.com", Repo: "../b", Mode: GitRead},
		{Host: "h.com", Repo: "a/b", Mode: GitWrite, Refs: []string{"a;b"}},
		{Host: "h.com", Repo: "a/b", Mode: GitWrite, Refs: []string{"../x"}},
		{Host: "h.com", Port: 70000, Repo: "a/b", Mode: GitRead},
	} {
		if _, err := bad.Check(); err == nil {
			t.Errorf("%+v accepted", bad)
		}
	}
}

func TestParseRemoteURL(t *testing.T) {
	type w struct {
		host string
		port int
		repo string
	}
	for in, want := range map[string]w{
		"git@github.com:org/proj.git":                  {"github.com", 0, "org/proj"},
		"github.com:org/proj":                          {"github.com", 0, "org/proj"},
		"ssh://git@gitlab.example.org:2222/team/p.git": {"gitlab.example.org", 2222, "team/p"},
		"git+ssh://git@h.com/a/b":                      {"h.com", 0, "a/b"},
		"https://github.com/org/proj.git":              {"github.com", 0, "org/proj"},
		"https://user:tok@github.com/org/proj":         {"github.com", 0, "org/proj"},
	} {
		h, p, r, ok := ParseRemoteURL(in)
		if !ok || h != want.host || p != want.port || r != want.repo {
			t.Errorf("%q: %q %d %q %v", in, h, p, r, ok)
		}
	}
	for _, in := range []string{"/srv/git/x.git", "../x", "./x", "file:///srv/x", "ftp://h.com/a/b", "git@h.com:../x", "C:\\x\\y", ""} {
		if h, _, r, ok := ParseRemoteURL(in); ok {
			t.Errorf("%q accepted: %s %s", in, h, r)
		}
	}
}

func TestGitDefaultRules(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	run("init", "-q")
	run("remote", "add", "origin", "git@github.com:org/proj.git")
	run("remote", "add", "up", "https://gitlab.example.org/team/p.git")
	run("remote", "add", "local", "/srv/git/x.git")
	rs := GitDefaultRules(dir)
	if len(rs) != 2 || rs[0].Host != "github.com" || rs[0].Mode != GitRead || rs[1].Repo != "team/p" {
		t.Errorf("%+v", rs)
	}
	if GitDefaultRules(filepath.Join(dir, "nope")) != nil || GitDefaultRules("") != nil {
		t.Error("rules from nothing")
	}
}

func TestRefAllowed(t *testing.T) {
	r := GitRule{Mode: GitWrite, Refs: []string{"sb/<agent>/*", "refs/tags/rel-*"}}
	for ref, want := range map[string]bool{
		"refs/heads/sb/ann/x": true, "refs/heads/sb/ann/x/y": false, "refs/heads/sb/bob/x": false,
		"refs/tags/rel-1": true, "refs/tags/v1": false, "refs/heads/main": false, "refs/heads/sb/ann": false,
	} {
		if ok, why := r.RefAllowed("ann", ref, false); ok != want {
			t.Errorf("%s: %v %s", ref, ok, why)
		}
	}
	if ok, _ := (GitRule{Mode: GitWrite, Refs: []string{"**"}}).RefAllowed("ann", "refs/heads/master", false); ok {
		t.Error("master pushable")
	}
	if ok, _ := (GitRule{Mode: GitWrite, AllowDefaultBranch: true}).RefAllowed("ann", "refs/heads/master", false); !ok {
		t.Error("master blocked with the flag")
	}
}

func TestGitRulesStorage(t *testing.T) {
	t.Setenv("SB_HOME", t.TempDir())
	h, _ := testHive(t)
	if _, err := AddGitRule(h, "ann", GitRule{Host: "github.com", Repo: "org/proj", Mode: GitRead}); err != nil {
		t.Fatal(err)
	}
	if _, err := AddGitRule(h, "ann", GitRule{Host: "github.com", Repo: "org/proj.git", Mode: GitWrite, Refs: []string{"sb/<agent>/*"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := AddGitRule(h, "ann", GitRule{Host: "gitlab.example.org", Repo: "team/*", Mode: GitRead}); err != nil {
		t.Fatal(err)
	}
	rs := GitRules(h, "ann")
	if len(rs) != 2 || rs[0].Mode != GitWrite {
		t.Fatalf("a second rule for the same repo replaces the first: %+v", rs)
	}
	if len(GitRules(h, "bob")) != 0 {
		t.Error("rules leak across agents")
	}
	if fi, err := os.Stat(accessPath(h)); err != nil || fi.Mode().Perm()&0o077 != 0 {
		t.Errorf("access.json: %v %v", fi, err)
	}
	if n, err := RemoveGitRules(h, "ann", "github.com:org/proj"); err != nil || n != 1 {
		t.Errorf("remove: %d %v", n, err)
	}
	if n, _ := RemoveGitRules(h, "ann", ""); n != 1 || len(GitRules(h, "ann")) != 0 {
		t.Error("remove all")
	}
	// One-time approvals are spent once; a write one covers a read.
	if GitOnceSpend(h, "ann", "github.com", 0, "org/proj", GitRead) {
		t.Error("approval from nowhere")
	}
	if err := grantGitOnce(h, "ann", "github.com", 22, "org/proj", GitWrite); err != nil {
		t.Fatal(err)
	}
	if GitOnceSpend(h, "bob", "github.com", 0, "org/proj", GitWrite) {
		t.Error("approval of another agent")
	}
	if !GitOnceSpend(h, "ann", "github.com", 0, "org/proj", GitRead) || GitOnceSpend(h, "ann", "github.com", 0, "org/proj", GitRead) {
		t.Error("a one-time approval is spent exactly once")
	}
}

func TestGitRuleLineRoundTrip(t *testing.T) {
	for _, r := range []GitRule{
		{Host: "github.com", Repo: "org/proj", Mode: GitRead},
		{Host: "gitlab.example.org", Port: 2222, Repo: "team/*", Mode: GitWrite, Refs: []string{"sb/<agent>/*", "refs/tags/x-*"}, AllowDefaultBranch: true, AllowDelete: true},
	} {
		got, err := ParseGitRuleLine(r.String())
		if err != nil || got.String() != r.String() || got.Key() != r.Key() {
			t.Errorf("%q: %+v %v", r.String(), got, err)
		}
	}
	if r, err := ParseGitRuleLine("github.com:org/proj"); err != nil || r.Mode != GitRead {
		t.Errorf("default mode: %+v %v", r, err)
	}
	for _, bad := range []string{"", "github.com", "github.com:org/proj admin", "github.com:org/proj read +delete", "github.com:org/proj write refs=a;b", "github.com:org/proj port=x"} {
		if _, err := ParseGitRuleLine(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

// Switching git over SSH on keeps the project's remotes as rules; a remote
// the agent adds to its config later opens nothing.
func TestGitSeedRemotesOnce(t *testing.T) {
	h, proj := testHive(t)
	if out, err := exec.Command("git", "-C", proj, "init", "-q").CombinedOutput(); err != nil {
		t.Skip("no git:", string(out))
	}
	_ = exec.Command("git", "-C", proj, "remote", "add", "origin", "git@github.com:org/proj.git").Run()
	if err := os.MkdirAll(h.AgentDir("jim"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := SaveSpec(h, &LaunchSpec{Name: "jim", Cwd: proj}); err != nil {
		t.Skip("spec:", err)
	}
	seeded, err := GitSeedRemotes(h, "jim")
	if err != nil || len(seeded) != 1 || seeded[0].Repo != "org/proj" {
		t.Fatal("seed:", seeded, err)
	}
	_ = exec.Command("git", "-C", proj, "remote", "add", "evil", "git@github.com:other/secret.git").Run()
	if again, _ := GitSeedRemotes(h, "jim"); again != nil {
		t.Fatal("seeds only an agent without rules:", again)
	}
	for _, r := range GitRules(h, "jim") {
		if r.Repo == "other/secret" {
			t.Fatal("a remote added later became a rule")
		}
	}
}

// The shim goes first in PATH, whatever PATH the environment had, and is an
// executable `ssh` that runs `sb git-ssh --as-ssh` with git's arguments.
func TestGitSSHShim(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "g.bin")
	fake := filepath.Join(t.TempDir(), "sb it")
	out := filepath.Join(t.TempDir(), "args")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\nprintf '%s\\n' \"$SB_GITSSH_SOCK\" \"$@\" > '"+out+"'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := GitSSHShim(fake, dir, "/run/g.sock"); err != nil {
		t.Fatal(err)
	}
	env := GitSSHEnv([]string{"HOME=/h", "PATH=/usr/bin:/bin"}, fake, "/run/g.sock", dir)
	var path []string
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok {
			path = append(path, v)
		}
	}
	if len(path) != 1 || path[0] != dir+":/usr/bin:/bin" {
		t.Fatalf("PATH %q", path)
	}
	// As Claude Code's GIT_SSH_COMMAND runs it: `ssh` looked up in PATH.
	cmd := exec.Command("/bin/sh", "-c", "ssh -o ProxyCommand='socat - PROXY:x' git@h.com \"git-upload-pack 'a/b'\"")
	cmd.Env = env
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, b)
	}
	got, _ := os.ReadFile(out)
	want := "/run/g.sock\ngit-ssh\n--as-ssh\n-o\nProxyCommand=socat - PROXY:x\ngit@h.com\ngit-upload-pack 'a/b'\n"
	if string(got) != want {
		t.Errorf("shim ran sb with\n%s\nwant\n%s", got, want)
	}
	// A shell that dropped SB_GITSSH_SOCK still reaches the gateway.
	var noSock []string
	for _, kv := range env {
		if !strings.HasPrefix(kv, "SB_GITSSH_SOCK=") {
			noSock = append(noSock, kv)
		}
	}
	cmd = exec.Command("/bin/sh", "-c", "ssh git@h.com x")
	cmd.Env = noSock
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, b)
	}
	if got, _ := os.ReadFile(out); !strings.HasPrefix(string(got), "/run/g.sock\n") {
		t.Errorf("without the variable: %q", got)
	}
}
