package hive

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func taskHive(t *testing.T, tasks string) *Hive {
	t.Helper()
	h, err := Open(filepath.Join(t.TempDir(), "hive"))
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range []string{"god", "jim", "pam"} {
		_ = h.EnsureAgent(Role{Name: a, Kind: "claude", Cwd: "/tmp"})
	}
	if tasks != "" {
		_ = os.WriteFile(h.tasksPath(), []byte(tasks), 0o644)
	}
	return h
}

func status(t *testing.T, h *Hive, id string) string {
	t.Helper()
	ts, err := h.Tasks()
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range ts {
		if x.ID == id {
			return x.Status
		}
	}
	return ""
}

func subjects(h *Hive, who string) string {
	var s []string
	for _, m := range h.Pending(who) {
		s = append(s, m.Subject)
	}
	return strings.Join(s, "|")
}

// Cancelling patches one card: every other card and unknown field stays,
// the owner is told to stop and god hears it.
func TestCancelCard(t *testing.T) {
	h := taskHive(t, `{"meta":7,"tasks":[{"id":"T1","title":"API","status":"doing","assignee":"jim","origin":{"x":1.50}},{"id":"T2","title":"Docs","status":"done","assignee":"pam"}]}`)
	res, err := h.CancelTask("T1", "not needed", "human")
	if err != nil || strings.Join(res.Told, ",") != "jim,god" {
		t.Fatal(res, err)
	}
	b, _ := os.ReadFile(h.tasksPath())
	for _, want := range []string{`"meta": 7`, `"x": 1.50`, `"cancelledAt"`, `"cancelReason": "not needed"`} {
		if !strings.Contains(string(b), want) {
			t.Fatalf("%s lost:\n%s", want, b)
		}
	}
	if status(t, h, "T1") != "cancelled" || status(t, h, "T2") != "done" {
		t.Fatal("statuses")
	}
	if !strings.Contains(subjects(h, "jim"), "Task cancelled: T1") || !strings.Contains(subjects(h, "god"), "cancelled by the human") || subjects(h, "pam") != "" {
		t.Fatal(subjects(h, "jim"), subjects(h, "god"), subjects(h, "pam"))
	}
	// Finished work stays finished, whoever asks.
	for _, f := range []func() error{
		func() error { _, e := h.CancelTask("T2", "", "human"); return e },
		func() error { _, e := h.SupersedeTask("T2", "again", "god"); return e },
	} {
		if err := f(); !errors.Is(err, ErrFinished) {
			t.Fatal(err)
		}
	}
	if status(t, h, "T2") != "done" {
		t.Fatal("a done card was revived")
	}
	if _, err := h.CancelTask("T1", "", "pam"); err == nil {
		t.Fatal("a worker changed a card")
	}
}

// A rewrite of tasks.json that brings a cancelled card back is undone;
// only the human reopens it.
func TestCancelledCardIsNotRevived(t *testing.T) {
	h := taskHive(t, `[{"id":"T1","title":"API","status":"todo"}]`)
	if h.KeepCancelled() != nil {
		t.Fatal("nothing was cancelled")
	}
	if _, err := h.CancelTask("T1", "", "human"); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(h.tasksPath(), []byte(`[{"id":"T1","title":"API","status":"doing"}]`), 0o644)
	if b := h.KeepCancelled(); len(b) != 1 || status(t, h, "T1") != "cancelled" {
		t.Fatal(b, status(t, h, "T1"))
	}
	if err := h.ReopenTask("T1"); err != nil {
		t.Fatal(err)
	}
	if h.KeepCancelled() != nil || status(t, h, "T1") != "todo" {
		t.Fatal("a reopened card was cancelled again")
	}
}

func TestSupersedeCard(t *testing.T) {
	h := taskHive(t, `[{"id":"T1","title":"API","status":"doing","assignee":"jim","priority":1}]`)
	old := h.Send(map[string]any{"to": "jim", "act": "request", "subject": "T1: build the API"}, "god", nil)
	res, err := h.SupersedeTask("T1", "API in Go\nwith tests", "god")
	if err != nil || res.NewID != "T1-v2" {
		t.Fatal(res, err)
	}
	ts, _ := h.Tasks()
	if len(ts) != 2 || ts[0].SupersededBy != "T1-v2" || ts[1].Title != "API in Go" || ts[1].Assignee != "jim" || ts[1].Status != "todo" {
		t.Fatalf("%+v", ts)
	}
	if len(h.ReadFloor().Open) != 0 {
		t.Fatal("the old request is still open: the stall check would remind jim of it")
	}
	p := h.Pending("jim")
	if len(p) != 1 || p[0].ID == old.ID || !strings.Contains(p[0].Body, "with tests") {
		t.Fatalf("%+v", p)
	}
	if res, err = h.SupersedeTask("T1-v2", "API in Rust", "god"); err != nil || res.NewID != "T1-v3" {
		t.Fatal(res, err)
	}
}

