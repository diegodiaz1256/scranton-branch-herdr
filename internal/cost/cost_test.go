package cost

import (
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"scranton-branch-herdr/internal/hive"
)

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func TestPricingTable(t *testing.T) {
	tb := Builtin()
	cases := map[string]string{
		"claude-opus-5-5":            "opus-5.5",
		"claude-opus-5":              "opus-4.6-5",
		"claude-opus-4-8[1m]":        "opus-4.6-5",
		"claude-opus-4-6":            "opus-4.6-5",
		"claude-opus-4-1-20250805":   "opus-legacy",
		"claude-opus-4-20250514":     "opus-legacy",
		"claude-3-opus-20240229":     "opus-legacy",
		"opus":                       "opus-newest",
		"claude-haiku-5-5":           "haiku-5.5",
		"claude-haiku-4-5-20251001":  "haiku-4.5",
		"claude-3-5-haiku-20241022":  "haiku-3.5",
		"claude-3-haiku-20240307":    "haiku-3",
		"claude-sonnet-4-5-20250929": "sonnet",
		"<synthetic>":                "synthetic",
		"gpt-5":                      "default (sonnet)",
	}
	for m, want := range cases {
		if got := tb.For(m).Name; got != want {
			t.Errorf("%s: %s, want %s", m, got, want)
		}
	}
	if c := tb.Cost("claude-opus-4-8", Usage{Input: 1e6, Output: 1e6}); !near(c, 30) {
		t.Fatalf("opus 4.8 1M in + 1M out: %v", c)
	}
	// A hive's own rules go first.
	root := t.TempDir()
	_ = os.WriteFile(filepath.Join(root, "pricing.json"), []byte(`{"rules":[{"name":"mine","match":"sonnet","input":1,"output":2,"cache_read":0,"cache_write":0}]}`), 0o644)
	if got := TableFor(root).For("claude-sonnet-4-5").Name; got != "mine" {
		t.Fatalf("override: %s", got)
	}
	if got := TableFor(root).For("claude-haiku-4-5").Name; got != "haiku-4.5" {
		t.Fatalf("override kept the rest: %s", got)
	}
}

// fixture: a hive with agent jim and a Claude projects folder of its own.
func fixture(t *testing.T) (*hive.Hive, string) {
	t.Helper()
	h, err := hive.Open(filepath.Join(t.TempDir(), "hive"))
	if err != nil {
		t.Fatal(err)
	}
	_ = h.EnsureAgent(hive.Role{Name: "jim", Kind: "claude", Cwd: "/tmp"})
	proj := filepath.Join(t.TempDir(), "projects")
	_ = os.MkdirAll(filepath.Join(proj, "-tmp"), 0o755)
	old := ProjectsRoot
	ProjectsRoot = func() string { return proj }
	t.Cleanup(func() { ProjectsRoot = old })
	oldN := Notify
	Notify = nil
	t.Cleanup(func() { Notify = oldN })
	return h, filepath.Join(proj, "-tmp", "11111111-2222-4333-8444-555555555555.jsonl")
}

func copyFixture(t *testing.T, name, dst string, appendTo bool) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	flag := os.O_CREATE | os.O_WRONLY | os.O_TRUNC
	if appendTo {
		flag = os.O_CREATE | os.O_WRONLY | os.O_APPEND
	}
	f, err := os.OpenFile(dst, flag, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	_, _ = f.Write(b)
}

var fixtureNow = time.Date(2026, 12, 10, 10, 5, 0, 0, time.UTC)

const fixtureUSD = 0.014375 + 0.00035 // opus 4.8 message once + haiku 4.5

