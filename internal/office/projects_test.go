package office

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"scranton-branch-herdr/internal/hive"
)

// The orchestrator hires in any project folder of the office, and in a
// worker's folder; nowhere else.
func TestHireInOfficeProjects(t *testing.T) {
	t.Setenv("SB_HOME", t.TempDir())
	h, front := testHive(t)
	parent := t.TempDir()
	back, other, shared := filepath.Join(parent, "backend"), filepath.Join(parent, "other"), filepath.Join(parent, "shared")
	for _, d := range []string{back, other, shared} {
		_ = os.MkdirAll(d, 0o755)
	}
	if err := h.UpdateOffice(func(o *hive.Office) { o.Project, o.Orchestrator = front, "god" }); err != nil {
		t.Fatal(err)
	}
	if err := agentCwdAllowed(h, h.Office().ProjectDirs(), back, "x"); err == nil || !strings.Contains(err.Error(), "sb office project add") {
		t.Fatalf("backend before it is a project: %v", err)
	}
	if err := AddProject(h, back); err != nil {
		t.Fatal(err)
	}
	if d := h.Office().ProjectDirs(); len(d) != 2 || d[0] != front || d[1] != back {
		t.Fatalf("dirs %v", d)
	}
	if err := agentCwdAllowed(h, h.Office().ProjectDirs(), filepath.Join(back, "."), "x"); err != nil {
		t.Fatal(err)
	}
	err := agentCwdAllowed(h, h.Office().ProjectDirs(), other, "x")
	if err == nil || !strings.Contains(err.Error(), "the office projects "+front+", "+back) {
		t.Fatalf("other: %v", err)
	}
	// A worker the human hired in shared/: the orchestrator may hire there too.
	if err := h.EnsureAgent(hive.Role{Name: "ann", Kind: "claude", Cwd: shared}); err != nil {
		t.Fatal(err)
	}
	if err := agentCwdAllowed(h, h.Office().ProjectDirs(), shared, "x"); err != nil {
		t.Fatalf("a worker's folder: %v", err)
	}
	if err := RemoveProject(h, front); err == nil {
		t.Fatal("removed the main project")
	}
	if err := RemoveProject(h, back); err != nil || len(h.Office().ProjectDirs()) != 1 {
		t.Fatalf("remove: %v %v", err, h.Office().ProjectDirs())
	}
	// God's prompt names them.
	_ = AddProject(h, back)
	if p := h.SystemPrompt(hive.Role{Name: "god", Orchestrator: true}, ""); !strings.Contains(p, "PROJECT FOLDERS: "+front+", "+back) {
		t.Fatal(p)
	}
}

// God's Git power: its own remotes in the mode given, the other projects'
// remotes to read.
func TestGitSetRemotesAllProjects(t *testing.T) {
	h := gitAgent(t, "git@github.com:org/front.git")
	back := t.TempDir()
	if out, err := exec.Command("git", "-C", back, "init", "-q").CombinedOutput(); err != nil {
		t.Skip(string(out))
	}
	_ = exec.Command("git", "-C", back, "remote", "add", "origin", "git@github.com:org/back.git").Run()
	if err := h.UpdateOffice(func(o *hive.Office) { o.Project = GitCwd(h, "jim") }); err != nil {
		t.Fatal(err)
	}
	if err := AddProject(h, back); err != nil {
		t.Fatal(err)
	}
	if _, err := GitSetRemotes(h, "jim", GitWrite); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, r := range GitRules(h, "jim") {
		got[r.Repo] = r.Mode
	}
	if got["org/front"] != GitWrite || got["org/back"] != GitRead || len(got) != 2 {
		t.Fatalf("rules %v", got)
	}
}
