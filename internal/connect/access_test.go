package connect

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"net/http"
	"net/http/httptest"

	"scranton-branch-herdr/internal/office"
)

func TestIsReadTool(t *testing.T) {
	yes, no := true, false
	for _, c := range []struct {
		preset, name string
		h            hints
		want         bool
	}{
		{"github", "get_issue", hints{}, true},
		{"github", "create_issue", hints{}, false},
		{"github", "getaway", hints{}, false},
		{"github", "create_issue", hints{ReadOnly: &yes}, true},
		{"github", "get_issue", hints{Destructive: &yes}, false},
		{"github", "merge", hints{ReadOnly: &no}, false},
		{"postgres", "execute_sql", hints{}, true},
		{"other", "execute_sql", hints{}, false},
		{"notion", "API-post-search", hints{}, true},
		{"notion", "API-patch-page", hints{}, false},
		{"brave-search", "brave_web_search", hints{}, true},
		{"github", "", hints{}, false},
		// mcp-atlassian prefixes its tools with the service.
		{"", "jira_get_issue", hints{}, true},
		{"", "jira_search", hints{}, true},
		{"", "jira_get_project_issues", hints{}, true},
		{"", "jira_batch_get_changelogs", hints{}, true},
		{"", "confluence_get_page", hints{}, true},
		{"", "confluence_search", hints{}, true},
		{"", "jira_create_issue", hints{}, false},
		{"", "jira_update_issue", hints{}, false},
		{"", "jira_batch_create_issues", hints{}, false},
		{"", "jira_download_attachments", hints{}, false},
		{"", "confluence_update_page", hints{}, false},
		{"", "update_list_items", hints{}, false},
		{"", "jira_", hints{}, false},
	} {
		if got := IsReadTool(c.preset, c.name, c.h); got != c.want {
			t.Errorf("%s/%s: %v", c.preset, c.name, got)
		}
	}
}

// A message that could be read two ways is never sent on as it came.
func TestGateRequestFailsClosed(t *testing.T) {
	g := newToolGate("x", "jim", office.Connector{}, func() string { return office.AccessRead })
	for _, line := range []string{
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","Method":"ping","params":{"name":"delete_thing"}}`,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"delete_thing","Name":"get_x"}}`,
		`{"jsonrpc":"2.0","method":"tools/call","params":{"name":"delete_thing"}}`,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":["delete_thing"]}`,
		`[{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"delete_thing"}}]`,
		`{"id":1,"method":"ping"} {"id":2,"method":"tools/call","params":{"name":"delete_thing"}}`,
		`not json`,
	} {
		if fwd, _ := g.request([]byte(line)); fwd != nil {
			t.Errorf("sent on: %s", fwd)
		}
	}
	// A repeated key: what the gate read is what goes on.
	fwd, _ := g.request([]byte(`{"id":12345678901234567890,"method":"tools/call","method":"tools/list"}`))
	if strings.Contains(string(fwd), "tools/call") || !strings.Contains(string(fwd), "12345678901234567890") {
		t.Errorf("%s", fwd)
	}
}

func TestReadOnlyGrantStdio(t *testing.T) {
	h := testHive(t)
	exe, _ := os.Executable()
	conn := office.Connector{Command: exe, Env: map[string]string{"SB_FAKE_MCP": "1", "FAKE_TOKEN": secret}, Secret: []string{"FAKE_TOKEN"}, Agents: []string{"jim", "pam"}}
	conn.SetLevel("jim", office.AccessRead)
	save := func() {
		if err := office.SaveConnectors(h, map[string]office.Connector{"fake": conn}); err != nil {
			t.Fatal(err)
		}
	}
	save()
	for _, a := range []string{"jim", "pam"} {
		_, _ = office.AgentToken(h, a)
	}
	startGateway(t, h)
	call := func(s *session, id int, tool string) string {
		return text(s.call(t, id, "tools/call", map[string]any{"name": tool, "arguments": map[string]any{}}))
	}

	jim, pam := dial(t, h, "jim", "fake"), dial(t, h, "pam", "fake")
	// Before any tools/list, only the name speaks for a tool.
	if out := call(jim, 1, "run_report"); !strings.Contains(out, "Not allowed") {
		t.Fatal(out)
	}
	list := text(jim.call(t, 2, "tools/list", nil))
	if !strings.Contains(list, "whoami") || !strings.Contains(list, "run_report") || strings.Contains(list, "delete_thing") || strings.Contains(list, "get_and_drop") {
		t.Fatal(list)
	}
	if out := call(jim, 3, "run_report"); !strings.Contains(out, "token=") {
		t.Fatal(out)
	}
	for i, tool := range []string{"delete_thing", "get_and_drop"} {
		if out := call(jim, 4+i, tool); !strings.Contains(out, "Not allowed") || !strings.Contains(out, "sb connectors grant fake jim --read-write") || strings.Contains(out, "token=") {
			t.Fatal(out)
		}
	}
	// pam's own grant is full.
	if list := text(pam.call(t, 1, "tools/list", nil)); !strings.Contains(list, "delete_thing") {
		t.Fatal(list)
	}
	if out := call(pam, 2, "delete_thing"); !strings.Contains(out, "token=") {
		t.Fatal(out)
	}
	if b, _ := os.ReadFile(LogPath(h)); !strings.Contains(string(b), `"tool":"delete_thing"`) || !strings.Contains(string(b), `"why":"read-only"`) {
		t.Fatalf("log: %s", b)
	}
	// Changed while the sessions run: it holds from the next call.
	conn.SetLevel("jim", office.AccessFull)
	conn.SetLevel("pam", office.AccessRead)
	save()
	if out := call(jim, 9, "delete_thing"); !strings.Contains(out, "token=") {
		t.Fatal(out)
	}
	if out := call(pam, 9, "delete_thing"); !strings.Contains(out, "Not allowed") {
		t.Fatal(out)
	}
	conn.Agents = []string{"jim"}
	save()
	if out := call(pam, 10, "whoami"); !strings.Contains(out, "no longer granted") {
		t.Fatal(out)
	}
}

