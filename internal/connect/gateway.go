package connect

// The office's MCP gateway (mcpGateway.ts), one process per office,
// started by sb outside every sandbox and listening on a unix socket
// (office.GatewaySocket). An agent's MCP config runs
// `sb connector-exec <id>`, which dials the socket, presents the agent's
// token and the connector id, then pipes MCP JSON lines both ways:
//
//   - a keyed stdio server: the gateway starts it with its secrets in the
//     server's own environment (never the agent's), one process per
//     connection, killed with its whole group when the agent hangs up;
//   - a remote server with auth headers: the gateway POSTs each message
//     to the real URL with the headers added (JSON or SSE answers);
//   - @integrations: the REST broker as an MCP server
//     (integration_list, integration_request).
//
// What the server sends back has every secret value masked. The grant is
// checked live on every connection: a token reaches only the connectors
// granted to its agent, and a revoked grant or a fired agent's deleted
// token stops working at once. A read-only grant is checked on every tool
// call (access.go).

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/mcp"
	"scranton-branch-herdr/internal/office"
	"scranton-branch-herdr/internal/policy"
)

// hello is the bridge's first line.
type hello struct {
	Token     string `json:"token"`
	Connector string `json:"connector"`
	Cwd       string `json:"cwd,omitempty"`
}

// Gateway serves one office.
type Gateway struct {
	H   *hive.Hive
	Log func(map[string]any)
	// Timeout for one remote request.
	Timeout time.Duration
}

func (g *Gateway) log(rec map[string]any) {
	if g.Log != nil {
		rec["ts"] = time.Now().UTC().Format(time.RFC3339)
		g.Log(rec)
	}
}

