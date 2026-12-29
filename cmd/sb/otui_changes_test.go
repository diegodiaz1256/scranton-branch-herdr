package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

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
	m.d.Rev.Changes = []office.BranchStatus{office.BranchStatusOf(h, "jim", "")}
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

// m in the Changes view: god's request preselects the mode, the tests run
// on the merged result, main moves, the card is done and god is told.
func TestTUIChangesMergeRequest(t *testing.T) {
	h, proj, wt := changesHive(t)
	o := h.Office()
	o.Orchestrator = "god"
	_ = h.SetOffice(o)
	_ = os.WriteFile(filepath.Join(wt, "b.txt"), []byte("b\n"), 0o644)
	gitC(t, wt, "add", "-A")
	gitC(t, wt, "commit", "-q", "-m", "add b")
	_ = os.WriteFile(filepath.Join(h.Root, "tasks.json"), []byte(`[{"id":"t1","title":"b","status":"doing","assignee":"jim"}]`), 0o644)
	var mr func(map[string]any) (string, error)
	for _, tl := range reviewTools(nil, h, "god") {
		if tl.Name == "merge_request" {
			mr = tl.Handler
		}
	}
	if _, err := mr(map[string]any{"agent": "jim", "mode": "squash", "note": "done"}); err != nil {
		t.Fatal(err)
	}
	m := newTUIModel(nil, h, pluginCtx{}, true)
	m.w, m.ht = 140, 40
	m.d.Rows = []manageRow{{Name: "god", God: true}, {Name: "jim"}}
	m.Update(tkey("C"))
	m.ld.changes.Store(true)
	m.ld.loadChanges(&m.d)
	if len(m.d.Rev.Requests) != 1 {
		t.Fatal("no request loaded")
	}
	out := checkFits(t, m, "changes with a request")
	if !strings.Contains(out, "god asks: squash") || !strings.Contains(out, "Changes 1") && !strings.Contains(out, "C ± Changes") {
		t.Fatalf("request not shown:\n%s", out)
	}
	m.Update(tkey("m"))
	if m.modal == nil || m.modal.fields[0].value() != "squash" {
		t.Fatal("m: no merge form with god's mode")
	}
	m.modal.fields[2].in.SetValue("test -f b.txt")
	cmd := m.submitModal()
	if cmd == nil {
		t.Fatal("no merge started")
	}
	m.Update(cmd())
	if m.modal == nil || !strings.Contains(strings.Join(m.modal.text, "\n"), "main is now at") {
		t.Fatalf("report %+v %s", m.modal, m.status)
	}
	if gitC(t, proj, "log", "-1", "--format=%s", "main") != "add b" {
		t.Fatal("main did not get the squash")
	}
	if ts, _ := h.Tasks(); ts[0].Status != "done" {
		t.Fatal("the card is not done")
	}
	if len(office.MergeRequests(h)) != 0 || len(h.Pending("god")) == 0 {
		t.Fatal("request not closed or god not told")
	}
}

// sb merge from the human's shell; an agent may not.
func TestCmdMerge(t *testing.T) {
	defer func(b string) { office.HireBin = b }(office.HireBin) // openHive sets it
	h, proj, wt := changesHive(t)
	_ = os.WriteFile(filepath.Join(wt, "b.txt"), []byte("b\n"), 0o644)
	gitC(t, wt, "add", "-A")
	gitC(t, wt, "commit", "-q", "-m", "add b")
	t.Setenv("SB_HIVE", h.Root)
	t.Setenv("SB_AGENT", "jim")
	if err := cmdMerge([]string{"jim"}); err == nil {
		t.Fatal("an agent merged")
	}
	t.Setenv("SB_AGENT", "")
	if err := cmdMerge([]string{"jim", "--test", "false"}); err == nil || !strings.Contains(err.Error(), "tests failed") {
		t.Fatalf("failing tests: %v", err)
	}
	if err := cmdMerge([]string{"jim", "--rebase", "--test", "test -f b.txt", "--cleanup"}); err != nil {
		t.Fatal(err)
	}
	if gitC(t, proj, "log", "-1", "--format=%s", "main") != "add b" || office.Worktree(h, "jim") != "" {
		t.Fatal("not merged or not cleaned up")
	}
}

// Two agents conflicting: the rows warn, the detail names the files.
func TestTUIChangesOverlap(t *testing.T) {
	h, proj, wt := changesHive(t)
	pam, err := office.AddWorktree(h, "pam", proj)
	if err != nil {
		t.Fatal(err)
	}
	_ = h.EnsureAgent(hive.Role{Name: "pam", Kind: "claude", Cwd: pam})
	for dir, s := range map[string]string{wt: "JIM", pam: "PAM"} {
		_ = os.WriteFile(filepath.Join(dir, "a.txt"), []byte("one\n"+s+"\nthree\n"), 0o644)
		gitC(t, dir, "commit", "-q", "-am", s)
	}
	m := newTUIModel(nil, h, pluginCtx{}, true)
	m.w, m.ht = 140, 40
	m.Update(tkey("C"))
	ov, _ := office.CheckOverlaps(h)
	m.d.Rev.Changes = []office.BranchStatus{office.BranchStatusOf(h, "jim", ""), office.BranchStatusOf(h, "pam", "")}
	m.d.Rev.Overlaps = ov
	out := checkFits(t, m, "overlap")
	if !strings.Contains(out, "⚠ conflicts with pam") || !strings.Contains(out, "⚠ conflicts with pam in a.txt") {
		t.Fatalf("no warning:\n%s", out)
	}
}

