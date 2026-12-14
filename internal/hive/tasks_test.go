package hive

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func tasksHive(t *testing.T, body string) (*Hive, string) {
	t.Helper()
	h, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(h.Root, "tasks.json")
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return h, p
}

func TestPatchTaskKeepsTheRest(t *testing.T) {
	h, p := tasksHive(t, `{"version":3,"tasks":[{"zeta":1,"id":"a","title":"x <y> & z","cost":12345678901234567890},{"id":"b","title":"B","status":"doing","assignee":"jim"}]}`)
	before, after, err := h.PatchTask("b", map[string]any{"status": "cancelled", "assignee": nil})
	if err != nil || before["assignee"] != "jim" || after["assignee"] != nil || after["cancelledAt"] == nil {
		t.Fatalf("%v %v %v", before, after, err)
	}
	b, _ := os.ReadFile(p)
	s := string(b)
	for _, want := range []string{`"version": 3`, `"x <y> & z"`, "12345678901234567890", `"status": "cancelled"`} {
		if !strings.Contains(s, want) {
			t.Fatalf("missing %s in %s", want, s)
		}
	}
	if strings.Index(s, "zeta") > strings.Index(s, `"a"`) {
		t.Fatal("an untouched card's keys were reordered")
	}
	if _, after, _ = h.PatchTask("b", map[string]any{"status": "todo"}); after["cancelledAt"] != nil {
		t.Fatal("reopened card keeps cancelledAt")
	}
	if _, _, err := h.PatchTask("gone", map[string]any{"status": "todo"}); err != ErrNoTask {
		t.Fatal(err)
	}
}

// Views adding cards at once, while the orchestrator rewrites the file with
// its own tools (truncate, then write): no card of a view is lost to
// another view, and a half-written file is never taken for the truth.
func TestEditTasksConcurrent(t *testing.T) {
	h, p := tasksHive(t, "[]\n")
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := h.AddTask(map[string]any{"title": fmt.Sprint("t", i)}); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	var list []map[string]any
	b, _ := os.ReadFile(p)
	if json.Unmarshal(b, &list) != nil || len(list) != 12 {
		t.Fatalf("%d cards", len(list))
	}
	ids := map[any]bool{}
	for _, c := range list {
		ids[c["id"]] = true
	}
	if len(ids) != 12 {
		t.Fatal("duplicate ids")
	}
	// Half-written: waits for the writer, then edits what it wrote.
	os.WriteFile(p, []byte(`[{"id":"a","ti`), 0o644)
	go func() {
		time.Sleep(300 * time.Millisecond)
		os.WriteFile(p, []byte(`[{"id":"a","title":"A","status":"todo"}]`), 0o644)
	}()
	if _, after, err := h.PatchTask("a", map[string]any{"status": "doing"}); err != nil || after["title"] != "A" {
		t.Fatalf("%v %v", after, err)
	}
	// Broken for good: refused and left as it is.
	os.WriteFile(p, []byte("[oops"), 0o644)
	if _, err := h.AddTask(map[string]any{"title": "x"}); err != ErrTasksBusy {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p); string(b) != "[oops" {
		t.Fatal("a broken file was overwritten")
	}
}

// A bubblewrapped orchestrator has the file itself bound: same inode.
func TestEditTasksInPlaceForBwrap(t *testing.T) {
	h, p := tasksHive(t, `[{"id":"a","title":"a long title that shrinks","status":"todo"}]`)
	if err := h.EnsureAgent(Role{Name: "god", Kind: "codex", Orchestrator: true, Sandbox: "bwrap"}); err != nil {
		t.Fatal(err)
	}
	st, _ := os.Stat(p)
	if _, _, err := h.PatchTask("a", map[string]any{"title": "s"}); err != nil {
		t.Fatal(err)
	}
	st2, _ := os.Stat(p)
	if !os.SameFile(st, st2) {
		t.Fatal("the bound file was replaced")
	}
	if b, _ := os.ReadFile(p); !json.Valid(b) {
		t.Fatalf("%s", b)
	}
}

func TestTaskNotices(t *testing.T) {
	c := func(status, who string) map[string]any {
		return map[string]any{"id": "t1", "title": "API", "status": status, "assignee": who}
	}
	to := func(ns []TaskNotice) (s string) {
		for _, n := range ns {
			s += n.To + ":" + n.Subject + "|"
		}
		return
	}
	for _, x := range []struct {
		b, a map[string]any
		want []string
		n    int
	}{
		{nil, c("todo", "jim"), []string{"god:New task"}, 1},
		{c("doing", "jim"), c("cancelled", "jim"), []string{"jim:Task cancelled", "god:"}, 2},
		{c("doing", "jim"), c("doing", "pam"), []string{"jim:Task reassigned", "god:"}, 2},
		{c("backlog", "jim"), c("cancelled", "jim"), []string{"god:"}, 1},
		{c("doing", "god"), c("done", "god"), []string{"god:"}, 1},
		{c("doing", "jim"), c("doing", "jim"), nil, 0},
	} {
		ns := TaskNotices("god", x.b, x.a)
		if len(ns) != x.n {
			t.Fatalf("%v: %s", x.want, to(ns))
		}
		for _, w := range x.want {
			if !strings.Contains(to(ns), w) {
				t.Fatalf("missing %s in %s", w, to(ns))
			}
		}
	}
}
