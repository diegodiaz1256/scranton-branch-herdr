package hook

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Each event of a turn lands in the agent's own feed: the prompt, the tool
// and its target, a refusal, the last line of the reply.
func TestActivityFeed(t *testing.T) {
	f := setup(t, true)
	run(t, f.env, map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "fix the bug\nplease"})
	run(t, f.env, pre("Read", map[string]any{"file_path": filepath.Join(f.proj, "a", "b", "main.go")}, f.proj))
	run(t, f.env, pre("Write", map[string]any{"file_path": filepath.Join(f.h.AgentDir("god"), "x.md"), "content": "x"}, f.proj))
	run(t, f.env, map[string]any{"hook_event_name": "Stop", "last_assistant_message": "Done.\n\nAll tests \x1b[31mpass"})
	evs := f.h.ReadActivity("jim", 0)
	var kinds []string
	for _, e := range evs {
		kinds = append(kinds, e.Kind)
	}
	if got := strings.Join(kinds, ","); got != "prompt,tool,tool,denied,stop" {
		t.Fatalf("kinds %s", got)
	}
	if evs[0].Text != "fix the bug …" || evs[1].Tool != "Read" || evs[1].Target != "…/b/main.go" {
		t.Fatalf("events %+v", evs[:2])
	}
	if strings.Contains(evs[4].Text, "\x1b") || !strings.Contains(evs[4].Text, "All tests") {
		t.Fatalf("stop text %q", evs[4].Text)
	}
	if evs[0].Agent != "jim" || evs[0].Time().IsZero() {
		t.Fatalf("agent/ts %+v", evs[0])
	}
}

// A link planted in place of the feed is replaced, never written through.
func TestActivityNoFollow(t *testing.T) {
	f := setup(t, true)
	victim := filepath.Join(t.TempDir(), "victim")
	_ = os.WriteFile(victim, []byte("keep"), 0o644)
	if err := os.Symlink(victim, f.h.ActivityPath("jim")); err != nil {
		t.Fatal(err)
	}
	run(t, f.env, map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "hi"})
	if b, _ := os.ReadFile(victim); string(b) != "keep" {
		t.Fatalf("wrote through link: %q", b)
	}
	if st, err := os.Lstat(f.h.ActivityPath("jim")); err != nil || !st.Mode().IsRegular() {
		t.Fatal("feed not a regular file")
	}
}

func TestToolTarget(t *testing.T) {
	for _, c := range []struct {
		in   map[string]any
		want string
	}{
		{map[string]any{"command": "go test ./...\necho hi"}, "go test ./... …"},
		{map[string]any{"pattern": "TODO"}, "TODO"},
		{map[string]any{"zzz": "v"}, "zzz=v"},
		{nil, ""},
	} {
		if got := ToolTarget("x", c.in); got != c.want {
			t.Fatalf("%v: %q want %q", c.in, got, c.want)
		}
	}
}
