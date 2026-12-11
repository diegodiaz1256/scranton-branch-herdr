package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"scranton-branch-herdr/internal/avatar"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

// fakeDash is a full dashboard: roster, feed, threads, cards and files,
// with wide and hostile text.
func fakeDash(tab int) dashView {
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	rows := fakeRoster(30)
	v := dashView{Session: "acme", Rows: rows, Tab: tab, Clock: now, Status: "ready", Now: map[string]agentNow{}}
	v.Now["w01"] = agentNow{InTurn: true, TurnStart: now.Add(-133 * time.Second), Tool: "Bash", Target: "go test ./internal/... \x1b[2J", LastReply: "全部通过 🎉"}
	for i := 0; i < 80; i++ {
		v.Feed = append(v.Feed, feedItem{At: now.Add(-time.Duration(i) * time.Minute), Agent: fmt.Sprintf("w%02d", i%9), Kind: []string{"tool", "prompt", "stop", "msg", "denied"}[i%5],
			Detail: "Edit …/src/认证/登录.go \x1b]0;pwn\x07 " + strings.Repeat("x", i)})
	}
	for i := 0; i < 25; i++ {
		irt := "m0"
		v.Threads = append(v.Threads, thread{ID: fmt.Sprintf("conv-%d", i), Subject: "评审 the 認証 refactor 🚀 " + strings.Repeat("z", i), Status: []string{"open", "answered", "info"}[i%3],
			Last: now.Add(-time.Duration(i) * time.Hour), WithUser: i%2 == 0,
			Msgs: []hive.Message{{ID: "m0", From: "god", To: "w01", Act: "request", Subject: "s", Body: "line one\nline 2 \x1b[38;5;9m", RequiresReply: true, CreatedAt: now.Format(time.RFC3339Nano)},
				{ID: "m1", From: "w01", To: "god", Act: "done", InReplyTo: &irt, Body: "ok", CreatedAt: now.Format(time.RFC3339Nano)}}})
	}
	for i := 0; i < 12; i++ {
		v.Tasks = append(v.Tasks, taskCard{ID: fmt.Sprint(i), Title: "修复 bug " + strings.Repeat("长", i), Status: []string{"doing", "todo", "done", "blocked"}[i%4], Assignee: "w01", Priority: "P1"})
		v.Delivs = append(v.Delivs, deliverable{Rel: "2026-12-11-报告/report-" + fmt.Sprint(i) + ".md", Path: "/h/research/x.md", ModTime: now.Add(-time.Duration(i) * time.Hour), Size: int64(i) * 3000})
	}
	return v
}

// Every view, every size: exactly height lines, none wider than width-1,
// the selection on screen, the tab bar and the help present, no escape
// sequence from agent text.
func TestRenderDashFits(t *testing.T) {
	for _, sz := range [][2]int{{80, 24}, {200, 50}, {72, 18}, {40, 10}, {120, 30}} {
		for tab := 0; tab < nTabs; tab++ {
			for _, sel := range []int{0, 5, 23, 79} {
				v := fakeDash(tab)
				v.Width, v.Height = sz[0], sz[1]
				v.Sel, v.FeedSel, v.ThreadSel, v.TaskSel = min(sel, 29), sel, min(sel, 24), min(sel, 23)
				out := renderDash(v)
				lines := visibleLines(out)
				if len(lines) != sz[1] {
					t.Fatalf("%v tab %d sel %d: %d lines", sz, tab, sel, len(lines))
				}
				for i, l := range lines {
					if w := strWidth(l); w > sz[0]-1 {
						t.Fatalf("%v tab %d sel %d line %d: %d cells: %q", sz, tab, sel, i, w, l)
					}
				}
				if !strings.Contains(out, "▶") {
					t.Fatalf("%v tab %d sel %d: no selection", sz, tab, sel)
				}
				for _, bad := range []string{"\x1b[2J", "\x1b]0;", "\x07", "\x1b[38;5;9m"} {
					if strings.Contains(out, bad) {
						t.Fatalf("%v tab %d: unsanitized %q", sz, tab, bad)
					}
				}
				if sz[0] >= 80 && !strings.Contains(out, "Activity") {
					t.Fatalf("%v tab %d: no tab bar", sz, tab)
				}
			}
		}
	}
	// The reader too.
	v := fakeDash(tabConvs)
	for _, sz := range [][2]int{{80, 24}, {200, 50}, {40, 10}} {
		v.Width, v.Height = sz[0], sz[1]
		v.Reader = threadReader(v.Threads[3], sz[0]-1, v.Clock)
		v.Reader.Top = 1000
		lines := visibleLines(renderDash(v))
		if len(lines) != sz[1] {
			t.Fatalf("reader %v: %d lines", sz, len(lines))
		}
		for _, l := range lines {
			if strWidth(l) > sz[0]-1 {
				t.Fatalf("reader %v: wide %q", sz, l)
			}
		}
	}
}

