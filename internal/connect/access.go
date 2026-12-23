package connect

// Read-only grants (connectionAccess.ts, mcpGateway.ts shapeToolList). A
// grant gives an agent a connector in full or read-only
// (office.Connector.Access). With a read-only one the agent's tools/list
// shows only tools that look, and a call to any other never reaches the
// server. Fail closed: a tool counts as read-only only when its server says
// so or its name does.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"sync"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

// hints are the annotations a server declares for a tool.
type hints struct {
	ReadOnly    *bool `json:"readOnlyHint"`
	Destructive *bool `json:"destructiveHint"`
}

// readName: names that only fetch, shared by every service's server.
var readName = regexp.MustCompile(`(?i)^(get|list|search|read|describe|explain|find|view|fetch|whoami|retrieve)([_-]|$)`)

// readTools: per preset, read-only tools that do not follow the name rule.
var readTools = map[string]*regexp.Regexp{
	// postgres-mcp runs with --access-mode=restricted: execute_sql only reads there.
	"postgres":     regexp.MustCompile(`(?i)^(execute_sql|explain_query|analyze_[a-z_]+|list_[a-z_]+|get_[a-z_]+)$`),
	"brave-search": regexp.MustCompile(`(?i)^brave_(web|local|news|image|video)_search$`),
	// They list and open the server's other toolsets for the session; every
	// tool that appears goes through the same check.
	"gitlab":    regexp.MustCompile(`^(discover_tools|help)$`),
	"bitbucket": regexp.MustCompile(`(?i)^browse_repository$`),
	// Notion's server names its tools API-<verb>-…
	"notion": regexp.MustCompile(`(?i)^API-(get|retrieve|query|list|post-search)([_-]|$)`),
}

// serviceTool: servers that prefix every tool with their service's name
// (mcp-atlassian: jira_get_issue, confluence_search). Only these known
// prefixes come off: any first word would make update_list_items a read.
var serviceTool = regexp.MustCompile(`(?i)^(jira|confluence)_(.+)$`)

// serviceRead: their read-only tools that the name rule misses.
// jira_download_attachments is not one: it writes files where told.
var serviceRead = regexp.MustCompile(`(?i)^batch_get_[a-z_]+$`)

// IsReadTool: does this tool only look (isReadTool)?
func IsReadTool(preset, name string, h hints) bool {
	if h.Destructive != nil && *h.Destructive {
		return false
	}
	if h.ReadOnly != nil && *h.ReadOnly {
		return true
	}
	re := readTools[preset]
	if readName.MatchString(name) || (re != nil && re.MatchString(name)) {
		return true
	}
	if m := serviceTool.FindStringSubmatch(name); m != nil {
		return readName.MatchString(m[2]) || serviceRead.MatchString(m[2])
	}
	return false
}

// toolGate stands between one agent's MCP client and one server.
type toolGate struct {
	granted           func() bool // checked before every message; false ends the session
	id, preset, agent string
	level             func() string     // the grant's level, read on every call
	refused           func(tool string) // told about refused calls (the log)
	mu                sync.Mutex
	hints             map[string]hints
	// intake, when set, judges the text of a tool call's result (intake
	// review): the text to hand on, or a message to give the agent instead.
	intake func(tool, text string) (out, msg string)
	seen   func([]ToolSeen)  // told of the server's full tool list
	calls  map[string]string // request id -> tool, for calls awaiting a result
}

// open: does the agent still hold the grant? (nil granted: always)
func (t *toolGate) open() bool { return t.granted == nil || t.granted() }

func newToolGate(id, agent string, c office.Connector, level func() string) *toolGate {
	return &toolGate{id: id, preset: orStr(c.Preset, id), agent: agent, level: level, hints: map[string]hints{}}
}

