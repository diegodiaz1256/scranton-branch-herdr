package hook

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"scranton-branch-herdr/internal/guard"
	"scranton-branch-herdr/internal/hive"
)

type fixture struct {
	h    *hive.Hive
	env  Env
	proj string
}

func setup(t *testing.T, sandboxed bool) fixture {
	t.Helper()
	root := t.TempDir()
	proj := filepath.Join(t.TempDir(), "proj")
	_ = os.MkdirAll(proj, 0o755)
	h, err := hive.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range []string{"god", "jim"} {
		_ = h.EnsureAgent(hive.Role{Name: a, Kind: "claude", Cwd: proj})
	}
	g := GuardFile{
		Policy: guard.Policy{
			Cwd: proj, Roots: []string{proj, h.AgentDir("jim"), root, "/tmp"}, Git: true, Contained: true, Home: "/home/u",
			Controls: []string{filepath.Join(root, "agents", "*", "settings.json"), filepath.Join(root, "agents", "*", "guard.json"), filepath.Join(root, "bin")},
		},
		Sandboxed: sandboxed, AgentsDir: filepath.Join(root, "agents"), Self: "jim",
	}
	_ = hive.WriteJSONAtomic(filepath.Join(h.AgentDir("jim"), "guard.json"), g)
	return fixture{h: h, env: Env{Agent: "jim", Hive: root, Home: "/home/u"}, proj: proj}
}

func run(t *testing.T, env Env, payload map[string]any) map[string]any {
	t.Helper()
	b, _ := json.Marshal(payload)
	var out bytes.Buffer
	if err := Run("claude", env, bytes.NewReader(b), &out); err != nil {
		t.Fatal(err)
	}
	var r map[string]any
	if err := json.Unmarshal(out.Bytes(), &r); err != nil {
		t.Fatalf("bad output %q", out.String())
	}
	return r
}

func denied(r map[string]any) string {
	h, _ := r["hookSpecificOutput"].(map[string]any)
	if h == nil || h["permissionDecision"] != "deny" {
		return ""
	}
	return h["permissionDecisionReason"].(string)
}

func pre(tool string, input map[string]any, cwd string) map[string]any {
	return map[string]any{"hook_event_name": "PreToolUse", "tool_name": tool, "tool_input": input, "cwd": cwd}
}

func TestOutsideHiveUntouched(t *testing.T) {
	r := run(t, Env{}, pre("Write", map[string]any{"file_path": "/etc/passwd"}, "/"))
	if len(r) != 0 {
		t.Fatal(r)
	}
}

func TestGuardFenceAndControls(t *testing.T) {
	f := setup(t, true)
	if d := denied(run(t, f.env, pre("Write", map[string]any{"file_path": filepath.Join(f.proj, "a.go")}, f.proj))); d != "" {
		t.Fatal("inside its folders:", d)
	}
	if d := denied(run(t, f.env, pre("Write", map[string]any{"file_path": "/etc/x"}, f.proj))); !strings.HasPrefix(d, "Refused: /etc/x is outside your folders.") {
		t.Fatal(d)
	}
	ctl := filepath.Join(f.h.AgentDir("jim"), "settings.json")
	if d := denied(run(t, f.env, pre("Edit", map[string]any{"file_path": ctl}, f.proj))); !strings.Contains(d, "control files") {
		t.Fatal(d)
	}
	if d := denied(run(t, f.env, pre("Bash", map[string]any{"command": "echo x > /home/u/.bashrc"}, f.proj))); !strings.Contains(d, "outside your folders") {
		t.Fatal(d)
	}
	if d := denied(run(t, f.env, pre("Bash", map[string]any{"command": "echo ok > " + filepath.Join(f.proj, "x")}, f.proj))); d != "" {
		t.Fatal(d)
	}
}

func TestOtherAgentFolderRefused(t *testing.T) {
	f := setup(t, true)
	p := filepath.Join(f.h.AgentDir("god"), "inbox", "placeholder.json")
	if d := denied(run(t, f.env, pre("Write", map[string]any{"file_path": p}, f.proj))); !strings.Contains(d, "another agent's folder") {
		t.Fatal(d)
	}
	if d := denied(run(t, f.env, pre("Bash", map[string]any{"command": "touch " + p}, f.proj))); !strings.Contains(d, "another agent's folder") {
		t.Fatal(d)
	}
	own := filepath.Join(f.h.AgentDir("jim"), "outbox", "m.json")
	if d := denied(run(t, f.env, pre("Write", map[string]any{"file_path": own}, f.proj))); d != "" {
		t.Fatal("own outbox:", d)
	}
}

func TestUnsandboxedShellFailsClosed(t *testing.T) {
	f := setup(t, false)
	if d := denied(run(t, f.env, pre("Bash", map[string]any{"command": "ls"}, f.proj))); !strings.Contains(d, "no OS sandbox") {
		t.Fatal(d)
	}
	if d := denied(run(t, f.env, pre("Read", map[string]any{"file_path": "/etc/hosts"}, f.proj))); d != "" {
		t.Fatal("reads go ahead:", d)
	}
}

func TestMissingPolicyFailsClosed(t *testing.T) {
	f := setup(t, true)
	_ = os.Remove(filepath.Join(f.h.AgentDir("jim"), "guard.json"))
	if d := denied(run(t, f.env, pre("Write", map[string]any{"file_path": filepath.Join(f.proj, "a")}, f.proj))); !strings.Contains(d, "could not be read") {
		t.Fatal(d)
	}
	if d := denied(run(t, f.env, pre("Bash", map[string]any{"command": "ls"}, f.proj))); d == "" {
		t.Fatal("shell must be refused")
	}
	if d := denied(run(t, f.env, pre("Grep", map[string]any{"pattern": "x"}, f.proj))); d != "" {
		t.Fatal("search goes ahead")
	}
}

func TestSteerOnceOldestFirst(t *testing.T) {
	f := setup(t, true)
	f.h.Send(map[string]any{"to": "jim", "subject": "first"}, "god", nil)
	f.h.Send(map[string]any{"to": "jim", "subject": "second"}, "god", nil)
	r := run(t, f.env, map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Read"})
	ctx := r["hookSpecificOutput"].(map[string]any)["additionalContext"].(string)
	if !strings.Contains(ctx, "hive-mail") || strings.Index(ctx, "first") > strings.Index(ctx, "second") {
		t.Fatal(ctx)
	}
	if r2 := run(t, f.env, map[string]any{"hook_event_name": "UserPromptSubmit"}); len(r2) != 0 {
		t.Fatal("steered twice", r2)
	}
	// The router will not wake it again for mail it was shown.
	if len(f.h.Unseen("jim", "nudged", f.h.Pending("jim"))) != 0 {
		t.Fatal("nudge after steer")
	}
	f.h.Send(map[string]any{"to": "jim", "subject": "third"}, "god", nil)
	r3 := run(t, f.env, map[string]any{"hook_event_name": "UserPromptSubmit"})
	if !strings.Contains(r3["hookSpecificOutput"].(map[string]any)["additionalContext"].(string), "third") {
		t.Fatal(r3)
	}
}

func TestStopNeverBlocks(t *testing.T) {
	f := setup(t, true)
	f.h.Send(map[string]any{"to": "jim"}, "god", nil)
	routed := false
	Router = func(*hive.Hive) { routed = true }
	defer func() { Router = nil }()
	r := run(t, f.env, map[string]any{"hook_event_name": "Stop"})
	if len(r) != 0 || !routed {
		t.Fatal(r, routed)
	}
}
