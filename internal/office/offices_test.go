package office

import (
	"os"
	"path/filepath"
	"testing"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
)

// No agent starts in $HOME (Claude asks to trust it on every start): god
// works in its own hive folder, a worker in its folder or the project.
func TestAgentCwdNeverHome(t *testing.T) {
	h, proj := testHive(t)
	home, _ := os.UserHomeDir()
	if got := AgentCwd(h, HireOpts{Name: "god", Orchestrator: true, Cwd: proj}); got != h.AgentDir("god") {
		t.Fatalf("god cwd %s", got)
	}
	if got := AgentCwd(h, HireOpts{Name: "jim", Cwd: proj}); got != proj {
		t.Fatalf("worker cwd %s", got)
	}
	if got := AgentCwd(h, HireOpts{Name: "jim", Cwd: home}); got != h.AgentDir("jim") {
		t.Fatalf("worker in $HOME without a project: %s", got)
	}
	_ = h.UpdateOffice(func(o *hive.Office) { o.Project = proj })
	if got := AgentCwd(h, HireOpts{Name: "jim", Cwd: home}); got != proj {
		t.Fatalf("worker in $HOME with a project: %s", got)
	}
	if got := AgentCwd(h, HireOpts{Name: "jim"}); got != proj {
		t.Fatalf("worker with no folder: %s", got)
	}
}

// Trust is accepted only for folders sb owns, atomically, keeping every
// other key of Claude's config.
func TestTrustClaudeFolder(t *testing.T) {
	h, proj := testHive(t)
	dir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	p := filepath.Join(dir, ".claude.json")
	_ = os.WriteFile(p, []byte(`{"oauthAccount":{"x":1},"projects":{"/other":{"hasTrustDialogAccepted":false}}}`), 0o600)
	if err := TrustClaudeFolder(h, proj); err == nil {
		t.Fatal("a folder outside the hive was trusted")
	}
	if err := TrustClaudeFolder(h, h.Root); err == nil {
		t.Fatal("the hive root itself must not be trusted")
	}
	god := h.AgentDir("god")
	if err := TrustClaudeFolder(h, god); err != nil {
		t.Fatal(err)
	}
	m := readJSON(t, p)
	pr := m["projects"].(map[string]any)
	if pr[god].(map[string]any)["hasTrustDialogAccepted"] != true {
		t.Fatalf("not trusted: %v", pr)
	}
	if pr["/other"].(map[string]any)["hasTrustDialogAccepted"] != false || m["oauthAccount"] == nil {
		t.Fatalf("other keys changed: %v", m)
	}
	if st, _ := os.Stat(p); st.Mode().Perm() != 0o600 {
		t.Fatalf("mode changed: %v", st.Mode())
	}
	// No config (Claude never ran here): nothing is created.
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	if err := TrustClaudeFolder(h, god); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), ".claude.json")); err == nil {
		t.Fatal("created a Claude config")
	}
}

// The start token only counts for the herdr server that wrote it, and only
// once: a pane restored by a later server waits for the human.
func TestGoTokenIsOneShotPerServer(t *testing.T) {
	h, _ := testHive(t)
	sock := filepath.Join(t.TempDir(), "herdr.sock")
	_ = os.WriteFile(sock, nil, 0o600)
	c := &herdr.Client{Socket: sock}
	if TakeGo(c, h, "god") {
		t.Fatal("no token, yet go")
	}
	if err := WriteGo(c, h, "god"); err != nil {
		t.Fatal(err)
	}
	if !TakeGo(c, h, "god") {
		t.Fatal("token not taken")
	}
	if TakeGo(c, h, "god") {
		t.Fatal("token taken twice")
	}
	_ = WriteGo(c, h, "god")
	// The server restarts: a new socket. The old file is kept aside, so its
	// inode cannot be reused within the same clock tick (the same identity).
	if err := os.Rename(sock, sock+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sock, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if TakeGo(c, h, "god") {
		t.Fatal("a token from an earlier server counted")
	}
}
