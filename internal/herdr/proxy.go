package herdr

// A sandboxed agent's door to herdr. herdr's own socket is full control of
// the human's terminals: anything that can connect to it can type a command
// into a pane outside every sandbox (`herdr pane run`). So the sandbox
// hides it, and the agent's supervisor, outside the sandbox, serves this
// narrow one instead: the live agent list, toasts, and reports about the
// agent's own pane (what herdr's integrations and `sb mcp` need).

import (
	"bufio"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// proxyReads are passed on as they are: they change nothing and show no
// terminal text.
var proxyReads = map[string]bool{"ping": true, "agent.list": true, "agent.get": true, "workspace.list": true, "notification.show": true}

// proxyOwnPane are passed on only for the agent's own pane.
var proxyOwnPane = map[string]bool{"pane.report_agent": true, "pane.report_agent_session": true, "pane.release_agent": true, "pane.report_metadata": true}

// ProxyAllows: may an agent in pane make this call?
func ProxyAllows(pane, method string, params map[string]any) bool {
	if proxyReads[method] {
		return true
	}
	id, _ := params["pane_id"].(string)
	return proxyOwnPane[method] && pane != "" && id == pane
}

// maxProxyLine bounds one request.
const maxProxyLine = 1 << 20

// ServeProxy listens on sock and passes allowed calls from the agent in
// pane on to c; own are calls this process answers itself. It returns once
// it listens; stop closes it.
func ServeProxy(c *Client, sock, pane string, own map[string]func()) (stop func(), err error) {
	if err := os.MkdirAll(filepath.Dir(sock), 0o700); err != nil {
		return nil, err
	}
	_ = os.Remove(sock)
	ln, err := net.Listen("unix", sock)
	if err != nil {
		return nil, err
	}
	_ = os.Chmod(sock, 0o600)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go proxyConn(c, conn, pane, own)
		}
	}()
	return func() { ln.Close() }, nil
}

func proxyConn(c *Client, conn net.Conn, pane string, own map[string]func()) {
	defer conn.Close()
	sc := bufio.NewScanner(conn)
	sc.Buffer(make([]byte, 64<<10), maxProxyLine)
	for {
		_ = conn.SetReadDeadline(time.Now().Add(time.Minute))
		if !sc.Scan() {
			return
		}
		var req struct {
			ID     string         `json:"id"`
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		out := map[string]any{}
		if json.Unmarshal(sc.Bytes(), &req) != nil {
			out["error"] = Error{Code: "bad_request", Message: "not a JSON request"}
		} else {
			out["id"] = req.ID
			var res json.RawMessage
			if f := own[req.Method]; f != nil {
				f()
				out["result"] = map[string]any{}
			} else if !ProxyAllows(pane, req.Method, req.Params) {
				out["error"] = Error{Code: "forbidden", Message: req.Method + " is not available inside an agent's sandbox"}
			} else if err := c.Call(req.Method, req.Params, &res); err != nil {
				if he, ok := err.(*Error); ok {
					out["error"] = he
				} else {
					out["error"] = Error{Code: "unavailable", Message: "herdr does not answer"}
				}
			} else {
				if len(res) == 0 {
					res = json.RawMessage("{}")
				}
				out["result"] = res
			}
		}
		b, _ := json.Marshal(out)
		_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
		if _, err := conn.Write(append(b, '\n')); err != nil {
			return
		}
	}
}

// Hidden is what a sandbox hides to keep an agent off every herdr session:
// herdr's config folder (its sockets live there) and, when this server's
// socket is elsewhere, the socket itself.
func Hidden() (dirs, files []string) {
	dir := configDir()
	if st, err := os.Stat(dir); err == nil && st.IsDir() {
		dirs = append(dirs, dir)
	}
	sock := SocketPath()
	if rel, err := filepath.Rel(dir, sock); err != nil || !filepath.IsLocal(rel) {
		if st, err := os.Stat(sock); err == nil && st.Mode()&os.ModeSocket != 0 {
			files = append(files, sock)
		}
	}
	dirs = append(dirs, coreDirs()...)
	if sock := os.Getenv("HC_SOCKET"); sock != "" {
		if st, err := os.Stat(sock); err == nil && st.Mode()&os.ModeSocket != 0 {
			files = append(files, sock)
		}
	}
	return
}

const runUser = "/run/user"

// coreDirs are herdr-core's folders (hc, the runtime of herdr's phone and
// desktop apps): its sockets run any command without asking, and its state
// keeps saved screens. They are made when missing, private as hc makes
// them: a sandbox can only hide a folder that is there, and hc may be
// started while the agent runs.
func coreDirs() []string {
	home, _ := os.UserHomeDir()
	state := os.Getenv("XDG_STATE_HOME")
	if state == "" {
		state = filepath.Join(home, ".local", "state")
	}
	parents := []string{state}
	var out []string
	// /run/user is hidden whole: with systemd the session bus is there too,
	// and `systemd-run --user` runs anything outside the sandbox.
	if st, err := os.Stat(runUser); err == nil && st.IsDir() {
		out = append(out, runUser)
	}
	if r := os.Getenv("XDG_RUNTIME_DIR"); r != "" && !strings.HasPrefix(filepath.Clean(r)+"/", runUser+"/") {
		parents = append(parents, r)
	}
	for _, p := range parents {
		if st, err := os.Stat(p); err != nil || !st.IsDir() || !filepath.IsAbs(p) {
			continue
		}
		d := filepath.Join(p, "herdr-core")
		if err := os.Mkdir(d, 0o700); err != nil && !os.IsExist(err) {
			continue
		}
		if !slices.Contains(out, d) {
			out = append(out, d)
		}
	}
	return out
}
