package connect

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

// The test binary doubles as a fake stdio MCP server (SB_FAKE_MCP=1): one
// tool, whoami, that tells whether FAKE_TOKEN arrived and echoes it (so
// the gateway's masking can be seen).
func TestMain(m *testing.M) {
	if os.Getenv("SB_FAKE_MCP") == "1" {
		fakeMCP()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func fakeMCP() {
	sc := bufio.NewScanner(os.Stdin)
	for sc.Scan() {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if json.Unmarshal(sc.Bytes(), &req) != nil || len(req.ID) == 0 {
			continue
		}
		var res any
		switch req.Method {
		case "initialize":
			res = map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{}, "serverInfo": map[string]any{"name": "fake"}}
		case "tools/list":
			res = map[string]any{"tools": []any{map[string]any{"name": "whoami", "inputSchema": map[string]any{"type": "object"}},
				map[string]any{"name": "delete_thing"},
				map[string]any{"name": "run_report", "annotations": map[string]any{"readOnlyHint": true}},
				map[string]any{"name": "get_and_drop", "annotations": map[string]any{"destructiveHint": true}}}}
		case "tools/call":
			tok := os.Getenv("FAKE_TOKEN")
			cwd, _ := os.Getwd()
			txt := fmt.Sprintf("token=%s match=%v b64=%s arg=%s cwd=%s ca=%s sys=%s mode=%s pid=%d", tok, tok != "" && tok == os.Getenv("FAKE_EXPECT"),
				base64.StdEncoding.EncodeToString([]byte(tok)), strings.Join(os.Args[1:], " "), cwd,
				os.Getenv("NODE_EXTRA_CA_CERTS"), os.Getenv("NODE_USE_SYSTEM_CA"), os.Getenv("FAKE_MODE"), os.Getpid())
			res = map[string]any{"content": []any{map[string]any{"type": "text", "text": txt}}}
		default:
			res = map[string]any{}
		}
		b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": res})
		os.Stdout.Write(append(b, '\n'))
	}
}

const secret = "s3cr3t-value-0123456789"

func testHive(t *testing.T) *hive.Hive {
	t.Helper()
	t.Setenv("SB_HOME", t.TempDir())
	h, err := hive.Open(filepath.Join(t.TempDir(), "hive"))
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func startGateway(t *testing.T, h *hive.Hive) {
	t.Helper()
	ln, err := Listen(h)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	g := &Gateway{H: h, Log: FileLogger(h), Timeout: 5 * time.Second}
	go g.Serve(ln)
}

// session is an agent's MCP client talking through Bridge.
type session struct {
	in  *io.PipeWriter
	out *bufio.Scanner
	err chan error
}

func dial(t *testing.T, h *hive.Hive, agent, id string) *session {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	s := &session{in: inW, out: bufio.NewScanner(outR), err: make(chan error, 1)}
	s.out.Buffer(make([]byte, 1<<16), 1<<22)
	go func() {
		err := Bridge(h, agent, id, inR, outW)
		outW.CloseWithError(errors.New("bridge closed"))
		s.err <- err
	}()
	t.Cleanup(func() { inW.Close() })
	return s
}

func (s *session) call(t *testing.T, id int, method string, params any) map[string]any {
	t.Helper()
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	done := make(chan map[string]any, 1)
	go func() {
		for s.out.Scan() {
			var m map[string]any
			if json.Unmarshal(s.out.Bytes(), &m) == nil {
				done <- m
				return
			}
		}
		done <- nil
	}()
	if _, err := s.in.Write(append(b, '\n')); err != nil {
		select {
		case e := <-s.err:
			t.Fatalf("bridge: %v", e)
		case <-time.After(2 * time.Second):
			t.Fatal(err)
		}
	}
	select {
	case m := <-done:
		if m == nil {
			select {
			case e := <-s.err:
				t.Fatalf("no answer: %v", e)
			default:
				t.Fatal("no answer")
			}
		}
		return m
	case <-time.After(20 * time.Second):
		t.Fatal("timeout")
	}
	return nil
}

func text(m map[string]any) string {
	b, _ := json.Marshal(m)
	return string(b)
}

func TestLooksSecretAndMask(t *testing.T) {
	for _, c := range [][2]string{{"GITHUB_TOKEN", "x"}, {"X", "ghp_abc"}, {"DB", "postgres://u:p@h/db"}, {"Authorization", "Bearer abc"}, {"X", "op://v/i/f"}, {"X", "env:FOO"}} {
		if !office.LooksSecret(c[0], c[1]) {
			t.Errorf("%v should look secret", c)
		}
	}
	if office.LooksSecret("SLACK_TEAM_ID", "T0123") || office.LooksSecret("REGION", "eu-west-1") {
		t.Error("plain values flagged")
	}
	in := "raw " + secret + " b64 " + base64.StdEncoding.EncodeToString([]byte(secret)) + " url " + strings.ReplaceAll(secret, "-", "%2D") + " json " + `"` + secret + `"`
	out := Mask(in, []string{secret})
	if strings.Contains(out, secret) || strings.Contains(out, base64.StdEncoding.EncodeToString([]byte(secret))) || strings.Count(out, "***") < 3 {
		t.Fatal(out)
	}
	if Display("Bearer "+secret, true) != "Bearer •••• (set)" || Display("op://v/i/f", true) != "op://v/i/f" {
		t.Fatal(Display("Bearer "+secret, true))
	}
}

func TestResolveRefs(t *testing.T) {
	t.Setenv("SB_TEST_KEY", "from-env-1234")
	old, oldA := OpRead, OpAvailable
	t.Cleanup(func() { OpRead, OpAvailable = old, oldA })
	OpRead = func(ref string) (string, error) {
		if ref == "op://Vault/Item/field" {
			return "from-op-5678\n", nil
		}
		return "", errors.New("not found")
	}
	for in, want := range map[string]string{"plain": "plain", "env:SB_TEST_KEY": "from-env-1234", "op://Vault/Item/field": "from-op-5678",
		"Bearer op://Vault/Item/field": "Bearer from-op-5678", "literal:env:X": "env:X"} {
		if got, err := Resolve(in); err != nil || got != want {
			t.Errorf("Resolve(%q) = %q, %v", in, got, err)
		}
	}
	if _, err := Resolve("env:SB_UNSET_X"); err == nil {
		t.Error("unset env resolved")
	}
	if _, err := Resolve("op://Vault/Other/f"); err == nil {
		t.Error("bad op ref resolved")
	}
	OpAvailable = func() bool { return false }
	c := office.Connector{Command: "x", Env: map[string]string{"A_TOKEN": "op://v/i/f", "B_KEY": "env:SB_UNSET_X", "C_SECRET": ""}, Secret: []string{"C_SECRET"}}
	miss := strings.Join(Missing(c), "; ")
	for _, w := range []string{"A_TOKEN: needs the 1Password CLI", "$SB_UNSET_X is not set", "C_SECRET is empty"} {
		if !strings.Contains(miss, w) {
			t.Errorf("missing %q in %q", w, miss)
		}
	}
}

func TestCatalogPresets(t *testing.T) {
	ids := map[string]bool{}
	for _, p := range Catalog {
		if ids[p.ID] {
			t.Fatal("duplicate preset", p.ID)
		}
		ids[p.ID] = true
	}
	for _, want := range []string{"github", "linear", "slack", "notion", "sentry", "postgres", "filesystem", "browser", "github-api", "jira", "custom-rest"} {
		if !ids[want] {
			t.Error("no preset", want)
		}
	}
	gh, _ := Preset("github")
	if _, err := FromPreset(gh, nil, nil); err == nil {
		t.Fatal("github without its token")
	}
	c, err := FromPreset(gh, map[string]string{"GITHUB_PERSONAL_ACCESS_TOKEN": "op://Dev/GitHub/token"}, []string{"jim"})
	if err != nil || !c.ViaGateway() || c.Env["GITHUB_PERSONAL_ACCESS_TOKEN"] != "op://Dev/GitHub/token" || c.Agents[0] != "jim" {
		t.Fatal(c, err)
	}
	lin, _ := Preset("linear")
	c, _ = FromPreset(lin, map[string]string{"Authorization": "lin_api_x"}, nil)
	if c.Headers["Authorization"] != "Bearer lin_api_x" || !c.ViaGateway() || c.Kind() != "http" {
		t.Fatal(c)
	}
	se, _ := Preset("sentry")
	c, _ = FromPreset(se, map[string]string{"SENTRY_ACCESS_TOKEN": "t", "SENTRY_HOST": "https://sentry.example.com/x"}, nil)
	if c.Env["SENTRY_HOST"] != "sentry.example.com" {
		t.Fatal(c.Env)
	}
	jira, _ := Preset("jira")
	c, _ = FromPreset(jira, map[string]string{"token": "a@b.c:tok"}, nil)
	if c.Kind() != "rest" || !strings.Contains(strings.Join(Missing(c), ";"), "your-domain") {
		t.Fatal(c, Missing(c))
	}
	fs, _ := Preset("filesystem")
	c, _ = FromPreset(fs, nil, nil)
	if c.ViaGateway() || SubstCwd(c.Args, "/w")[2] != "/w" {
		t.Fatal(c)
	}
}

// A keyed stdio server runs behind the gateway: the agent's bridge gets
// the tools, the server gets the key, the answer has it masked, another
// agent's token cannot reach it and a revoked token stops working.
func TestGatewayStdio(t *testing.T) {
	h := testHive(t)
	exe, _ := os.Executable()
	_ = office.SaveConnectors(h, map[string]office.Connector{
		"fake": {Command: exe, Args: []string{"<cwd>"}, Env: map[string]string{"SB_FAKE_MCP": "1", "FAKE_TOKEN": secret, "FAKE_EXPECT": secret}, Secret: []string{"FAKE_TOKEN"}, Agents: []string{"jim"}},
	})
	for _, a := range []string{"jim", "pam"} {
		if _, err := office.AgentToken(h, a); err != nil {
			t.Fatal(err)
		}
	}
	startGateway(t, h)

	s := dial(t, h, "jim", "fake")
	if r := s.call(t, 1, "initialize", map[string]any{"protocolVersion": "2025-06-18"}); r["result"] == nil {
		t.Fatal(text(r))
	}
	r := s.call(t, 2, "tools/call", map[string]any{"name": "whoami", "arguments": map[string]any{}})
	out := text(r)
	if !strings.Contains(out, "match=true") || strings.Contains(out, secret) || strings.Contains(out, base64.StdEncoding.EncodeToString([]byte(secret))) || !strings.Contains(out, "token=***") {
		t.Fatal(out)
	}
	cwd, _ := os.Getwd()
	if !strings.Contains(out, "arg="+cwd) {
		t.Fatalf("<cwd> not replaced: %s", out)
	}

	// pam is not granted.
	if err := Bridge(h, "pam", "fake", strings.NewReader(""), io.Discard); err == nil || !strings.Contains(err.Error(), "not granted") {
		t.Fatalf("pam reached jim's connector: %v", err)
	}
	// A revoked token stops working.
	office.RevokeAgentToken(h, "jim")
	if err := Bridge(h, "jim", "fake", strings.NewReader(""), io.Discard); err == nil {
		t.Fatal("revoked token still works")
	}
	if b, _ := os.ReadFile(LogPath(h)); strings.Contains(string(b), secret) || !strings.Contains(string(b), `"agent":"jim"`) {
		t.Fatalf("gateway log: %s", b)
	}
	if st := Test(h, "fake", 20*time.Second); !st.OK || !strings.Contains(st.Msg, "whoami") {
		t.Fatalf("test: %+v", st)
	}
}

// A remote MCP server: the gateway adds the auth header, keeps the
// session id, reads SSE answers and masks what comes back.
func TestGatewayRemote(t *testing.T) {
	h := testHive(t)
	var sawSession bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+secret {
			w.WriteHeader(401)
			return
		}
		if r.Method == "DELETE" {
			return
		}
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		switch req.Method {
		case "initialize":
			w.Header().Set("Mcp-Session-Id", "sess-1")
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"2025-06-18","capabilities":{}}}`, req.ID)
		case "tools/list":
			sawSession = r.Header.Get("Mcp-Session-Id") == "sess-1" && r.Header.Get("Mcp-Protocol-Version") == "2025-06-18"
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprintf(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/progress\"}\n\ndata: {\"jsonrpc\":\"2.0\",\"id\":%s,\"result\":{\"tools\":[{\"name\":\"echo\"}],\"note\":\"key %s\"}}\n\n", req.ID, secret)
		default:
			w.WriteHeader(202)
		}
	}))
	defer srv.Close()
	_ = office.SaveConnectors(h, map[string]office.Connector{
		"remote": {URL: srv.URL + "/mcp", Type: "http", Headers: map[string]string{"Authorization": "Bearer " + secret}},
		"wrong":  {URL: srv.URL + "/mcp", Type: "http", Headers: map[string]string{"Authorization": "Bearer nope-nope"}},
	})
	_, _ = office.AgentToken(h, "jim")
	startGateway(t, h)
	s := dial(t, h, "jim", "remote")
	if r := s.call(t, 1, "initialize", map[string]any{}); r["result"] == nil {
		t.Fatal(text(r))
	}
	r := s.call(t, 2, "tools/list", map[string]any{})
	if out := text(r); !strings.Contains(out, "echo") || strings.Contains(out, secret) || !sawSession {
		t.Fatalf("%s session=%v", out, sawSession)
	}
	w := dial(t, h, "jim", "wrong")
	if r := w.call(t, 1, "initialize", map[string]any{}); !strings.Contains(text(r), "refused the stored key") {
		t.Fatal(text(r))
	}
	if st := Test(h, "remote", 5*time.Second); !st.OK || !strings.Contains(st.Msg, "echo") {
		t.Fatalf("%+v", st)
	}
}

// The REST broker: the credential is added, reads only by default, more
// methods when allowed, the path stays under the base, other hosts are
// refused, an ungranted agent is refused and the answer is masked.
func TestBroker(t *testing.T) {
	h := testHive(t)
	t.Setenv("SB_TEST_API_TOKEN", secret)
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got = append(got, r.Method+" "+r.URL.RequestURI()+" auth="+r.Header.Get("Authorization")+" cookie="+r.Header.Get("Cookie"))
		fmt.Fprintf(w, "you sent %s; your key is %s; body %s", r.URL.Path, strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), body)
	}))
	defer srv.Close()
	_ = office.SaveConnectors(h, map[string]office.Connector{
		"api":  {Type: "rest", BaseURL: srv.URL + "/api", Auth: "bearer", Token: "env:SB_TEST_API_TOKEN", Agents: []string{"jim"}},
		"rw":   {Type: "rest", BaseURL: srv.URL + "/api", Auth: "bearer", Token: secret, Methods: []string{"POST"}, Agents: []string{"jim"}},
		"gql":  {Type: "rest", BaseURL: srv.URL + "/graphql", Auth: "header", AuthHeader: "Authorization", Token: secret},
		"none": {Type: "rest", BaseURL: srv.URL + "/api", Auth: "bearer", Token: "", Agents: []string{"jim"}},
	})
	b := &Broker{H: h, Log: FileLogger(h)}
	out, err := b.Request("jim", "api", "GET", "/items?state=open", "", map[string]string{"Authorization": "Bearer stolen", "Cookie": "c=1"})
	if err != nil || !strings.Contains(out, "HTTP 200") || !strings.Contains(out, "you sent /api/items") || strings.Contains(out, secret) || !strings.Contains(out, "your key is ***") {
		t.Fatal(out, err)
	}
	if !strings.Contains(got[0], "auth=Bearer "+secret) || !strings.HasSuffix(got[0], "cookie=") || !strings.Contains(got[0], "?state=open") {
		t.Fatal(got)
	}
	if _, err := b.Request("jim", "api", "POST", "/items", `{"a":1}`, nil); err == nil || !strings.Contains(err.Error(), "not allowed") {
		t.Fatal("POST on a read-only integration:", err)
	}
	if out, err := b.Request("jim", "rw", "POST", "/items", `{"a":1}`, nil); err != nil || !strings.Contains(out, `body {"a":1}`) {
		t.Fatal(out, err)
	}
	if _, err := b.Request("jim", "rw", "DELETE", "/items/1", "", nil); err == nil {
		t.Fatal("DELETE allowed")
	}
	// GraphQL: a query reads, a mutation writes.
	if _, err := b.Request("jim", "gql", "POST", "", `{"query":"{ viewer { id } }"}`, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Request("jim", "gql", "POST", "", `{"query":"mutation { x }"}`, nil); err == nil {
		t.Fatal("mutation allowed read-only")
	}
	for _, p := range []string{"../secret", "/%2e%2e/x", "https://evil.example.com/x", "//evil.example.com/x"} {
		if _, err := b.Request("jim", "api", "GET", p, "", nil); err == nil {
			t.Errorf("path %q allowed", p)
		}
	}
	if _, err := b.Request("pam", "api", "GET", "/items", "", nil); err == nil || !strings.Contains(err.Error(), "not granted") {
		t.Fatal("pam used jim's integration:", err)
	}
	if _, err := b.Request("jim", "none", "GET", "/items", "", nil); err == nil {
		t.Fatal("no credential, still sent")
	}
	if b, _ := os.ReadFile(LogPath(h)); strings.Contains(string(b), secret) || strings.Contains(string(b), "state=open") || !strings.Contains(string(b), `"allowed":false`) {
		t.Fatalf("log: %s", b)
	}
	// Through the gateway, as an MCP tool.
	_, _ = office.AgentToken(h, "jim")
	startGateway(t, h)
	s := dial(t, h, "jim", office.IntegrationsID)
	r := s.call(t, 1, "tools/call", map[string]any{"name": "integration_list", "arguments": map[string]any{}})
	if out := text(r); !strings.Contains(out, "- api:") || !strings.Contains(out, "- gql:") {
		t.Fatal(out)
	}
	r = s.call(t, 2, "tools/call", map[string]any{"name": "integration_request", "arguments": map[string]any{"integration": "api", "path": "/x"}})
	if out := text(r); !strings.Contains(out, "HTTP 200") || strings.Contains(out, secret) {
		t.Fatal(out)
	}
	if st := Test(h, "api", 5*time.Second); !st.OK {
		t.Fatalf("%+v", st)
	}
}

func saveFake(t *testing.T, h *hive.Hive) {
	t.Helper()
	exe, _ := os.Executable()
	if err := office.SaveConnectors(h, map[string]office.Connector{
		"fake": {Command: exe, Env: map[string]string{"SB_FAKE_MCP": "1", "FAKE_TOKEN": secret}, Secret: []string{"FAKE_TOKEN"}, Agents: []string{"jim"}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := office.AgentToken(h, "jim"); err != nil {
		t.Fatal(err)
	}
}

// A CLI keeps its bridge for the whole session. A gateway that crashed took
// the connector's tools away until the agent was restarted, and nothing
// started it again.
func TestBridgeOutlivesTheGateway(t *testing.T) {
	h := testHive(t)
	saveFake(t, h)
	ln, err := Listen(h)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var conns []net.Conn
	g := &Gateway{H: h}
	go g.Serve(trackListener{ln, &mu, &conns})
	s := dial(t, h, "jim", "fake")
	s.call(t, 1, "initialize", map[string]any{"protocolVersion": "2025-06-18"})
	fmt.Fprintln(s.in, `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	if m := s.call(t, 2, "tools/list", nil); m["result"] == nil {
		t.Fatal(m)
	}
	ln.Close() // the gateway dies
	mu.Lock()
	for _, c := range conns {
		c.Close()
	}
	mu.Unlock()
	WakeGateway = func(h *hive.Hive) { startGateway(t, h) }
	defer func() { WakeGateway = nil }()
	// A call that meets the dying connection says so; the next one works.
	for id := 3; ; id++ {
		m := s.call(t, id, "tools/list", nil)
		if m["result"] != nil {
			break
		}
		if id > 4 {
			t.Fatalf("never came back: %v", m)
		}
	}
}

type trackListener struct {
	net.Listener
	mu    *sync.Mutex
	conns *[]net.Conn
}

func (l trackListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err == nil {
		l.mu.Lock()
		*l.conns = append(*l.conns, c)
		l.mu.Unlock()
	}
	return c, err
}

// A revoked grant stopped new connections only: the one a running CLI held
// kept working.
func TestRevokeEndsAnOpenSession(t *testing.T) {
	h := testHive(t)
	saveFake(t, h)
	startGateway(t, h)
	s := dial(t, h, "jim", "fake")
	s.call(t, 1, "initialize", map[string]any{"protocolVersion": "2025-06-18"})
	m, _ := office.LoadConnectors(h)
	c := m["fake"]
	c.Agents = []string{"-"}
	m["fake"] = c
	if err := office.SaveConnectors(h, m); err != nil {
		t.Fatal(err)
	}
	if r := s.call(t, 2, "tools/list", nil); !strings.Contains(fmt.Sprint(r["error"]), "no longer granted") {
		t.Fatalf("the call after the revoke: %v", r)
	}
	if r := s.call(t, 3, "tools/list", nil); r["error"] == nil {
		t.Fatalf("a later call: %v", r)
	}
}

// Bitbucket Data Center: a pasted address is made ready for a path, the
// token is a bearer one, and the probes ask its own REST API.
func TestBitbucketPresets(t *testing.T) {
	mcp, _ := Preset("bitbucket")
	if _, err := FromPreset(mcp, map[string]string{"BITBUCKET_TOKEN": "x"}, nil); err == nil {
		t.Fatal("no URL, yet it was made")
	}
	for in, want := range map[string]string{
		"https://bb.example.com/":     "https://bb.example.com",
		"bb.example.com/bitbucket/":   "https://bb.example.com/bitbucket",
		"env:BB_URL":                  "env:BB_URL",
		"http://bb.example.com:7990/": "http://bb.example.com:7990",
	} {
		c, err := FromPreset(mcp, map[string]string{"BITBUCKET_URL": in, "BITBUCKET_TOKEN": "op://Dev/bb/token"}, []string{"jim"})
		if err != nil || c.Env["BITBUCKET_URL"] != want || !c.ViaGateway() {
			t.Fatalf("%s: %+v %v", in, c, err)
		}
	}
	u, hdr, _ := presetProbe(office.Connector{Preset: "bitbucket"}, &Resolved{Env: map[string]string{"BITBUCKET_URL": "https://bb.example.com/bitbucket", "BITBUCKET_TOKEN": "tok"}})
	if u != "https://bb.example.com/bitbucket/rest/api/1.0/projects?limit=1" || hdr["Authorization"] != "Bearer tok" {
		t.Fatalf("probe %q %v", u, hdr)
	}
	for tool, read := range map[string]bool{"list_pull_requests": true, "get_diff": true, "browse_repository": true, "search": true,
		"merge_pull_request": false, "approve_pull_request": false, "delete_branch": false, "add_comment": false} {
		if IsReadTool("bitbucket", tool, hints{}) != read {
			t.Errorf("%s: read-only should be %v", tool, read)
		}
	}

	rest, _ := Preset("bitbucket-api")
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.URL.RequestURI()
		if r.Header.Get("Authorization") != "Bearer good" {
			w.WriteHeader(401)
			return
		}
		w.Write([]byte(`{"values":[],"isLastPage":true}`))
	}))
	defer srv.Close()
	c, err := FromPreset(rest, map[string]string{"base_url": srv.URL + "/rest/api/1.0/", "token": "good"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if st := testRest(c, &Resolved{Token: "good"}); !st.OK || got != "/rest/api/1.0/projects?limit=1" {
		t.Fatalf("%+v %s", st, got)
	}
	if st := testRest(c, &Resolved{Token: "bad"}); st.OK || !strings.Contains(st.Msg, "refused") {
		t.Fatalf("%+v", st)
	}
}
