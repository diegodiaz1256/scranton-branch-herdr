package office

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"scranton-branch-herdr/internal/hive"
)

func TestSaveEdit(t *testing.T) {
	h, proj := testHive(t)
	bin := t.TempDir()
	_ = os.WriteFile(filepath.Join(bin, "codex"), []byte("#!/bin/sh\n"), 0o755)
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	if err := h.EnsureAgent(hive.Role{Name: "jim", Kind: "claude", Role: "dev", Cwd: proj, Sandbox: "none"}); err != nil {
		t.Fatal(err)
	}
	spec := &LaunchSpec{Name: "jim", Kind: "claude", Bin: "claude", Cwd: proj, SessionID: newUUID(), Pane: "w1:p3",
		Opts: HireOpts{Name: "jim", Kind: "claude", Role: "dev", Cwd: proj, Unsafe: true, Args: []string{"--x"}}}
	if err := SaveSpec(h, spec); err != nil {
		t.Fatal(err)
	}
	e, err := CurrentEdit(h, "jim")
	if err != nil || e.Role != "dev" || e.Cwd != proj {
		t.Fatalf("%+v %v", e, err)
	}
	if changed, _, err := SaveEdit(h, "jim", e); changed || err != nil {
		t.Fatal("nothing changed", changed, err)
	}
	e.Role, e.Goal, e.Model = "qa", "no bugs", "opus"
	changed, moved, err := SaveEdit(h, "jim", e)
	if err != nil || !changed || moved {
		t.Fatal(changed, moved, err)
	}
	s, _ := LoadSpec(h, "jim")
	r, _ := h.Role("jim")
	id, _ := os.ReadFile(filepath.Join(h.AgentDir("jim"), "identity.md"))
	if s.Opts.Role != "qa" || s.Opts.Model != "opus" || s.SessionID != spec.SessionID || s.Pane != "w1:p3" || s.Fresh || r.Goal != "no bugs" || !strings.Contains(string(id), "no bugs") {
		t.Fatalf("%+v %+v", s, r)
	}
	for _, bad := range []AgentEdit{
		{Role: "qa", Kind: "claude", Cwd: proj, Model: "--dangerous"},
		{Role: "qa", Kind: "nope", Cwd: proj},
		{Role: "qa", Kind: "claude", Cwd: "/"},
		{Role: "qa", Kind: "claude", Cwd: h.Root},
	} {
		if _, _, err := SaveEdit(h, "jim", bad); err == nil {
			t.Fatalf("taken: %+v", bad)
		}
	}
	for _, bad := range []AgentEdit{
		{Role: "qa", Kind: "claude", Cwd: proj, Effort: "huge"},
		{Role: "qa", Kind: "claude", Cwd: proj, Perm: "bypass"},
		{Role: "qa", Kind: "claude", Cwd: proj, Blocked: "--x"},
		{Role: "qa", Kind: "claude", Cwd: proj, Folders: h.Root},
		{Role: "qa", Kind: "claude", Cwd: proj, Folders: "/"},
	} {
		if _, _, err := SaveEdit(h, "jim", bad); err == nil {
			t.Fatalf("taken: %+v", bad)
		}
	}
	extra := t.TempDir()
	e.Instructions, e.Effort, e.Perm, e.Blocked, e.Folders = "be brief\nno emojis", "high", PermEdits, "WebFetch, Bash(git push:*, x)", extra
	if _, moved, err = SaveEdit(h, "jim", e); err != nil || moved {
		t.Fatal(moved, err)
	}
	s, _ = LoadSpec(h, "jim")
	s.Opts.SbBin = "/usr/bin/sb"
	pr, err := Prepare(h, s.Opts)
	if err != nil {
		t.Fatal(err)
	}
	line := strings.Join(pr.Args, " ")
	set, _ := os.ReadFile(filepath.Join(h.AgentDir("jim"), "settings.json"))
	gf, _ := os.ReadFile(filepath.Join(h.AgentDir("jim"), "guard.json"))
	for _, w := range []string{"--model opus", "--effort high", "--permission-mode acceptEdits", "no emojis"} {
		if !strings.Contains(line, w) {
			t.Errorf("args miss %q: %s", w, line)
		}
	}
	if !strings.Contains(string(set), "Bash(git push:*, x)") || !strings.Contains(string(set), extra) || !strings.Contains(string(gf), extra) {
		t.Errorf("settings %s\nguard %s", set, gf)
	}
	e.Kind = "codex"
	if _, moved, err = SaveEdit(h, "jim", e); err != nil || !moved {
		t.Fatal(moved, err)
	}
	if s, _ = LoadSpec(h, "jim"); s.Opts.Kind != "codex" || s.Opts.Model != "" || s.Opts.Args != nil || !s.Fresh || s.Opts.Effort != "high" {
		t.Fatalf("%+v", s)
	}
}

// The running supervisor says its pane: what Claim falls back to when a
// write race lost it from the spec.
func TestSupervisorPaneKnown(t *testing.T) {
	h, _ := testHive(t)
	_ = h.EnsureAgent(hive.Role{Name: "jim", Kind: "claude"})
	_ = SaveSpec(h, &LaunchSpec{Name: "jim", Kind: "claude"})
	cmd := exec.Command("sh", "-c", "sleep 30; :", "run", "jim")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	_ = os.WriteFile(PidPath(h, "jim"), []byte(strconv.Itoa(cmd.Process.Pid)+" w1:p9\n"), 0o644)
	for i := 0; i < 40 && !SupervisorAlive(h, "jim"); i++ {
		time.Sleep(25 * time.Millisecond) // the shell is still starting
	}
	if !SupervisorAlive(h, "jim") || SupervisorPane(h, "jim") != "w1:p9" {
		t.Fatal("supervisor not seen")
	}
}

func TestAccessFromTheAgent(t *testing.T) {
	m := []string{"jim", "pam", "ann"}
	c := Connector{}
	c.SetLevel("*", AccessRead)
	c.GrantTo("jim", AccessFull, m)
	if c.Level("jim") != AccessFull || c.Level("pam") != AccessRead || !c.Everyone() {
		t.Fatalf("%+v", c)
	}
	c.GrantTo("pam", AccessNone, m)
	if c.Level("pam") != AccessNone || c.Level("jim") != AccessFull || c.Level("ann") != AccessRead {
		t.Fatalf("%+v", c)
	}
	c.GrantTo("jim", AccessNone, m)
	c.GrantTo("ann", AccessNone, m)
	if c.Everyone() || c.Allowed("jim") || c.Allowed("new") {
		t.Fatalf("opened to everyone: %+v", c)
	}
	c.GrantTo("pam", AccessRead, m)
	if c.Level("pam") != AccessRead || c.Allowed("ann") {
		t.Fatalf("%+v", c)
	}
}