// The Stop hook reads the transcript into the ledger: per model, the
// message written as two content blocks counted once; a second Stop with
// nothing new adds nothing; a torn line waits until it is complete.
func TestIngestTranscriptIncrementally(t *testing.T) {
	h, tp := fixture(t)
	copyFixture(t, "transcript.jsonl", tp, false)
	// A torn last line (the writer is mid-write).
	f, _ := os.OpenFile(tp, os.O_APPEND|os.O_WRONLY, 0o644)
	_, _ = f.WriteString(`{"type":"assistant","timestamp":"2026-12-10T10:00:20.000Z","requestId":"req_3","message":{"id":"msg_3","model":"claude-haiku-4-5","usage":{"input_tokens":1000000`)
	f.Close()

	p := map[string]any{"transcript_path": tp}
	Hook(h, "jim", "Stop", p, fixtureNow)
	s := LoadState(h, "jim")
	if !near(s.USD, fixtureUSD) || s.Transcript != tp {
		t.Fatalf("usd %v want %v (%+v)", s.USD, fixtureUSD, s)
	}
	if s.Work != 1000+200+300+100+50 {
		t.Fatalf("work tokens %d", s.Work)
	}
	Hook(h, "jim", "Stop", p, fixtureNow)
	if s2 := LoadState(h, "jim"); !near(s2.USD, fixtureUSD) {
		t.Fatalf("second read counted again: %v", s2.USD)
	}
	// The writer finishes the line.
	f, _ = os.OpenFile(tp, os.O_APPEND|os.O_WRONLY, 0o644)
	_, _ = f.WriteString(`,"output_tokens":0}}}` + "\n")
	f.Close()
	Hook(h, "jim", "Stop", p, fixtureNow)
	if s3 := LoadState(h, "jim"); !near(s3.USD, fixtureUSD+1.0) {
		t.Fatalf("completed line: %v", s3.USD)
	}
	st, err := OpenStore(h.Root)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	rows, _ := st.ByAgent("")
	if len(rows) != 1 || rows[0].Agent != "jim" || len(rows[0].Models) != 3 || rows[0].Usage.CacheRead != 5000 {
		t.Fatalf("rows %+v", rows)
	}
	if got := st.Office(Day(fixtureNow)); !near(got, fixtureUSD+1.0) {
		t.Fatalf("office today %v", got)
	}
}

// The transcript path comes from the hook payload: only a regular file
// below the Claude projects folder is read, never through a link.
func TestReadTailRefusesLinksAndOutside(t *testing.T) {
	_, tp := fixture(t)
	copyFixture(t, "transcript.jsonl", tp, false)
	if _, _, _, err := ReadTail("/etc/passwd.jsonl", 0, 0); err == nil {
		t.Fatal("outside the projects folder read")
	}
	if _, _, _, err := ReadTail(filepath.Join(filepath.Dir(tp), "..", "..", "x.jsonl"), 0, 0); err == nil {
		t.Fatal("dot-dot escape read")
	}
	secret := filepath.Join(t.TempDir(), "secret.jsonl")
	_ = os.WriteFile(secret, []byte(`{"type":"assistant"}`+"\n"), 0o600)
	ln := filepath.Join(filepath.Dir(tp), "link.jsonl")
	_ = os.Symlink(secret, ln)
	if _, _, _, err := ReadTail(ln, 0, 0); err == nil {
		t.Fatal("followed a file link")
	}
	dirLink := filepath.Join(ProjectsRoot(), "evil")
	_ = os.Symlink(filepath.Dir(secret), dirLink)
	if _, _, _, err := ReadTail(filepath.Join(dirLink, "secret.jsonl"), 0, 0); err == nil {
		t.Fatal("followed a folder link")
	}
	hard := filepath.Join(filepath.Dir(tp), "hard.jsonl")
	if os.Link(secret, hard) == nil {
		if _, _, _, err := ReadTail(hard, 0, 0); err == nil {
			t.Fatal("read a hard link")
		}
	}
	b, off, _, err := ReadTail(tp, 0, 0)
	if err != nil || off == 0 || len(b) == 0 {
		t.Fatalf("plain read: %v %d", err, off)
	}
}

