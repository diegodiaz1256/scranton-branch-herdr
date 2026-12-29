package office

import (
	"os"
	"path/filepath"
	"testing"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
)

// herdr agent names are global to the server: an agent named god in
// another office's pane is not this office's god.
func TestOursChecksThePane(t *testing.T) {
	h, proj := testHive(t)
	_ = h.EnsureAgent(hive.Role{Name: "god", Kind: "claude", Orchestrator: true, Cwd: proj})
	_ = SaveSpec(h, &LaunchSpec{Name: "god", Kind: "claude", Cwd: proj, Pane: "w1:p2"})
	if !Ours(h, herdr.Agent{Name: "god", PaneID: "w1:p2"}) {
		t.Fatal("own pane not ours")
	}
	if Ours(h, herdr.Agent{Name: "god", PaneID: "w2:p1"}) {
		t.Fatal("another office's god taken as ours")
	}
	if Ours(h, herdr.Agent{Name: "stranger", PaneID: "w1:p3"}) {
		t.Fatal("a non-member taken as ours")
	}
}

// A requested cwd never widens the sandbox over the hive, home or /.
func TestCheckCwd(t *testing.T) {
	h, proj := testHive(t)
	home, _ := os.UserHomeDir()
	bad := []string{"/", home, h.Root, filepath.Dir(h.Root), filepath.Join(h.Root, ".launch"), h.AgentDir("pam")}
	for _, c := range bad {
		if CheckCwd(h, c, "jim") == nil {
			t.Fatalf("%s allowed", c)
		}
	}
	// Through a link, and not there yet: still inside the hive.
	link := filepath.Join(t.TempDir(), "lnk")
	if err := os.Symlink(h.Root, link); err != nil {
		t.Fatal(err)
	}
	if CheckCwd(h, filepath.Join(link, "new", "folder"), "jim") == nil {
		t.Fatal("a new folder in the hive allowed through a link")
	}
	research := filepath.Join(h.Root, "research", "xmas")
	for _, c := range []string{proj, h.AgentDir("jim"), research} {
		if err := CheckCwd(h, c, "jim"); err != nil {
			t.Fatalf("%s refused: %v", c, err)
		}
	}
	if err := agentCwdAllowed(h, []string{proj}, research, "jim"); err != nil {
		t.Fatalf("research/<topic> refused for a hire request: %v", err)
	}
	if err := agentCwdAllowed(h, []string{proj}, t.TempDir(), "jim"); err == nil {
		t.Fatal("a folder outside the office project allowed")
	}
	sub := filepath.Join(proj, "api")
	_ = os.MkdirAll(sub, 0o755)
	if err := agentCwdAllowed(h, []string{proj}, sub, "jim"); err != nil {
		t.Fatal(err)
	}
}

// A launch spec someone else can write is never run.
func TestLoadSpecRefusesWritableSpec(t *testing.T) {
	h, proj := testHive(t)
	_ = SaveSpec(h, &LaunchSpec{Name: "jim", Kind: "claude", Cwd: proj})
	if _, err := LoadSpec(h, "jim"); err != nil {
		t.Fatal(err)
	}
	_ = os.Chmod(SpecPath(h, "jim"), 0o666)
	if _, err := LoadSpec(h, "jim"); err == nil {
		t.Fatal("world-writable spec loaded")
	}
	_ = os.Remove(SpecPath(h, "jim"))
	evil := filepath.Join(t.TempDir(), "evil.json")
	_ = os.WriteFile(evil, []byte(`{"name":"jim","bin":"/bin/sh"}`), 0o600)
	_ = os.Symlink(evil, SpecPath(h, "jim"))
	if _, err := LoadSpec(h, "jim"); err == nil {
		t.Fatal("spec read through a link")
	}
}

// A wrapped CLI gets its login, sessions and history, never its whole
// config folder (config and hooks stay read-only) nor ~/.cache.
func TestToolStateIsNarrow(t *testing.T) {
	home := "/home/u"
	for _, kind := range []string{"codex", "gemini", "pi", "opencode", "agy", "kimi"} {
		ts := toolStateFor(kind, home)
		for _, d := range ts.Dirs {
			for _, bad := range []string{home, home + "/.codex", home + "/.gemini", home + "/.pi", home + "/.cache", home + "/.config"} {
				if d == bad {
					t.Fatalf("%s: whole %s writable", kind, d)
				}
			}
		}
	}
	ts := toolStateFor("codex", home)
	if !contains(ts.Controls, home+"/.codex/config.toml") || !contains(ts.Files, home+"/.codex/auth.json") {
		t.Fatalf("codex state %+v", ts)
	}
	if len(toolStateFor("kimi", home).Dirs) != 0 {
		t.Fatal("unknown engines get no home folder")
	}
}