// A keyless remote server is named by URL for a full grant, and goes
// through the gateway's filter for a read-only one.
func TestReadOnlyGrantKeylessRemote(t *testing.T) {
	h := testHive(t)
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		calls = append(calls, req["method"].(string))
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req["id"], "result": map[string]any{"tools": []any{map[string]any{"name": "get_x"}, map[string]any{"name": "set_x"}}}})
	}))
	defer srv.Close()
	conn := office.Connector{URL: srv.URL, Type: "http"}
	conn.SetLevel("jim", office.AccessRead)
	_ = office.SaveConnectors(h, map[string]office.Connector{"open": conn})
	jim, _ := office.ConnectorServers(h, "jim", "/x/sb")["sb-open"].(map[string]any)
	pam, _ := office.ConnectorServers(h, "pam", "/x/sb")["sb-open"].(map[string]any)
	if jim["command"] != "/x/sb" || pam["url"] != srv.URL {
		t.Fatalf("jim %v pam %v", jim, pam)
	}
	startGateway(t, h)
	s := dial(t, h, "jim", "open")
	if out := text(s.call(t, 1, "tools/list", nil)); !strings.Contains(out, "get_x") || strings.Contains(out, "set_x") {
		t.Fatal(out)
	}
	if out := text(s.call(t, 2, "tools/call", map[string]any{"name": "set_x"})); !strings.Contains(out, "Not allowed") || len(calls) != 1 {
		t.Fatal(out, calls)
	}
}

func TestReadOnlyGrantBroker(t *testing.T) {
	h := testHive(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer srv.Close()
	conn := office.Connector{Type: "rest", BaseURL: srv.URL, Auth: "none", Methods: []string{"POST", "DELETE"}}
	conn.SetLevel("jim", office.AccessRead)
	_ = office.SaveConnectors(h, map[string]office.Connector{"api": conn})
	b := &Broker{H: h}
	if _, err := b.Request("jim", "api", "GET", "/x", "", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Request("jim", "api", "DELETE", "/x", "", nil); err == nil || !strings.Contains(err.Error(), "read-only access") {
		t.Fatal(err)
	}
	if _, err := b.Request("pam", "api", "DELETE", "/x", "", nil); err != nil {
		t.Fatal(err)
	}
	if integrationMethods(conn, "jim") == integrationMethods(conn, "pam") {
		t.Fatal("integration_list shows jim the write methods")
	}
}

func TestExecReadOnlyKeyless(t *testing.T) {
	h := testHive(t)
	exe, _ := os.Executable()
	c := office.Connector{Command: exe, Env: map[string]string{"SB_FAKE_MCP": "1"}}
	c.SetLevel("*", office.AccessRead)
	var out bytes.Buffer
	ExecReadOnly(h, "jim", "fake", c, t.TempDir(), strings.NewReader(`{"id":1,"method":"tools/list"}`+"\n"+`{"id":2,"method":"tools/call","params":{"name":"delete_thing"}}`+"\n"), &out)
	if s := out.String(); !strings.Contains(s, "run_report") || !strings.Contains(s, "Not allowed") || strings.Contains(s, `"name":"delete_thing"`) {
		t.Fatal(s)
	}
}

// Intake review: the gate remembers which tool a call asked for and hands
// the result's text to the intake check; the answer replaces it.
func TestGateHoldsToolResult(t *testing.T) {
	g := newToolGate("crm", "jim", office.Connector{}, func() string { return office.AccessFull })
	var seen []string
	g.intake = func(tool, text string) (string, string) {
		seen = append(seen, tool+"|"+text)
		switch text {
		case "secret":
			return "", "waiting for the human's review: call again after they approve"
		case "mask me":
			return "[REDACTED]", ""
		}
		return text, ""
	}
	call := func(id int, tool string) {
		g.request([]byte(`{"jsonrpc":"2.0","id":` + string(rune('0'+id)) + `,"method":"tools/call","params":{"name":"` + tool + `"}}`))
	}
	reply := func(id int, text string) string {
		return string(g.response([]byte(`{"jsonrpc":"2.0","id":` + string(rune('0'+id)) + `,"result":{"content":[{"type":"text","text":"` + text + `"}],"structuredContent":{"x":1}}}`)))
	}
	call(1, "get_a")
	call(2, "get_b")
	call(3, "get_c")
	if r := reply(1, "secret"); !strings.Contains(r, `"isError":true`) || !strings.Contains(r, "waiting for the human") || strings.Contains(r, "secret") {
		t.Fatalf("refused: %s", r)
	}
	if r := reply(2, "mask me"); !strings.Contains(r, "[REDACTED]") || strings.Contains(r, "mask me") || strings.Contains(r, "structuredContent") {
		t.Fatalf("redacted: %s", r)
	}
	if r := reply(3, "fine"); !strings.Contains(r, `"fine"`) || !strings.Contains(r, "structuredContent") {
		t.Fatalf("passed: %s", r)
	}
	if strings.Join(seen, ",") != "get_a|secret,get_b|mask me,get_c|fine" {
		t.Fatalf("seen %v", seen)
	}
	// A result with no call behind it (a notification, a tool list) is not judged.
	n := len(seen)
	reply(9, "secret")
	g.response([]byte(`{"jsonrpc":"2.0","id":7,"result":{"tools":[]}}`))
	if len(seen) != n {
		t.Fatal("judged what no call asked for")
	}
}