func TestFindLimit(t *testing.T) {
	madrid, err := time.LoadLocation("Europe/Madrid")
	if err != nil {
		t.Skip("no tzdata")
	}
	now := time.Date(2026, 12, 10, 10, 0, 0, 0, madrid) // 10:00 Madrid
	cases := []struct {
		text, kind string
		want       time.Time
	}{
		{"⎿ You've hit your session limit · resets 3pm (Europe/Madrid)", KindUsage, time.Date(2026, 12, 10, 15, 0, 0, 0, madrid)},
		{"5-hour limit reached ∙ resets 9am", KindUsage, time.Date(2026, 12, 11, 9, 0, 0, 0, madrid)},
		{"Usage limit reached · continuing automatically at 4:30pm", KindUsage, time.Date(2026, 12, 10, 16, 30, 0, 0, madrid)},
		{"Claude AI usage limit reached|1765400000", KindUsage, time.Unix(1765400000, 0)},
		{"You've hit your weekly limit · resets Dec 15, 9am", KindUsage, time.Date(2026, 12, 15, 9, 0, 0, 0, madrid)},
		{"Automatic continue cancelled · /rate-limit-options to re-arm", KindUsage, time.Time{}},
		{`API Error: 429 {"type":"error","error":{"type":"rate_limit_error"}} try again in 30 seconds`, KindRate, now.Add(30 * time.Second)},
		{`API Error: 529 {"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`, KindOverloaded, time.Time{}},
		// Codex and Gemini CLI.
		{"■ You've hit your usage limit. Upgrade to Pro or try again in 4 days 3 hours 2 minutes.", KindUsage, now.Add(99*time.Hour + 2*time.Minute)},
		{"[API Error: Quota exceeded for quota metric 'Generate Content API requests per minute' (RESOURCE_EXHAUSTED)]", KindRate, time.Time{}},
		{"Error 429 Too Many Requests, retry-after: 20", KindRate, now.Add(20 * time.Second)},
	}
	for _, c := range cases {
		h := FindLimit("some output\n"+c.text+"\n> ", now)
		if h == nil || h.Kind != c.kind || !h.Reset.Equal(c.want) {
			t.Errorf("%q: %+v, want %s %v", c.text, h, c.kind, c.want)
		}
	}
	for _, s := range []string{"", "all tests passed (429 cases)", "You've used 91% of your session limit · resets 3pm", "the rate limiter module is done"} {
		if h := FindLimit(s, now); h != nil {
			t.Errorf("false positive on %q: %+v", s, h)
		}
	}
}

// A usage-limit stop in the transcript marks the agent limited until the
// reset time; the toast says when; a tool running again lifts it.
func TestTranscriptLimitMarksLimited(t *testing.T) {
	h, tp := fixture(t)
	copyFixture(t, "transcript.jsonl", tp, false)
	copyFixture(t, "limit.jsonl", tp, true)
	var toasts []string
	Notify = func(a, b string) { toasts = append(toasts, a+" | "+b) }
	now := time.Date(2026, 12, 10, 10, 2, 0, 0, time.UTC) // 11:02 Madrid
	Hook(h, "jim", "Stop", map[string]any{"transcript_path": tp}, now)
	s := LoadState(h, "jim")
	if !s.LimitedAt(now) || s.Limited.Kind != KindUsage || s.Limited.Source != "transcript" {
		t.Fatalf("not limited: %+v", s.Limited)
	}
	if want := time.Date(2026, 12, 10, 14, 0, 0, 0, time.UTC); !s.Limited.Until.Equal(want) {
		t.Fatalf("until %v want %v", s.Limited.Until, want)
	}
	if !s.Paused(now) || s.Paused(s.Limited.Until.Add(time.Second)) {
		t.Fatal("pause window wrong")
	}
	if len(toasts) != 1 || !strings.Contains(toasts[0], "jim hit its usage limit") {
		t.Fatalf("toasts %v", toasts)
	}
	Hook(h, "jim", "PostToolUse", map[string]any{"tool_name": "Read", "tool_input": map[string]any{"file_path": "/x"}}, now)
	if LoadState(h, "jim").Limited != nil {
		t.Fatal("a tool ran but the limit stayed")
	}
	// An old limit in a resumed session's history does not hold.
	h2, tp2 := fixture(t)
	copyFixture(t, "limit.jsonl", tp2, false)
	Hook(h2, "jim", "Stop", map[string]any{"transcript_path": tp2}, now.Add(48*time.Hour))
	if s := LoadState(h2, "jim"); s.Limited != nil {
		t.Fatalf("stale limit: %+v", s.Limited)
	}
}

