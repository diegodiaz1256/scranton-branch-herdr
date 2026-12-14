package office

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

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
	e.Kind = "codex"
	if _, moved, err = SaveEdit(h, "jim", e); err != nil || !moved {
		t.Fatal(moved, err)
	}
	if s, _ = LoadSpec(h, "jim"); s.Opts.Kind != "codex" || s.Opts.Model != "" || s.Opts.Args != nil || !s.Fresh {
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
	if !SupervisorAlive(h, "jim") || SupervisorPane(h, "jim") != "w1:p9" {
		t.Fatal("supervisor not seen")
	}
}
