package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
)

// checkFits: exactly h lines of exactly w cells.
func checkFits(t *testing.T, m *tuiModel, what string) string {
	t.Helper()
	out := m.View()
	lines := strings.Split(out, "\n")
	if len(lines) != m.ht {
		t.Fatalf("%s %dx%d: %d lines", what, m.w, m.ht, len(lines))
	}
	for i, l := range lines {
		if w := ansi.StringWidth(l); w != m.w {
			t.Fatalf("%s %dx%d line %d: %d cells: %q", what, m.w, m.ht, i, w, ansi.Strip(l))
		}
	}
	return ansi.Strip(out)
}

func graphTUI(w, h int) *tuiModel {
	m := fakeTUI(w, h)
	m.d.Rows = m.d.Rows[:5]
	m.d.Rows[1].Display = "Dwight"
	now := m.clock
	for i := 0; i < 3; i++ {
		m.d.Mail = append(m.d.Mail, logMsg{At: now.Add(-time.Duration(10-i) * time.Minute), From: "god", To: "w01", Subject: "do the API"})
	}
	m.d.Mail = append(m.d.Mail, logMsg{At: now.Add(-2 * time.Minute), From: "w01", To: "god", Subject: "API done"},
		logMsg{At: now.Add(-1 * time.Minute), From: "human", To: "god", Subject: "ship it"},
		logMsg{At: now, From: "god", To: "all", Subject: "standup", Delivered: []string{"w02", "w03"}})
	return m
}

func TestTUIAgentsGraph(t *testing.T) {
	m := graphTUI(160, 45)
	m.Update(tkey("v"))
	if !m.vf.graph {
		t.Fatal("v: no graph")
	}
	out := checkFits(t, m, "graph")
	for _, want := range []string{"Graph · 5 agents", "god ★", "Dwight", "plan the release", "Mail · god", "4 sent · 2 received", "→ w01", "you", "messages"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in\n%s", want, out)
		}
	}
	braille := false
	for _, r := range out {
		if r > 0x2800 && r <= 0x28FF {
			braille = true
		}
	}
	if !braille {
		t.Fatalf("no edges drawn:\n%s", out)
	}
	pairs := mailPairs(m.d.Mail, map[string]bool{"god": true, "w01": true, "w02": true, "w03": true, "human": true})
	got := map[string][2]int{}
	for _, p := range pairs {
		got[p.a+"-"+p.b] = [2]int{p.ab, p.ba}
	}
	if got["god-w01"] != [2]int{3, 1} || got["god-human"] != [2]int{0, 1} || got["god-w02"] != [2]int{1, 0} {
		t.Fatalf("pairs %v", got)
	}
	// A count with its arrow, on the god-w01 edge.
	if !strings.Contains(out, "3") || !strings.ContainsAny(out, "→←↑↓↗↘↙↖") {
		t.Fatalf("no arrows:\n%s", out)
	}
	// Select by key and by click; Esc goes back to the list.
	m.Update(tkey("right"))
	if m.sel[navAgents] != 1 {
		t.Fatalf("right: sel %d", m.sel[navAgents])
	}
	out = checkFits(t, m, "graph sel")
	if !strings.Contains(out, "Mail · Dwight") || !strings.Contains(out, "← god") {
		t.Fatalf("selected mail:\n%s", out)
	}
	x, y := zoneAt(t, m, "agent:3")
	m.Update(click(x, y))
	if m.sel[navAgents] != 3 {
		t.Fatalf("click: sel %d", m.sel[navAgents])
	}
	m.Update(tkey("esc"))
	if m.vf.graph {
		t.Fatal("esc keeps the graph")
	}
	for _, sz := range [][2]int{{80, 24}, {200, 50}, {60, 16}, {40, 10}} {
		g := graphTUI(sz[0], sz[1])
		g.vf.graph = true
		checkFits(t, g, "graph")
		g = fakeTUI(sz[0], sz[1]) // 30 agents, no mail
		g.vf.graph = true
		checkFits(t, g, "graph 30")
	}
}

func TestTUITasksSearch(t *testing.T) {
	m := fakeTUI(120, 40)
	m.setNav(navTasks)
	m.Update(tkey("/"))
	if !m.typing() {
		t.Fatal("/: no search box")
	}
	for _, r := range "blocked" {
		m.Update(tkey(string(r)))
	}
	cols := m.kanban()
	if len(cols[0])+len(cols[1])+len(cols[3]) != 0 || len(cols[2]) != 3 {
		t.Fatalf("search: %d %d %d %d", len(cols[0]), len(cols[1]), len(cols[2]), len(cols[3]))
	}
	m.Update(tkey("enter"))
	out := checkFits(t, m, "tasks search")
	if !strings.Contains(out, "3 of 12") || !strings.Contains(out, "blocked") {
		t.Fatalf("search line:\n%s", out)
	}
	m.Update(tkey("esc")) // clears the search
	if m.taskFiltered() {
		t.Fatal("esc keeps the search")
	}
	m.Update(tkey("f")) // backlog
	m.Update(tkey("f")) // to do
	if m.vf.taskStatus != "todo" {
		t.Fatalf("status filter %q", m.vf.taskStatus)
	}
	cols = m.kanban()
	if len(cols[0]) != 3 || len(cols[1]) != 0 {
		t.Fatalf("status filter: %d %d", len(cols[0]), len(cols[1]))
	}
	out = checkFits(t, m, "tasks filter")
	if !strings.Contains(out, "f to do") {
		t.Fatalf("filter line:\n%s", out)
	}
	m.w, m.ht = 70, 20
	checkFits(t, m, "tasks narrow")
}