// AgentForToken finds whose token this is (constant-time compare).
func AgentForToken(h *hive.Hive, token string) (string, bool) {
	if len(token) < 32 {
		return "", false
	}
	dir := filepath.Join(office.SecretsDir(h), "agents")
	ents, err := os.ReadDir(dir)
	if err != nil {
		return "", false
	}
	found := ""
	for _, e := range ents {
		name, ok := strings.CutSuffix(e.Name(), ".token")
		if !ok || !hive.NameRe.MatchString(name) {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		if t := strings.TrimSpace(string(b)); len(t) == len(token) && subtle.ConstantTimeCompare([]byte(t), []byte(token)) == 1 {
			found = name
		}
	}
	return found, found != ""
}

// Serve accepts connections until the listener closes.
func (g *Gateway) Serve(ln net.Listener) error {
	for {
		conn, err := ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		go g.handle(conn)
	}
}

func (g *Gateway) handle(conn net.Conn) {
	defer conn.Close()
	r := bufio.NewReaderSize(conn, 64<<10)
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	line, err := r.ReadBytes('\n')
	if err != nil {
		return
	}
	_ = conn.SetReadDeadline(time.Time{})
	var hi hello
	if json.Unmarshal(line, &hi) != nil {
		writeLine(conn, map[string]any{"error": "bad hello"})
		return
	}
	refuse := func(why string) {
		writeLine(conn, map[string]any{"error": why})
	}
	agent, ok := AgentForToken(g.H, hi.Token)
	if !ok {
		g.log(map[string]any{"connector": hi.Connector, "allowed": false, "why": "bad token"})
		refuse("unknown or revoked token")
		return
	}
	if hi.Connector == office.RunnersID {
		writeLine(conn, map[string]any{"ok": true})
		g.serveRunners(agent, r, conn)
		return
	}
	if hi.Connector == office.WebID { // web.go
		if !office.WebEnabled(g.H, agent) {
			g.log(map[string]any{"agent": agent, "connector": hi.Connector, "allowed": false, "why": "not granted"})
			refuse("the office web tools are not given to " + agent)
			return
		}
		writeLine(conn, map[string]any{"ok": true})
		g.serveWeb(agent, r, conn)
		return
	}
	all, err := office.LoadConnectors(g.H)
	if err != nil {
		refuse("cannot read the office's connectors")
		return
	}
	if hi.Connector == office.IntegrationsID {
		writeLine(conn, map[string]any{"ok": true})
		g.log(map[string]any{"agent": agent, "connector": hi.Connector, "event": "open"})
		g.serveIntegrations(agent, r, conn)
		return
	}
	c, ok := all[hi.Connector]
	if why := policy.ConnectorOK(g.H, agent, hi.Connector); ok && why != "" {
		g.log(map[string]any{"agent": agent, "connector": hi.Connector, "allowed": false, "why": "policy"})
		refuse(fmt.Sprintf("connector %q refused by the sensitivity policy: %s", hi.Connector, why))
		return
	}
	if !ok || !c.Allowed(agent) || c.Kind() == "rest" {
		g.log(map[string]any{"agent": agent, "connector": hi.Connector, "allowed": false, "why": "not granted"})
		why := fmt.Sprintf("connector %q is not granted to %s", hi.Connector, agent)
		if ok && c.Kind() != "rest" {
			why += ": ask the human (" + grantCmd(hi.Connector, agent, "[--read-only|--read-write]") + ")"
		}
		refuse(why)
		return
	}
	res, err := ResolveAll(c)
	if err != nil {
		g.log(map[string]any{"agent": agent, "connector": hi.Connector, "allowed": false, "why": "secret"})
		refuse(fmt.Sprintf("connector %q cannot start: %v", hi.Connector, err))
		return
	}
	// A CLI keeps its connection for its whole session: the grant is checked
	// again on every message, so a revoke or a fire ends it at once.
	granted := func() bool {
		if a, ok := AgentForToken(g.H, hi.Token); !ok || a != agent {
			return false
		}
		now, err := office.LoadConnectors(g.H)
		c, ok := now[hi.Connector]
		return err == nil && ok && c.Allowed(agent) && policy.ConnectorOK(g.H, agent, hi.Connector) == ""
	}
	g.log(map[string]any{"agent": agent, "connector": hi.Connector, "event": "open"})
	writeLine(conn, map[string]any{"ok": true})
	gate := newToolGate(hi.Connector, agent, c, liveLevel(g.H, agent, hi.Connector))
	gate.granted = granted
	gate.seen = func(l []ToolSeen) { saveSeen(g.H, hi.Connector, l) }
	// Intake review: a rule `from connector` holds a tool result for the
	// human (opt-in by rule; without a policy it passes).
	gate.intake = func(tool, text string) (string, string) {
		return policy.HoldConnectorResult(g.H, agent, hi.Connector, tool, text)
	}
	gate.refused = func(tool string) {
		g.log(map[string]any{"agent": agent, "connector": hi.Connector, "tool": hive.Clean(tool, 80), "allowed": false, "why": "read-only"})
	}
	// A change to what the server runs with (its command, env, headers or
	// the office's CA bundle) ends the connection once nothing is in
	// flight: the agent's bridge connects again on its next call and
	// replays the handshake, so a running agent gets a server started with
	// the new settings without a restart.
	busy := &inflight{ids: map[string]bool{}}
	quit := make(chan struct{})
	defer close(quit)
	go g.watchSettings(hi.Connector, agent, connFingerprint(g.H, c), busy, func() { conn.Close() }, quit)
	if c.Kind() == "http" {
		g.serveRemote(hi.Connector, c, res, gate, r, conn, busy)
	} else {
		g.serveStdio(hi.Connector, c, res, ServerEnv(g.H, c, res), hi.Cwd, gate, r, conn, busy)
	}
	g.log(map[string]any{"agent": agent, "connector": hi.Connector, "event": "close"})
}

func writeLine(w io.Writer, v any) {
	b, _ := json.Marshal(v)
	_, _ = w.Write(append(b, '\n'))
}

// SubstCwd replaces "<cwd>" in a server's args with the agent's folder.
func SubstCwd(args []string, cwd string) []string {
	out := make([]string, len(args))
	for i, a := range args {
		if cwd != "" {
			a = strings.ReplaceAll(a, "<cwd>", cwd)
		}
		out[i] = a
	}
	return out
}

// uvOverrideEnv writes the override lines to a file uv reads.
func uvOverrideEnv(h *hive.Hive, lines []string) []string {
	if len(lines) == 0 {
		return nil
	}
	text := strings.Join(lines, "\n") + "\n"
	sum := sha256.Sum256([]byte(text))
	p := filepath.Join(hive.StateBase(), "uv-overrides", hex.EncodeToString(sum[:8])+".txt")
	if os.MkdirAll(filepath.Dir(p), 0o755) != nil || os.WriteFile(p, []byte(text), 0o644) != nil {
		return nil
	}
	return []string{"UV_OVERRIDE=" + p}
}

// ServerEnv: the gateway's environment, the office's TLS settings (Node
// and uv trust the system's store, the office's CA bundle), then the
// connector's own (resolved): the connector's values win.
func ServerEnv(h *hive.Hive, c office.Connector, res *Resolved) []string {
	env := append(os.Environ(), office.ConnectorTLSEnv(h)...)
	for k, v := range res.Env {
		env = append(env, k+"="+v)
	}
	return append(env, uvOverrideEnv(h, c.UVOverrides)...)
}

// pumpMasked sends the server's lines to the agent: through the gate, with
// the secrets masked.
func pumpMasked(dst io.Writer, src io.Reader, gate *toolGate, secrets []string, mu *sync.Mutex, busy *inflight) {
	sc := bufio.NewScanner(src)
	sc.Buffer(make([]byte, 64<<10), 32<<20)
	for sc.Scan() {
		busy.answered(sc.Bytes())
		line := Mask(string(gate.response(sc.Bytes())), secrets)
		mu.Lock()
		_, err := io.WriteString(dst, line+"\n")
		mu.Unlock()
		if err != nil {
			return
		}
	}
}

func (g *Gateway) serveStdio(id string, c office.Connector, res *Resolved, env []string, cwd string, gate *toolGate, in io.Reader, conn io.Writer, busy *inflight) {
	cmd := exec.Command(c.Command, SubstCwd(c.Args, cwd)...)
	cmd.Env = env
	if st, err := os.Stat(cwd); err == nil && st.IsDir() {
		cmd.Dir = cwd
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdin, _ := cmd.StdinPipe()
	stdout, _ := cmd.StdoutPipe()
	var stderr tail
	cmd.Stderr = &stderr
	var mu sync.Mutex
	if err := cmd.Start(); err != nil {
		writeLine(conn, rpcErr(nil, -32000, fmt.Sprintf("%s cannot start: %v", id, err)))
		return
	}
	done := make(chan struct{})
	go func() {
		pumpMasked(conn, stdout, gate, res.Secrets, &mu, busy)
		close(done)
	}()
	go func() {
		sc := bufio.NewScanner(in)
		sc.Buffer(make([]byte, 64<<10), 32<<20)
		for sc.Scan() {
			if !gate.open() {
				mu.Lock()
				refuseRevoked(conn, id, sc.Bytes())
				mu.Unlock()
				break
			}
			forward, answer := gate.request(sc.Bytes())
			if answer != nil {
				mu.Lock()
				_, _ = conn.Write(append(answer, '\n'))
				mu.Unlock()
			}
			if forward == nil {
				continue
			}
			busy.sent(forward)
			if _, err := stdin.Write(append(forward[:len(forward):len(forward)], '\n')); err != nil {
				break
			}
		}
		stdin.Close() // the agent hung up or lost the grant: EOF to the server
		select {
		case <-done:
		case <-time.After(3 * time.Second):
		}
		killGroup(cmd)
	}()
	<-done
	killGroup(cmd)
	_ = cmd.Wait()
	if s := strings.TrimSpace(stderr.String()); s != "" {
		g.log(map[string]any{"connector": id, "stderr": Mask(s, res.Secrets)})
	}
}

// refuseRevoked answers a message that came after the grant was taken away.
func refuseRevoked(w io.Writer, id string, line []byte) {
	var m rpcHead
	if json.Unmarshal(line, &m) == nil && m.Method != "" && m.hasID() {
		writeLine(w, rpcErr(m.ID, -32000, fmt.Sprintf("connector %q is no longer granted to you", id)))
	}
}

func killGroup(cmd *exec.Cmd) {
	if cmd.Process != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
		time.AfterFunc(2*time.Second, func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) })
	}
}