// decodeObject reads one JSON object keeping its numbers and the exact case
// of its keys (encoding/json matches struct fields in any case, so a second
// "Method" key could hide a call from a struct).
func decodeObject(line []byte) (map[string]any, bool) {
	d := json.NewDecoder(bytes.NewReader(line))
	d.UseNumber()
	var m map[string]any
	if d.Decode(&m) != nil || m == nil {
		return nil, false
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, false // more than one value on the line
	}
	return m, true
}

// request checks one line from the agent: what to send on to the server
// (nil: nothing) and what to answer the agent (nil: nothing).
func (t *toolGate) request(line []byte) (forward, answer []byte) {
	t.track(line)
	level := t.level()
	if level == office.AccessFull {
		return line, nil
	}
	fail := func(id any, code int, msg string) []byte {
		b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": code, "message": msg}})
		return b
	}
	m, ok := decodeObject(line)
	if !ok {
		return nil, fail(nil, -32600, t.id+": one JSON-RPC message per line, please (no batches)")
	}
	if m["method"] == "tools/call" {
		p, _ := m["params"].(map[string]any)
		name, _ := p["name"].(string)
		t.mu.Lock()
		h := t.hints[name]
		t.mu.Unlock()
		if level != office.AccessRead || !IsReadTool(t.preset, name, h) {
			if t.refused != nil {
				t.refused(name)
			}
			id, isReq := m["id"]
			if !isReq || id == nil {
				return nil, nil
			}
			why := fmt.Sprintf("Not allowed: you have read-only access to %s, and %q may change things. Ask the human to allow it (sb connectors grant %s %s --read-write).", t.id, name, t.id, t.agent)
			if level != office.AccessRead {
				why = fmt.Sprintf("Not allowed: %s is no longer granted to you. Ask the human.", t.id)
			}
			b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"isError": true,
				"content": []any{map[string]any{"type": "text", "text": why}}}})
			return nil, b
		}
	}
	// What was checked is what goes on: never the raw bytes, which another
	// parser could read another way.
	b, err := json.Marshal(m)
	if err != nil {
		return nil, fail(m["id"], -32600, "bad message")
	}
	return b, nil
}

// response shapes one line from the server: a tool list loses the tools the
// grant forbids, and the tools' annotations are remembered.
func (t *toolGate) response(line []byte) []byte {
	if t.intake != nil {
		if line = t.holdResult(line); line == nil {
			return nil
		}
	}
	if !bytes.Contains(line, []byte(`"tools"`)) && !bytes.Contains(line, []byte(`"serverInfo"`)) {
		return line
	}
	m, ok := decodeObject(line)
	if !ok {
		return line
	}
	res, _ := m["result"].(map[string]any)
	if _, hello := res["serverInfo"].(map[string]any); hello && t.level() == office.AccessRead {
		// The handshake: say that there is more than it will list.
		was, _ := res["instructions"].(string)
		res["instructions"] = strings.TrimSpace(was + "\n\n" + readOnlyNote(t.id, t.agent))
		if b, err := json.Marshal(m); err == nil {
			return b
		}
		return line
	}
	tools, ok := res["tools"].([]any)
	if !ok {
		return line
	}
	level := t.level()
	keep := []any{}
	var list []ToolSeen
	for _, x := range tools {
		tool, _ := x.(map[string]any)
		name, _ := tool["name"].(string)
		var h hints
		if a, ok := tool["annotations"]; ok {
			b, _ := json.Marshal(a)
			_ = json.Unmarshal(b, &h)
		}
		t.mu.Lock()
		t.hints[name] = h
		t.mu.Unlock()
		read := IsReadTool(t.preset, name, h)
		list = append(list, ToolSeen{name, read})
		if level == office.AccessRead && read {
			keep = append(keep, x)
		}
	}
	if t.seen != nil {
		t.seen(list)
	}
	if level == office.AccessFull {
		return line
	}
	res["tools"] = keep
	b, err := json.Marshal(m)
	if err != nil {
		return nil
	}
	return b
}

