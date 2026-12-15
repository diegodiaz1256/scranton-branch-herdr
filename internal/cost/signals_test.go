package cost

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"scranton-branch-herdr/internal/hive"
)

func apiErrLine(at time.Time, i int) string {
	return fmt.Sprintf(`{"type":"assistant","timestamp":%q,"isApiErrorMessage":true,"sessionId":"s1","message":{"id":"err_%d","model":"<synthetic>","content":[{"type":"text","text":"API Error: 500 Internal server error"}],"usage":{"input_tokens":0,"output_tokens":0}}}`, at.UTC().Format(time.RFC3339Nano), i)
}

func workLine(at time.Time, i int, out int64) string {
	return fmt.Sprintf(`{"type":"assistant","timestamp":%q,"requestId":"r%d","sessionId":"s1","message":{"id":"m%d","model":"claude-haiku-4-5","content":[{"type":"text","text":"x"}],"usage":{"input_tokens":10,"output_tokens":%d,"cache_read_input_tokens":0,"cache_creation_input_tokens":0}}}`, at.UTC().Format(time.RFC3339Nano), i, i, out)
}

func appendLines(t *testing.T, p string, lines ...string) {
	t.Helper()
	f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	for _, l := range lines {
		_, _ = f.WriteString(l + "\n")
	}
}

func tripActions(s State) string {
	var a []string
	for _, t := range s.Trips {
		a = append(a, t.Signal+":"+t.Action)
	}
	return strings.Join(a, ",")
}

// An error storm, from the transcript (API errors that are not limits) and
// from StopFailure hooks: warn (log + toast), then a steer note one step
// later, and on the default ladder nothing harder. It clears when the
// errors age out of the window.
func TestSignalErrorStormWarnThenSteer(t *testing.T) {
	h, tp := fixture(t)
	var toasts []string
	Notify = func(a, b string) { toasts = append(toasts, a+" | "+b) }
	now := fixtureNow
	var lines []string
	for i := range 3 {
		lines = append(lines, apiErrLine(now.Add(-time.Duration(i)*time.Second), i))
	}
	appendLines(t, tp, lines...)
	Hook(h, "jim", "Stop", map[string]any{"transcript_path": tp}, now)
	if s := LoadState(h, "jim"); len(s.Errors) != 3 || s.Signal != "" || s.Limited != nil {
		t.Fatalf("3 transcript errors, no trip, no limit: %+v", s)
	}
	Hook(h, "jim", "StopFailure", map[string]any{}, now)
	r := Hook(h, "jim", "StopFailure", map[string]any{}, now)
	s := LoadState(h, "jim")
	if s.Signal != "errors" || s.Level != stepWarn || r.Context != "" || len(toasts) != 1 || !strings.Contains(toasts[0], "error storm: 5 API errors") {
		t.Fatalf("warn: %+v ctx %q toasts %v", s, r.Context, toasts)
	}
	// Within the step: nothing more.
	if r := Hook(h, "jim", "PostToolUse", map[string]any{"tool_name": "Read", "tool_input": map[string]any{"n": 1}}, now.Add(time.Minute)); r.Context != "" {
		t.Fatalf("early steer: %q", r.Context)
	}
	r = Hook(h, "jim", "PostToolUse", map[string]any{"tool_name": "Read", "tool_input": map[string]any{"n": 2}}, now.Add(2*time.Minute+time.Second))
	if !strings.Contains(r.Context, "Office breaker: error storm") || r.Stop != "" {
		t.Fatalf("steer: %+v", r)
	}
	// The default ladder tops out at steer: no halt, however long.
	r = Hook(h, "jim", "PostToolUse", map[string]any{"tool_name": "Read", "tool_input": map[string]any{"n": 3}}, now.Add(4*time.Minute+2*time.Second))
	if s := LoadState(h, "jim"); s.Halted || r.Stop != "" || r.Context != "" {
		t.Fatalf("default ladder halted: %+v %+v", s, r)
	}
	// The errors age out: the signal clears.
	Hook(h, "jim", "PostToolUse", map[string]any{"tool_name": "Read", "tool_input": map[string]any{"n": 4}}, now.Add(6*time.Minute))
	s = LoadState(h, "jim")
	if s.Signal != "" || tripActions(s) != "errors:warn,errors:steer,errors:clear" {
		t.Fatalf("clear: %q %s", s.Signal, tripActions(s))
	}
	if !strings.Contains(readLog(t, h), `"kind":"breaker-trip"`) {
		t.Fatal("no breaker-trip in the log")
	}
}

func readLog(t *testing.T, h *hive.Hive) string {
	b, _ := os.ReadFile(filepath.Join(h.Root, "log.jsonl"))
	return string(b)
}