// tail keeps the last 2 KB of a stream.
type tail struct {
	mu sync.Mutex
	b  []byte
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b = append(t.b, p...)
	if len(t.b) > 2048 {
		t.b = t.b[len(t.b)-2048:]
	}
	return len(p), nil
}

func (t *tail) String() string { t.mu.Lock(); defer t.mu.Unlock(); return string(t.b) }

func rpcErr(id json.RawMessage, code int, msg string) map[string]any {
	var idv any
	if len(id) > 0 {
		idv = id
	}
	return map[string]any{"jsonrpc": "2.0", "id": idv, "error": map[string]any{"code": code, "message": msg}}
}

// remote is one agent's session with a remote MCP server.
type remote struct {
	url       string
	headers   map[string]string
	sessionID string
	protocol  string
	client    *http.Client
}

func (g *Gateway) serveRemote(id string, c office.Connector, res *Resolved, gate *toolGate, in io.Reader, conn io.Writer, busy *inflight) {
	t := g.Timeout
	if t == 0 {
		t = 120 * time.Second
	}
	s := &remote{url: c.URL, headers: res.Headers, client: &http.Client{Timeout: t,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 64<<10), 32<<20)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		if !gate.open() {
			refuseRevoked(conn, id, line)
			break
		}
		forward, answer := gate.request(line)
		if answer != nil {
			_, _ = conn.Write(append(answer, '\n'))
		}
		if forward == nil {
			continue
		}
		line = forward
		var msg struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if json.Unmarshal(line, &msg) != nil {
			writeLine(conn, rpcErr(nil, -32700, "parse error"))
			continue
		}
		isReq := msg.Method != "" && len(msg.ID) > 0 && string(msg.ID) != "null"
		if msg.Method == "" {
			continue // an answer to a server request: nothing to relay it to
		}
		busy.sent(line)
		reply := s.forward(id, append([]byte{}, line...), msg.ID, isReq)
		busy.done(msg.ID)
		if reply != nil {
			_, _ = io.WriteString(conn, Mask(string(gate.response(reply)), res.Secrets)+"\n")
		}
	}
	if s.sessionID != "" {
		req, _ := http.NewRequest("DELETE", s.url, nil)
		for k, v := range s.headers {
			req.Header.Set(k, v)
		}
		req.Header.Set("Mcp-Session-Id", s.sessionID)
		cl := &http.Client{Timeout: 5 * time.Second}
		if resp, err := cl.Do(req); err == nil {
			resp.Body.Close()
		}
	}
}

