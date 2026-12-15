package transfer

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/memory"
	"scranton-branch-herdr/internal/office"
)

const (
	secretEnv    = "SUPERSECRET-env-value-0042"
	secretHeader = "Bearer-hdr-secret-77781"
	ghToken      = "ghp_abcdefghijklmnopqrstuvwxyz0123456789"
	restToken    = "rest-secret-token-9988"
)

func write(t *testing.T, p, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

// unpacked: every member's bytes, by path.
func unpacked(t *testing.T, b []byte) map[string][]byte {
	t.Helper()
	gz, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(gz)
	out := map[string][]byte{}
	for {
		hd, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if hd.Typeflag == tar.TypeReg {
			d, _ := io.ReadAll(tr)
			out[hd.Name] = d
		}
	}
	return out
}

func assertNoSecrets(t *testing.T, where string, b []byte) {
	t.Helper()
	for _, s := range []string{secretEnv, secretHeader, ghToken, restToken} {
		if bytes.Contains(b, []byte(s)) {
			t.Fatalf("%s holds a secret %q", where, s)
		}
	}
}

// makePluginOffice builds an office with a bit of everything.
func makePluginOffice(t *testing.T, session string) (*hive.Hive, string) {
	t.Helper()
	project := t.TempDir()
	os.MkdirAll(filepath.Join(project, "api"), 0o755)
	h, err := hive.CreateOffice(session, "alpha", project)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.EnsureAgent(hive.Role{Name: "god", Kind: "claude", Role: "orchestrator", Cwd: h.AgentDir("god"), Orchestrator: true}); err != nil {
		t.Fatal(err)
	}
	if err := h.EnsureAgent(hive.Role{Name: "dev", Kind: "codex", Role: "backend dev", Goal: "ship the API", Cwd: filepath.Join(project, "api")}); err != nil {
		t.Fatal(err)
	}
	if err := office.SaveSpec(h, &office.LaunchSpec{Name: "dev", Kind: "codex", SessionID: "11111111-2222-3333-4444-555555555555",
		Env: map[string]string{"TOKEN": secretEnv}, Opts: office.HireOpts{Name: "dev", Kind: "codex", Model: "gpt-5.5", Cwd: filepath.Join(project, "api")}}); err != nil {
		t.Fatal(err)
	}
	_ = h.UpdateOffice(func(o *hive.Office) {
		o.Model = "opus"
		o.Caps.OfficeCapUSD, o.Caps.TokenCap = 25, 500000
	})
	write(t, filepath.Join(h.AgentDir("dev"), "memory.md"), "# Memory of dev\n\nthe token is "+secretEnv+" and "+ghToken+"\n")
	write(t, filepath.Join(h.AgentDir("dev"), "inbox", ".done", "2026-01-01T00-00-00-000Z-1.json"),
		`{"id":"m1","conversation":"c1","in_reply_to":null,"from":"god","to":"dev","act":"request","subject":"do it","body":"please","hops":0,"requires_reply":true,"needs_human":false,"created_at":"2026-01-01T00:00:00Z"}`)
	write(t, filepath.Join(h.AgentDir("god"), "outbox", ".sent", "m1.json"),
		`{"id":"m1","conversation":"c1","in_reply_to":null,"from":"god","to":"dev","act":"request","subject":"do it","body":"please","hops":0,"requires_reply":true,"needs_human":false,"created_at":"2026-01-01T00:00:00Z"}`)
	write(t, filepath.Join(h.AgentDir("dev"), "inbox", "m2.json"),
		`{"id":"m2","conversation":"c2","in_reply_to":null,"from":"god","to":"dev","act":"inform","subject":"fyi","body":"x","hops":0,"requires_reply":false,"needs_human":false,"created_at":"2026-01-02T00:00:00Z"}`)
	write(t, filepath.Join(h.Root, "tasks.json"), `[{"id":"T1","title":"API","status":"doing","assignee":"dev"}]`)
	write(t, filepath.Join(h.Root, "board.md"), "# Board\n\nplan; leaked "+ghToken+"\n")
	write(t, filepath.Join(h.Root, "research", "2026-01-01-api", "report.md"), "# Report\n")
	write(t, filepath.Join(h.Root, "research", "2026-01-01-api", "chart.bin"), "\x00\x01binary")
	// A link in research must never be followed or carried.
	_ = os.Symlink("/etc/passwd", filepath.Join(h.Root, "research", "passwd"))
	if err := office.SaveConnectors(h, map[string]office.Connector{
		"github": {Command: "npx", Args: []string{"-y", "gh-mcp", "--token", secretEnv}, Env: map[string]string{"GITHUB_TOKEN": secretEnv, "VAULT": "op://dev/gh/token", "LOG_LEVEL": "debug"}, Agents: []string{"dev"}, Access: map[string]string{"dev": "read"}},
		"api":    {Type: "rest", BaseURL: "https://api.example.com", Auth: "bearer", Token: restToken, Methods: []string{"GET"}},
		"remote": {Type: "http", URL: "https://user:pw@mcp.example.com/x?api_key=" + secretEnv + "&v=1", Headers: map[string]string{"Authorization": secretHeader}},
	}); err != nil {
		t.Fatal(err)
	}
	m, err := memory.Open(memory.Path(h.Root))
	if err != nil {
		t.Fatal(err)
	}
	m.Remember("dev", "the API uses port 8080", "api")
	m.Remember("god", "dev owns the API", "")
	m.Close()
	return h, project
}

func exportBytes(t *testing.T, h *hive.Hive) ([]byte, *Manifest) {
	t.Helper()
	var buf bytes.Buffer
	m, _, err := ExportPlugin(h, &buf, "test")
	if err != nil {
		t.Fatal(err)
	}
	return buf.Bytes(), m
}

func TestPluginRoundTrip(t *testing.T) {
	t.Setenv("SB_HOME", t.TempDir())
	h, project := makePluginOffice(t, "s1")
	arch, m := exportBytes(t, h)
	all := unpacked(t, arch)
	for p, b := range all {
		assertNoSecrets(t, p, b)
		if strings.Contains(string(b), "11111111-2222-3333-4444-555555555555") {
			t.Fatalf("%s carries a session id", p)
		}
	}
	if _, ok := all["hive/research/passwd"]; ok {
		t.Fatal("a link was carried")
	}
	for _, want := range []string{"manifest.json", "memory.jsonl", "hive/board.md", "hive/tasks.json", "hive/research/2026-01-01-api/report.md",
		"hive/agents/dev/memory.md", "hive/agents/dev/mail/read/2026-01-01T00-00-00-000Z-1.json", "hive/agents/dev/mail/pending/m2.json", "hive/agents/god/mail/sent/m1.json"} {
		if _, ok := all[want]; !ok {
			t.Errorf("missing member %s", want)
		}
	}
	if string(all["hive/tasks.json"]) == "" || !strings.Contains(string(all["hive/tasks.json"]), `"tasks"`) {
		t.Errorf("tasks not canonical: %s", all["hive/tasks.json"])
	}
	if !reflect.DeepEqual(m.RequiredSecrets, []string{"Authorization", "GITHUB_TOKEN", "api token"}) {
		t.Errorf("required secrets %v", m.RequiredSecrets)
	}
	dev := m.Agents[0]
	if dev.ID != "dev" || dev.Provider != "codex" || dev.Model != "gpt-5.5" || dev.Cwd != PhProject+"/api" {
		t.Errorf("dev %+v", dev)
	}

	res, err := ImportReader(bytes.NewReader(arch), ImportOpts{Session: "s1", Name: "beta"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Project != project {
		t.Errorf("project %q, want %q", res.Project, project)
	}
	nh := &hive.Hive{Root: res.Root}
	if got := nh.Members(); !reflect.DeepEqual(got, []string{"dev", "god"}) {
		t.Fatalf("members %v", got)
	}
	r, _ := nh.Role("dev")
	if r.Kind != "codex" || r.Goal != "ship the API" || r.Cwd != filepath.Join(project, "api") || r.Orchestrator {
		t.Errorf("dev role %+v", r)
	}
	if s, err := office.LoadSpec(nh, "dev"); err != nil || s.SessionID != "" || s.Opts.Model != "gpt-5.5" || len(s.Env) != 0 {
		t.Errorf("dev spec %+v %v", s, err)
	}
	if !office.Stopped(nh, "dev") || !office.Stopped(nh, "god") {
		t.Error("imported agents must start offline")
	}
	o := nh.Office()
	if o.Orchestrator != "god" || o.Model != "opus" || o.OfficeCapUSD != 25 || o.TokenCap != 500000 || o.Auto || o.AllowUnsandboxed {
		t.Errorf("office %+v", o)
	}
	conns, _ := office.LoadConnectors(nh)
	if c := conns["github"]; c.Env["VAULT"] != "op://dev/gh/token" || c.Env["LOG_LEVEL"] != "debug" || c.Env["GITHUB_TOKEN"] != "" || !reflect.DeepEqual(c.Agents, []string{"dev"}) || c.Level("dev") != "read" {
		t.Errorf("github connector %+v", c)
	}
	if c := conns["api"]; c.BaseURL != "https://api.example.com" || c.Token != "" || c.Auth != "bearer" {
		t.Errorf("api connector %+v", c)
	}
	if c := conns["remote"]; c.URL != "https://mcp.example.com/x?v=1" || len(c.Headers) != 0 {
		t.Errorf("remote connector %+v", c)
	}
	// Second export of the import: the same office (but its name).
	arch2, m2 := exportBytes(t, nh)
	m.ExportedAt, m2.ExportedAt, m2.Office.Name = "", "", m.Office.Name
	if !reflect.DeepEqual(m, m2) {
		a, _ := json.MarshalIndent(m, "", " ")
		b, _ := json.MarshalIndent(m2, "", " ")
		t.Fatalf("manifests differ:\n%s\n%s", a, b)
	}
	all2 := unpacked(t, arch2)
	delete(all, "manifest.json")
	delete(all2, "manifest.json")
	keys := func(m map[string][]byte) []string {
		var k []string
		for p := range m {
			k = append(k, p)
		}
		sort.Strings(k)
		return k
	}
	if !reflect.DeepEqual(keys(all), keys(all2)) {
		t.Fatalf("members differ:\n%v\n%v", keys(all), keys(all2))
	}
	for p, b := range all {
		if strings.HasSuffix(p, ".json") {
			var x, y any
			json.Unmarshal(b, &x)
			json.Unmarshal(all2[p], &y)
			if !reflect.DeepEqual(x, y) {
				t.Errorf("%s differs:\n%s\n%s", p, b, all2[p])
			}
		} else if p != "hive/agents/god/identity.md" && p != "hive/agents/dev/identity.md" && !bytes.Equal(b, all2[p]) {
			t.Errorf("%s differs:\n%q\n%q", p, b, all2[p])
		}
	}
	// No secret anywhere in the imported hive either.
	filepath.Walk(res.Root, func(p string, info os.FileInfo, err error) error {
		if err == nil && info.Mode().IsRegular() {
			b, _ := os.ReadFile(p)
			assertNoSecrets(t, p, b)
		}
		return nil
	})
	// A second import under the same name is refused.
	if _, err := ImportReader(bytes.NewReader(arch), ImportOpts{Session: "s1", Name: "beta"}); err == nil {
		t.Fatal("import over an existing office")
	}
}

func TestMemoryRowsCarried(t *testing.T) {
	t.Setenv("SB_HOME", t.TempDir())
	h, _ := makePluginOffice(t, "s1")
	arch, _ := exportBytes(t, h)
	res, err := ImportReader(bytes.NewReader(arch), ImportOpts{Session: "s1", Name: "copy"})
	if err != nil {
		t.Fatal(err)
	}
	a, _ := readMemoryRows(memory.Path(h.Root))
	b, _ := readMemoryRows(memory.Path(res.Root))
	if len(a) != 2 || !reflect.DeepEqual(a, b) {
		t.Fatalf("memory rows %v vs %v", a, b)
	}
	db, _ := memory.Open(memory.Path(res.Root))
	defer db.Close()
	if items, _ := db.Search("port", 5); len(items) != 1 {
		t.Fatalf("imported memory is not searchable: %v", items)
	}
}

type tarMember struct {
	name string
	typ  byte
	body string
	link string
	size int64
}

func tarGz(t *testing.T, ms []tarMember) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, m := range ms {
		size := int64(len(m.body))
		if m.typ != tar.TypeReg {
			size = 0
		}
		hd := &tar.Header{Name: m.name, Typeflag: m.typ, Mode: 0o644, Size: size, Linkname: m.link, Format: tar.FormatPAX}
		if err := tw.WriteHeader(hd); err != nil {
			t.Fatal(err)
		}
		if m.typ == tar.TypeReg {
			tw.Write([]byte(m.body))
		}
	}
	tw.Close()
	gz.Close()
	return buf.Bytes()
}

const okManifest = `{"spec":"scranton-office@1","source":{"app":"plugin"},"office":{"name":"x","caps":{}},"agents":[{"id":"dev","name":"dev","provider":"claude"}],"memory":{"kind":"none","rows":0}}`

func TestUnpackRefusesUnsafeArchives(t *testing.T) {
	cases := map[string][]tarMember{
		"zip-slip":   {{name: "hive/research/../../../evil", typ: tar.TypeReg, body: "x"}},
		"absolute":   {{name: "/etc/evil", typ: tar.TypeReg, body: "x"}},
		"backslash":  {{name: `hive\research\x`, typ: tar.TypeReg, body: "x"}},
		"drive":      {{name: "C:/x", typ: tar.TypeReg, body: "x"}},
		"unknown":    {{name: "hive/.launch/dev.json", typ: tar.TypeReg, body: "{}"}},
		"agent-cfg":  {{name: "hive/agents/dev/settings.json", typ: tar.TypeReg, body: "{}"}},
		"bad-mail":   {{name: "hive/agents/dev/mail/pending/../x.json", typ: tar.TypeReg, body: "{}"}},
		"duplicated": {{name: "hive/board.md", typ: tar.TypeReg, body: "a"}, {name: "hive/board.md", typ: tar.TypeReg, body: "b"}},
	}
	for name, ms := range cases {
		dest := filepath.Join(t.TempDir(), "out")
		if _, err := Unpack(bytes.NewReader(tarGz(t, ms)), dest); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// Links are skipped and never created; the rest still lands.
	dest := filepath.Join(t.TempDir(), "out")
	skipped, err := Unpack(bytes.NewReader(tarGz(t, []tarMember{
		{name: "manifest.json", typ: tar.TypeReg, body: okManifest},
		{name: "hive/research/link", typ: tar.TypeSymlink, link: "/etc/passwd"},
		{name: "hive/research/hard", typ: tar.TypeLink, link: "manifest.json"},
		{name: "hive/research/ok.md", typ: tar.TypeReg, body: "fine"},
	})), dest)
	if err != nil || len(skipped) != 2 {
		t.Fatalf("skipped %v err %v", skipped, err)
	}
	if _, err := os.Lstat(filepath.Join(dest, "hive", "research", "link")); err == nil {
		t.Fatal("a link was created")
	}
	if b, _ := os.ReadFile(filepath.Join(dest, "hive", "research", "ok.md")); string(b) != "fine" {
		t.Fatal("regular member missing")
	}
	// Not gzip at all.
	if _, err := Unpack(strings.NewReader("PK\x03\x04 zip"), filepath.Join(t.TempDir(), "z")); err == nil {
		t.Fatal("accepted a non-gzip file")
	}
}

func TestUnpackSizeLimits(t *testing.T) {
	// A header that claims more than one member may hold is left out
	// without its body being read; the body is missing, so the archive is
	// still refused as cut short.
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	tw.WriteHeader(&tar.Header{Name: "hive/research/big.bin", Typeflag: tar.TypeReg, Mode: 0o644, Size: MaxFileBytes + 1})
	gz.Close()
	if _, err := Unpack(bytes.NewReader(buf.Bytes()), filepath.Join(t.TempDir(), "o")); err == nil {
		t.Fatal("a cut-short archive was accepted")
	}
	// Too many members.
	ms := make([]tarMember, 0, MaxEntries+1)
	for i := 0; i <= MaxEntries; i++ {
		ms = append(ms, tarMember{name: "hive/research", typ: tar.TypeDir})
	}
	if _, err := Unpack(bytes.NewReader(tarGz(t, ms)), filepath.Join(t.TempDir(), "o")); err == nil {
		t.Fatal("too many members accepted")
	}
}

func TestPathsAndEngines(t *testing.T) {
	for in, want := range map[string]string{
		`C:\Users\me\code\proj`:            "/mnt/c/Users/me/code/proj",
		`d:/work`:                          "/mnt/d/work",
		`\\wsl.localhost\Ubuntu\home\me\x`: "/home/me/x",
		`\\wsl$\Debian\home\me`:            "/home/me",
		"/home/me/already":                 "/home/me/already",
	} {
		if got := WinToWSL(in); got != want {
			t.Errorf("WinToWSL(%q) = %q, want %q", in, got, want)
		}
	}
	if got := WSLToWin("/mnt/c/Users/me/proj", ""); got != `C:\Users\me\proj` {
		t.Errorf("WSLToWin %q", got)
	}
	if got := WSLToWin("/home/me", "Ubuntu"); got != `\\wsl.localhost\Ubuntu\home\me` {
		t.Errorf("WSLToWin distro %q", got)
	}
	if got := ToPlaceholder(`C:\Users\Me\Proj\api`, `c:\users\me\proj`, "", ""); got != PhProject+"/api" {
		t.Errorf("windows placeholder %q", got)
	}
	if got := FromPlaceholder(PhProject+"/../../etc", "/p", "", ""); got != "/p" {
		t.Errorf("placeholder escaped: %q", got)
	}
	for p, want := range map[string]string{"codex": "codex", "": "claude", "claude-code": "claude", "antigravity": "claude", "custom": "claude"} {
		if k, _ := EngineFor(p); k != want {
			t.Errorf("EngineFor(%q) = %q", p, k)
		}
	}
	if _, w := EngineFor("antigravity"); w == "" {
		t.Error("no warning for an unknown engine")
	}
	if got := Slug("Jim Halpert!"); got != "jim-halpert" {
		t.Errorf("slug %q", got)
	}
	if got := Slug("42"); got != "a-42" {
		t.Errorf("slug %q", got)
	}
}

// makeAppOffice writes an app office (as the Electron app leaves it) and its
// floor settings; returns the userData folder.
func makeAppOffice(t *testing.T) (userData, home, project string) {
	t.Helper()
	userData = filepath.Join(t.TempDir(), "Scranton Branch")
	home = filepath.Join(t.TempDir(), "My Office")
	project = t.TempDir()
	cfg := map[string]any{
		"harnessHome": home, "registeredRepos": []string{project}, "godModel": "claude-opus-4-8", "costCapUsd": 12.5,
		"agentTokenCaps": map[string]any{"jim-1": 90000}, "agentUnsandboxed": []string{"jim-1"},
		"slackBotToken": "xoxb-1234567890-abcdefghij",
		"customMcp": []any{map[string]any{"id": "c1", "name": "Linear", "transport": map[string]any{"kind": "stdio", "command": "npx", "args": []string{"linear-mcp"}},
			"env": map[string]any{"LINEAR_KEY": secretEnv}, "secretEnv": []string{"LINEAR_KEY"}, "enabled": true, "agents": []string{"jim-1"}}},
	}
	cb, _ := json.Marshal(cfg)
	write(t, filepath.Join(userData, "config.json"), string(cb))
	reg := map[string]any{"godId": "god", "agents": map[string]any{
		"god":   map[string]any{"id": "god", "name": "Michael", "provider": "claude", "role": "orchestrator", "cwd": home, "isGod": true, "status": "idle", "sessionId": "9999"},
		"jim-1": map[string]any{"id": "jim-1", "name": "Jim Halpert", "provider": "antigravity", "role": "sales", "cwd": filepath.Join(project, "web"), "status": "idle"},
		"old":   map[string]any{"id": "old", "name": "Jim Halpert", "provider": "claude", "cwd": project, "archived": true, "supersededBy": "jim-1"},
	}}
	rb, _ := json.Marshal(reg)
	write(t, filepath.Join(home, "hive", "registry.json"), string(rb))
	write(t, filepath.Join(home, "roster.json"), `{"version":1,"agents":[{"id":"jim-1","name":"Jim Halpert","description":"sales","goal":"close deals","model":"claude-sonnet-4-6","character":"jim","accent":"blue","worktreePath":"/x/wt"}],"archived":[],"restorable":[],"queues":{},"selectedId":null}`)
	write(t, filepath.Join(home, "hive", "tasks.json"), `{"tasks":[{"id":"DUN-1","title":"Call","status":"todo","assignee":"jim-1","dependsOn":[],"priority":1,"createdAt":"2026-01-01"}]}`)
	write(t, filepath.Join(home, "hive", "board.md"), "# Hive board\n")
	write(t, filepath.Join(home, "hive", "agents", "jim-1", "memory.md"), "Jim remembers "+secretEnv+"\n")
	write(t, filepath.Join(home, "hive", "agents", "jim-1", "identity.md"), "# Jim\n")
	write(t, filepath.Join(home, "hive", "agents", "jim-1", "settings.json"), `{"secret":"`+secretEnv+`"}`)
	write(t, filepath.Join(home, "hive", "agents", "jim-1", "inbox", "a.json"), `{"id":"a","from":"god","to":"jim-1","act":"request","subject":"s","body":"b","cc":["god"]}`)
	write(t, filepath.Join(home, "hive", "cost-ledger.jsonl"), `{"agent_id":"jim-1","session_id":"x","ts":1,"input":10,"output":5,"cache_read":1,"cache_creation":2,"model":"m","usd":0.5}`+"\n"+`{"agent_id":"jim-1","input":1,"output":1,"cache_read":0,"cache_creation":0,"model":"m","usd":0.25}`+"\n")
	write(t, filepath.Join(home, "hive", "research", "DUN-1", "notes.md"), "notes\n")
	return
}

func TestImportFromAppData(t *testing.T) {
	t.Setenv("SB_HOME", t.TempDir())
	userData, home, project := makeAppOffice(t)
	t.Setenv("SB_APP_DATA", userData)
	list := ListAppOffices()
	if len(list) != 1 || list[0].Name != "My Office" || list[0].Agents != 3 {
		t.Fatalf("offices %+v", list)
	}
	before := snapshot(t, home)
	res, warns, err := ImportAppOffice(list[0], ImportOpts{Session: "s2"}, "test")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, snapshot(t, home)) {
		t.Fatal("the app's data was changed")
	}
	if res.Office != "my-office" || res.Agents["jim-1"] != "jim-1" || res.Agents["god"] != "god" {
		t.Fatalf("result %+v", res)
	}
	if _, ok := res.Agents["old"]; ok {
		t.Error("a superseded agent was imported")
	}
	h := &hive.Hive{Root: res.Root}
	r, _ := h.Role("jim-1")
	if r.Kind != "claude" || r.Cwd != filepath.Join(project, "web") || r.Goal != "close deals" {
		t.Errorf("jim role %+v", r)
	}
	if s, _ := office.LoadSpec(h, "jim-1"); s == nil || s.Opts.Model != "claude-sonnet-4-6" || !s.Opts.Worktree || s.SessionID != "" {
		t.Errorf("jim spec %+v", s)
	}
	joined := strings.Join(append(warns, res.Warnings...), "\n")
	for _, w := range []string{"antigravity", "sandboxed", "LINEAR_KEY"} {
		if !strings.Contains(joined, w) {
			t.Errorf("no warning about %s in:\n%s", w, joined)
		}
	}
	if o := h.Office(); o.Orchestrator != "god" || o.Model != "claude-opus-4-8" || o.OfficeCapUSD != 12.5 {
		t.Errorf("office %+v", o)
	}
	if b, _ := os.ReadFile(filepath.Join(h.Root, "tasks.json")); !strings.HasPrefix(strings.TrimSpace(string(b)), "[") || !strings.Contains(string(b), "jim-1") {
		t.Errorf("tasks %s", b)
	}
	if _, err := os.Stat(filepath.Join(h.AgentDir("jim-1"), "inbox", "a.json")); err != nil {
		t.Error("pending mail not carried")
	}
	var c Cost
	if b, err := os.ReadFile(filepath.Join(h.Root, "imported", "cost.json")); err != nil || json.Unmarshal(b, &c) != nil || c.TotalUSD != 0.75 || c.Agents[0].Input != 11 {
		t.Errorf("cost %+v %v", c, err)
	}
	filepath.Walk(res.Root, func(p string, info os.FileInfo, err error) error {
		if err == nil && info.Mode().IsRegular() {
			b, _ := os.ReadFile(p)
			assertNoSecrets(t, p, b)
			if bytes.Contains(b, []byte("xoxb-1234567890-abcdefghij")) {
				t.Errorf("%s holds the Slack token", p)
			}
		}
		return nil
	})
}

// snapshot: every file's bytes under dir.
func snapshot(t *testing.T, dir string) map[string]string {
	out := map[string]string{}
	filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			b, _ := os.ReadFile(p)
			out[p] = string(b) + info.ModTime().String()
		}
		return nil
	})
	return out
}