// The Agents view shows what a working agent does now and the selected
// agent's detail.
func TestRenderAgentsDoing(t *testing.T) {
	v := fakeDash(tabAgents)
	v.Width, v.Height, v.Sel = 200, 50, 1
	v.Rows[1].Live, v.Rows[1].State = true, "working"
	out := csiRe.ReplaceAllString(renderDash(v), "")
	for _, want := range []string{"▸ Bash go test", "2m13s", "said: 全部通过", "1 Agents", "2 Activity", "3 Conversations (9 open)", "4 Tasks"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in\n%s", want, out)
		}
	}
}

func TestNowFrom(t *testing.T) {
	ts := func(s int) string { return time.Unix(int64(1000+s), 0).UTC().Format(time.RFC3339Nano) }
	n := nowFrom([]hive.Activity{{Ts: ts(0), Kind: "prompt", Text: "go"}, {Ts: ts(5), Kind: "tool", Tool: "Read", Target: "a.go"}, {Ts: ts(9), Kind: "stop", Text: "done"}})
	if n.InTurn || n.LastReply != "done" || n.Tool != "Read" {
		t.Fatalf("%+v", n)
	}
	n = nowFrom([]hive.Activity{{Ts: ts(0), Kind: "stop"}, {Ts: ts(5), Kind: "tool", Tool: "Bash", Target: "ls"}})
	if !n.InTurn || n.doing(time.Unix(1065, 0)) != "Bash ls · 1m00s" {
		t.Fatalf("%+v %q", n, n.doing(time.Unix(1065, 0)))
	}
}

// Threads: grouped by conversation, open until a request is answered;
// the human's reply answers the newest agent message in the thread.
func TestThreadsAndReply(t *testing.T) {
	h, err := hive.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"god", "jim"} {
		_ = h.EnsureAgent(hive.Role{Name: n, Kind: "claude", Cwd: "/tmp"})
	}
	_ = h.UpdateOffice(func(o *hive.Office) { o.Orchestrator = "god" })
	q := h.Send(map[string]any{"to": "jim", "act": "request", "subject": "build it", "conversation": "conv-a"}, "god", nil)
	var mc mailCache
	th := mc.threads(h)
	if len(th) != 1 || th[0].Status != "open" || th[0].who() != "god → jim" {
		t.Fatalf("%+v", th)
	}
	h.Send(map[string]any{"act": "done", "subject": "built", "conversation": "conv-a", "in_reply_to": q.ID}, "jim", nil)
	h.Send(map[string]any{"to": "human", "act": "query", "subject": "ship?", "conversation": "conv-b"}, "god", nil)
	th = mc.threads(h)
	st := map[string]string{}
	for _, x := range th {
		st[x.ID] = x.Status
	}
	if st["conv-a"] != "answered" || st["conv-b"] != "open" {
		t.Fatalf("statuses %v", st)
	}
	var b thread
	for _, x := range th {
		if x.ID == "conv-b" {
			b = x
		}
	}
	if !b.WithUser {
		t.Fatal("conv-b is with the human")
	}
	to, p := humanReply(b, "yes")
	if to != "god" || p["act"] != "inform" || p["conversation"] != "conv-b" || p["in_reply_to"] != b.Msgs[0].ID {
		t.Fatalf("reply %s %v", to, p)
	}
	m := h.Send(p, "human", nil)
	th = mc.threads(h)
	for _, x := range th {
		if x.ID == "conv-b" && (x.Status != "answered" || len(x.Msgs) != 2) {
			t.Fatalf("after reply %+v (%s)", x, m.ID)
		}
	}
}