// forward POSTs one message; the reply line for a request, nil otherwise.
func (s *remote) forward(id string, body []byte, rid json.RawMessage, isReq bool) []byte {
	fail := func(why string) []byte {
		if !isReq {
			return nil
		}
		b, _ := json.Marshal(rpcErr(rid, -32000, id+" "+why))
		return b
	}
	req, err := http.NewRequest("POST", s.url, bytes.NewReader(body))
	if err != nil {
		return fail("bad URL")
	}
	for k, v := range s.headers {
		req.Header.Set(k, v)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if s.sessionID != "" {
		req.Header.Set("Mcp-Session-Id", s.sessionID)
	}
	if s.protocol != "" {
		req.Header.Set("Mcp-Protocol-Version", s.protocol)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return fail("cannot be reached: " + scrubURLError(err))
	}
	defer resp.Body.Close()
	if sid := resp.Header.Get("Mcp-Session-Id"); sid != "" {
		s.sessionID = sid
	}
	if resp.StatusCode == 401 || resp.StatusCode == 403 {
		return fail(fmt.Sprintf("refused the stored key (HTTP %d); update it with sb connectors edit", resp.StatusCode))
	}
	if resp.StatusCode >= 300 {
		return fail(fmt.Sprintf("answered HTTP %d", resp.StatusCode))
	}
	if !isReq {
		return nil
	}
	var reply []byte
	if strings.Contains(resp.Header.Get("Content-Type"), "text/event-stream") {
		reply = fromSSE(resp.Body, rid)
	} else {
		reply, _ = io.ReadAll(io.LimitReader(resp.Body, 32<<20))
		reply = bytes.TrimSpace(reply)
	}
	if len(reply) == 0 {
		return fail("sent no answer")
	}
	var r struct {
		Result struct {
			ProtocolVersion string `json:"protocolVersion"`
		} `json:"result"`
	}
	if json.Unmarshal(reply, &r) == nil && r.Result.ProtocolVersion != "" {
		s.protocol = r.Result.ProtocolVersion
	}
	return compactJSON(reply)
}

func compactJSON(b []byte) []byte {
	var out bytes.Buffer
	if json.Compact(&out, b) == nil {
		return out.Bytes()
	}
	return bytes.ReplaceAll(b, []byte("\n"), nil)
}

func scrubURLError(err error) string {
	s := err.Error()
	if i := strings.LastIndex(s, ": "); i >= 0 {
		return s[i+2:]
	}
	return s
}

// fromSSE: the reply to id from an SSE stream (other events skipped).
func fromSSE(body io.Reader, id json.RawMessage) []byte {
	sc := bufio.NewScanner(body)
	sc.Buffer(make([]byte, 64<<10), 32<<20)
	var data []string
	take := func() []byte {
		text := strings.Join(data, "\n")
		data = nil
		if text == "" {
			return nil
		}
		var m struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if json.Unmarshal([]byte(text), &m) == nil && m.Method == "" && bytes.Equal(bytes.TrimSpace(m.ID), bytes.TrimSpace(id)) {
			return []byte(text)
		}
		return nil
	}
	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), "\r")
		if line == "" {
			if m := take(); m != nil {
				return m
			}
			continue
		}
		if d, ok := strings.CutPrefix(line, "data:"); ok {
			data = append(data, strings.TrimPrefix(d, " "))
		}
	}
	return take()
}

