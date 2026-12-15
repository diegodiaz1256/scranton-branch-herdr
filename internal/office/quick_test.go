package office

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"scranton-branch-herdr/internal/hive"
)

// MarkFresh drops the recorded session: the next start is a new one.
func TestMarkFresh(t *testing.T) {
	h, proj := testHive(t)
	if err := h.EnsureAgent(hive.Role{Name: "jim", Kind: "claude", Cwd: proj}); err != nil {
		t.Fatal(err)
	}
	if err := SaveSpec(h, &LaunchSpec{Name: "jim", Kind: "claude", Cwd: proj, SessionID: "0b7f6b8e-1c1a-4d55-9a4e-3f1e2d3c4b5a", Continue: true, Opts: HireOpts{Name: "jim", Kind: "claude"}}); err != nil {
		t.Fatal(err)
	}
	if err := MarkFresh(h, "jim"); err != nil {
		t.Fatal(err)
	}
	s, err := LoadSpec(h, "jim")
	if err != nil || !s.Fresh || s.SessionID != "" || s.Continue {
		t.Fatalf("spec %+v %v", s, err)
	}
	if MarkFresh(h, "nobody") == nil {
		t.Fatal("a stranger was marked")
	}
}

func TestWorktreeStatus(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	h, proj := testHive(t)
	t.Setenv("SB_HOME", t.TempDir())
	gitT(t, proj, "init", "-q", "-b", "main")
	gitT(t, proj, "commit", "-q", "--allow-empty", "-m", "base")
	if _, err := WorktreeStatus(h, "jim"); err == nil {
		t.Fatal("no worktree yet")
	}
	wt, err := AddWorktree(h, "jim", proj)
	if err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(wt, "a.txt"), []byte("a"), 0o644)
	gitT(t, wt, "add", "a.txt")
	gitT(t, wt, "commit", "-q", "-m", "jim's work")
	_ = os.WriteFile(filepath.Join(wt, "b.txt"), []byte("b"), 0o644)
	lines, err := WorktreeStatus(h, "jim")
	if err != nil {
		t.Fatal(err)
	}
	all := strings.Join(lines, "\n")
	for _, want := range []string{"sb/jim/work", "1 ahead of main, 0 behind", "Uncommitted: 1 file(s)", "jim's work", "merge sb/jim/work"} {
		if !strings.Contains(all, want) {
			t.Fatalf("missing %q in\n%s", want, all)
		}
	}
}

func TestShellWord(t *testing.T) {
	for in, want := range map[string]string{"/a/b": "/a/b", "a b": "'a b'", "it's": `'it'\''s'`, "$(x)": "'$(x)'", "": "''"} {
		if got := shellWord(in); got != want {
			t.Fatalf("shellWord(%q) = %q, want %q", in, got, want)
		}
	}
}
