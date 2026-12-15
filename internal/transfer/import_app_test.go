package transfer

import (
	"archive/tar"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

// setAppConfig merges extra into the floor's config.json of an app office.
func setAppConfig(t *testing.T, userData string, extra map[string]any) {
	t.Helper()
	p := filepath.Join(userData, "config.json")
	var cfg map[string]any
	b, err := os.ReadFile(p)
	if err != nil || json.Unmarshal(b, &cfg) != nil {
		t.Fatalf("config: %v", err)
	}
	for k, v := range extra {
		cfg[k] = v
	}
	out, _ := json.Marshal(cfg)
	write(t, p, string(out))
}

// smallLimits makes the format's limits tiny for one test.
func smallLimits(t *testing.T, l limits) {
	t.Helper()
	was := defaultLimits
	defaultLimits = l
	t.Cleanup(func() { defaultLimits = was })
}

func importApp(t *testing.T, userData string, opts ImportOpts) (*ImportResult, string) {
	t.Helper()
	t.Setenv("SB_APP_DATA", userData)
	list := ListAppOffices()
	if len(list) != 1 {
		t.Fatalf("offices %+v", list)
	}
	res, warns, err := ImportAppOffice(list[0], opts, "test")
	if err != nil {
		t.Fatal(err)
	}
	return res, strings.Join(append(warns, res.Warnings...), "\n")
}

// A REST API of the app (a Jira custom-rest with a secretRef) becomes an
// sb REST connector: base URL, auth, who may use it and how. Its key is
// encrypted with the app's OS key store, so it comes as "needs its key".
func TestImportAppRestIntegrations(t *testing.T) {
	t.Setenv("SB_HOME", t.TempDir())
	userData, _, _ := makeAppOffice(t)
	const cipher = "djEwAAAAencrypted-by-safeStorage-0123456789"
	write(t, filepath.Join(userData, "integration-secrets.json"), `{"int:jira":"`+cipher+`"}`)
	setAppConfig(t, userData, map[string]any{
		"integrations": []any{
			map[string]any{"id": "jira", "label": "Jira", "kind": "custom-rest", "baseUrl": "https://acme.atlassian.net/rest/api/3",
				"authType": "header", "authHeader": "X-Api-Token", "secretRef": "int:jira", "enabled": true, "createdAt": 1, "updatedAt": 2},
			map[string]any{"id": "github", "label": "GitHub", "kind": "github", "baseUrl": "https://api.github.com",
				"authType": "github", "secretRef": "int:github", "enabled": true},
			map[string]any{"id": "status", "label": "Status page", "kind": "custom-rest", "baseUrl": "https://status.example.com/api",
				"authType": "none", "enabled": true},
			map[string]any{"id": "old", "label": "Old API", "kind": "custom-rest", "baseUrl": "https://old.example.com",
				"authType": "bearer", "secretRef": "int:old", "enabled": false},
		},
		"integrationScopes": map[string]any{"jira": []string{"jim-1"}},
		"integrationPolicy": map[string]any{"jira": "readwrite", "status": "none"},
	})
	res, joined := importApp(t, userData, ImportOpts{Session: "s1"})
	h := &hive.Hive{Root: res.Root}
	conns, err := office.LoadConnectors(h)
	if err != nil {
		t.Fatal(err)
	}
	j, ok := conns["jira"]
	if !ok {
		t.Fatalf("jira not imported: %v\n%s", office.ConnectorIDs(conns), joined)
	}
	if j.Kind() != "rest" || j.BaseURL != "https://acme.atlassian.net/rest/api/3" || j.Auth != "header" || j.AuthHeader != "X-Api-Token" || j.Token != "" {
		t.Errorf("jira %+v", j)
	}
	if !reflect.DeepEqual(j.Agents, []string{"jim-1"}) || j.Level("jim-1") != office.AccessFull || j.Allowed("god") {
		t.Errorf("jira grants %+v access %+v", j.Agents, j.Access)
	}
	if len(j.Methods) == 0 {
		t.Error("a readwrite REST API came read-only")
	}
	g := conns["github"]
	if g.Kind() != "rest" || g.Auth != "github" || !g.Allowed("god") || g.Level("god") != office.AccessRead || len(g.Methods) != 0 {
		t.Errorf("github %+v", g)
	}
	if s := conns["status"]; s.Kind() != "rest" || s.Allowed("god") || s.Allowed("jim-1") {
		t.Errorf("status (level none) %+v", s)
	}
	if _, ok := conns["old"]; ok {
		t.Error("a turned-off REST API was imported")
	}
	for _, w := range []string{"connector jira needs secrets", "--token", "Old API left out"} {
		if !strings.Contains(joined, w) {
			t.Errorf("no %q in:\n%s", w, joined)
		}
	}
	need := strings.Join(res.RequiredSecrets, ",")
	if !strings.Contains(need, "jira token") || !strings.Contains(need, "github token") || strings.Contains(need, "status") {
		t.Errorf("required secrets %v", res.RequiredSecrets)
	}
	filepath.Walk(res.Root, func(p string, info os.FileInfo, err error) error {
		if err == nil && info.Mode().IsRegular() {
			if b, _ := os.ReadFile(p); bytes.Contains(b, []byte(cipher)) {
				t.Errorf("%s holds the app's encrypted key", p)
			}
		}
		return nil
	})
}

// caveman-shrink is an MCP server that wraps another one: the server it
// wraps is its arguments. Every shape the app may hold it in must come out
// as one command with all of them, in order, and its plain env values.
func TestImportAppWrapperConnector(t *testing.T) {
	t.Setenv("SB_HOME", t.TempDir())
	userData, _, _ := makeAppOffice(t)
	stdio := func(cmd string, args ...string) map[string]any {
		return map[string]any{"kind": "stdio", "command": cmd, "args": args}
	}
	setAppConfig(t, userData, map[string]any{"customMcp": []any{
		map[string]any{"id": "custom--caveman-shrink", "name": "caveman-shrink",
			"transport": stdio("npx", "caveman-shrink", "npx", "-y", "@modelcontextprotocol/server-filesystem", `C:\Users\me\docs`),
			"env":       map[string]any{"CAVEMAN_SHRINK_FIELDS": "description,title", "CAVEMAN_SHRINK_DEBUG": "0"}, "secretEnv": []string{},
			"enabled": true, "agents": nil, "source": "Claude Code"},
		map[string]any{"id": "custom--shrink-win", "name": "shrink-win",
			"transport": stdio("cmd", "/c", "npx", "caveman-shrink", "uvx", "mcp-server-fetch"),
			"env":       map[string]any{}, "secretEnv": []string{}, "enabled": true, "agents": []string{"jim-1"}},
		map[string]any{"id": "custom--shrink-line", "name": "shrink-line",
			"transport": stdio(`npx caveman-shrink npx "@scope/server x" --root /srv`),
			"env":       map[string]any{}, "secretEnv": []string{}, "enabled": true, "agents": nil},
		map[string]any{"id": "custom--keyed", "name": "keyed",
			"transport": stdio("npx.cmd", "caveman-shrink", "npx", "linear-mcp"),
			"env":       map[string]any{"LOG_LEVEL": "debug"}, "secretEnv": []string{"LINEAR_API_KEY"}, "enabled": true, "agents": nil},
	}})
	res, joined := importApp(t, userData, ImportOpts{Session: "s1"})
	conns, err := office.LoadConnectors(&hive.Hive{Root: res.Root})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{
		"caveman-shrink": {"npx", "caveman-shrink", "npx", "-y", "@modelcontextprotocol/server-filesystem", "/mnt/c/Users/me/docs"},
		"shrink-win":     {"npx", "caveman-shrink", "uvx", "mcp-server-fetch"},
		"shrink-line":    {"npx", "caveman-shrink", "npx", "@scope/server x", "--root", "/srv"},
		"keyed":          {"npx", "caveman-shrink", "npx", "linear-mcp"},
	}
	for id, line := range want {
		c, ok := conns[id]
		if !ok {
			t.Errorf("%s not imported:\n%s", id, joined)
			continue
		}
		if got := append([]string{c.Command}, c.Args...); !reflect.DeepEqual(got, line) {
			t.Errorf("%s: %q, want %q", id, got, line)
		}
	}
	c := conns["caveman-shrink"]
	if c.Env["CAVEMAN_SHRINK_FIELDS"] != "description,title" || c.Env["CAVEMAN_SHRINK_DEBUG"] != "0" {
		t.Errorf("plain env lost: %+v", c.Env)
	}
	if !reflect.DeepEqual(conns["shrink-win"].Agents, []string{"jim-1"}) {
		t.Errorf("grant lost: %+v", conns["shrink-win"].Agents)
	}
	k := conns["keyed"]
	if k.Env["LOG_LEVEL"] != "debug" || !k.SecretKeys()["LINEAR_API_KEY"] {
		t.Errorf("keyed %+v", k)
	}
	if strings.Contains(joined, "CAVEMAN_SHRINK_FIELDS") || !strings.Contains(joined, "LINEAR_API_KEY") {
		t.Errorf("secrets asked for:\n%s", joined)
	}
	// A plain value is not a secret: the office's other files keep it.
	if b, _ := os.ReadFile(filepath.Join(res.Root, "imported", "manifest.json")); bytes.Contains(b, []byte(Redacted)) && !bytes.Contains(b, []byte("caveman-shrink")) {
		t.Errorf("manifest scrubbed too much:\n%s", b)
	}
}

func TestLocalCommand(t *testing.T) {
	for _, c := range []struct {
		cmd  string
		args []string
		want []string
	}{
		{"npx", []string{"caveman-shrink", "npx", "srv"}, []string{"npx", "caveman-shrink", "npx", "srv"}},
		{"cmd.exe", []string{"/d", "/s", "/c", "npx caveman-shrink npx srv"}, []string{"npx", "caveman-shrink", "npx", "srv"}},
		{"C:\\Windows\\System32\\cmd.exe", []string{"/c", "uvx", "srv"}, []string{"uvx", "srv"}},
		{"node.exe", []string{`C:\tools\srv.js`}, []string{"node", "/mnt/c/tools/srv.js"}},
		{"/usr/bin/my tool", nil, []string{"/usr/bin/my", "tool"}},
	} {
		cmd, args, _ := localCommand(c.cmd, c.args)
		if got := append([]string{cmd}, args...); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s %q: %q, want %q", c.cmd, c.args, got, c.want)
		}
	}
	if _, _, how := localCommand("npx", []string{"-y", "srv"}); how != "" {
		t.Errorf("a plain command was changed: %s", how)
	}
}

