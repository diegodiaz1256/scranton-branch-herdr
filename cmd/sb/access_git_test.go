package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

// sb access git allow without --port uses the remote's port; deny removes
// that one rule and says git over SSH stays on.
func TestAccessGitPorts(t *testing.T) {
	t.Setenv("SB_HOME", t.TempDir())
	h, err := hive.Open(filepath.Join(t.TempDir(), "hive"))
	if err != nil {
		t.Fatal(err)
	}
	proj := t.TempDir()
	if out, err := exec.Command("git", "-C", proj, "init", "-q").CombinedOutput(); err != nil {
		t.Skip("no git:", string(out))
	}
	_ = exec.Command("git", "-C", proj, "remote", "add", "origin", "ssh://git@git.example.org:7999/team/proj.git").Run()
	if err := h.EnsureAgent(hive.Role{Name: "jim", Kind: "claude", Cwd: proj}); err != nil {
		t.Fatal(err)
	}
	_ = os.MkdirAll(h.AgentDir("jim"), 0o755)
	s := &office.LaunchSpec{Name: "jim", Cwd: proj}
	s.Opts.GitSSH = true
	if err := office.SaveSpec(h, s); err != nil {
		t.Skip("spec:", err)
	}
	out := capture(t, func() {
		if err := cmdAccessGit(h, []string{"allow", "jim", "git.example.org:team/proj", "write", "--refs", "sb/jim/*"}); err != nil {
			t.Fatal(err)
		}
	})
	if !strings.Contains(out, "port=7999") {
		t.Fatalf("allow: %s", out)
	}
	_ = capture(t, func() {
		if err := cmdAccessGit(h, []string{"allow", "jim", "git.example.org:team/proj", "read", "--port", "22"}); err != nil {
			t.Fatal(err)
		}
	})
	if err := cmdAccessGit(h, []string{"deny", "jim", "git.example.org:team/proj"}); err == nil || !strings.Contains(err.Error(), "--port") {
		t.Fatalf("deny without a port, two rules: %v", err)
	}
	out = capture(t, func() {
		if err := cmdAccessGit(h, []string{"deny", "jim", "git.example.org:team/proj", "write", "port=7999", "refs=sb/<agent>/*"}); err != nil {
			t.Fatal(err)
		}
	})
	rs := office.GitRules(h, "jim")
	if len(rs) != 1 || rs[0].Port != 0 || !strings.Contains(out, "1 rule(s) left; git over SSH stays on") {
		t.Fatalf("deny one: %s %+v", out, rs)
	}
	out = capture(t, func() {
		if err := cmdAccessGit(h, []string{"deny", "jim", "git.example.org:team/proj", "--port", "22"}); err != nil {
			t.Fatal(err)
		}
	})
	if !office.GitSSHEnabled(h, "jim") || !strings.Contains(out, "no rules left: git over SSH stays on") {
		t.Fatalf("deny last: %s", out)
	}
}