// sb worktree config sets the office's setup; u in Changes reruns it and
// shows its log; the edit form keeps the agent's own.
func TestWorktreeSetupCmdAndRerun(t *testing.T) {
	defer func(b string) { office.HireBin = b }(office.HireBin)
	h, _, wt := changesHive(t)
	_ = h.EnsureAgent(hive.Role{Name: "jim", Kind: "claude", Cwd: wt, Sandbox: "none"})
	t.Setenv("SB_HIVE", h.Root)
	t.Setenv("SB_AGENT", "")
	if err := cmdWorktree([]string{"config", "--setup", "echo set up on $PORT", "--ports", "4"}); err != nil {
		t.Fatal(err)
	}
	if s := h.Office().Worktree; s == nil || s.Setup != "echo set up on $PORT" || s.Ports != 4 {
		t.Fatalf("settings %+v", s)
	}
	m := newTUIModel(nil, h, pluginCtx{}, true)
	m.w, m.ht = 140, 40
	m.Update(tkey("C"))
	m.d.Rev.Changes = []office.BranchStatus{office.BranchStatusOf(h, "jim", "")}
	m.Update(tkey("u"))
	if m.modal == nil {
		t.Fatal("u: no confirm")
	}
	cmd := m.submitModal()
	m.Update(cmd())
	if m.modal == nil || !strings.Contains(strings.Join(m.modal.text, "\n"), "set up on 20000") {
		t.Fatalf("report %+v", m.modal)
	}
	m.modal = nil
	m.openEdit("jim")
	if m.modal == nil || m.modal.named(fWTSetup) == nil {
		t.Fatal("the edit form has no worktree setup")
	}
	m.modal.named(fWTSetup).in.SetValue("make deps")
	runCmd(m, m.submitModal())
	if office.AgentWorktreeSettings(h, "jim").Setup != "make deps" {
		t.Fatal("the agent's own setup was not saved")
	}
}

// K lists the turns; picking one, then confirming, rolls the files back.
func TestTUIChangesRollback(t *testing.T) {
	h, _, wt := changesHive(t)
	_ = os.WriteFile(filepath.Join(wt, "a.txt"), []byte("turn one\n"), 0o644)
	if n, err := office.CheckpointTurn(h, "jim"); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	_ = os.WriteFile(filepath.Join(wt, "a.txt"), []byte("turn two\n"), 0o644)
	if n, _ := office.CheckpointTurn(h, "jim"); n != 2 {
		t.Fatal("no turn 2")
	}
	m := newTUIModel(nil, h, pluginCtx{}, true)
	m.w, m.ht = 140, 40
	m.d.Rows = []manageRow{{Name: "god", God: true}, {Name: "jim", State: "idle"}}
	m.Update(tkey("C"))
	m.ld.changes.Store(true)
	m.ld.loadChanges(&m.d)
	if out := checkFits(t, m, "turns"); !strings.Contains(out, "2 checkpoint(s), the last turn 2") {
		t.Fatalf("no checkpoints line:\n%s", out)
	}
	m.Update(tkey("K"))
	if m.modal == nil || len(m.modal.items) != 2 {
		t.Fatal("K: no list of turns")
	}
	m.Update(tkey("down"))
	m.Update(tkey("enter"))
	if m.modal == nil || m.modal.kind != mConfirm {
		t.Fatal("no confirm")
	}
	runCmd(m, m.submitModal())
	if b, _ := os.ReadFile(filepath.Join(wt, "a.txt")); string(b) != "turn one\n" {
		t.Fatalf("a.txt %q (%s)", b, m.status)
	}
	if len(office.Checkpoints(h, "jim")) != 3 {
		t.Fatal("the state before was not kept")
	}
}

