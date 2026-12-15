package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"go/format"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"scranton-branch-herdr/internal/testsock"
	"strings"
	"testing"
	"unicode/utf8"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/office"
)

// fakeRoster is n agents with wide (CJK, emoji) names, roles and tasks.
func fakeRoster(n int) []manageRow {
	rows := []manageRow{{Name: "god", Role: "orchestrator", Engine: "claude/opus", State: "idle", God: true, Live: true, Task: "plan the release"}}
	for i := 1; i < n; i++ {
		rows = append(rows, manageRow{Name: fmt.Sprintf("w%02d", i), Role: "开发者 · バックエンド 🚀 role " + strings.Repeat("長", i%7),
			Engine: "claude/sonnet", State: []string{"working", "idle", "offline", "blocked", "unknown"}[i%5],
			Task: "修复登录错误 and ship 🎉 " + strings.Repeat("任务", i%9), Unread: i % 4, Queued: i % 2, Sandbox: "bwrap"})
	}
	return rows
}

func visibleLines(out string) []string {
	return strings.Split(csiRe.ReplaceAllString(out, ""), "\r\n")
}

// Every size: exactly height lines, none wider than width-1 cells, and the
// selected row on screen, including with 40 agents and wide names.
func TestRenderManageFitsAndScrolls(t *testing.T) {
	rows := fakeRoster(40)
	notes := []manageNote{{When: "12:10", From: "god", Subject: "完成了 the 認証 refactor 🎉"}, {When: "12:11", From: "w03", Subject: "done"}}
	hires := []office.PendingHire{{HireRequest: office.HireRequest{Name: "newbie", Role: "测试员", Cwd: "/home/u/项目"}, From: "god"}}
	for _, sz := range [][2]int{{72, 18}, {80, 24}, {120, 30}, {200, 50}, {40, 10}} {
		for _, hs := range [][]office.PendingHire{nil, hires} {
			for _, sel := range []int{0, 1, 20, 39, 40} {
				out := renderManage("acme", hs, rows, notes, 3, sel, sz[0], sz[1], "ready")
				lines := visibleLines(out)
				if len(lines) != sz[1] {
					t.Fatalf("%v sel %d: %d lines, want %d", sz, sel, len(lines), sz[1])
				}
				for i, l := range lines {
					if w := strWidth(l); w > sz[0]-1 {
						t.Fatalf("%v sel %d line %d: %d cells > %d: %q", sz, sel, i, w, sz[0]-1, l)
					}
				}
				if sel < len(hs)+len(rows) && !strings.Contains(out, "▶") {
					t.Fatalf("%v sel %d: selection off screen", sz, sel)
				}
				if !strings.Contains(out, "q") {
					t.Fatalf("%v: help missing", sz)
				}
			}
		}
	}
}

func TestPadWide(t *testing.T) {
	for _, s := range []string{"名前テスト長い", "ab🚀cd", "étude", "plain"} {
		for n := 1; n < 12; n++ {
			if w := strWidth(pad(s, n)); w != n {
				t.Fatalf("pad(%q,%d) is %d cells", s, n, w)
			}
		}
	}
	if strWidth("名前") != 4 || strWidth("🚀") != 2 || strWidth("é") != 1 {
		t.Fatal("widths")
	}
}

func TestSplitKeys(t *testing.T) {
	cases := map[string][]string{
		"jj":                      {"j", "j"},
		"\x1b[A\x1b[Bq":           {"\x1b[A", "\x1b[B", "q"},
		"\x1b":                    {"\x1b"},
		"\x1bOA\r\n":              {"\x1bOA", "\r"},
		"\x1b[200~a\nb\x1b[201~k": {"\x1b[200~a\nb\x1b[201~", "k"},
		"名j":                      {"名", "j"},
	}
	for in, want := range cases {
		if got := splitKeys(in); strings.Join(got, "|") != strings.Join(want, "|") {
			t.Fatalf("%q: %q, want %q", in, got, want)
		}
	}
}

func TestReadInputPipe(t *testing.T) {
	r := bufio.NewReader(strings.NewReader("abc \n\n\x1b\n"))
	if l, ok := readInput(r); l != "abc" || !ok {
		t.Fatal(l, ok)
	}
	if l, ok := readInput(r); l != "" || !ok {
		t.Fatal("empty line", l, ok)
	}
	if _, ok := readInput(r); ok {
		t.Fatal("Esc must cancel")
	}
	if _, ok := readInput(r); ok {
		t.Fatal("EOF must cancel")
	}
}

