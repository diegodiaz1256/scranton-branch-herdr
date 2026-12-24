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
	snap := ""
	Checkpoint = func(_ *hive.Hive, a string) { snap = a }
	defer func() { Checkpoint = nil }()
	r := run(t, f.env, map[string]any{"hook_event_name": "Stop"})
	if len(r) != 0 || !routed || snap != "jim" {
		t.Fatal(r, routed, snap)
	}
}

// The guard roots may include a temp folder that also holds the hive: the
// hive scope still allows only the agent's own places in it (real-Claude E2E).
func TestHiveScopeEvenUnderTmpRoot(t *testing.T) {
	f := setup(t, true)
	g, _ := LoadGuard(f.h, "jim")
	g.HiveRoot = f.h.Root
	g.HiveWritable = []string{f.h.AgentDir("jim"), filepath.Join(f.h.Root, "research")}
	_ = hive.WriteJSONAtomic(filepath.Join(f.h.AgentDir("jim"), "guard.json"), g)
	write := func(p string) string {
		return denied(run(t, f.env, map[string]any{"hook_event_name": "PreToolUse", "tool_name": "Write", "cwd": f.proj,
			"tool_input": map[string]any{"file_path": p, "content": "x"}}))
	}
	if r := write(filepath.Join(f.h.Root, "board.md")); !strings.Contains(r, "shared hive") {
		t.Fatalf("board.md by a worker: %q", r)
	}
	if r := write(filepath.Join(f.h.Root, "research", "n.md")); r != "" {
		t.Fatalf("research refused: %q", r)
	}
	if r := write(filepath.Join(f.h.AgentDir("jim"), "memory.md")); r != "" {
		t.Fatalf("own memory refused: %q", r)
	}
	r := denied(run(t, f.env, map[string]any{"hook_event_name": "PreToolUse", "tool_name": "Bash", "cwd": f.proj,
		"tool_input": map[string]any{"command": "echo x > " + filepath.Join(f.h.Root, "office.json")}}))
	if r == "" {
		t.Fatal("shell write to office.json allowed")
	}
}

// An oversized or malformed tool call is refused, not truncated into "allow".
func TestOversizedPayloadDenied(t *testing.T) {
	f := setup(t, true)
	big := `{"hook_event_name":"PreToolUse","tool_name":"Write","tool_input":{"file_path":"/etc/x","content":"` + strings.Repeat("a", MaxPayload) + `"}}`
	var out bytes.Buffer
	_ = Run("claude", f.env, strings.NewReader(big), &out)
	var r map[string]any
	_ = json.Unmarshal(out.Bytes(), &r)
	if !strings.Contains(denied(r), "too large") {
		t.Fatalf("oversized: %s", out.String()[:min(out.Len(), 200)])
	}
	out.Reset()
	_ = Run("claude", f.env, strings.NewReader(`{"hook_event_name":"PreToolUse","tool_name":"Bash",`), &out)
	_ = json.Unmarshal(out.Bytes(), &r)
	if denied(r) == "" {
		t.Fatalf("malformed allowed: %s", out.String())
	}
}

// Past the budget from process start, the guard denies instead of running
// out the CLI's clock (which would mean "allow").
func TestLateDecisionDenied(t *testing.T) {
	f := setup(t, true)
	old := Start
	Start = Start.Add(-Budget)
	defer func() { Start = old }()
	r := denied(run(t, f.env, map[string]any{"hook_event_name": "PreToolUse", "tool_name": "Read", "cwd": f.proj,
		"tool_input": map[string]any{"file_path": filepath.Join(f.proj, "a")}}))
	if !strings.Contains(r, "in time") {
		t.Fatalf("late: %q", r)
	}
}

// SessionStart runs no turn: its context must not stop the router's wake.
func TestSessionStartDoesNotSuppressWake(t *testing.T) {
	f := setup(t, true)
	f.h.Send(map[string]any{"to": "jim", "act": "request", "subject": "s", "body": "b"}, "god", nil)
	f.h.Route(nil)
	r := run(t, f.env, map[string]any{"hook_event_name": "SessionStart"})
	if !strings.Contains(fmtJSON(r), "hive-mail") {
		t.Fatalf("no context: %v", r)
	}
	p := f.h.Pending("jim")
	if len(f.h.Unseen("jim", "nudged", p)) != 1 || len(f.h.Unseen("jim", "steered", p)) != 1 {
		t.Fatal("SessionStart marked mail seen")
	}
}

