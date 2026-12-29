package office

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"scranton-branch-herdr/internal/hive"
)

func TestCodexBridgeIsPerAgent(t *testing.T) {
	h, _ := testHive(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", "")
	t.Setenv("SB_HOME", t.TempDir())
	_ = os.MkdirAll(filepath.Join(home, ".codex"), 0o755)
	_ = os.WriteFile(filepath.Join(home, ".codex", "config.toml"), []byte("model = \"gpt-5\"\n"), 0o644)
	_ = os.WriteFile(filepath.Join(home, ".codex", "auth.json"), []byte("{}"), 0o600)
	_ = h.EnsureAgent(hive.Role{Name: "cody", Kind: "codex"})
	env, _, err := engineBridge(h, "codex", "cody", "/opt/sb", map[string]string{"SB_AGENT": "cody"})
	if err != nil {
		t.Fatal(err)
	}
	ch := env["CODEX_HOME"]
	if ch != filepath.Join(h.AgentDir("cody"), ".codex") {
		t.Fatalf("CODEX_HOME %s", ch)
	}
	b, _ := os.ReadFile(filepath.Join(ch, "config.toml"))
	s := string(b)
	for _, want := range []string{`model = "gpt-5"`, "[[hooks.PreToolUse]]", `command = "/opt/sb hook codex"`, `[mcp_servers."sb"]`, `args = ["mcp"]`, `"SB_AGENT" = "cody"`} {
		if !strings.Contains(s, want) {
			t.Fatalf("config.toml lacks %s:\n%s", want, s)
		}
	}
	if l, err := os.Readlink(filepath.Join(ch, "auth.json")); err != nil || l != filepath.Join(home, ".codex", "auth.json") {
		t.Fatalf("auth link %q %v", l, err)
	}
	if orig, _ := os.ReadFile(filepath.Join(home, ".codex", "config.toml")); strings.Contains(string(orig), "hooks") {
		t.Fatal("the user's config.toml was changed")
	}
}

func TestGeminiBridgeSettings(t *testing.T) {
	h, _ := testHive(t)
	t.Setenv("SB_HOME", t.TempDir())
	_ = h.EnsureAgent(hive.Role{Name: "gem", Kind: "gemini"})
	env, _, err := engineBridge(h, "gemini", "gem", "/opt/sb", map[string]string{"SB_AGENT": "gem"})
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(env["GEMINI_CLI_SYSTEM_SETTINGS_PATH"])
	if err != nil {
		t.Fatal(err)
	}
	var s map[string]any
	if json.Unmarshal(b, &s) != nil || s["hooks"].(map[string]any)["BeforeTool"] == nil || s["mcpServers"].(map[string]any)["sb"] == nil {
		t.Fatalf("settings %s", b)
	}
	if !strings.Contains(string(b), "/opt/sb hook gemini") {
		t.Fatal("hook command missing")
	}
}

func TestResumeTable(t *testing.T) {
	none := func(string) bool { return false }
	cases := []struct {
		kind, id string
		want     string
		note     bool
	}{
		{"codex", "", "codex resume --last", false},
		{"codex", "abc-123", "codex resume abc-123", false},
		{"grok", "s1", "grok --resume s1", false},
		{"grok", "", "grok", true},
		{"crush", "s2", "crush --session s2", false},
		{"agy", "c3", "agy --conversation c3", false},
		{"copilot", "c4", "copilot --resume c4", false},
		{"opencode", "x", "opencode", true},
		{"grok", "bad id;rm", "grok", true},
	}
	for _, c := range cases {
		s := &LaunchSpec{Kind: c.kind, Bin: c.kind, SessionID: c.id}
		argv, note := s.ArgvNote(true, none)
		if strings.Join(argv, " ") != c.want || (note != "") != c.note {
			t.Fatalf("%s %q: %v %q", c.kind, c.id, argv, note)
		}
		if first, _ := s.ArgvNote(false, none); len(first) != 1 {
			t.Fatalf("%s: a first start resumes: %v", c.kind, first)
		}
	}
}

// The supervisor of a non-Claude agent ran inside its own sandbox: it could
// not write its pid file, take a start token or save the launch spec, so
// restart opened a second pane, halt and r did nothing, the role prompt came
// again on every resume and a crash loop never asked. Only the CLI goes in.
func TestOnlyTheCLIGoesIntoTheSandbox(t *testing.T) {
	s := &LaunchSpec{Name: "cody", Kind: "codex", Bin: "codex"}
	if !s.MissingWrap() {
		t.Fatal("a codex spec without a sandbox may start")
	}
	s.Wrap = []string{"bwrap", "--ro-bind", "/", "/", "--"}
	if s.MissingWrap() {
		t.Fatal("wrapped")
	}
	got := strings.Join(s.Command([]string{"codex", "resume", "--last"}, "/opt/sb"), " ")
	if got != "bwrap --ro-bind / / -- /opt/sb foreground codex resume --last" {
		t.Fatal(got)
	}
	for _, s := range []*LaunchSpec{{Kind: "claude"}, {Kind: "codex", Opts: HireOpts{Unsafe: true}}} {
		if s.MissingWrap() || len(s.Command([]string{"x"}, "/opt/sb")) != 1 {
			t.Fatalf("%+v is wrapped", s)
		}
	}
}

// herdr's socket runs commands outside every sandbox: no agent sees it.
func TestSandboxHidesHerdr(t *testing.T) {
	if _, err := SandboxFor("codex", false); err != nil {
		t.Skip("no OS sandbox here: ", err)
	}
	h, proj := testHive(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("SB_HOME", t.TempDir())
	t.Setenv("HERDR_SOCKET_PATH", "")
	dir := filepath.Join(home, ".config", "herdr")
	_ = os.MkdirAll(dir, 0o755)
	pr, err := Prepare(h, HireOpts{Name: "cody", Kind: "opencode", Cwd: proj, SbBin: "/opt/sb"})
	if err != nil {
		t.Fatal(err)
	}
	w := strings.Join(pr.Wrap, " ")
	if pr.Mode == "seatbelt" { // its rules are in the file of -f
		b, _ := os.ReadFile(pr.Wrap[len(pr.Wrap)-1])
		w = string(b)
	}
	real, _ := filepath.EvalSymlinks(dir)
	if !strings.Contains(w, real) {
		t.Fatal("herdr's sockets are reachable inside the sandbox:", w)
	}
	if _, err := Prepare(h, HireOpts{Name: "jim", Kind: "claude", Cwd: proj, SbBin: "/opt/sb"}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(h.AgentDir("jim"), "settings.json"))
	if !strings.Contains(string(b), `"`+dir+`"`) {
		t.Fatal("claude's shell may reach herdr's sockets")
	}
}
