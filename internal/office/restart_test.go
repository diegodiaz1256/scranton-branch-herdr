package office

import (
	"bufio"
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
)

// fakeSock answers the socket API with handler; it records every method.
func fakeSock(t *testing.T, handler func(method string, params map[string]any) any) (*herdr.Client, func() []string) {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "h.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	var mu sync.Mutex
	var calls []string
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				r := bufio.NewReader(conn)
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
					mu.Lock()
					calls = append(calls, req.Method)
					mu.Unlock()
					out := map[string]any{"id": req.ID}
					if res := handler(req.Method, req.Params); res == nil {
						out["error"] = map[string]any{"code": "not_found", "message": "not found"}
					} else {
						out["result"] = res
					}
					b, _ := json.Marshal(out)
					conn.Write(append(b, '\n'))
				}
			}(conn)
		}
	}()
	return &herdr.Client{Socket: sock, Timeout: 2 * time.Second}, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string{}, calls...)
	}
}

// The "second god" race: a message (or r, or sb restart) right after /exit
// finds the agent gone from herdr while its supervisor is about to start
// it again, or waits on a restored pane. Restart must hand the start to
// that supervisor (a start token) and adopt what it starts: never open a
// second pane on the same session, however many callers race.
func TestRestartWithLiveSupervisorOpensNoSecondPane(t *testing.T) {
	h, proj := testHive(t)
	_ = h.EnsureAgent(hive.Role{Name: "god", Kind: "claude", Orchestrator: true, Cwd: proj, Sandbox: "claude-native"})
	_ = SaveSpec(h, &LaunchSpec{Name: "god", Kind: "claude", Bin: "claude", Cwd: proj, Pane: "w1:p9", SessionID: newUUID(),
		Opts: HireOpts{Name: "god", Kind: "claude", Orchestrator: true, Cwd: proj}})
	// A stand-in supervisor: its command line says `sb run … god`.
	sup := exec.Command("/bin/sh", "-c", "sleep 30; :", "run", "god")
	if err := sup.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sup.Process.Kill(); _ = sup.Wait() })
	_ = os.MkdirAll(filepath.Dir(PidPath(h, "god")), 0o755)
	_ = os.WriteFile(PidPath(h, "god"), []byte(strconv.Itoa(sup.Process.Pid)+" w1:p2\n"), 0o644)
	for i := 0; i < 100 && !SupervisorAlive(h, "god"); i++ {
		time.Sleep(10 * time.Millisecond) // until the child has exec'd sh
	}
	if !SupervisorAlive(h, "god") || SupervisorPane(h, "god") != "w1:p2" {
		t.Fatal("supervisor not seen")
	}
	var c *herdr.Client
	var calls func() []string
	c, calls = fakeSock(t, func(method string, p map[string]any) any {
		started := false
		if b, err := os.ReadFile(GoPath(h, "god")); err == nil && len(b) > 0 {
			started = true // the supervisor got its token: its CLI is up
		}
		switch method {
		case "agent.get":
			return nil // between two starts: herdr has no agent named god
		case "agent.list":
			if started {
				return map[string]any{"agents": []any{map[string]any{"pane_id": "w1:p2", "agent_status": "idle", "agent": "claude"}}}
			}
			return map[string]any{"agents": []any{}}
		case "pane.list":
			return map[string]any{"panes": []any{}}
		case "workspace.list":
			return map[string]any{"workspaces": []any{map[string]any{"workspace_id": "w1"}}}
		}
		return map[string]any{}
	})
	var wg sync.WaitGroup
	errs := make([]error, 4)
	panes := make([]string, 4)
	for i := range 4 { // a double message, r in Office: manage, sb restart
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			res, err := Restart(c, h, "god", 5*time.Second)
			errs[i] = err
			if res != nil {
				panes[i] = res.Pane
			}
		}(i)
	}
	wg.Wait()
	for i := range errs {
		if errs[i] != nil || panes[i] != "w1:p2" {
			t.Fatalf("caller %d: pane %q err %v", i, panes[i], errs[i])
		}
	}
	for _, m := range calls() {
		if m == "layout.apply" || m == "pane.close" || m == "pane.send_text" {
			t.Fatalf("a restart with a live supervisor called %s", m)
		}
	}
}

// The supervisor quits (q) while callers wait for it: exactly one of them
// opens a new pane; the others find the agent running.
func TestRestartAfterSupervisorQuitsOpensOnePane(t *testing.T) {
	h, proj := testHive(t)
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	_ = h.EnsureAgent(hive.Role{Name: "god", Kind: "claude", Orchestrator: true, Cwd: proj, Sandbox: "none"})
	_ = SaveSpec(h, &LaunchSpec{Name: "god", Kind: "claude", Bin: "claude", Cwd: h.AgentDir("god"), Pane: "w1:p2", SessionID: newUUID(),
		Opts: HireOpts{Name: "god", Kind: "claude", Orchestrator: true, Unsafe: true}})
	sup := exec.Command("/bin/sh", "-c", "sleep 1; :", "run", "god")
	if err := sup.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { _ = sup.Wait() }()
	_ = os.MkdirAll(filepath.Dir(PidPath(h, "god")), 0o755)
	_ = os.WriteFile(PidPath(h, "god"), []byte(strconv.Itoa(sup.Process.Pid)+" w1:p2\n"), 0o644)
	var mu sync.Mutex
	launched := 0
	c, _ := fakeSock(t, func(method string, p map[string]any) any {
		mu.Lock()
		defer mu.Unlock()
		switch method {
		case "layout.apply":
			launched++
			return map[string]any{"root_pane": map[string]any{"pane_id": "w1:p7"}}
		case "agent.get":
			if launched > 0 {
				return map[string]any{"agent": map[string]any{"name": "god", "pane_id": "w1:p7", "agent_status": "idle"}}
			}
			return nil
		case "agent.list":
			if launched > 0 {
				return map[string]any{"agents": []any{map[string]any{"name": "god", "pane_id": "w1:p7", "agent_status": "idle", "agent": "claude"}}}
			}
			return map[string]any{"agents": []any{}}
		case "pane.list":
			return map[string]any{"panes": []any{}}
		case "workspace.list":
			return map[string]any{"workspaces": []any{map[string]any{"workspace_id": "w1"}}}
		}
		return map[string]any{}
	})
	HireBin = "/bin/true"
	t.Cleanup(func() { HireBin = "" })
	var wg sync.WaitGroup
	for range 3 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if res, err := Restart(c, h, "god", 10*time.Second); err != nil || res.Pane != "w1:p7" {
				t.Errorf("restart: %+v %v", res, err)
			}
		}()
	}
	wg.Wait()
	if launched != 1 {
		t.Fatalf("opened %d panes, want 1", launched)
	}
}