func TestTUIDelivsSearchFilterSort(t *testing.T) {
	m := fakeTUI(140, 40)
	m.d.Delivs = append(m.d.Delivs, deliverable{Rel: "w01/site/index.html", Path: "/h/agents/w01/site/index.html", ModTime: m.clock.Add(-30 * time.Hour), Size: 10})
	m.setNav(navDelivs)
	m.Update(tkey("/"))
	for _, r := range "report-1" {
		m.Update(tkey(string(r)))
	}
	m.Update(tkey("enter"))
	if n := len(m.delivs()); n != 3 {
		t.Fatalf("search: %d", n)
	}
	out := checkFits(t, m, "delivs search")
	if !strings.Contains(out, "Deliverables · 3 of 13") || !strings.Contains(out, "report-1") {
		t.Fatalf("search:\n%s", out)
	}
	m.Update(tkey("esc"))
	if m.delivFiltered() {
		t.Fatal("esc keeps the search")
	}
	m.Update(tkey("f")) // .html
	if l := m.delivs(); m.vf.delivType != ".html" || len(l) != 1 || l[0].Rel != "w01/site/index.html" {
		t.Fatalf("type filter %q: %v", m.vf.delivType, l)
	}
	m.Update(tkey("f")) // .md
	m.Update(tkey("f")) // all
	m.Update(tkey("F")) // research (sorted: research, w01)
	if l := m.delivs(); m.vf.delivAgent != "research" || len(l) != 12 {
		t.Fatalf("folder filter %q: %d", m.vf.delivAgent, len(l))
	}
	m.Update(tkey("F"))
	if l := m.delivs(); m.vf.delivAgent != "w01" || len(l) != 1 {
		t.Fatalf("folder filter %q: %d", m.vf.delivAgent, len(l))
	}
	out = checkFits(t, m, "delivs folder")
	if !strings.Contains(out, "F w01") {
		t.Fatalf("filter line:\n%s", out)
	}
	m.Update(tkey("esc"))
	m.Update(tkey("v"))
	if l := m.delivs(); !strings.HasPrefix(l[0].Rel, "2026-12-11-报告/report-0") {
		t.Fatalf("by name: %s", l[0].Rel)
	}
	m.Update(tkey("v"))
	if l := m.delivs(); !strings.HasSuffix(l[0].Rel, "report-11.md") {
		t.Fatalf("by size: %s", l[0].Rel)
	}
	if out := checkFits(t, m, "delivs size"); !strings.Contains(out, "by size") {
		t.Fatalf("sort title:\n%s", out)
	}
	m.w, m.ht = 70, 20
	checkFits(t, m, "delivs narrow")
}

func TestTUIDelivHistory(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	dir := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=Pam", "-c", "user.email=pam@example.com", "-c", "commit.gpgsign=false"}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+filepath.Join(dir, "none"), "GIT_CONFIG_NOSYSTEM=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	git("init", "-q")
	sub := filepath.Join(dir, "research")
	_ = os.MkdirAll(sub, 0o755)
	p := filepath.Join(sub, "notes.md")
	_ = os.WriteFile(p, []byte("the very first draft\n"), 0o644)
	git("add", "-A")
	git("commit", "-q", "-m", "first version")
	_ = os.WriteFile(p, []byte("the final text\n"), 0o644)
	git("commit", "-q", "-am", "second version")

	top, cs, err := fileHistory(p)
	if err != nil || len(cs) != 2 || cs[0].Subject != "second version" || cs[1].Author != "Pam" || cs[1].Path != "research/notes.md" || top == "" {
		t.Fatalf("history %q %+v %v", top, cs, err)
	}
	m := fakeTUI(140, 40)
	st, _ := os.Stat(p)
	m.d.Delivs = []deliverable{{Rel: "notes.md", Path: p, ModTime: st.ModTime(), Size: st.Size()}}
	m.setNav(navDelivs)
	cmd := m.update(tkey("H"))
	if cmd == nil {
		t.Fatal("H: no command")
	}
	m.Update(cmd())
	out := checkFits(t, m, "history")
	for _, want := range []string{"History · notes.md", "second version", "first version", "Pam", "the final text"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in\n%s", want, out)
		}
	}
	m.Update(tkey("down"))
	cmd = m.update(tkey("enter"))
	if cmd == nil {
		t.Fatal("enter: no command")
	}
	m.Update(cmd())
	out = checkFits(t, m, "old version")
	if !strings.Contains(out, "the very first draft") || strings.Contains(out, "the final text") {
		t.Fatalf("old version:\n%s", out)
	}
	m.Update(tkey("H"))
	if m.histOpen() {
		t.Fatal("H keeps the history")
	}
	// Outside a repository: it says so.
	q := filepath.Join(t.TempDir(), "x.md")
	_ = os.WriteFile(q, []byte("x"), 0o644)
	if _, _, err := fileHistory(q); err == nil {
		t.Fatal("history outside a repo")
	}
}