func TestExpandPath(t *testing.T) {
	home, _ := os.UserHomeDir()
	for in, want := range map[string]string{
		"~":        home,
		"~/src/x":  filepath.Join(home, "src", "x"),
		"sub/dir":  "/base/sub/dir",
		"../up":    "/up",
		"/abs/./p": "/abs/p",
		" /trim/ ": "/trim",
	} {
		if got := expandPath(in, "/base"); got != want {
			t.Fatalf("%q: %q, want %q", in, got, want)
		}
	}
}

func TestFirstLineCutsByRune(t *testing.T) {
	s := firstLine(strings.Repeat("é", 100)+"\nnext", 80)
	if !utf8.ValidString(s) || utf8.RuneCountInString(s) != 80 {
		t.Fatalf("%q", s)
	}
}

func TestCheckConnector(t *testing.T) {
	for _, bad := range []struct{ id, url string }{{"sb", ""}, {"Bad", ""}, {"x", "file:///etc/passwd"}, {"x", "javascript:x"}, {"x", "https://"}} {
		if err := checkConnector(nil, bad.id, office.Connector{URL: bad.url, Command: "npx"}); err == nil {
			t.Fatalf("%+v accepted", bad)
		}
	}
	if err := checkConnector(nil, "github", office.Connector{URL: "https://api.example.com/mcp"}); err != nil {
		t.Fatal(err)
	}
}

// The usage of sb action lists exactly the manifest's actions.
func TestActionIDsMatchManifest(t *testing.T) {
	b, err := os.ReadFile("../../herdr-plugin.toml")
	if err != nil {
		t.Fatal(err)
	}
	var inToml []string
	for _, m := range regexp.MustCompile(`"action", "([a-z0-9-]+)"`).FindAllStringSubmatch(string(b), -1) {
		inToml = append(inToml, m[1])
	}
	got, want := strings.Join(sortedCopy(actionIDs), ","), strings.Join(sortedCopy(inToml), ",")
	if got != want {
		t.Fatalf("actionIDs %s, manifest %s", got, want)
	}
}

func sortedCopy(s []string) []string {
	c := append([]string(nil), s...)
	for i := range c {
		for j := i + 1; j < len(c); j++ {
			if c[j] < c[i] {
				c[i], c[j] = c[j], c[i]
			}
		}
	}
	return c
}

// Every Go file of the repo is gofmt-clean.
func TestGofmt(t *testing.T) {
	err := filepath.WalkDir("../..", func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (d.Name() == ".git" || d.Name() == "bin" || d.Name() == "testdata") {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(p, ".go") {
			return nil
		}
		src, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if out, err := format.Source(src); err != nil || string(out) != string(src) {
			t.Errorf("%s is not gofmt-clean (gofmt -w %s)", p, p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// Alt+D opened the dashboard's tab but an attached client stayed on the
// agent's pane (herdr focuses a new plugin tab on the server only): the next
// keys went to the agent. The tab is focused by its own call.
func TestDashboardTabTakesTheClientThere(t *testing.T) {
	sock := testsock.Path(t, "h.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	calls := make(chan string, 20)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			sc := bufio.NewScanner(conn)
			for sc.Scan() {
				var req struct {
					ID, Method string
					Params     map[string]any
				}
				_ = json.Unmarshal(sc.Bytes(), &req)
				var res any = map[string]any{}
				switch req.Method {
				case "pane.list":
					res = map[string]any{"panes": []any{map[string]any{"pane_id": "w1:p3", "label": "Office dashboard"}}}
				case "pane.process_info": // the pane a restart left: a shell
					res = map[string]any{"process_info": map[string]any{"foreground_processes": []any{map[string]any{"argv": []any{"/bin/bash"}}}}}
				case "plugin.pane.open":
					res = map[string]any{"plugin_pane": map[string]any{"pane": map[string]any{"pane_id": "w1:p9", "tab_id": "w1:t4"}}}
				case "tab.focus":
					calls <- fmt.Sprint(req.Params["tab_id"])
				}
				b, _ := json.Marshal(map[string]any{"id": req.ID, "result": res})
				_, _ = conn.Write(append(b, '\n'))
			}
			conn.Close()
		}
	}()
	if err := openDashboard(&herdr.Client{Socket: sock}, pluginCtx{WorkspaceID: "w1"}); err != nil {
		t.Fatal(err)
	}
	select {
	case id := <-calls:
		if id != "w1:t4" {
			t.Fatal(id)
		}
	default:
		t.Fatal("the new tab was not focused")
	}
}
