package office

import (
	"bufio"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"scranton-branch-herdr/internal/testsock"
	"strings"
	"sync"
	"testing"
	"time"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
)

// fakeHerdr answers agent.list with fixed states and records agent.prompt.
type fakeHerdr struct {
	mu      sync.Mutex
	status  map[string]string
	prompts map[string][]string
	calls   []string                     // "method target" of every other request
	screen  map[string]string            // pane id: what pane.read returns
	tokens  map[string]map[string]string // pane id: its tokens (pane.report_metadata)
	display map[string]string            // pane id: its display_agent
}

func startFake(t *testing.T, status map[string]string) (*herdr.Client, *fakeHerdr) {
	t.Helper()
	sock := testsock.Path(t, "h.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	f := &fakeHerdr{status: status, prompts: map[string][]string{}, screen: map[string]string{},
		tokens: map[string]map[string]string{}, display: map[string]string{}}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				r := bufio.NewReader(conn)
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
				var res any = map[string]any{}
				f.mu.Lock()
				switch req.Method {
				case "agent.list":
					var as []map[string]any
					for n, s := range f.status {
						as = append(as, map[string]any{"name": n, "agent_status": s, "pane_id": "p-" + n})
					}
					res = map[string]any{"agents": as}
				case "agent.get":
					n, _ := req.Params["target"].(string)
					if st, ok := f.status[n]; ok {
						res = map[string]any{"agent": map[string]any{"name": n, "agent_status": st, "pane_id": "p-" + n}}
					}
				case "pane.read":
					p, _ := req.Params["pane_id"].(string)
					res = map[string]any{"read": map[string]any{"text": f.screen[p]}}
				case "pane.report_metadata", "workspace.report_metadata":
					p, _ := req.Params["pane_id"].(string)
					if ws, ok := req.Params["workspace_id"].(string); ok {
						p = ws
					}
					if d, ok := req.Params["display_agent"].(string); ok {
						f.display[p] = d
					}
					if f.tokens[p] == nil {
						f.tokens[p] = map[string]string{}
					}
					tok, _ := req.Params["tokens"].(map[string]any)
					if len(tok) > 16 { // herdr refuses the report
						tok = nil
					}
					for k, v := range tok {
						if s, ok := v.(string); ok {
							f.tokens[p][k] = s[:min(len(s), 80)] // as herdr cuts it
						} else {
							delete(f.tokens[p], k)
						}
					}
				case "pane.send_keys":
					p, _ := req.Params["pane_id"].(string)
					f.calls = append(f.calls, "pane.send_keys "+p)
				case "pane.close":
					p, _ := req.Params["pane_id"].(string)
					f.calls = append(f.calls, "pane.close "+p)
					delete(f.status, strings.TrimPrefix(p, "p-"))
				case "notification.show":
					t, _ := req.Params["title"].(string)
					b, _ := req.Params["body"].(string)
					f.calls = append(f.calls, "notification.show "+t+" | "+b)
				case "agent.prompt":
					n, _ := req.Params["target"].(string)
					n = strings.TrimPrefix(n, "p-") // sb targets the pane
					txt, _ := req.Params["text"].(string)
					f.prompts[n] = append(f.prompts[n], txt)
				}
				f.mu.Unlock()
				b, _ := json.Marshal(map[string]any{"id": req.ID, "result": res})
				_, _ = conn.Write(append(b, '\n'))
			}(conn)
		}
	}()
	return &herdr.Client{Socket: sock, Timeout: 2 * time.Second}, f
}

func (f *fakeHerdr) count(n string) int { f.mu.Lock(); defer f.mu.Unlock(); return len(f.prompts[n]) }

