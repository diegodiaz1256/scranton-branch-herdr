package office

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"scranton-branch-herdr/internal/hive"
)

// A rename moves the whole office: its hive, secrets and worktrees, and
// every stored path sb keeps (launch specs, roles, CLI configs, secrets,
// git's worktree records, offices.json, Claude's transcripts of agents
// working inside the hive). The office opens under its new name and
// nothing sb reads names the old folder; history (log, mail) stays as it
// was written.
func TestRenameOffice(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	base := t.TempDir()
	t.Setenv("SB_HOME", filepath.Join(base, "state"))
	t.Setenv("HOME", filepath.Join(base, "home"))
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(base, "claude"))
	const s = "sess"
	proj := filepath.Join(base, "proj")
	_ = os.MkdirAll(proj, 0o755)
	gitT(t, proj, "init", "-q")
	gitT(t, proj, "commit", "-q", "--allow-empty", "-m", "x")

	h, err := hive.CreateOffice(s, "acme", proj)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := hive.CreateOffice(s, "beta", proj); err != nil {
		t.Fatal(err)
	}
	oldDir := filepath.Dir(h.Root)
	god := h.AgentDir("god")
	if err := h.EnsureAgent(hive.Role{Name: "god", Kind: "claude", Cwd: god, Orchestrator: true}); err != nil {
		t.Fatal(err)
	}
	wt, err := AddWorktree(h, "jim", proj)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.EnsureAgent(hive.Role{Name: "jim", Kind: "codex", Cwd: wt}); err != nil {
		t.Fatal(err)
	}
	sid := "0f2c3d4e-1111-4222-8333-444455556666"
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(SaveSpec(h, &LaunchSpec{Name: "god", Kind: "claude", Bin: "claude", SessionID: sid, Cwd: god,
		Args: []string{"--settings", filepath.Join(god, "settings.json"), "--mcp-config=" + filepath.Join(god, "mcp.json")},
		Env:  map[string]string{"SB_HIVE": h.Root, "SB_PROXY": HerdrProxySocket(h, "god")}, Opts: HireOpts{Name: "god", Kind: "claude", Orchestrator: true}}))
	must(SaveSpec(h, &LaunchSpec{Name: "jim", Kind: "codex", Bin: "codex", Cwd: wt, SessionID: "abc",
		Env: map[string]string{"CODEX_HOME": filepath.Join(h.AgentDir("jim"), ".codex"), "SB_GATEWAY": GatewaySocket(h)}, Opts: HireOpts{Name: "jim", Kind: "codex", Cwd: wt}}))
	must(os.WriteFile(filepath.Join(god, "settings.json"), []byte(`{"sandbox":{"roots":["`+h.Root+`","`+SecretsDir(h)+`"]}}`), 0o644))
	must(os.MkdirAll(filepath.Join(h.AgentDir("jim"), ".codex"), 0o755))
	must(os.WriteFile(filepath.Join(h.AgentDir("jim"), ".codex", "config.toml"), []byte("[mcp_servers.sb]\nenv = { SB_HIVE = \""+h.Root+"\" }\n"), 0o600))
	must(os.MkdirAll(filepath.Join(h.Root, "control"), 0o755))
	must(os.WriteFile(filepath.Join(h.Root, "control", "schedules.json"), []byte(`[{"cwd":"`+wt+`"}]`), 0o644))
	// A neighbour whose name starts the same is left alone.
	must(os.WriteFile(filepath.Join(h.Root, "control", "other.json"), []byte(`{"p":"`+oldDir+`x/hive"}`), 0o644))
	must(os.MkdirAll(SecretsDir(h), 0o700))
	must(os.WriteFile(ConnectorsPath(h), []byte(`{"tool":{"command":"`+filepath.Join(h.Root, "bin", "tool")+`"}}`), 0o600))
	must(os.WriteFile(filepath.Join(SecretsDir(h), "gateway.lock"), nil, 0o600))
	mail := filepath.Join(god, "inbox", "m1.json")
	must(os.MkdirAll(filepath.Dir(mail), 0o755))
	must(os.WriteFile(mail, []byte(`{"body":"see `+h.Root+`"}`), 0o644))
	tr := filepath.Join(ClaudeProjects(), claudeProjectDir(god), sid+".jsonl")
	must(os.MkdirAll(filepath.Dir(tr), 0o700))
	must(os.WriteFile(tr, []byte(`{"sessionId":"`+sid+`"}`+"\n"), 0o600))
	must(hive.BindWorkspace(s, "w1", "acme"))
	must(hive.BindWorkspace(s, "w2", "beta"))
	must(hive.SetActive(s, "beta", "srv"))
	must(hive.SetActive(s, "acme", "srv"))
	oldSecrets, oldWT := SecretsDir(h), WorktreeRoot(h)

	// Refused: the default office, a taken name, a bad name, "default".
	for _, c := range [][2]string{{"default", "x"}, {"acme", "beta"}, {"acme", "Bad"}, {"acme", "default"}, {"acme", "acme"}, {"nope", "x"}} {
		if _, err := RenameOfficeFiles(s, c[0], c[1]); err == nil {
			t.Fatalf("rename %s -> %s was accepted", c[0], c[1])
		}
	}
	if _, err := RenameOfficeFiles(s, "default", "x"); !errors.Is(err, ErrRenameDefault) {
		t.Fatalf("default: %v", err)
	}
	if !hive.OfficeExists(s, "acme") {
		t.Fatal("a refused rename moved the office")
	}

	res, err := RenameOfficeFiles(s, "acme", "widgets")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Warnings) > 0 {
		t.Fatalf("warnings: %v", res.Warnings)
	}
	nh := &hive.Hive{Root: hive.OfficeRoot(s, "widgets")}
	newDir := filepath.Dir(nh.Root)
	if hive.OfficeExists(s, "acme") || !hive.OfficeExists(s, "widgets") || res.Root != nh.Root {
		t.Fatal("the folder did not move")
	}
	var names []string
	for _, o := range hive.ListOffices(s) {
		names = append(names, o.Name)
	}
	if slices.Contains(names, "acme") || !slices.Contains(names, "widgets") {
		t.Fatalf("offices %v", names)
	}
	if o := nh.Office(); nh.Name() != "widgets" || o.Name != "widgets" || o.Project != proj {
		t.Fatalf("office.json %+v", o)
	}
	for _, p := range []string{oldSecrets, oldWT} {
		if _, err := os.Lstat(p); err == nil {
			t.Fatalf("%s is still there", p)
		}
	}
	if _, err := os.Stat(filepath.Join(SecretsDir(nh), "gateway.lock")); err == nil {
		t.Fatal("the old gateway's lock file was kept")
	}

	// No stored path names the old office, except history.
	for _, root := range []string{nh.Root, SecretsDir(nh)} {
		_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || strings.HasSuffix(p, filepath.Join("inbox", "m1.json")) || strings.HasSuffix(p, ".jsonl") || strings.HasSuffix(p, ".lock") {
				return nil
			}
			b, _ := os.ReadFile(p)
			if i := strings.Index(string(b), oldDir); i >= 0 && !strings.HasPrefix(string(b)[i:], oldDir+"x") {
				t.Errorf("%s still names %s:\n%s", p, oldDir, b)
			}
			for _, old := range []string{oldSecrets, oldWT} {
				if strings.Contains(string(b), old) {
					t.Errorf("%s still names %s", p, old)
				}
			}
			return nil
		})
	}
	if b, _ := os.ReadFile(filepath.Join(nh.Root, "control", "other.json")); !strings.Contains(string(b), oldDir+"x/hive") {
		t.Fatalf("a longer path was rewritten: %s", b)
	}
	if b, _ := os.ReadFile(filepath.Join(newDir, "hive", "agents", "god", "inbox", "m1.json")); !strings.Contains(string(b), h.Root) {
		t.Fatal("mail was rewritten")
	}
	gs, err := LoadSpec(nh, "god")
	if err != nil || gs.Cwd != nh.AgentDir("god") || gs.SessionID != sid || gs.Env["SB_HIVE"] != nh.Root || gs.Env["SB_PROXY"] != HerdrProxySocket(nh, "god") ||
		gs.Args[1] != filepath.Join(nh.AgentDir("god"), "settings.json") || gs.Args[2] != "--mcp-config="+filepath.Join(nh.AgentDir("god"), "mcp.json") {
		t.Fatalf("god's spec %+v %v", gs, err)
	}
	nwt := filepath.Join(WorktreeRoot(nh), "jim")
	js, err := LoadSpec(nh, "jim")
	if err != nil || js.Cwd != nwt || js.Opts.Cwd != nwt || js.Env["SB_GATEWAY"] != GatewaySocket(nh) {
		t.Fatalf("jim's spec %+v %v", js, err)
	}
	if r, err := nh.Role("jim"); err != nil || r.Cwd != nwt {
		t.Fatalf("jim's role %+v %v", r, err)
	}
	if b, err := os.ReadFile(ConnectorsPath(nh)); err != nil || !strings.Contains(string(b), nh.Root) {
		t.Fatalf("connectors %s %v", b, err)
	}

	// The worktree works where it is now, and git knows it there.
	if Worktree(nh, "jim") != nwt || slices.Contains(res.Worktrees, "jim") == false {
		t.Fatalf("worktree %q %v", Worktree(nh, "jim"), res.Worktrees)
	}
	if br, ok := registeredBranch(proj, nwt); !ok || br != "sb/jim/work" {
		t.Fatalf("git does not know the moved worktree: %q %v\n%s", br, ok, gitT(t, proj, "worktree", "list", "--porcelain"))
	}
	if list := gitT(t, proj, "worktree", "list", "--porcelain"); strings.Contains(list, oldWT) {
		t.Fatalf("git still lists the old path:\n%s", list)
	}
	if got := gitT(t, nwt, "branch", "--show-current"); got != "sb/jim/work" {
		t.Fatalf("branch in the moved worktree: %q", got)
	}

	// god's conversation is where Claude looks for it from its new folder.
	if _, err := os.Stat(filepath.Join(ClaudeProjects(), claudeProjectDir(nh.AgentDir("god")), sid+".jsonl")); err != nil || res.Transcripts != 1 {
		t.Fatalf("transcript not copied (%d): %v", res.Transcripts, err)
	}
	if _, err := os.Stat(tr); err != nil {
		t.Fatal("the old transcript was removed")
	}

	// offices.json follows.
	if hive.OfficeForWorkspace(s, "w1") != "widgets" || hive.OfficeForWorkspace(s, "w2") != "beta" ||
		hive.ActiveOffice(s, "srv") != "widgets" || !slices.Equal(hive.OpenOffices(s, "srv"), []string{"beta", "widgets"}) {
		t.Fatalf("offices.json: active %q open %v", hive.ActiveOffice(s, "srv"), hive.OpenOffices(s, "srv"))
	}
	if !slices.Equal(res.Bound, []string{"w1"}) {
		t.Fatalf("bound %v", res.Bound)
	}
	if b, _ := os.ReadFile(filepath.Join(nh.Root, "log.jsonl")); !strings.Contains(string(b), `"kind":"office-rename"`) || !strings.Contains(string(b), `"from":"acme"`) {
		t.Fatalf("not logged: %s", b)
	}

	// It opens under its new name, and the old one is free again.
	if oh, err := hive.Open(hive.OfficeRoot(s, "widgets")); err != nil || len(oh.Members()) != 2 {
		t.Fatalf("open: %v", err)
	}
	if err := hive.CheckNewOfficeName(s, "acme"); err != nil {
		t.Fatalf("the old name is not free: %v", err)
	}
}

