package herdr

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// A sandboxed agent reached herdr's own socket and typed a command into a
// pane outside every sandbox. Through its supervisor's proxy it reads the
// agent list and reports on its own pane, nothing else.
func TestProxyKeepsAnAgentToItsOwnPane(t *testing.T) {
	var got []string
	real := fakeServer(t, func(method string, params map[string]any) (any, *Error) {
		got = append(got, method)
		return map[string]any{"agents": []any{map[string]any{"pane_id": "w1:p3", "name": "cody"}}}, nil
	})
	sock := filepath.Join(t.TempDir(), "run", "a.sock")
	stop, err := ServeProxy(&Client{Socket: real}, sock, "w1:p3", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	c := &Client{Socket: sock}
	if as, err := c.Agents(); err != nil || len(as) != 1 || as[0].Name != "cody" {
		t.Fatalf("agent.list: %v %v", as, err)
	}
	own := map[string]any{"pane_id": "w1:p3", "agent_session_id": "s1"}
	if err := c.Call("pane.report_agent_session", own, nil); err != nil {
		t.Fatal(err)
	}
	got = nil
	for _, m := range []string{"pane.run", "pane.send_text", "pane.send_input", "pane.read", "pane.split", "pane.close", "layout.apply", "agent.prompt", "agent.start", "plugin.action.invoke", "workspace.create", "server.stop"} {
		if err := c.Call(m, own, nil); !IsCode(err, "forbidden") {
			t.Errorf("%s: %v, want forbidden", m, err)
		}
	}
	if err := c.Call("pane.report_agent_session", map[string]any{"pane_id": "w1:p1"}, nil); !IsCode(err, "forbidden") {
		t.Errorf("another pane's session: %v", err)
	}
	if len(got) > 0 {
		t.Fatalf("reached herdr: %v", got)
	}
}

func TestHiddenCoversEverySession(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".config", "herdr")
	_ = os.MkdirAll(dir, 0o755)
	t.Setenv("HERDR_SOCKET_PATH", filepath.Join(dir, "sessions", "x", "herdr.sock"))
	// herdr-core's folders too, made before hc exists.
	run := t.TempDir()
	t.Setenv("XDG_RUNTIME_DIR", run)
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, "state"))
	t.Setenv("HC_SOCKET", "")
	_ = os.MkdirAll(filepath.Join(home, "state"), 0o755)
	core := []string{filepath.Join(home, "state", "herdr-core")}
	if u := filepath.Join("/run/user", strconv.Itoa(os.Getuid())); isDirectory(u) {
		core = append(core, filepath.Join(u, "herdr-core"))
	}
	core = append(core, filepath.Join(run, "herdr-core"))
	if d, f := Hidden(); !slices.Equal(d, append([]string{dir}, core...)) || len(f) != 0 {
		t.Fatal(d, f)
	}
	if st, err := os.Stat(core[len(core)-1]); err != nil || st.Mode().Perm() != 0o700 {
		t.Fatal("not private", err)
	}
	out := fakeServer(t, nil)
	t.Setenv("HERDR_SOCKET_PATH", out)
	if _, f := Hidden(); !slices.Equal(f, []string{out}) {
		t.Fatal("a socket outside the config folder stays reachable:", strings.Join(f, ","))
	}
}

func isDirectory(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}