// Real-Claude E2E: every agent idle, the human's goal open, nothing moves.
// The office nudges: the worker that owns an unanswered request, and god
// for the goal it owns; backoff and a cap stop it from looping.
func TestStallNudgesOwnersWithBackoffAndCap(t *testing.T) {
	t.Setenv("SB_STALL_SECS", "60")
	h, err := hive.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range []string{"god", "alice", "bob"} {
		_ = h.EnsureAgent(hive.Role{Name: a, Kind: "claude", Cwd: "/tmp"})
	}
	goal := h.Send(map[string]any{"to": "god", "act": "request", "subject": "slugify demo"}, "human", nil)
	step := h.Send(map[string]any{"to": "alice", "act": "request", "subject": "apply the change"}, "bob", nil)
	h.MarkDone("god", []string{goal.ID})
	// Unread notices and answers in god's inbox are not open work.
	h.Send(map[string]any{"to": "god", "act": "inform", "subject": "[hired] alice"}, "system", nil)
	h.Send(map[string]any{"to": "god", "act": "done", "subject": "fyi"}, "bob", nil)
	h.MarkSeen("god", "nudged", h.Pending("god"))
	h.MarkDone("alice", []string{step.ID})
	c, f := startFake(t, map[string]string{"god": "idle", "alice": "done", "bob": "idle"})

	now := time.Now()
	if n, next := StallCheck(c, h, now); len(n) != 0 || next <= 0 {
		t.Fatalf("too early: %v %v", n, next)
	}
	now = now.Add(61 * time.Second)
	n, next := StallCheck(c, h, now)
	if strings.Join(n, ",") != "alice,god" || next != 120*time.Second {
		t.Fatalf("first: %v next %v", n, next)
	}
	if !strings.Contains(f.prompts["alice"][0], step.ID) || !strings.Contains(f.prompts["alice"][0], "hive_reply") {
		t.Fatalf("worker text: %s", f.prompts["alice"][0])
	}
	if g := f.prompts["god"][0]; !strings.Contains(g, "alice done") || !strings.Contains(g, "slugify demo") || strings.Contains(g[strings.Index(g, "Open:"):], "fyi") || strings.Contains(g, "[hired]") {
		t.Fatalf("god text: %s", g)
	}
	// Within the backoff: nothing.
	if n, _ := StallCheck(c, h, now.Add(30*time.Second)); len(n) != 0 {
		t.Fatalf("backoff ignored: %v", n)
	}
	// Busy floor: no nudge, no reschedule (the next event starts a sleeper).
	f.mu.Lock()
	f.status["bob"] = "working"
	f.mu.Unlock()
	if n, next := StallCheck(c, h, now.Add(10*time.Minute)); len(n) != 0 || next != 0 {
		t.Fatalf("busy: %v %v", n, next)
	}
	f.mu.Lock()
	f.status["bob"] = "idle"
	f.mu.Unlock()
	// Cap: never more than MaxStallNudges per owner for the same open set.
	for i := 0; i < 10; i++ {
		StallCheck(c, h, now.Add(time.Duration(i+1)*20*time.Minute))
	}
	if f.count("alice") != MaxStallNudges || f.count("god") > MaxStallNudges+1 {
		t.Fatalf("cap: alice %d god %d", f.count("alice"), f.count("god"))
	}
	// Answering closes it: nothing left, the sleeper may stop.
	_, _ = h.WriteOutbox("alice", map[string]any{"act": "done", "subject": "applied", "in_reply_to": step.ID})
	_, _ = h.WriteOutbox("god", map[string]any{"act": "done", "subject": "met", "in_reply_to": goal.ID})
	h.Route(nil)
	h.MarkDone("bob", []string{"all"})
	h.MarkDone("god", []string{"all"})
	if n, next := StallCheck(c, h, now.Add(5*time.Hour)); len(n) != 0 || next != 0 {
		t.Fatalf("after answers: %v %v", n, next)
	}
}

func TestStallOff(t *testing.T) {
	t.Setenv("SB_STALL_SECS", "0")
	h, _ := hive.Open(t.TempDir())
	if StallAfter(h) != 0 {
		t.Fatal("not off")
	}
}

// Real-Claude E2E: a router took another router's claimed file
// (.claimed-alice.json) for a new request and hired alice three times.
func TestClaimedHireNotTakenAgain(t *testing.T) {
	h, _ := hive.Open(t.TempDir())
	_ = h.EnsureAgent(hive.Role{Name: "god", Kind: "claude", Cwd: "/tmp", Orchestrator: true})
	dir := filepath.Join(h.AgentDir("god"), "hires")
	_ = os.MkdirAll(dir, 0o755)
	claimed := filepath.Join(dir, ".claimed-alice.json")
	_ = os.WriteFile(claimed, []byte(`{"name":"alice"}`), 0o644)
	c, _ := startFake(t, map[string]string{"god": "idle"})
	if got := ProcessHires(c, h, "/bin/true"); len(got) != 0 {
		t.Fatalf("hired %v", got)
	}
	if _, err := os.Stat(claimed); err != nil {
		t.Fatal("claimed file was taken")
	}
	if len(h.Pending("god")) != 0 {
		t.Fatal("answered a claimed file")
	}
}