// A big office still imports: files over the per-file limit, or past the
// total, are left out and reported; --include-large brings them, and
// --no-research leaves research out.
func TestImportAppBigOfficeSkipsLargeFiles(t *testing.T) {
	t.Setenv("SB_HOME", t.TempDir())
	userData, home, _ := makeAppOffice(t)
	rs := filepath.Join(home, "hive", "research")
	write(t, filepath.Join(rs, "huge.bin"), strings.Repeat("h", 9000))
	write(t, filepath.Join(rs, "a", "part1.md"), strings.Repeat("a", 3000))
	write(t, filepath.Join(rs, "a", "part2.md"), strings.Repeat("b", 3000))
	write(t, filepath.Join(rs, "a", "part3.md"), strings.Repeat("c", 3000))
	smallLimits(t, limits{file: 4000, total: MaxManifestBytes + 8000, archive: 1 << 20, entries: 1000})

	res, joined := importApp(t, userData, ImportOpts{Session: "s1"})
	got := map[string]Skipped{}
	for _, s := range res.Skipped {
		got[s.Path] = s
	}
	if s, ok := got["hive/research/huge.bin"]; !ok || s.Size != 9000 || !strings.Contains(s.Why, "one file") {
		t.Errorf("huge.bin: %+v (all %+v)", s, res.Skipped)
	}
	if s, ok := got["hive/research/a/part3.md"]; !ok || s.Size != 3000 || !strings.Contains(s.Why, "in all") {
		t.Errorf("part3: %+v (all %+v)", s, res.Skipped)
	}
	if len(res.Skipped) != 2 {
		t.Errorf("skipped %+v", res.Skipped)
	}
	for _, f := range []string{"a/part1.md", "a/part2.md", "DUN-1/notes.md"} {
		if _, err := os.Stat(filepath.Join(res.Root, "research", filepath.FromSlash(f))); err != nil {
			t.Errorf("%s missing", f)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(res.Root, "board.md")); len(b) == 0 {
		t.Error("the board was lost")
	}
	if b, _ := os.ReadFile(filepath.Join(res.Root, "imported", "manifest.json")); !bytes.Contains(b, []byte("left out for their size")) {
		t.Errorf("no note in the manifest:\n%s\n%s", b, joined)
	}

	res2, _ := importApp(t, userData, ImportOpts{Session: "s1", Name: "big", IncludeLarge: true})
	if len(res2.Skipped) != 0 {
		t.Errorf("--include-large skipped %+v", res2.Skipped)
	}
	if b, _ := os.ReadFile(filepath.Join(res2.Root, "research", "huge.bin")); len(b) != 9000 {
		t.Errorf("huge.bin %d bytes", len(b))
	}

	res3, _ := importApp(t, userData, ImportOpts{Session: "s1", Name: "lean", NoResearch: true})
	if len(res3.Skipped) != 0 {
		t.Errorf("--no-research skipped %+v", res3.Skipped)
	}
	if ents, _ := os.ReadDir(filepath.Join(res3.Root, "research")); len(ents) != 0 {
		t.Errorf("research came with --no-research: %v", ents)
	}
	if _, err := os.Stat(filepath.Join(res3.Root, "board.md")); err != nil {
		t.Error("--no-research lost the board")
	}
}

// A .sboffice file with a member too big is read without it.
func TestUnpackLeavesBigMembersOut(t *testing.T) {
	smallLimits(t, limits{file: 100, total: 1000, archive: 1 << 20, entries: 100})
	arch := tarGz(t, []tarMember{
		{name: "manifest.json", typ: tar.TypeReg, body: okManifest},
		{name: "hive/research/big.bin", typ: tar.TypeReg, body: strings.Repeat("x", 500)},
		{name: "hive/research/ok.md", typ: tar.TypeReg, body: "fine"},
		{name: "hive/research/b1.md", typ: tar.TypeReg, body: strings.Repeat("y", 100)},
		{name: "hive/research/b2.md", typ: tar.TypeReg, body: strings.Repeat("z", 100)},
	})
	dest := filepath.Join(t.TempDir(), "o")
	skipped, large, err := unpack(bytes.NewReader(arch), dest, defaultLimits, nil)
	if err != nil || len(skipped) != 0 {
		t.Fatalf("%v %v", skipped, err)
	}
	if len(large) != 1 || large[0].Path != "hive/research/big.bin" || large[0].Size != 500 {
		t.Fatalf("large %+v", large)
	}
	if b, _ := os.ReadFile(filepath.Join(dest, "hive", "research", "ok.md")); string(b) != "fine" {
		t.Error("the rest did not land")
	}
	if _, err := os.Stat(filepath.Join(dest, "hive", "research", "big.bin")); err == nil {
		t.Error("the big member landed")
	}
	// --no-research
	dest2 := filepath.Join(t.TempDir(), "o")
	if _, _, err := unpack(bytes.NewReader(arch), dest2, largeLimits, func(n string) bool { return strings.HasPrefix(n, "hive/research") }); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dest2, "hive", "research")); err == nil {
		t.Error("research landed with --no-research")
	}
}

func TestSecretLookingKeepsCredentialURLs(t *testing.T) {
	red := &Redactor{}
	secretLooking(map[string]any{"tokenUrl": "https://bot:hunter2secret@example.com/x", "authType": "bearer"}, "", red, 0)
	if got := red.Text("https://bot:hunter2secret@example.com/x bearer"); strings.Contains(got, "hunter2secret") || !strings.Contains(got, "bearer") {
		t.Fatal(got)
	}
}