// serveIntegrations: the broker as an MCP server on this connection.
func (g *Gateway) serveIntegrations(agent string, in io.Reader, out io.Writer) {
	b := &Broker{H: g.H, Log: func(rec map[string]any) { rec["kind"] = "integration"; g.Log2(rec) }}
	s := IntegrationsServer(b, agent)
	_ = s.Serve(in, out)
}

// Log2 logs without overwriting the record's own ts.
func (g *Gateway) Log2(rec map[string]any) {
	if g.Log != nil {
		g.Log(rec)
	}
}

// IntegrationsServer: integration_list and integration_request for one agent.
func IntegrationsServer(b *Broker, agent string) *mcp.Server {
	return &mcp.Server{Name: "sb-integrations", Version: "1",
		Instructions: "REST APIs the office connected for you. The credential is added by sb; you never see it. integration_list shows what you may call.",
		Tools: []mcp.Tool{
			{Name: "integration_list", Description: "The REST APIs (integrations) you may call, with their base URL and the methods allowed.",
				InputSchema: mcp.Obj(nil, map[string]any{}),
				Handler: func(map[string]any) (string, error) {
					ids, all, err := b.Integrations(agent)
					if err != nil {
						return "", err
					}
					if len(ids) == 0 {
						return "No integrations are granted to you.", nil
					}
					var sb strings.Builder
					for _, id := range ids {
						c := all[id]
						methods := integrationMethods(c, agent)
						name := id
						if p, ok := Preset(c.Preset); ok {
							name += " (" + p.Name + ")"
						}
						fmt.Fprintf(&sb, "- %s: %s · methods %s", name, c.BaseURL, methods)
						if len(c.Hosts) > 0 {
							fmt.Fprintf(&sb, " · full URLs also on %s", strings.Join(c.Hosts, ", "))
						}
						sb.WriteString("\n")
					}
					return sb.String(), nil
				}},
			{Name: "integration_request", Description: "Call a REST API the office connected (integration_list). sb adds the credential. path is relative to the integration's base URL (with its query string).",
				InputSchema: mcp.Obj([]string{"integration", "path"}, map[string]any{
					"integration": mcp.Str("the integration id (integration_list)"),
					"method":      mcp.Str("GET (default), POST, PUT, PATCH, DELETE…"),
					"path":        mcp.Str("path under the base URL, e.g. /repos/owner/repo/issues?state=open"),
					"body":        map[string]any{"description": "request body: a JSON object/array (sent as JSON) or a string"},
					"headers":     map[string]any{"type": "object", "description": "extra request headers (auth headers are ignored)"},
				}),
				Handler: func(a map[string]any) (string, error) {
					body := ""
					switch v := a["body"].(type) {
					case string:
						body = v
					case nil:
					default:
						bb, _ := json.Marshal(v)
						body = string(bb)
					}
					hdr := map[string]string{}
					if m, ok := a["headers"].(map[string]any); ok {
						for k, v := range m {
							if s, ok := v.(string); ok {
								hdr[k] = s
							}
						}
					}
					id, _ := a["integration"].(string)
					method, _ := a["method"].(string)
					path, _ := a["path"].(string)
					return b.Request(agent, strings.TrimSpace(id), method, path, body, hdr)
				}},
		}}
}

// ---- process ----