func fmtJSON(v any) string { b, _ := json.Marshal(v); return string(b) }

func runHook(t *testing.T, provider string, env Env, payload string) map[string]any {
	t.Helper()
	var out strings.Builder
	if err := Run(provider, env, strings.NewReader(payload), &out); err != nil {
		t.Fatal(err)
	}
	var v map[string]any
	_ = json.Unmarshal([]byte(out.String()), &v)
	return v
}

// The human halts an agent: its next hook ends the turn, once.
func TestHaltEndsTheTurnOnce(t *testing.T) {
	h, err := hive.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	_ = h.EnsureAgent(hive.Role{Name: "jim", Kind: "claude"})
	env := Env{Agent: "jim", Hive: h.Root}
	if err := h.Halt("jim"); err != nil {
		t.Fatal(err)
	}
	v := runHook(t, "claude", env, `{"hook_event_name":"PostToolUse"}`)
	if v["continue"] != false {
		t.Fatalf("not halted: %v", v)
	}
	if v := runHook(t, "claude", env, `{"hook_event_name":"PostToolUse"}`); v["continue"] == false {
		t.Fatal("halted twice")
	}
}

// The human's notes come before the mail, once each; Gemini gets its shape.
func TestHumanSteerAndGeminiShape(t *testing.T) {
	h, err := hive.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	_ = h.EnsureAgent(hive.Role{Name: "gem", Kind: "gemini"})
	if _, err := h.AddSteer("gem", "use postgres, not sqlite"); err != nil {
		t.Fatal(err)
	}
	h.Send(map[string]any{"to": "gem", "act": "inform", "subject": "fyi"}, "human", nil)
	env := Env{Agent: "gem", Hive: h.Root}
	v := runHook(t, "gemini", env, `{"hook_event_name":"AfterTool","tool_name":"read_file"}`)
	hs, _ := v["hookSpecificOutput"].(map[string]any)
	ctx, _ := hs["additionalContext"].(string)
	if hs["hookEventName"] != "AfterTool" || !strings.Contains(ctx, "use postgres") || strings.Index(ctx, "human-steer") > strings.Index(ctx, "hive-mail") {
		t.Fatalf("context: %v", v)
	}
	if len(h.PendingSteers("gem")) != 0 {
		t.Fatal("note not marked shown")
	}
	_ = h.Halt("gem")
	v = runHook(t, "gemini", env, `{"hook_event_name":"BeforeTool","tool_name":"run_shell_command","tool_input":{"command":"ls"}}`)
	if v["decision"] != "deny" || v["continue"] != false {
		t.Fatalf("gemini halt: %v", v)
	}
	for i := 0; i < hive.MaxSteers; i++ {
		_, _ = h.AddSteer("gem", "n")
	}
	if _, err := h.AddSteer("gem", "one too many"); err == nil {
		t.Fatal("no cap")
	}
}

// A halt stamp waits for a step inside a turn: the human's own next
// message (UserPromptSubmit) goes in untouched.
func TestHaltStampNotTakenByAPrompt(t *testing.T) {
	h, err := hive.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	_ = h.EnsureAgent(hive.Role{Name: "jim", Kind: "claude"})
	env := Env{Agent: "jim", Hive: h.Root}
	_ = h.Halt("jim")
	if v := runHook(t, "claude", env, `{"hook_event_name":"UserPromptSubmit","prompt":"hi"}`); v["continue"] == false || v["decision"] != nil {
		t.Fatalf("the prompt was eaten: %v", v)
	}
	if v := runHook(t, "claude", env, `{"hook_event_name":"PreToolUse","tool_name":"Read","tool_input":{"file_path":"/etc/hosts"}}`); v["continue"] != false {
		t.Fatalf("the stamp was lost: %v", v)
	}
}