func TestTasksAndDeliverables(t *testing.T) {
	h, err := hive.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(h.Root, "tasks.json"), []byte(`[{"id":"t1","title":"done one","status":"done"},{"id":"t2","title":"now","status":"doing","assignee":"jim"},{"title":"later"}]`), 0o644)
	ts := loadTasks(h)
	if len(ts) != 3 || ts[0].ID != "t2" || ts[1].Status != "todo" || ts[2].Status != "done" {
		t.Fatalf("%+v", ts)
	}
	d := filepath.Join(h.Root, "research", "2026-12-11-x")
	_ = os.MkdirAll(d, 0o755)
	_ = os.WriteFile(filepath.Join(d, "old.md"), []byte("a"), 0o644)
	_ = os.Chtimes(filepath.Join(d, "old.md"), time.Now().Add(-time.Hour), time.Now().Add(-time.Hour))
	_ = os.WriteFile(filepath.Join(d, "new.html"), []byte("b"), 0o644)
	_ = os.Symlink("/etc", filepath.Join(h.Root, "research", "link"))
	ds := loadDeliverables(h, 10)
	if len(ds) != 2 || !strings.HasSuffix(ds[0].Rel, "new.html") || !isRich(ds[0].Path) || isRich(ds[1].Path) {
		t.Fatalf("%+v", ds)
	}
}

func TestWrapText(t *testing.T) {
	l := wrapText("alpha beta gamma delta 认证认证认证认证认证认证", 12, 0)
	for _, s := range l {
		if strWidth(s) > 12 {
			t.Fatalf("wide %q", s)
		}
	}
	if got := wrapText("aa bb cc dd ee ff gg hh ii jj", 8, 2); len(got) != 2 || !strings.HasSuffix(got[1], "…") {
		t.Fatalf("%q", got)
	}
}

// Avatars at 80x24 in every icon mode: the roster and the hire requests
// carry the icon, the selected one its portrait, and the frame still fits.
func TestRenderAvatarsFit(t *testing.T) {
	for _, m := range []avatar.Mode{avatar.Nerd, avatar.ASCII, avatar.None} {
		for _, sz := range [][2]int{{80, 24}, {200, 50}} {
			for _, sel := range []int{0, 1, 2} {
				v := fakeDash(tabAgents)
				v.Icons, v.Width, v.Height, v.Sel = m, sz[0], sz[1], sel
				v.Hires = fakeHires()
				for i := range v.Rows {
					v.Rows[i].Icon = avatar.For(v.Rows[i].Name, v.Rows[i].Role, v.Rows[i].Engine, v.Rows[i].God, m).Prefix()
				}
				out := renderDash(v)
				lines := visibleLines(out)
				if len(lines) != sz[1] {
					t.Fatalf("%s %v sel %d: %d lines", m, sz, sel, len(lines))
				}
				for _, l := range lines {
					if strWidth(l) > sz[0]-1 {
						t.Fatalf("%s %v sel %d: wide %q", m, sz, sel, l)
					}
				}
				plain := csiRe.ReplaceAllString(out, "")
				if m == avatar.ASCII && !strings.Contains(plain, "* god") {
					t.Fatalf("%s: no crown on god:\n%s", m, plain)
				}
				if m != avatar.None && sel < 2 && !strings.Contains(plain, "|") && !strings.Contains(plain, "▀") {
					t.Fatalf("%s sel %d: no portrait", m, sel)
				}
			}
		}
	}
}

func fakeHires() []office.PendingHire {
	return []office.PendingHire{{HireRequest: office.HireRequest{Name: "newbie", Role: "QA 测试员", Cwd: "/home/u/项目", Goal: "test it all"}, From: "god"},
		{HireRequest: office.HireRequest{Name: "pam", Role: "designer"}, From: "god"}}
}
