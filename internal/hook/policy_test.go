package hook

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"scranton-branch-herdr/internal/policy"
)

func TestPolicyDeniesLabelledFoldersAndRecordsDeliverables(t *testing.T) {
	t.Setenv("SB_HOME", t.TempDir())
	t.Setenv("SB_AGENT", "")
	f := setup(t, true)
	fin := filepath.Join(t.TempDir(), "finance")
	_ = os.MkdirAll(fin, 0o755)
	p, err := policy.Parse([]byte("levels:\n  - name: public\n  - name: secret\n"))
	if err != nil {
		t.Fatal(err)
	}
	p.Labels.Paths = []policy.PathLabel{{Glob: fin, Level: "secret"}}
	if _, err := policy.Save(f.h, p, "t"); err != nil {
		t.Fatal(err)
	}
	p, _ = policy.Load(f.h)
	// jim is public: the folder labelled after its start is denied at once.
	out := run(t, f.env, map[string]any{"hook_event_name": "PreToolUse", "tool_name": "Read", "tool_input": map[string]any{"file_path": filepath.Join(fin, "q1.xlsx")}, "cwd": f.proj})
	if !strings.Contains(toString(out), "deny") {
		t.Fatalf("read of a secret folder by a public agent: %v", out)
	}
	_ = policy.SetClearance(f.h, p, "jim", "secret", "t")
	out = run(t, f.env, map[string]any{"hook_event_name": "PreToolUse", "tool_name": "Read", "tool_input": map[string]any{"file_path": filepath.Join(fin, "q1.xlsx")}, "cwd": f.proj})
	if strings.Contains(toString(out), "deny") {
		t.Fatalf("a cleared agent was denied: %v", out)
	}
	// A write in research/ labels the folder with the writer's clearance.
	topic := filepath.Join(f.h.Root, "research", "t1")
	_ = os.MkdirAll(topic, 0o755)
	run(t, f.env, map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Write", "tool_input": map[string]any{"file_path": filepath.Join(topic, "r.md")}, "cwd": f.proj})
	if lv := p.DeliverableLevel(f.h, "t1"); lv != "secret" {
		t.Fatalf("deliverable level %q", lv)
	}
}

func toString(m map[string]any) string {
	var b strings.Builder
	var walk func(any)
	walk = func(v any) {
		switch t := v.(type) {
		case string:
			b.WriteString(t + " ")
		case map[string]any:
			for k, x := range t {
				b.WriteString(k + " ")
				walk(x)
			}
		}
	}
	walk(m)
	return b.String()
}
