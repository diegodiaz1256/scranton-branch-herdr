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
	"scranton-branch-herdr/internal/mcp"
	"scranton-branch-herdr/internal/office"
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

// god changes an agent's Docker and git access only with those God powers.
func TestAgentEditAccessNeedsPowers(t *testing.T) {
	h, err := hive.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	_ = h.EnsureAgent(hive.Role{Name: "jim", Kind: "claude", Cwd: t.TempDir()})
	c := fakeAgents(t, "idle")
	edit := func() func(map[string]any) (string, error) {
		for _, tl := range manageTools(c, h, "god") {
			if tl.Name == "agent_edit" {
				return tl.Handler
			}
		}
		return nil
	}()
	for _, a := range []map[string]any{{"name": "jim", "docker": "manage"}, {"name": "jim", "git": "write"}} {
		if _, err := edit(a); err == nil || !strings.Contains(err.Error(), "has not given you this power") {
			t.Fatalf("%v without the power: %v", a, err)
		}
	}
	p := hive.DefaultGodPowers()
	p.Docker, p.Git = true, true
	if err := h.SetOffice(hive.Office{Orchestrator: "god", GodPowers: &p}); err != nil {
		t.Fatal(err)
	}
	if _, err := edit(map[string]any{"name": "jim", "docker": "root"}); err == nil || !strings.Contains(err.Error(), "off, read or manage") {
		t.Fatalf("bad docker mode: %v", err)
	}
	if _, err := edit(map[string]any{"name": "jim", "git": "maybe"}); err == nil {
		t.Fatal("bad git value accepted")
	}
	// With the powers it gets past the checks (and here may fail later: no
	// launch spec, no supervisor).
	for _, a := range []map[string]any{{"name": "jim", "docker": "read"}, {"name": "jim", "git": "write"}} {
		if _, err := edit(a); err != nil && strings.Contains(err.Error(), "power") {
			t.Fatalf("%v with the power: %v", a, err)
		}
	}
	// Where the office can prepare an agent (an OS sandbox here), the change
	// is saved: its next start gets it.
	if sandboxUsable() {
		e, err := office.CurrentEdit(h, "jim")
		if err != nil || e.Docker != office.DockerRead || !e.GitSSH {
			t.Fatalf("not saved: %+v %v", e, err)
		}
		if _, err := edit(map[string]any{"name": "jim", "docker": "off", "git": "off"}); err != nil {
			t.Fatal(err)
		}
		if e, _ := office.CurrentEdit(h, "jim"); e.Docker != office.DockerOff || e.GitSSH {
			t.Fatalf("not switched off: %+v", e)
		}
	}
}

func sandboxUsable() bool {
	_, err := office.SandboxFor("claude", false)
	return err == nil
}

// hive_done never answers "moved 0" to a call it could not read: id is an
// alias, nothing usable is an error, and every id not moved is named.
func TestHiveDoneArgs(t *testing.T) {
	h, err := hive.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	_ = h.EnsureAgent(hive.Role{Name: "jim", Kind: "claude", Cwd: "/tmp"})
	var done func(map[string]any) (string, error)
	var schema map[string]any
	for _, tl := range mcpServer(nil, h, "jim").Tools {
		if tl.Name == "hive_done" {
			done, schema = tl.Handler, tl.InputSchema
		}
	}
	m1 := h.Send(map[string]any{"to": "jim", "act": "inform", "subject": "a", "body": "x"}, "human", nil)
	m2 := h.Send(map[string]any{"to": "jim", "act": "inform", "subject": "b", "body": "y"}, "human", nil)
	m3 := h.Send(map[string]any{"to": "jim", "act": "inform", "subject": "c", "body": "z"}, "human", nil)
	// The field report: {"id": "<msg-id>"}.
	out, err := done(map[string]any{"id": m1.ID})
	if err != nil || !strings.Contains(out, "Moved 1 message(s)") || !strings.Contains(out, m1.ID) {
		t.Fatalf("id alias: %q %v", out, err)
	}
	if bad, note := mcp.CheckArgs(schema, map[string]any{"id": m1.ID}); bad != "" || note != "" {
		t.Fatalf("id is part of the schema: %q %q", bad, note)
	}
	for _, a := range []map[string]any{{}, {"ids": []any{}}, {"ids": 3}, {"ids": []any{1}}, {"ids": []any{"all", m2.ID}}, {"idz": []any{m2.ID}}} {
		if _, err := done(a); err == nil {
			t.Fatalf("%v accepted", a)
		}
	}
	if _, err := done(map[string]any{}); !strings.Contains(err.Error(), "ids is required") {
		t.Fatal(err)
	}
	// Nothing moved, an unknown id: an error that says so.
	if _, err := done(map[string]any{"ids": []any{"nope-1"}}); err == nil || !strings.Contains(err.Error(), "nope-1 (no such message in this inbox)") {
		t.Fatalf("unknown: %v", err)
	}
	// Already handled alone: no error, but said.
	if out, err := done(map[string]any{"ids": []any{m1.ID}}); err != nil || !strings.Contains(out, "already handled") {
		t.Fatalf("again: %q %v", out, err)
	}
	// Mixed: moved, and the rest named.
	out, err = done(map[string]any{"ids": []any{m2.ID, "nope-2"}})
	if err != nil || !strings.Contains(out, "Moved 1") || !strings.Contains(out, "nope-2 (no such message") {
		t.Fatalf("mixed: %q %v", out, err)
	}
	if out, err := done(map[string]any{"ids": m3.ID}); err != nil || !strings.Contains(out, "Moved 1") {
		t.Fatalf("ids as a string: %q %v", out, err)
	}
	if len(h.Pending("jim")) != 0 {
		t.Fatal("left in the inbox")
	}
}