// Token velocity over the threshold trips; the hard-stop ladder climbs
// warn → steer → halt → stop, and the router takes the stop once.
func TestSignalVelocityHardStopLadder(t *testing.T) {
	h, tp := fixture(t)
	setCaps(t, h, func(c *hive.Caps) {
		c.TokenVelocity, c.BreakerLadder, c.LadderStepSecs, c.ErrorStorm, c.RunawayRepeat = 1000, "stop", 60, -1, -1
	})
	now := fixtureNow
	step := func(i int, out int64) HookResult {
		at := now.Add(time.Duration(i) * time.Minute)
		appendLines(t, tp, workLine(at, i, out))
		return Hook(h, "jim", "Stop", map[string]any{"transcript_path": tp}, at)
	}
	step(0, 100)
	step(1, 500) // ~500/min
	if s := LoadState(h, "jim"); s.Signal != "" {
		t.Fatalf("slow tripped: %+v", s.Trips)
	}
	step(2, 5000)
	if s := LoadState(h, "jim"); s.Signal != "velocity" || s.Level != stepWarn {
		t.Fatalf("warn: %+v", s.Trips)
	}
	step(3, 5000)
	if s := LoadState(h, "jim"); s.Level != stepSteer || s.Halted {
		t.Fatalf("steer: %+v", s.Trips)
	}
	step(4, 5000)
	if s := LoadState(h, "jim"); !s.Halted || !strings.Contains(s.Reason, "token velocity") || s.StopReq {
		t.Fatalf("halt: %+v", s)
	}
	if d := Hook(h, "jim", "PreToolUse", map[string]any{"tool_name": "Read"}, now.Add(4*time.Minute)).Deny; d == "" {
		t.Fatal("halted agent's tool not refused")
	}
	// Halted, its hooks evaluate nothing more: the stop comes from a fresh
	// trip after a reset with the ladder still climbing.
	Update(h, "jim", func(s *State) { s.Halted = false })
	step(5, 5000)
	s := LoadState(h, "jim")
	if !s.StopReq || tripActions(s) != "velocity:warn,velocity:steer,velocity:halt,velocity:stop" {
		t.Fatalf("stop: %v %s", s.StopReq, tripActions(s))
	}
	if _, ok := TakeStop(h, "jim"); !ok {
		t.Fatal("router did not get the stop")
	}
	if _, ok := TakeStop(h, "jim"); ok {
		t.Fatal("stop taken twice")
	}
	Reset(h, "jim", now.Add(6*time.Minute))
	if s := LoadState(h, "jim"); s.Signal != "" || s.Halted || s.StopReq {
		t.Fatalf("reset left the ladder: %+v", s)
	}
}

// No progress: spending with nothing written for no_progress_mins trips;
// a file changed in the agent's folder (by a shell, say) counts as progress;
// a Write tool clears it.
func TestSignalNoProgress(t *testing.T) {
	h, tp := fixture(t)
	setCaps(t, h, func(c *hive.Caps) { c.NoProgressMins, c.ErrorStorm, c.RunawayRepeat = 10, -1, -1 })
	cwd := t.TempDir()
	old := ScanEvery
	ScanEvery = 0
	t.Cleanup(func() { ScanEvery = old })
	now := fixtureNow
	tick := func(i int) HookResult {
		at := now.Add(time.Duration(i) * time.Minute)
		appendLines(t, tp, workLine(at, i, 300))
		return Hook(h, "jim", "PostToolUse", map[string]any{"tool_name": "Grep", "tool_input": map[string]any{"i": i}, "transcript_path": tp, "cwd": cwd}, at)
	}
	Hook(h, "jim", "UserPromptSubmit", map[string]any{"prompt": "go"}, now)
	for i := 1; i < 10; i++ {
		tick(i)
	}
	if s := LoadState(h, "jim"); s.Signal != "" {
		t.Fatalf("early: %+v", s.Trips)
	}
	// A file written by a shell command 3 minutes in: progress.
	f := filepath.Join(cwd, "out.txt")
	_ = os.WriteFile(f, []byte("x"), 0o644)
	_ = os.Chtimes(f, now.Add(3*time.Minute), now.Add(3*time.Minute))
	tick(11)
	if s := LoadState(h, "jim"); s.Signal != "" || !s.LastProgress.Equal(now.Add(3*time.Minute)) {
		t.Fatalf("file change not seen: %+v %v", s.Trips, s.LastProgress)
	}
	tick(13)
	if s := LoadState(h, "jim"); s.Signal != "noprogress" || !strings.Contains(s.Trips[len(s.Trips)-1].Why, "no progress") {
		t.Fatalf("trip: %+v", s.Trips)
	}
	at := now.Add(14 * time.Minute)
	Hook(h, "jim", "PostToolUse", map[string]any{"tool_name": "Write", "tool_input": map[string]any{"file_path": "/p"}, "cwd": cwd}, at)
	if s := LoadState(h, "jim"); s.Signal != "" {
		t.Fatalf("write did not clear: %+v", s.Trips)
	}
	// Not spending: no trip, however long.
	h2, _ := fixture(t)
	setCaps(t, h2, func(c *hive.Caps) { c.NoProgressMins = 1 })
	Hook(h2, "jim", "UserPromptSubmit", map[string]any{}, now)
	Hook(h2, "jim", "PostToolUse", map[string]any{"tool_name": "Read", "tool_input": map[string]any{}}, now.Add(time.Hour))
	if s := LoadState(h2, "jim"); s.Signal != "" {
		t.Fatalf("idle tripped: %+v", s.Trips)
	}
}
