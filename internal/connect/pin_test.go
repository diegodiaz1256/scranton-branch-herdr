package connect

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

func TestPackageOf(t *testing.T) {
	for _, c := range []struct{ cmd, name, version, pinned string }{
		{"npx -y @upstash/context7-mcp", "@upstash/context7-mcp", "", "npx -y @upstash/context7-mcp@1.2.3"},
		{"npx -y @playwright/mcp@latest --headless", "@playwright/mcp", "latest", "npx -y @playwright/mcp@1.2.3 --headless"},
		{"npx -y server-fs@0.4.0 -p 80", "server-fs", "0.4.0", "npx -y server-fs@1.2.3 -p 80"},
		{"npx --package=@a/b@2.0.0 b", "@a/b", "2.0.0", "npx --package=@a/b@1.2.3 b"},
		{"npx --package @a/b b", "@a/b", "", "npx --package @a/b@1.2.3 b"},
		{"uvx mcp-server-git --repository <cwd>", "mcp-server-git", "", "uvx mcp-server-git@1.2.3 --repository <cwd>"},
		{"uvx --python 3.12 mcp-atlassian", "mcp-atlassian", "", "uvx --python 3.12 mcp-atlassian@1.2.3"},
		{"uvx --from pkg[x]==1.0 tool", "pkg[x]", "1.0", "uvx --from pkg[x]==1.2.3 tool"},
	} {
		f := strings.Fields(c.cmd)
		in := office.Connector{Command: f[0], Args: f[1:]}
		p, ok := PackageOf(in)
		if !ok || p.Name != c.name || p.Version != c.version {
			t.Fatalf("%s: %+v %v", c.cmd, p, ok)
		}
		out, err := WithVersion(in, "1.2.3")
		if got := out.Command + " " + strings.Join(out.Args, " "); err != nil || got != c.pinned {
			t.Fatalf("%s: %s %v", c.cmd, got, err)
		}
		if strings.Join(in.Args, " ") != strings.Join(f[1:], " ") {
			t.Fatal("changed the caller's args")
		}
	}
	for _, cmd := range []string{"node server.js", "npx -y", "npx -y ./local", "uvx git+https://x/y", "npx -y https://x/y.tgz"} {
		f := strings.Fields(cmd)
		if p, ok := PackageOf(office.Connector{Command: f[0], Args: f[1:]}); ok {
			t.Fatalf("%s: %+v", cmd, p)
		}
	}
	// Every catalog entry that runs a package can be pinned.
	for _, p := range Catalog {
		if p.Command == "npx" || p.Command == "uvx" {
			if _, err := WithVersion(office.Connector{Command: p.Command, Args: p.Args}, "1.0.0"); err != nil {
				t.Fatal(p.ID, err)
			}
		}
	}
	for _, c := range [][3]string{{"1.2.3", "1.4.0", ""}, {"1.2.3", "2.0.0", "major"}, {"0.4.1", "0.5.0", "major"}, {"0.4.1", "0.4.9", ""}, {"2.0.0", "1.9.9", "older"}, {"2025.1.2", "2025.4.1", ""}} {
		if got := VersionJump(c[0], c[1]); got != c[2] {
			t.Fatalf("%v: %q", c, got)
		}
	}
}

func TestLatestPyPI(t *testing.T) {
	t.Setenv("UV_DEFAULT_INDEX", "")
	t.Setenv("UV_INDEX_URL", "")
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/mcp-atlassian/json" {
			w.WriteHeader(404)
			return
		}
		_, _ = w.Write([]byte(`{"info":{"version":"0.24.10"}}`))
	}))
	defer s.Close()
	old := PyPIURL
	PyPIURL = s.URL + "/"
	defer func() { PyPIURL = old }()
	if v, err := Latest(Package{Runner: "uvx", Name: "mcp-atlassian"}, 5*time.Second); err != nil || v != "0.24.10" {
		t.Fatal(v, err)
	}
	if _, err := Latest(Package{Runner: "uvx", Name: "nope"}, 5*time.Second); err == nil {
		t.Fatal("404")
	}
}

func TestConnectorTools(t *testing.T) {
	t.Setenv("SB_HOME", t.TempDir())
	h, err := hive.Open(filepath.Join(t.TempDir(), "hive"))
	if err != nil {
		t.Fatal(err)
	}
	gl := office.Connector{Preset: "gitlab", Command: "npx", Args: []string{"x"}, Env: map[string]string{"GITLAB_PERSONAL_ACCESS_TOKEN": "glpat-supersecret", "GITLAB_PERMISSION_MODE": "readonly"}}
	gl.SetAgents([]string{"jim"})
	gl.SetLevel("jim", office.AccessRead)
	sl := office.Connector{Preset: "slack", Command: "npx", Args: []string{"y"}}
	sl.SetAgents([]string{"pam"})
	if err := office.SaveConnectors(h, map[string]office.Connector{"gitlab": gl, "slack": sl}); err != nil {
		t.Fatal(err)
	}
	g := newToolGate("gitlab", "jim", gl, func() string { return office.AccessRead })
	g.seen = func(l []ToolSeen) { saveSeen(h, "gitlab", l) }
	out := string(g.response([]byte(`{"jsonrpc":"2.0","id":2,"result":{"tools":[{"name":"get_issue"},{"name":"create_issue"},{"name":"discover_tools"}]}}`)))
	if strings.Contains(out, "create_issue") || !strings.Contains(out, "discover_tools") {
		t.Fatal(out)
	}
	// The handshake says the grant is read-only, and keeps the server's own text.
	var hi struct {
		Result struct{ Instructions string }
	}
	_ = json.Unmarshal(g.response([]byte(`{"jsonrpc":"2.0","id":1,"result":{"serverInfo":{"name":"x"},"instructions":"Be nice.","capabilities":{"tools":{}}}}`)), &hi)
	if !strings.HasPrefix(hi.Result.Instructions, "Be nice.") || !strings.Contains(hi.Result.Instructions, "sb connectors grant gitlab jim --read-write") {
		t.Fatalf("%q", hi.Result.Instructions)
	}
	text, err := ConnectorTools(h, "jim")
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{"read-only grant, 2 tool(s)", "exist, not listed to you: create_issue", "sb connectors grant gitlab jim --read-write", "GITLAB_PERMISSION_MODE=readonly", "GITLAB_TOOLSETS=core,pipelines", "slack (Slack): exists, not given to you"} {
		if !strings.Contains(text, w) {
			t.Fatalf("no %q in\n%s", w, text)
		}
	}
	if strings.Contains(text, "supersecret") {
		t.Fatal("a key went out")
	}
}
