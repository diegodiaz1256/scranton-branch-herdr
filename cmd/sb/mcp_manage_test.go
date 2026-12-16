package main

import (
	"bufio"
	"encoding/json"
	"net"
	"strings"
	"testing"
	"time"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/testsock"
)

// fakeAgents answers agent.get with status for every agent.
func fakeAgents(t *testing.T, status string) *herdr.Client {
	sock := testsock.Path(t, "h.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				line, err := bufio.NewReader(conn).ReadBytes('\n')
				if err != nil {
					return
				}
				var req struct {
					ID     string         `json:"id"`
					Method string         `json:"method"`
					Params map[string]any `json:"params"`
				}
				_ = json.Unmarshal(line, &req)
				var res any = map[string]any{}
				if req.Method == "agent.get" {
					n, _ := req.Params["target"].(string)
					res = map[string]any{"agent": map[string]any{"name": n, "agent_status": status, "pane_id": "p-" + n}}
				}
				b, _ := json.Marshal(map[string]any{"id": req.ID, "result": res})
				_, _ = conn.Write(append(b, '\n'))
			}(conn)
		}
	}()
	return &herdr.Client{Socket: sock, Timeout: 2 * time.Second}
}

// god may not cut a working agent's turn: only forced, with a reason.
func TestAgentRestartRefusesMidTurn(t *testing.T) {
	h, err := hive.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	_ = h.EnsureAgent(hive.Role{Name: "jim", Kind: "claude", Cwd: "/tmp"})
	c := fakeAgents(t, "working")
	var restart func(map[string]any) (string, error)
	for _, tl := range manageTools(c, h, "god") {
		if tl.Name == "agent_restart" {
			restart = tl.Handler
		}
	}
	for _, a := range []map[string]any{{"name": "jim"}, {"name": "jim", "force": true}, {"name": "jim", "force": true, "reason": "  "}} {
		if _, err := restart(a); err == nil || !strings.Contains(err.Error(), "jim is working") {
			t.Fatalf("%v: %v", a, err)
		}
	}
	// Forced with a reason, it goes on (and here fails later: no supervisor).
	_, err = restart(map[string]any{"name": "jim", "force": true, "reason": "stuck for an hour"})
	if err != nil && strings.Contains(err.Error(), "jim is working") {
		t.Fatal("forced with a reason, still refused")
	}
}