func setCaps(t *testing.T, h *hive.Hive, fn func(*hive.Caps)) {
	t.Helper()
	if err := h.UpdateOffice(func(o *hive.Office) { fn(&o.Caps) }); err != nil {
		t.Fatal(err)
	}
}

// Runaway: the same call 8 times steers (once), 16 halts: the turn stops,
// every tool call is refused, prompts are blocked, a toast; the human's
// reset lifts it.
func TestBreakerRunawaySteerThenHalt(t *testing.T) {
	h, _ := fixture(t)
	var toasts []string
	Notify = func(a, b string) { toasts = append(toasts, a) }
	call := map[string]any{"tool_name": "Bash", "tool_input": map[string]any{"command": "sleep 30; git status"}}
	now := fixtureNow
	var steers int
	for i := 1; i <= 15; i++ {
		r := Hook(h, "jim", "PostToolUse", call, now)
		if r.Stop != "" {
			t.Fatalf("halted early at %d", i)
		}
		if r.Context != "" {
			steers++
			if i != 8 || !strings.Contains(r.Context, "same Bash call 8 times") {
				t.Fatalf("steer at %d: %s", i, r.Context)
			}
		}
	}
	if steers != 1 {
		t.Fatalf("steers %d", steers)
	}
	r := Hook(h, "jim", "PostToolUse", call, now)
	if !strings.Contains(r.Stop, "sb limits reset jim") {
		t.Fatalf("no halt at 16: %+v", r)
	}
	if len(toasts) != 1 || !strings.Contains(toasts[0], "jim halted") {
		t.Fatalf("toasts %v", toasts)
	}
	if d := Hook(h, "jim", "PreToolUse", map[string]any{"tool_name": "Read"}, now).Deny; !strings.Contains(d, "Halted") {
		t.Fatalf("tool not refused: %q", d)
	}
	if b := Hook(h, "jim", "UserPromptSubmit", map[string]any{"prompt": "go on"}, now).Block; b == "" {
		t.Fatal("prompt not blocked")
	}
	Reset(h, "jim", now)
	if d := Hook(h, "jim", "PreToolUse", map[string]any{"tool_name": "Read"}, now).Deny; d != "" {
		t.Fatalf("still refused after reset: %s", d)
	}
	// A different call between repeats is not a loop.
	for i := 0; i < 20; i++ {
		in := map[string]any{"tool_name": "Bash", "tool_input": map[string]any{"command": "ls " + strings.Repeat("x", i%2)}}
		if r := Hook(h, "jim", "PostToolUse", in, now); r.Stop != "" || r.Context != "" {
			t.Fatalf("alternating calls tripped at %d: %+v", i, r)
		}
	}
	// Off.
	setCaps(t, h, func(c *hive.Caps) { c.RunawayRepeat = -1 })
	for i := 0; i < 40; i++ {
		if r := Hook(h, "jim", "PostToolUse", call, now); r.Stop != "" || r.Context != "" {
			t.Fatalf("runaway_repeat -1 still trips: %+v", r)
		}
	}
}