// A request nobody has seen goes without a word; a seen one tells its
// owner to stop; an answered one is finished.
func TestCancelRequest(t *testing.T) {
	h := taskHive(t, "")
	a := h.Send(map[string]any{"to": "jim", "act": "request", "subject": "one"}, "god", nil)
	if res, err := h.CancelTask(a.ID, "", "god"); err != nil || len(res.Told) != 0 || len(h.Pending("jim")) != 0 || len(h.ReadFloor().Open) != 0 {
		t.Fatal(res, err, subjects(h, "jim"))
	}
	b := h.Send(map[string]any{"to": "jim", "act": "request", "subject": "two"}, "god", nil)
	h.MarkSeen("jim", "nudged", h.Pending("jim"))
	if _, err := h.CancelTask(b.ID, "", "pam"); err == nil {
		t.Fatal("pam took back god's request")
	}
	if res, err := h.SupersedeTask(b.ID, "two, but better", "god"); err != nil || res.NewID == "" {
		t.Fatal(res, err)
	}
	p := h.Pending("jim")
	if len(p) != 1 || p[0].Act != "request" || p[0].Conversation != b.Conversation || !strings.Contains(p[0].Body, b.ID) {
		t.Fatalf("%+v", p)
	}
	_, _ = h.WriteOutbox("jim", map[string]any{"act": "done", "in_reply_to": p[0].ID, "body": "ok"})
	h.Route(nil)
	if _, err := h.CancelTask(p[0].ID, "", "god"); !errors.Is(err, ErrFinished) {
		t.Fatal(err)
	}
	if _, err := h.CancelTask("nope", "", "human"); !errors.Is(err, ErrNoWork) {
		t.Fatal(err)
	}
}

// tasks.json swapped for a link is never written through.
func TestTasksNoFollow(t *testing.T) {
	h := taskHive(t, "")
	out := filepath.Join(t.TempDir(), "victim")
	_ = os.WriteFile(out, []byte(`[{"id":"T1","status":"todo"}]`), 0o644)
	_ = os.Remove(h.tasksPath())
	_ = os.Symlink(out, h.tasksPath())
	if _, err := h.CancelTask("T1", "", "human"); err == nil {
		t.Fatal("followed a link")
	}
	if b, _ := os.ReadFile(out); strings.Contains(string(b), "cancelled") {
		t.Fatal("wrote through a link")
	}
}

func TestPauseAndGates(t *testing.T) {
	h := taskHive(t, "")
	if ch, err := h.SetOfficePaused(true); !ch || err != nil || !h.AutoPaused("jim") || h.ToolBlock("jim", "Bash") != "" {
		t.Fatal("an office pause holds new turns, not tools")
	}
	_ = h.Halt("jim")
	if ch, _ := h.SetOfficePaused(false); !ch || h.AutoPaused("jim") {
		t.Fatal("resume")
	}
	if _, err := os.Stat(h.HaltPath("jim")); err != nil {
		t.Fatal("resuming the office cleared the human's halt")
	}
	_, _ = h.SetAgentPaused("jim", true)
	if h.ToolBlock("jim", "Read") == "" || h.ToolBlock("pam", "Read") != "" || h.OfficePaused() {
		t.Fatal("agent pause")
	}
	_, _ = h.SetAgentPaused("jim", false)
	if err := h.GateTool("jim", "WebFetch", true); err != nil || h.ToolBlock("jim", "webfetch") == "" || h.ToolBlock("jim", "Read") != "" {
		t.Fatal("gate")
	}
	if h.GateTool("jim", "../x", true) == nil || h.GateTool("../x", "Read", true) == nil {
		t.Fatal("bad names accepted")
	}
	if _ = h.GateTool("jim", "WebFetch", false); h.Gates("jim") != nil {
		t.Fatal("ungate")
	}
}

// An answer to a scheduled run goes to the orchestrator.
func TestAnswerToSchedulerReachesGod(t *testing.T) {
	h := taskHive(t, "")
	m := h.Send(map[string]any{"to": "jim", "act": "request", "subject": "nightly"}, Scheduler, nil)
	_, _ = h.WriteOutbox("jim", map[string]any{"act": "done", "in_reply_to": m.ID, "subject": "nightly ok", "body": "green"})
	h.Route(nil)
	if subjects(h, "god") != "nightly ok" || len(h.ReadFloor().Open) != 0 {
		t.Fatal(subjects(h, "god"))
	}
}
