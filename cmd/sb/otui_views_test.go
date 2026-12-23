package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"scranton-branch-herdr/internal/hive"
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
	// Boxes with handles, step edges, and the counts by each end.
	for _, want := range []string{"╭", "┴", "┬", "▼3", "▲1", "≡ 9 tasks"} {
		if !strings.Contains(out, want) {
			t.Fatalf("diagram: missing %q in\n%s", want, out)
		}
	}
	pairs := mailPairs(m.d.Mail, map[string]bool{"god": true, "w01": true, "w02": true, "w03": true, "human": true})
	got := map[string][2]int{}
	for _, p := range pairs {
		got[p.a+"-"+p.b] = [2]int{p.ab, p.ba}
	}
	if got["god-w01"] != [2]int{3, 1} || got["god-human"] != [2]int{0, 1} || got["god-w02"] != [2]int{1, 0} {
		t.Fatalf("pairs %v", got)
	}
	// Select by key and by click; Esc goes back to the list.
	// The arrows go to the nearest box that way: down from god is an
	// agent of the row below, up comes back.
	god := m.gPos[0]
	m.Update(tkey("down"))
	if p, ok := m.gPos[m.sel[navAgents]]; !ok || m.sel[navAgents] == 0 || p[1] <= god[1] {
		t.Fatalf("down: sel %d at %v (god at %v)", m.sel[navAgents], p, god)
	}
	m.Update(tkey("up"))
	if m.sel[navAgents] != 0 {
		t.Fatalf("up: sel %d", m.sel[navAgents])
	}
	m.View()
	x, y := zoneAt(t, m, "agent:1")
	m.Update(click(x, y))
	out = checkFits(t, m, "graph sel")
	if !strings.Contains(out, "Mail · Dwight") || !strings.Contains(out, "← god") {
		t.Fatalf("selected mail:\n%s", out)
	}
	x, y = zoneAt(t, m, "agent:3")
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
	m.Update(tkey("v")) // newest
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

// On the graph, the selected agent's open tasks are listed beside it: one
// dragged onto another agent's box is that agent's now (the old owner is
// told to stop, the orchestrator to dispatch it), and T does the same from
// the keyboard.
func TestTUIGraphHandOver(t *testing.T) {
	m := liveTUI(t)
	m.w, m.ht = 160, 45
	file := filepath.Join(m.h.Root, "tasks.json")
	if err := os.WriteFile(file, []byte(`[{"id":"t1","title":"API","status":"doing","owner":"jim"},{"id":"t2","title":"Page","status":"todo","assignee":"jim"},{"id":"t3","title":"Old","status":"done","assignee":"jim"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := m.h.EnsureAgent(hive.Role{Name: "pam", Kind: "claude"}); err != nil {
		t.Fatal(err)
	}
	load := func() { m.ld.stale.Store(true); m.Update(dataMsg{d: m.ld.load("")}) }
	load()
	var names []string
	jim, pam := -1, -1
	for i, r := range m.d.Rows {
		names = append(names, r.Name)
		switch r.Name {
		case "jim":
			jim = i
		case "pam":
			pam = i
		}
	}
	if jim < 0 || pam < 0 {
		t.Fatalf("rows %v", names)
	}
	m.vf.graph = true
	m.sel[navAgents] = jim
	out := wantFrame(t, "graph", m)
	if !strings.Contains(out, "≡ 2 tasks") || !strings.Contains(out, "Tasks") || !strings.Contains(out, "API") || strings.Contains(out, "Old") {
		t.Fatalf("jim's tasks:\n%s", out)
	}
	// Drag t1 from the panel onto pam's box.
	x, y := zoneAt(t, m, "gtask:t1")
	m.Update(click(x, y))
	if m.gDrag != "t1" {
		t.Fatalf("drag %q", m.gDrag)
	}
	x, y = zoneAt(t, m, "agent:"+itoa(pam))
	m.Update(tea.MouseMsg{X: x, Y: y, Action: tea.MouseActionMotion})
	if !strings.Contains(m.status, "give t1 to pam") {
		t.Fatalf("status %q", m.status)
	}
	_, cmd := m.Update(tea.MouseMsg{X: x, Y: y, Button: tea.MouseButtonLeft, Action: tea.MouseActionRelease})
	if cmd == nil {
		t.Fatal("the drop did nothing")
	}
	m.Update(cmd())
	load()
	b, _ := os.ReadFile(file)
	if s := string(b); !strings.Contains(s, `"owner": "pam"`) && !strings.Contains(s, `"owner":"pam"`) {
		t.Fatalf("after the drop: %s", s)
	}
	if len(m.h.Pending("jim")) == 0 {
		t.Fatal("jim was not told to stop")
	}
	// T: pick the task, then who gets it.
	m.sel[navAgents] = jim
	m.View()
	pressAll(m, "T")
	if m.modal == nil || !strings.Contains(m.modal.title, "Hand over") {
		t.Fatalf("T: %+v", m.modal)
	}
	pressAll(m, "enter")
	if m.modal == nil || !strings.Contains(m.modal.title, "Who does") {
		t.Fatalf("then: %+v", m.modal)
	}
	// Dropped outside any box: nothing changes.
	m.closeModal()
	m.View()
	x, y = zoneAt(t, m, "gtask:t2")
	m.Update(click(x, y))
	if _, cmd := m.Update(tea.MouseMsg{X: 0, Y: m.ht - 1, Button: tea.MouseButtonLeft, Action: tea.MouseActionRelease}); cmd != nil || m.gDrag != "" {
		t.Fatal("a drop outside the boxes did something")
	}
}