// liveLevel reads the agent's level from the office's list on every call,
// so a changed grant holds at once, also in a running session.
func liveLevel(h *hive.Hive, agent, id string) func() string {
	return func() string {
		m, err := office.LoadConnectors(h)
		if err != nil {
			return office.AccessNone
		}
		c, ok := m[id]
		if !ok {
			return office.AccessNone
		}
		return c.Level(agent)
	}
}

// ExecReadOnly runs a keyless stdio server for an agent whose grant is
// read-only, as its own child (inside its sandbox), through the gate. There
// is no key to protect here: an agent with a shell could start the same
// server itself, so this keeps its tools honest rather than fencing it.
func ExecReadOnly(h *hive.Hive, agent, id string, c office.Connector, cwd string, in io.Reader, out io.Writer) {
	gate := newToolGate(id, agent, c, func() string { return c.Level(agent) })
	env := append(os.Environ(), office.ConnectorTLSEnv(h)...)
	for k, v := range c.Env {
		env = append(env, k+"="+v)
	}
	g := &Gateway{H: h}
	g.serveStdio(id, c, &Resolved{}, env, cwd, gate, in, out, nil)
}

// readOnlyMethods: what the broker tells a read-only agent it may do.
const readOnlyMethods = "GET (+ POST searches/GraphQL queries)"

// integrationMethods: the methods one agent may use on a REST connector.
func integrationMethods(c office.Connector, agent string) string {
	if len(c.Methods) == 0 || c.Level(agent) != office.AccessFull {
		return readOnlyMethods
	}
	return "GET, " + strings.Join(c.Methods, ", ")
}

// track remembers which tool a tools/call request asks for (by request id),
// so the result can be held by name when an intake rule says so.
func (t *toolGate) track(line []byte) {
	if t.intake == nil || !bytes.Contains(line, []byte(`"tools/call"`)) {
		return
	}
	m, ok := decodeObject(line)
	if !ok || m["method"] != "tools/call" || m["id"] == nil {
		return
	}
	p, _ := m["params"].(map[string]any)
	name, _ := p["name"].(string)
	id, _ := json.Marshal(m["id"])
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.calls == nil {
		t.calls = map[string]string{}
	}
	if len(t.calls) > 256 { // a client that never reads: do not grow forever
		t.calls = map[string]string{}
	}
	t.calls[string(id)] = name
}

// holdResult passes a tool call's result through the intake check. It may
// wait for the human (bounded by the check itself).
func (t *toolGate) holdResult(line []byte) []byte {
	if !bytes.Contains(line, []byte(`"result"`)) {
		return line
	}
	m, ok := decodeObject(line)
	if !ok || m["id"] == nil {
		return line
	}
	id, _ := json.Marshal(m["id"])
	t.mu.Lock()
	tool, ok := t.calls[string(id)]
	delete(t.calls, string(id))
	t.mu.Unlock()
	res, _ := m["result"].(map[string]any)
	if !ok || res == nil {
		return line
	}
	content, _ := res["content"].([]any)
	var texts []string
	for _, c := range content {
		if cm, _ := c.(map[string]any); cm != nil && cm["type"] == "text" {
			if s, _ := cm["text"].(string); s != "" {
				texts = append(texts, s)
			}
		}
	}
	if len(texts) == 0 {
		return line
	}
	joined := strings.Join(texts, "\n")
	out, msg := t.intake(tool, joined)
	switch {
	case msg != "":
		res = map[string]any{"isError": true, "content": []any{map[string]any{"type": "text", "text": msg}}}
	case out == joined:
		return line
	default:
		// Released changed (redacted or edited): one text part, and no
		// structured copy of the original.
		delete(res, "structuredContent")
		res["content"] = []any{map[string]any{"type": "text", "text": out}}
	}
	m["result"] = res
	b, err := json.Marshal(m)
	if err != nil {
		return nil
	}
	return b
}
