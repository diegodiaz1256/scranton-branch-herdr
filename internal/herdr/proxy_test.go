package herdr

import (
	"os"
	"path/filepath"
	"slices"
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
	if d, f := Hidden(); !slices.Equal(d, []string{dir}) || len(f) != 0 {
		t.Fatal(d, f)
	}
	out := fakeServer(t, nil)
	t.Setenv("HERDR_SOCKET_PATH", out)
	if _, f := Hidden(); !slices.Equal(f, []string{out}) {
		t.Fatal("a socket outside the config folder stays reachable:", strings.Join(f, ","))
	}
}