func TestBreakerNoProgress(t *testing.T) {
	h, _ := fixture(t)
	setCaps(t, h, func(c *hive.Caps) { c.RunawayToolCalls = 3 })
	now := fixtureNow
	read := func(i int) HookResult {
		return Hook(h, "jim", "PostToolUse", map[string]any{"tool_name": "Grep", "tool_input": map[string]any{"pattern": strings.Repeat("a", i+1)}}, now)
	}
	if r := read(0); r.Context != "" {
		t.Fatal("early")
	}
	read(1)
	if r := read(2); !strings.Contains(r.Context, "3 tool calls without writing") {
		t.Fatalf("no steer at 3: %+v", r)
	}
	// A file written is progress.
	Hook(h, "jim", "PostToolUse", map[string]any{"tool_name": "Write", "tool_input": map[string]any{"file_path": "/p/a"}}, now)
	if s := LoadState(h, "jim"); s.SinceProgress != 0 {
		t.Fatalf("write not progress: %d", s.SinceProgress)
	}
	for i := 0; i < 5; i++ {
		read(10 + i)
	}
	if r := read(20); r.Stop == "" {
		t.Fatalf("no halt at 6: %+v", LoadState(h, "jim"))
	}
}

// Caps: an agent's daily USD cap steers at 80% and halts at 100%; the
// office cap halts every agent; a reset grants a fresh allowance.
func TestBreakerCaps(t *testing.T) {
	c := hive.Caps{CostCapUSD: 1, OfficeCapUSD: 3, TokenCap: 1000}
	day := Day(fixtureNow)
	s := State{Day: day, USD: 0.5}
	if v := Evaluate(c, s, fixtureNow); v.Halt || v.Steer != "" {
		t.Fatalf("50%%: %+v", v)
	}
	s.USD = 0.85
	if v := Evaluate(c, s, fixtureNow); v.Halt || !strings.Contains(v.Steer, "$0.85 of your daily cost cap") {
		t.Fatalf("85%%: %+v", v)
	}
	s.USD = 1.01
	if v := Evaluate(c, s, fixtureNow); !v.Halt || !strings.Contains(v.Why, "daily cost cap reached: $1.01 of $1.00") {
		t.Fatalf("101%%: %+v", v)
	}
	// Yesterday's spend does not count today.
	if v := Evaluate(c, s, fixtureNow.Add(24*time.Hour)); v.Halt {
		t.Fatalf("new day: %+v", v)
	}
	if v := Evaluate(c, State{Day: day, Work: 1000}, fixtureNow); !v.Halt || !strings.Contains(v.Why, "token cap") {
		t.Fatalf("tokens: %+v", v)
	}
	if v := Evaluate(c, State{Day: day, OfficeUSD: 3.2}, fixtureNow); !v.Halt || !strings.Contains(v.Why, "office daily cost cap") {
		t.Fatalf("office: %+v", v)
	}
	// After a reset the caps count from the lift.
	lifted := State{Day: day, USD: 1.5, LiftDay: day, LiftUSD: 1.01}
	if v := Evaluate(c, lifted, fixtureNow); v.Halt {
		t.Fatalf("lifted: %+v", v)
	}
	if v := Evaluate(hive.Caps{RunawayRepeat: -1}, State{Day: day, USD: 1e6, Work: 1e12}, fixtureNow); v.Halt || v.Steer != "" {
		t.Fatalf("caps are off by default: %+v", v)
	}

	// End to end through the hook: the Stop that pushes jim over the cap
	// halts him; the next tool call is refused.
	h, tp := fixture(t)
	setCaps(t, h, func(cc *hive.Caps) { cc.CostCapUSD = 0.01 })
	copyFixture(t, "transcript.jsonl", tp, false)
	Hook(h, "jim", "Stop", map[string]any{"transcript_path": tp}, fixtureNow)
	if st := LoadState(h, "jim"); !st.Halted || !strings.Contains(st.Reason, "daily cost cap") {
		t.Fatalf("not halted at cap: %+v", st)
	}
	if d := Hook(h, "jim", "PreToolUse", map[string]any{"tool_name": "Edit"}, fixtureNow).Deny; d == "" {
		t.Fatal("halted agent's tool call allowed")
	}
	Reset(h, "jim", fixtureNow)
	if r := Hook(h, "jim", "PostToolUse", map[string]any{"tool_name": "Read", "tool_input": map[string]any{}, "transcript_path": tp}, fixtureNow); r.Stop != "" {
		t.Fatalf("reset did not grant an allowance: %+v", r)
	}
}