// Listen opens the office's socket: an error when a live gateway holds it
// (a stale socket file is removed).
func Listen(h *hive.Hive) (net.Listener, error) {
	p := office.GatewaySocket(h)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return nil, err
	}
	if c, err := net.DialTimeout("unix", p, 300*time.Millisecond); err == nil {
		c.Close()
		return nil, errors.New("a gateway already runs for this office")
	}
	_ = os.Remove(p)
	old := syscall.Umask(0o077)
	ln, err := net.Listen("unix", p)
	syscall.Umask(old)
	if err != nil {
		return nil, err
	}
	_ = os.Chmod(p, 0o600)
	return ln, nil
}

// Running: a gateway answers on the office's socket.
func Running(h *hive.Hive) bool {
	c, err := net.DialTimeout("unix", office.GatewaySocket(h), 300*time.Millisecond)
	if err != nil {
		return false
	}
	c.Close()
	return true
}

// Ensure starts the office's gateway (`sb mcp-gateway --hive <root>`,
// detached, its own session) unless one runs. It must be called from
// outside any agent sandbox (sb's own process).
func Ensure(h *hive.Hive, sbBin string) error {
	if Running(h) {
		return nil
	}
	if err := os.MkdirAll(office.SecretsDir(h), 0o700); err != nil {
		return err
	}
	logf, err := os.OpenFile(filepath.Join(office.SecretsDir(h), "gateway.err"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer logf.Close()
	cmd := exec.Command(sbBin, "mcp-gateway", "--hive", h.Root)
	cmd.Stdout, cmd.Stderr = logf, logf
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	_ = cmd.Process.Release()
	for i := 0; i < 30; i++ {
		if Running(h) {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return errors.New("the gateway did not start (see " + filepath.Join(office.SecretsDir(h), "gateway.err") + ")")
}

// Lock takes the office's gateway lock (one gateway per office).
func Lock(h *hive.Hive) (*os.File, error) {
	if err := os.MkdirAll(office.SecretsDir(h), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(office.SecretsDir(h), "gateway.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, errors.New("a gateway already runs for this office")
	}
	return f, nil
}

// inflight: the requests a connection's server has not answered yet.
type inflight struct {
	mu  sync.Mutex
	ids map[string]bool
}

func (f *inflight) sent(line []byte) {
	if f == nil {
		return
	}
	var m rpcHead
	if json.Unmarshal(line, &m) == nil && m.Method != "" && m.hasID() {
		f.mu.Lock()
		f.ids[string(m.ID)] = true
		f.mu.Unlock()
	}
}

func (f *inflight) answered(line []byte) {
	if f == nil {
		return
	}
	var m rpcHead
	if json.Unmarshal(line, &m) == nil && m.Method == "" && m.hasID() {
		f.done(m.ID)
	}
}

func (f *inflight) done(id json.RawMessage) {
	if f == nil || len(id) == 0 {
		return
	}
	f.mu.Lock()
	delete(f.ids, string(id))
	f.mu.Unlock()
}

func (f *inflight) idle() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.ids) == 0
}

// connFingerprint: what a connector's server is started with (not who it
// is granted to), and the office's CA bundle.
func connFingerprint(h *hive.Hive, c office.Connector) string {
	b, _ := json.Marshal(struct {
		Command, URL, Type, BaseURL, Auth, Token string
		Args, UV                                 []string
		Env, Headers                             map[string]string
		CA                                       string
	}{c.Command, c.URL, c.Type, c.BaseURL, c.Auth, c.Token, c.Args, c.UVOverrides, c.Env, c.Headers, office.CAFingerprint(h)})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// SettingsCheck is how often a connection looks for changed settings.
var SettingsCheck = 2 * time.Second

func (g *Gateway) watchSettings(id, agent, fp string, busy *inflight, stop func(), quit <-chan struct{}) {
	for {
		select {
		case <-quit:
			return
		case <-time.After(SettingsCheck):
		}
		all, err := office.LoadConnectors(g.H)
		c, ok := all[id]
		if err != nil || !ok || connFingerprint(g.H, c) == fp || !busy.idle() {
			continue // gone: the grant check ends it; busy: next time
		}
		g.log(map[string]any{"agent": agent, "connector": id, "event": "reload", "why": "its settings changed: the next call starts it again"})
		stop()
		return
	}
}
