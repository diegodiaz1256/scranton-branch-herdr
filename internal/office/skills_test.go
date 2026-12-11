package office

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"scranton-branch-herdr/internal/skills"
)

// Per-engine placement: claude loads the plugin folder, codex gets a copy
// in its CODEX_HOME, others get an index in their prompt. No CLI runs:
// PATH is empty and HOME is a temp folder.
func TestSkillsPlacementPerEngine(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CODEX_HOME", "")
	h, proj := testHive(t)

	pr, err := Prepare(h, HireOpts{Name: "jim", Kind: "claude", Cwd: proj, Unsafe: true, SbBin: "/opt/sb"})
	if err != nil {
		t.Fatal(err)
	}
	root := skills.AgentRoot(h, "jim")
	i := slices.Index(pr.Args, "--plugin-dir")
	if i < 0 || pr.Args[i+1] != root {
		t.Fatalf("claude args lack --plugin-dir %s: %v", root, pr.Args)
	}
	if _, err := os.Stat(filepath.Join(root, "skills", "temporal", "SKILL.md")); err != nil {
		t.Fatal("bundled skill not synced for claude")
	}
	if pr.Env["SB_SKILLS_DIR"] != filepath.Join(root, "skills") || pr.Env["AGENT_DIR"] != h.AgentDir("jim") {
		t.Fatalf("env %v", pr.Env)
	}
	if !strings.Contains(pr.Prompt, "office skills are loaded") {
		t.Fatal("claude prompt lacks the skills line")
	}
	// The skills folder is never inside the agent's writable folder.
	if strings.HasPrefix(root, h.AgentDir("jim")) || strings.HasPrefix(root, proj) {
		t.Fatal("skills inside a writable folder")
	}

	pr, err = Prepare(h, HireOpts{Name: "cody", Kind: "codex", Cwd: proj, Unsafe: true, SbBin: "/opt/sb"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(h.AgentDir("cody"), ".codex", "skills", "temporal", "SKILL.md")); err != nil {
		t.Fatal("codex skills not in its CODEX_HOME")
	}
	if slices.Contains(pr.Args, "--plugin-dir") {
		t.Fatal("codex got a claude flag")
	}

	pr, err = Prepare(h, HireOpts{Name: "gem", Kind: "gemini", Cwd: proj, Unsafe: true, SbBin: "/opt/sb"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(pr.Prompt, "read its SKILL.md in "+skills.AgentSkillsDir(h, "gem")) || !strings.Contains(pr.Prompt, "temporal (") {
		t.Fatalf("gemini prompt lacks the skills index: %s", pr.Prompt)
	}
}
