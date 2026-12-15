package office

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"scranton-branch-herdr/internal/hive"
)

func TestAgentPortsAllocation(t *testing.T) {
	h, proj, _ := reviewRepo(t)
	for _, n := range []string{"pam", "kev"} {
		if _, err := AddWorktree(h, n, proj); err != nil {
			t.Fatal(err)
		}
	}
	env := WorktreeEnv(h, "jim")
	if env["PORT"] != "20000" || env["SB_PORT_BASE"] != "20000" || env["SB_PORT_COUNT"] != "10" || env["SB_AGENT"] != "jim" {
		t.Fatalf("jim %v", env)
	}
	if b, n := AgentPorts(h, "pam"); b != 20010 || n != 10 {
		t.Fatal("pam", b, n)
	}
	if b, _ := AgentPorts(h, "jim"); b != 20000 {
		t.Fatal("jim's block moved", b)
	}
	if err := RemoveWorktree(h, "jim", true); err != nil {
		t.Fatal(err)
	}
	if b, _ := AgentPorts(h, "kev"); b != 20000 {
		t.Fatal("a freed block is not reused", b)
	}
	if WorktreeEnv(h, "jim") != nil {
		t.Fatal("env for an agent without a worktree")
	}
	_ = SetOfficeWorktreeSettings(h, func(s *WorktreeSettings) { s.Ports = -1 })
	if _, n := AgentPorts(h, "pam"); n != 0 {
		t.Fatal("ports off, yet handed out")
	}
}

func TestWorktreeConfigLayers(t *testing.T) {
	h, proj, _ := reviewRepo(t)
	writeT(t, filepath.Join(proj, ".sb", "worktree.json"), `{"setup":"repo","teardown":"repo-down","env_template":".env.example"}`)
	if c := WorktreeConfig(h, "jim"); c.Setup != "repo" || c.Teardown != "repo-down" || c.EnvTemplate != ".env.example" {
		t.Fatalf("repo %+v", c)
	}
	_ = SetOfficeWorktreeSettings(h, func(s *WorktreeSettings) { s.Setup = "office" })
	_ = SetAgentWorktreeSettings(h, "jim", "", "agent-down")
	if c := WorktreeConfig(h, "jim"); c.Setup != "office" || c.Teardown != "agent-down" {
		t.Fatalf("layers %+v", c)
	}
	_ = SetAgentWorktreeSettings(h, "jim", "", "")
	if _, err := os.Stat(agentWTPath(h, "jim")); !os.IsNotExist(err) {
		t.Fatal("empty agent settings not removed")
	}
}

// The setup runs once (again when forced or changed), sees its ports, and
// makes .env from the template; the teardown runs when the worktree goes.
func TestWorktreeSetupTeardown(t *testing.T) {
	h, proj, wt := reviewRepo(t)
	_ = h.EnsureAgent(hive.Role{Name: "jim", Kind: "claude", Cwd: wt, Sandbox: "none"})
	out := t.TempDir()
	writeT(t, filepath.Join(proj, ".env.example"), "PORT=${PORT}\nNAME=${SB_AGENT}\n")
	_ = SetOfficeWorktreeSettings(h, func(s *WorktreeSettings) {
		s.Setup = `echo "$PORT $SB_AGENT" >> ` + filepath.Join(out, "setup.txt")
		s.Teardown = `echo down >> ` + filepath.Join(out, "down.txt")
		s.EnvTemplate = ".env.example"
	})
	msg, err := RunWorktreeHook(h, "jim", "setup", false)
	if err != nil || !strings.Contains(msg, "setup ok") || !strings.Contains(msg, "made ") {
		t.Fatal(msg, err)
	}
	if b, _ := os.ReadFile(filepath.Join(wt, ".env")); string(b) != "PORT=20000\nNAME=jim\n" {
		t.Fatalf(".env %q", b)
	}
	if _, err := RunWorktreeHook(h, "jim", "setup", false); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(out, "setup.txt")); string(b) != "20000 jim\n" {
		t.Fatalf("setup ran %q", b)
	}
	if _, err := RunWorktreeHook(h, "jim", "setup", true); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(out, "setup.txt")); strings.Count(string(b), "jim") != 2 {
		t.Fatal("force did not run it again")
	}
	if b, _ := os.ReadFile(HookLog(h, "jim", "setup")); !strings.Contains(string(b), "# exit 0") {
		t.Fatalf("log %q", b)
	}
	_ = SetAgentWorktreeSettings(h, "jim", "exit 3", "")
	if _, err := RunWorktreeHook(h, "jim", "setup", false); err == nil || !strings.Contains(err.Error(), "exited 3") || SetupDone(h, "jim") {
		t.Fatal("a failed setup", err)
	}
	_ = os.Remove(filepath.Join(wt, ".env"))
	if err := RemoveWorktree(h, "jim", false); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(out, "down.txt")); string(b) != "down\n" {
		t.Fatalf("teardown %q", b)
	}
}