// testdata/app-export.sboffice is written by the app's own exporter
// (scranton-branch: test/office-transfer.test.cjs, SB_WRITE_FIXTURE).
func TestImportAppExportFixture(t *testing.T) {
	t.Setenv("SB_HOME", t.TempDir())
	fx := filepath.Join("testdata", "app-export.sboffice")
	if _, err := os.Stat(fx); err != nil {
		t.Skip("no fixture")
	}
	project := t.TempDir()
	res, err := ImportFile(fx, ImportOpts{Session: "s3", Project: project})
	if err != nil {
		t.Fatal(err)
	}
	h := &hive.Hive{Root: res.Root}
	if got := h.Members(); len(got) != 2 {
		t.Fatalf("members %v (%v)", got, res.Agents)
	}
	god := h.Office().Orchestrator
	if r, err := h.Role(god); err != nil || !r.Orchestrator {
		t.Fatalf("orchestrator %s: %+v %v", god, r, err)
	}
	worker := res.Agents["jim-1"]
	r, err := h.Role(worker)
	if err != nil || r.Kind != "codex" || r.Cwd != filepath.Join(project, "web") {
		t.Fatalf("worker %s: %+v %v", worker, r, err)
	}
	if b, _ := os.ReadFile(filepath.Join(h.AgentDir(worker), "memory.md")); !strings.Contains(string(b), "Jim remembers") {
		t.Errorf("memory %q", b)
	}
	b, _ := os.ReadFile(filepath.Join(h.AgentDir(worker), "inbox", ".done", "m1.json"))
	var msg map[string]any
	if json.Unmarshal(b, &msg) != nil || msg["to"] != worker || msg["from"] != god {
		t.Errorf("mail %s", b)
	}
	var tasks []map[string]any
	tb, _ := os.ReadFile(filepath.Join(h.Root, "tasks.json"))
	if json.Unmarshal(tb, &tasks) != nil || len(tasks) != 1 || tasks[0]["assignee"] != worker {
		t.Errorf("tasks %s", tb)
	}
	fb, _ := os.ReadFile(fx)
	raw := map[string][]byte{}
	for p, d := range unpacked(t, fb) {
		raw[p] = d
		assertNoSecrets(t, p, d)
	}
	if _, ok := raw["manifest.json"]; !ok {
		t.Fatal("no manifest")
	}
}

// SB_WRITE_FIXTURE=<file> writes a plugin export for the app's tests
// (scranton-branch: test/fixtures/office-transfer/plugin-export.sboffice).
func TestWritePluginFixture(t *testing.T) {
	out := os.Getenv("SB_WRITE_FIXTURE")
	if out == "" {
		t.Skip("SB_WRITE_FIXTURE not set")
	}
	t.Setenv("SB_HOME", t.TempDir())
	h, _ := makePluginOffice(t, "fx")
	arch, _ := exportBytes(t, h)
	if err := os.WriteFile(out, arch, 0o644); err != nil {
		t.Fatal(err)
	}
}