// Changes lists every repository of the office: the project's checkout with
// the agent in it, its merge request, the worktrees, a branch pushed; and
// the agents that are in none.
func TestTUIChangesRepos(t *testing.T) {
	h, proj, _ := changesHive(t)
	gitC(t, proj, "remote", "add", "origin", "https://gitlab.example.org/team/app.git")
	gitC(t, proj, "checkout", "-q", "-b", "feature/login")
	_ = os.WriteFile(filepath.Join(proj, "a.txt"), []byte("one\nLOGIN\nthree\n"), 0o644)
	gitC(t, proj, "commit", "-q", "-am", "login")
	_ = h.UpdateOffice(func(o *hive.Office) { o.Project = proj })
	_ = h.EnsureAgent(hive.Role{Name: "ann", Kind: "claude", Cwd: proj})
	_ = h.EnsureAgent(hive.Role{Name: "bob", Kind: "claude", Cwd: t.TempDir()})
	h.Log(map[string]any{"kind": "git-push", "agent": "jim", "host": "gitlab.example.org", "repo": "team/app", "refs": []string{"refs/heads/fix/api"}, "allowed": true})
	key := "gitlab.example.org/team/app"
	mr := &office.MR{Forge: office.ForgeGitLab, Number: 12, URL: "https://gitlab.example.org/team/app/-/merge_requests/12", Title: "Login", Branch: "feature/login", Base: "main", State: "open",
		Checks: "failing", Detail: "pipeline failed", Approvals: 1, Needed: 2, Threads: 3, Blocked: []string{"missing approvals", "!9 API"}}
	lastMRs.Store(&mrSnap{root: h.Root, sets: map[string]office.MRSet{key: {By: map[string]*office.MR{"feature/login": mr}}}})
	defer lastMRs.Store(nil)
	mrAt.Store(time.Now().Unix()) // no forge is asked here
	defer mrAt.Store(0)
	m := newTUIModel(nil, h, pluginCtx{}, true)
	m.Update(tkey("C"))
	m.w, m.ht = 160, 40
	if out := checkFits(t, m, "not read yet"); !strings.Contains(out, "reading the repositories") {
		t.Fatalf("before the first read:\n%s", out)
	}
	m.ld.changes.Store(true)
	m.ld.loadChanges(&m.d)
	for i, s := range m.d.Rev.Changes {
		if s.Branch == "feature/login" {
			m.sel[navChanges] = i
		}
	}
	for _, sz := range [][2]int{{160, 40}, {100, 30}, {80, 24}, {60, 20}} {
		m.w, m.ht = sz[0], sz[1]
		checkFits(t, m, "repositories")
	}
	m.w, m.ht = 160, 40
	out := checkFits(t, m, "repositories")
	for _, want := range []string{"team/app", "ann", "feature/login", "↑1 ↓0", "!12 ✗ CI 1/2 approved 3 thread(s) blocked", "MR      !12 Login → main · open", "✗ pipeline failed · 1 of 2 approvals · 3 open thread(s)",
		"blocked by: missing approvals; !9 API", "jim +1", "sb/jim/work", "fix/api", "pushed, not fetched here", "Not listed", "bob: ", "is not in a git repository"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q", want)
		}
	}
	if t.Failed() {
		t.Fatalf("\n%s", out)
	}
	// Its diff opens and a comment goes to the agent there; sb's own merge
	// is for worktrees.
	m.Update(tkey("m"))
	if m.modal != nil || !strings.Contains(m.status, "own sb worktree") {
		t.Fatalf("m on a checkout: %q", m.status)
	}
	m.Update(tkey("enter"))
	_, cmd := m.Update(tkey("enter"))
	if cmd == nil {
		t.Fatal("no diff")
	}
	m.Update(cmd())
	if out := checkFits(t, m, "diff"); !strings.Contains(out, "LOGIN") || !strings.Contains(out, "ann · a.txt") {
		t.Fatalf("diff:\n%s", out)
	}
	for i, r := range m.ch.rows {
		if r.r != nil && r.r.Text == "LOGIN" {
			m.ch.cursor = i
		}
	}
	m.Update(tkey("c"))
	m.modal.fields[0].area.SetValue("quieter")
	runCmd(m, m.submitModal())
	m.Update(tkey("R"))
	runCmd(m, m.submitModal())
	if got := h.Pending("ann"); len(got) != 1 || !strings.Contains(got[0].Subject+got[0].Body, "feature/login") || !strings.Contains(got[0].Body, "quieter") {
		t.Fatalf("mail %+v", got)
	}
}

// Without a repository the view says why each agent is not listed.
func TestTUIChangesEmptySaysWhy(t *testing.T) {
	t.Setenv("SB_HOME", t.TempDir())
	h, err := hive.Open(filepath.Join(t.TempDir(), "hive"))
	if err != nil {
		t.Fatal(err)
	}
	_ = h.EnsureAgent(hive.Role{Name: "bob", Kind: "claude", Cwd: t.TempDir()})
	_ = h.EnsureAgent(hive.Role{Name: "kim", Kind: "claude"})
	m := newTUIModel(nil, h, pluginCtx{}, true)
	m.w, m.ht = 260, 30 // room for a long temp folder (macOS)
	m.Update(tkey("C"))
	m.ld.changes.Store(true)
	m.ld.loadChanges(&m.d)
	out := checkFits(t, m, "empty")
	for _, want := range []string{"No git repository in this office", "bob: ", "is not in a git repository", "kim: it has no working folder"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
}