// A rename that cannot move every folder puts back the ones it moved.
func TestRenameOfficeRollsBack(t *testing.T) {
	base := t.TempDir()
	t.Setenv("SB_HOME", filepath.Join(base, "state"))
	const s = "sess"
	h, err := hive.CreateOffice(s, "acme", "")
	if err != nil {
		t.Fatal(err)
	}
	nh := &hive.Hive{Root: hive.OfficeRoot(s, "widgets")}
	_ = os.MkdirAll(SecretsDir(h), 0o700)
	_ = os.MkdirAll(WorktreeRoot(h), 0o755)
	_ = os.MkdirAll(WorktreeRoot(nh), 0o755) // in the way
	if _, err := RenameOfficeFiles(s, "acme", "widgets"); err == nil {
		t.Fatal("renamed over an existing folder")
	}
	if _, err := os.Stat(SecretsDir(h)); err != nil || !hive.OfficeExists(s, "acme") || hive.OfficeExists(s, "widgets") {
		t.Fatal("not rolled back")
	}
}

func TestReplacePaths(t *testing.T) {
	pairs := [][2]string{{"/s/offices/a", "/s/offices/b"}}
	for in, want := range map[string]string{
		"/s/offices/a/hive":          "/s/offices/b/hive",
		`"/s/offices/a"`:             `"/s/offices/b"`,
		"--x=/s/offices/a/hive/y":    "--x=/s/offices/b/hive/y",
		"/s/offices/ab/hive":         "/s/offices/ab/hive",
		"/t/s/offices/a/hive":        "/t/s/offices/a/hive",
		"/s/offices/a:/s/offices/a/": "/s/offices/b:/s/offices/b/",
	} {
		if got := replacePaths(in, pairs); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}
