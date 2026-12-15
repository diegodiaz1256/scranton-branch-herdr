package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"scranton-branch-herdr/internal/testsock"
	"testing"
	"time"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

// bigOffice: 15 live agents, 2000 messages (each inbox's newest 200/15
// unread, the rest filed) with their log lines, full activity feeds and a
// herdr that answers at once.
func bigOffice(tb testing.TB) (*herdr.Client, *hive.Hive) {
	tb.Helper()
	tb.Setenv("SB_HOME", tb.TempDir())
	tb.Setenv("HOME", tb.TempDir())
	tb.Setenv("SB_STALL_SECS", "0")
	h, err := hive.Open(filepath.Join(tb.TempDir(), "hive"))
	if err != nil {
		tb.Fatal(err)
	}
	var names []string
	var agents []any
	for i := 0; i < 15; i++ {
		n := fmt.Sprintf("agent%02d", i)
		if i == 0 {
			n = "god"
		}
		names = append(names, n)
		pane := fmt.Sprintf("w1:p%d", i+1)
		_ = h.EnsureAgent(hive.Role{Name: n, Kind: "claude", Role: "backend developer: APIs", Goal: "ship", Orchestrator: i == 0, Sandbox: "claude-native"})
		_ = office.SaveSpec(h, &office.LaunchSpec{Name: n, Kind: "claude", Pane: pane})
		agents = append(agents, map[string]any{"name": n, "pane_id": pane, "agent": "claude", "agent_status": "working"})
		for k := 0; k < 200; k++ {
			_ = h.AppendActivity(n, hive.Activity{Kind: "tool", Tool: "Bash", Target: "go test ./internal/office -run TestSomething"})
		}
	}
	_ = h.UpdateOffice(func(o *hive.Office) { o.Orchestrator = "god" })
	log, _ := os.OpenFile(filepath.Join(h.Root, "log.jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	at := time.Now().Add(-48 * time.Hour)
	for i := 0; i < 2000; i++ {
		from, to := names[i%15], names[(i+1+i%7)%15]
		ts := at.Add(time.Duration(i) * time.Minute).UTC().Format(time.RFC3339Nano)
		m := hive.Message{ID: fmt.Sprintf("2026-12-14T10-%02d-%02d-000Z-%06d", i/60%60, i%60, i), Conversation: fmt.Sprintf("conv-%d", i/4), From: from, To: to, Act: "request",
			Subject: "please look at the failing test in the API", Body: "a body of a few lines that says what to do and where", CreatedAt: ts, RequiresReply: true}
		dir := filepath.Join(h.AgentDir(to), "inbox")
		if i < 1800 {
			dir = filepath.Join(dir, ".done")
		}
		_ = os.MkdirAll(dir, 0o755)
		b, _ := json.Marshal(m)
		_ = os.WriteFile(filepath.Join(dir, m.ID+".json"), b, 0o644)
		l, _ := json.Marshal(map[string]any{"kind": "msg", "id": m.ID, "from": from, "to": to, "act": m.Act, "subject": m.Subject, "delivered": []string{to}, "ts": ts})
		fmt.Fprintf(log, "%s\n", l)
		for _, k := range []string{"wake", "claim", "steer"} {
			fmt.Fprintf(log, `{"kind":%q,"agent":%q,"ts":%q}`+"\n", k, to, ts)
		}
	}
	log.Close()
	sock := testsock.Path(tb, "h.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				sc := bufio.NewScanner(conn)
				for sc.Scan() {
					var req struct{ ID, Method string }
					_ = json.Unmarshal(sc.Bytes(), &req)
					b, _ := json.Marshal(map[string]any{"id": req.ID, "result": map[string]any{"agents": agents}})
					conn.Write(append(b, '\n'))
				}
			}()
		}
	}()
	return &herdr.Client{Socket: sock}, h
}

func BenchmarkRoutePass(b *testing.B) {
	c, h := bigOffice(b)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := office.RouteAndWake(c, h); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkTUIRefresh(b *testing.B) {
	c, h := bigOffice(b)
	l := newLoader(c, h)
	b.Run("first", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			newLoader(c, h).load("agent01")
		}
	})
	l.load("agent01")
	b.Run("next", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			l.load("agent01")
		}
	})
}

func BenchmarkTUIView(b *testing.B) {
	c, h := bigOffice(b)
	m := newTUIModel(c, h, pluginCtx{}, true)
	m.d = m.ld.load("agent01")
	m.w, m.ht = 200, 50
	for v := 0; v < 10; v++ {
		m.nav = v
		b.Run(fmt.Sprint(v), func(b *testing.B) {
			for i := 0; i < b.N; i++ {
				_ = m.View()
			}
		})
	}
}
