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

func gitC(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %s", args, out)
	}
	return strings.TrimSpace(string(out))
}

// changesHive: an office whose agent jim works in a worktree of proj.
func changesHive(t *testing.T) (*hive.Hive, string, string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	t.Setenv("SB_HOME", t.TempDir())
	for k, v := range map[string]string{"GIT_AUTHOR_NAME": "t", "GIT_AUTHOR_EMAIL": "t@t", "GIT_COMMITTER_NAME": "t", "GIT_COMMITTER_EMAIL": "t@t"} {
		t.Setenv(k, v)
	}
	h, err := hive.Open(filepath.Join(t.TempDir(), "hive"))
	if err != nil {
		t.Fatal(err)
	}
	proj := filepath.Join(t.TempDir(), "proj")
	_ = os.MkdirAll(proj, 0o755)
	gitC(t, proj, "init", "-q", "-b", "main")
	_ = os.WriteFile(filepath.Join(proj, "a.txt"), []byte("one\ntwo\nthree\n"), 0o644)
	gitC(t, proj, "add", "-A")
	gitC(t, proj, "commit", "-q", "-m", "base")
	wt, err := office.AddWorktree(h, "jim", proj)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range []string{"god", "jim"} {
		_ = h.EnsureAgent(hive.Role{Name: a, Kind: "claude", Orchestrator: a == "god", Cwd: wt})
	}
	return h, proj, wt
}

// The Changes view: agent, files, a diff; a comment on a line goes to the
// agent as one message with the file, the line and the quoted text.
func TestTUIChangesReview(t *testing.T) {
	h, _, wt := changesHive(t)
	_ = os.WriteFile(filepath.Join(wt, "a.txt"), []byte("one\nTWO\nthree\n"), 0o644)
	gitC(t, wt, "commit", "-q", "-am", "shout")
	m := newTUIModel(nil, h, pluginCtx{}, true)
	m.w, m.ht = 160, 40
	m.d.Rows = []manageRow{{Name: "god", God: true}, {Name: "jim"}}
	m.d.Branches = map[string]string{"jim": "sb/jim/work"}
	m.Update(tkey("C"))
	if m.nav != navChanges {
		t.Fatal("C: not the Changes view")
	}
	m.d.Changes = []office.BranchStatus{office.BranchStatusOf(h, "jim", "")}
	out := checkFits(t, m, "changes")
	if !strings.Contains(out, "jim") || !strings.Contains(out, "↑1 ↓0") || !strings.Contains(out, "+1 -1") {
		t.Fatalf("list:\n%s", out)
	}
	m.Update(tkey("enter"))
	if out := checkFits(t, m, "files"); m.ch.level != chFiles || !strings.Contains(out, "a.txt") {
		t.Fatalf("files:\n%s", out)
	}
	_, cmd := m.Update(tkey("enter"))
	if m.ch.level != chDiff || cmd == nil {
		t.Fatal("enter: no diff")
	}
	m.Update(cmd())
	out = checkFits(t, m, "diff side by side")
	if !strings.Contains(out, "TWO") || !strings.Contains(out, "│") {
		t.Fatalf("diff:\n%s", out)
	}
	for i, r := range m.ch.rows {
		if r.r != nil && r.r.Text == "TWO" {
			m.ch.cursor = i
		}
	}
	m.Update(tkey("c"))
	if m.modal == nil {
		t.Fatal("c: no comment form")
	}
	m.modal.fields[0].area.SetValue("lower case please")
	runCmd(m, m.submitModal())
	if len(m.ch.comments["jim"]) != 1 || m.ch.comments["jim"][0].Line != 2 {
		t.Fatalf("comments %+v", m.ch.comments)
	}
	m.Update(tkey("s"))
	if out := checkFits(t, m, "diff unified"); m.splitOn() || !strings.Contains(out, "✎") {
		t.Fatalf("unified:\n%s", out)
	}
	m.Update(tkey("R"))
	if m.modal == nil {
		t.Fatal("R: no confirm")
	}
	runCmd(m, m.submitModal())
	got := h.Pending("jim")
	if len(got) != 1 || !strings.Contains(got[0].Body, "a.txt:2") || !strings.Contains(got[0].Body, "> TWO") || !strings.Contains(got[0].Body, "lower case please") {
		t.Fatalf("mail %+v", got)
	}
	if len(m.ch.comments["jim"]) != 0 {
		t.Fatal("sent comments still waiting")
	}
	m.Update(tkey("esc"))
	m.Update(tkey("esc"))
	if m.ch.level != chAgents || m.nav != navChanges {
		t.Fatal("esc: not back at the list")
	}
}

// branch_diff: the orchestrator reads a worker's branch, capped; an agent
// without a worktree is refused.
func TestMCPBranchDiff(t *testing.T) {
	h, _, wt := changesHive(t)
	_ = os.WriteFile(filepath.Join(wt, "a.txt"), []byte("one\nTWO\nthree\n"), 0o644)
	gitC(t, wt, "commit", "-q", "-am", "shout")
	var tool func(map[string]any) (string, error)
	for _, tl := range reviewTools(nil, h, "god") {
		if tl.Name == "branch_diff" {
			tool = tl.Handler
		}
	}
	if tool == nil {
		t.Fatal("no branch_diff")
	}
	out, err := tool(map[string]any{"agent": "jim"})
	if err != nil || !strings.Contains(out, "1 commit(s) ahead of main") || !strings.Contains(out, "+TWO") {
		t.Fatalf("%q %v", out, err)
	}
	if out, _ := tool(map[string]any{"agent": "jim", "stat_only": true}); strings.Contains(out, "+TWO") {
		t.Fatalf("stat_only %q", out)
	}
	if _, err := tool(map[string]any{"agent": "god"}); err == nil {
		t.Fatal("god has no worktree")
	}
}
