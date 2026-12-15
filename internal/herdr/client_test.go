package herdr

import (
	"bufio"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"scranton-branch-herdr/internal/testsock"
	"testing"
	"time"
)

// fakeServer answers NDJSON requests with handler's result.
func fakeServer(t *testing.T, handler func(method string, params map[string]any) (any, *Error)) string {
	t.Helper()
	dir := testsock.Dir(t)
	sock := filepath.Join(dir, "h.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				r := bufio.NewReader(c)
				for {
					line, err := r.ReadBytes('\n')
					if err != nil {
						return
					}
					var req struct {
						ID     string         `json:"id"`
						Method string         `json:"method"`
						Params map[string]any `json:"params"`
					}
					_ = json.Unmarshal(line, &req)
					if req.Method == "events.subscribe" {
						b, _ := json.Marshal(map[string]any{"id": req.ID, "result": map[string]any{"type": "subscription_started"}})
						c.Write(append(b, '\n'))
						for i := 0; i < 3; i++ {
							b, _ := json.Marshal(map[string]any{"event": "pane_agent_status_changed", "data": map[string]any{"type": "pane_agent_status_changed", "pane_id": "w1:p1"}})
							c.Write(append(b, '\n'))
						}
						continue
					}
					res, herr := handler(req.Method, req.Params)
					out := map[string]any{"id": req.ID}
					if herr != nil {
						out["error"] = herr
					} else {
						out["result"] = res
					}
					b, _ := json.Marshal(out)
					c.Write(append(b, '\n'))
				}
			}(c)
		}
	}()
	return sock
}

func TestCallAndError(t *testing.T) {
	sock := fakeServer(t, func(m string, p map[string]any) (any, *Error) {
		switch m {
		case "ping":
			return map[string]any{"type": "pong"}, nil
		case "agent.list":
			return map[string]any{"agents": []any{map[string]any{"name": "god", "agent": "claude", "agent_status": "idle", "pane_id": "w1:p1"}}}, nil
		}
		return nil, &Error{Code: "unknown_method", Message: m}
	})
	c := &Client{Socket: sock, Timeout: time.Second}
	if err := c.Ping(); err != nil {
		t.Fatal(err)
	}
	as, err := c.Agents()
	if err != nil || len(as) != 1 || as[0].Name != "god" || as[0].Status != "idle" {
		t.Fatalf("agents: %v %+v", err, as)
	}
	err = c.Call("nope", nil, nil)
	if !IsCode(err, "unknown_method") {
		t.Fatalf("want unknown_method, got %v", err)
	}
}

func TestSubscribe(t *testing.T) {
	sock := fakeServer(t, func(string, map[string]any) (any, *Error) { return nil, nil })
	c := &Client{Socket: sock}
	n := 0
	err := c.Subscribe([]map[string]any{{"type": "pane.agent_status_changed", "pane_id": "w1:p1"}}, func(e Event) bool {
		if e.Type != "pane_agent_status_changed" {
			t.Errorf("type %q", e.Type)
		}
		n++
		return n < 3
	})
	if err != nil || n != 3 {
		t.Fatalf("subscribe: %v n=%d", err, n)
	}
}

func TestSessionName(t *testing.T) {
	if got := SessionName("/h/.config/herdr/sessions/sbtest/herdr.sock"); got != "sbtest" {
		t.Fatal(got)
	}
	if got := SessionName("/h/.config/herdr/herdr.sock"); got != "default" {
		t.Fatal(got)
	}
}

func TestFirstPaneID(t *testing.T) {
	raw := json.RawMessage(`{"type":"layout_apply","layout":{"workspace_id":"w1","tab_id":"w1:t2","root":{"type":"pane","pane_id":"w1:p4"}}}`)
	if got := firstPaneID(raw); got != "w1:p4" {
		t.Fatal(got)
	}
}

// TestLive runs against a real herdr server when SB_TEST_SOCKET is set
// (scripts/sbtest.sh up exports it for the isolated sbtest session).
func TestLive(t *testing.T) {
	sock := os.Getenv("SB_TEST_SOCKET")
	if sock == "" {
		t.Skip("SB_TEST_SOCKET not set")
	}
	c := &Client{Socket: sock}
	if err := c.Ping(); err != nil {
		t.Fatal(err)
	}
	ws, err := c.WorkspaceCreate(os.TempDir(), "sb-live-test")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Call("workspace.close", map[string]any{"workspace_id": ws}, nil)
	pane, err := c.NewTabWithPane(ws, "t", LayoutPane{Command: []string{"sh", "-c", "echo SB_LIVE_$X; exec sh"}, Env: map[string]string{"X": "OK"}})
	if err != nil || pane == "" {
		t.Fatalf("layout: %v %q", err, pane)
	}
	if err := c.WaitOutput(pane, "SB_LIVE_OK", 5*time.Second); err != nil {
		t.Fatal(err)
	}
}
