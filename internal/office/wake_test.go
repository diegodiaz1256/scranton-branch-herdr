package office

import (
	"bufio"
	"encoding/json"
	"net"
	"scranton-branch-herdr/internal/testsock"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
)

// Router passes run side by side: the agent is woken once.
func TestWakeOnce(t *testing.T) {
	h := &hive.Hive{Root: t.TempDir()}
	if err := h.EnsureAgent(hive.Role{Name: "jim", Kind: "claude"}); err != nil {
		t.Fatal(err)
	}
	h.Send(map[string]any{"to": "jim", "act": "request", "subject": "s", "body": "b"}, "human", nil)
	var typed atomic.Int32
	sock := testsock.Path(t, "h.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				r := bufio.NewReader(c)
				for {
					l, err := r.ReadBytes('\n')
					if err != nil {
						return
					}
					var q struct{ ID, Method string }
					_ = json.Unmarshal(l, &q)
					var res any = map[string]any{}
					switch q.Method {
					case "agent.get":
						res = map[string]any{"agent": map[string]any{"name": "jim", "pane_id": "p1", "agent_status": "idle"}}
					case "agent.prompt":
						typed.Add(1)
						time.Sleep(20 * time.Millisecond)
					}
					b, _ := json.Marshal(map[string]any{"id": q.ID, "result": res})
					_, _ = c.Write(append(b, '\n'))
				}
			}()
		}
	}()
	pending := h.Pending("jim")
	if len(pending) != 1 {
		t.Fatal("no mail")
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := wake(&herdr.Client{Socket: sock}, h, "jim", "p1", pending); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if n := typed.Load(); n != 1 {
		t.Fatalf("typed %d times", n)
	}
}

func TestRecentMail(t *testing.T) {
	now := time.Now()
	if !recentMail(hive.Message{CreatedAt: now.Add(-time.Minute).UTC().Format(time.RFC3339Nano)}, now) {
		t.Fatal("new mail")
	}
	if recentMail(hive.Message{CreatedAt: now.Add(-time.Hour).UTC().Format(time.RFC3339Nano)}, now) || recentMail(hive.Message{}, now) {
		t.Fatal("old mail")
	}
}