// The human paused jim: every tool is refused, before the guard. A gated
// tool is refused alone. A paused office refuses nothing: the running turn
// ends on its own, but no mail is steered into it.
func TestPauseAndGate(t *testing.T) {
	f := setup(t, true)
	call := func(tool string) string {
		return denied(run(t, f.env, map[string]any{"hook_event_name": "PreToolUse", "tool_name": tool, "tool_input": map[string]any{"file_path": filepath.Join(f.proj, "a")}, "cwd": f.proj}))
	}
	_, _ = f.h.SetAgentPaused("jim", true)
	if r := call("Read"); !strings.Contains(r, "Paused by the human") {
		t.Fatal(r)
	}
	_, _ = f.h.SetAgentPaused("jim", false)
	_ = f.h.GateTool("jim", "Write", true)
	if r := call("Write"); !strings.Contains(r, "gated") {
		t.Fatal(r)
	}
	if r := call("Read"); r != "" {
		t.Fatal(r)
	}
	_, _ = f.h.SetOfficePaused(true)
	f.h.Send(map[string]any{"to": "jim", "act": "request", "subject": "more"}, "god", nil)
	if r := call("Read"); r != "" {
		t.Fatal("an office pause must not stop tools: ", r)
	}
	if s := Steer(f.h, "jim", "PostToolUse"); s != "" {
		t.Fatal("mail steered while paused")
	}
	_, _ = f.h.SetOfficePaused(false)
	if s := Steer(f.h, "jim", "PostToolUse"); !strings.Contains(s, "more") {
		t.Fatal("the mail is lost after the resume")
	}
}

// The human's "run without sandbox": a free shell, the file fence and the
// control files stay.
func TestSandboxOffShellFree(t *testing.T) {
	f := setup(t, false)
	p := filepath.Join(f.h.AgentDir("jim"), "guard.json")
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	var g map[string]any
	if err := json.Unmarshal(b, &g); err != nil {
		t.Fatal(err)
	}
	g["sandbox"] = "off"
	b, _ = json.Marshal(g)
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
	if d := denied(run(t, f.env, pre("Bash", map[string]any{"command": "ls"}, f.proj))); d != "" {
		t.Fatal("shell refused:", d)
	}
	if d := denied(run(t, f.env, pre("Write", map[string]any{"file_path": "/etc/x"}, f.proj))); !strings.Contains(d, "outside your folders") {
		t.Fatal("file fence:", d)
	}
	ctl := filepath.Join(f.h.AgentDir("jim"), "settings.json")
	if d := denied(run(t, f.env, pre("Edit", map[string]any{"file_path": ctl}, f.proj))); !strings.Contains(d, "control files") {
		t.Fatal("control files:", d)
	}
}

// Stop records the jobs that run on; a compaction keeps the record, a new
// start clears it.
func TestStopRecordsBackgroundJobs(t *testing.T) {
	f := setup(t, true)
	run(t, f.env, map[string]any{"hook_event_name": "Stop", "background_tasks": []any{map[string]any{"id": "b1", "type": "shell", "status": "running"}}})
	if tn := f.h.LastTurn("jim"); tn.Background != 1 || tn.Ended.IsZero() {
		t.Fatalf("%+v", tn)
	}
	run(t, f.env, map[string]any{"hook_event_name": "SessionStart", "source": "compact"})
	if f.h.LastTurn("jim").Background != 1 {
		t.Fatal("a compaction dropped it")
	}
	run(t, f.env, map[string]any{"hook_event_name": "SessionStart", "source": "resume"})
	if tn := f.h.LastTurn("jim"); !tn.Ended.IsZero() {
		t.Fatalf("kept over a restart: %+v", tn)
	}
	run(t, f.env, map[string]any{"hook_event_name": "Stop"})
	if tn := f.h.LastTurn("jim"); tn.Background != 0 || tn.Ended.IsZero() {
		t.Fatalf("%+v", tn)
	}
}

// The end of a turn files what the agent read in it and needs no answer.
func TestStopFilesReadNotices(t *testing.T) {
	f := setup(t, true)
	f.h.Send(map[string]any{"to": "jim", "act": "inform", "subject": "fyi"}, "god", nil)
	f.h.Send(map[string]any{"to": "jim", "act": "request", "subject": "do it"}, "god", nil)
	run(t, f.env, map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Read"})
	run(t, f.env, map[string]any{"hook_event_name": "Stop"})
	p := f.h.Pending("jim")
	if len(p) != 2 {
		t.Fatalf("only announced, and filed: %d left", len(p))
	}
	f.h.MarkRead("jim", p, p)
	run(t, f.env, map[string]any{"hook_event_name": "StopFailure"})
	if n := len(f.h.Pending("jim")); n != 2 {
		t.Fatalf("filed after a failed turn: %d left", n)
	}
	run(t, f.env, map[string]any{"hook_event_name": "Stop"})
	if p = f.h.Pending("jim"); len(p) != 1 || p[0].Act != "request" {
		t.Fatalf("%+v", p)
	}
}
