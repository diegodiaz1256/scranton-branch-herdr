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

// put writes lines to a session file (appending).
func put(t *testing.T, path string, lines ...string) {
	t.Helper()
	_ = os.MkdirAll(filepath.Dir(path), 0o755)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	_, _ = f.WriteString(strings.Join(lines, "\n") + "\n")
}

func row(t *testing.T, root, agent string) Row {
	t.Helper()
	st, err := OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	rows, _ := st.ByAgent("")
	for _, r := range rows {
		if r.Agent == agent {
			return r
		}
	}
	return Row{}
}

func usageJSON(in, cached, write, out int) string {
	return fmt.Sprintf(`{"input_tokens":%d,"cached_input_tokens":%d,"cache_write_input_tokens":%d,"output_tokens":%d,"reasoning_output_tokens":5,"total_tokens":%d}`, in, cached, write, out, in+out)
}

func codexRecord(sec int, thread, id, usage string) string {
	return fmt.Sprintf(`{"timestamp":"2026-12-10T10:00:%02d.000Z","type":"token_usage_record","payload":{"thread_id":%q,"turn_id":"t","session_id":%q,"root_turn_id":"t","response_id":%q,"model":"gpt-6-sol","usage":%s,"turn_token_usage":%s,"thread_token_usage":%s}}`, sec, thread, thread, id, usage, usage, usage)
}

func codexCount(sec int, last, total string) string {
	return fmt.Sprintf(`{"timestamp":"2026-12-10T10:00:%02d.500Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":%s,"last_token_usage":%s,"model_context_window":272000},"rate_limits":null}}`, sec, total, last)
}

func codexMeta(thread, forked string) string {
	if forked != "" {
		forked = `,"forked_from_id":"` + forked + `"`
	}
	return `{"timestamp":"2026-12-10T10:00:00.000Z","type":"session_meta","payload":{"id":"` + thread + `","cwd":"/tmp"` + forked + `}}`
}

// Codex 0.160 and later: one token_usage_record per response. The
// token_count beside it is not counted again, nor the records a subagent's
// rollout copied from its parent; the subagent's own are, at Stop.
func TestCodexRecords(t *testing.T) {
	h, _ := fixture(t)
	dir := filepath.Join(h.AgentDir("jim"), ".codex", "sessions", "2026", "12", "10")
	tp := filepath.Join(dir, "rollout-2026-12-10T10-00-00-aaa.jsonl")
	u := usageJSON(10000, 4000, 1000, 100)
	put(t, tp, codexMeta("aaa", ""), codexRecord(1, "aaa", "r1", u), codexCount(1, u, u))
	sub := filepath.Join(dir, "rollout-2026-12-10T10-00-02-bbb.jsonl")
	put(t, sub, codexMeta("bbb", "aaa"), codexRecord(1, "aaa", "r1", u), codexRecord(2, "bbb", "r9", usageJSON(1000, 0, 0, 0)))
	_ = os.Chtimes(sub, fixtureNow, fixtureNow)

	p := map[string]any{"transcript_path": tp, "session_id": "aaa"}
	// gpt-6-sol: 5000 in at 2, 4000 cached at 0.2, 1000 written at 2.5, 100 out at 10.
	first, second := 0.01+0.0008+0.0025+0.001, 0.002
	Hook(h, "jim", "Stop", p, fixtureNow)
	Hook(h, "jim", "Stop", p, fixtureNow)
	if s := LoadState(h, "jim"); !near(s.USD, first+second) || s.Transcript != tp {
		t.Fatalf("%+v want %v", s, first+second)
	}
	if r := row(t, h.Root, "jim"); r.Usage != (Usage{Input: 6000, Output: 100, CacheRead: 4000, CacheWrite: 1000}) || len(r.Unpriced) > 0 {
		t.Fatalf("%+v", r)
	}
	// The next read starts after the cursor: token_count still stays out.
	put(t, tp, codexCount(3, u, usageJSON(20000, 8000, 2000, 200)), codexRecord(4, "aaa", "r2", usageJSON(300000, 0, 0, 1000)))
	Hook(h, "jim", "Stop", p, fixtureNow)
	long := 0.3*4 + 0.001*15 // above 272K: twice the input price, 1.5 times the output's
	if s := LoadState(h, "jim"); !near(s.USD, first+second+long) {
		t.Fatalf("%v want %v", s.USD, first+second+long)
	}
	// The file comes back as another one (Codex compresses old rollouts and
	// writes them anew): what was counted is not counted again.
	b, _ := os.ReadFile(tp)
	_ = os.WriteFile(tp+".new", b, 0o644)
	_ = os.Rename(tp+".new", tp)
	put(t, tp, codexRecord(5, "aaa", "r3", usageJSON(1000, 0, 0, 0)))
	Hook(h, "jim", "Stop", p, fixtureNow)
	if s := LoadState(h, "jim"); !near(s.USD, first+2*second+long) {
		t.Fatalf("read anew: %v want %v", s.USD, first+2*second+long)
	}
}

// Codex before that: token_count only, sent again when the rate limits
// move, and the model in turn_context (which may be in an earlier read).
func TestCodexTokenCount(t *testing.T) {
	h, _ := fixture(t)
	tp := filepath.Join(h.AgentDir("jim"), ".codex", "sessions", "2026", "12", "10", "rollout-x.jsonl")
	p := map[string]any{"transcript_path": tp}
	put(t, tp, codexMeta("aaa", ""), `{"timestamp":"2026-12-10T10:00:00.000Z","type":"turn_context","payload":{"cwd":"/tmp","model":"gpt-5.3-codex"}}`,
		`{"timestamp":"2026-12-10T10:00:00.100Z","type":"event_msg","payload":{"type":"token_count","info":null,"rate_limits":{}}}`)
	Hook(h, "jim", "Stop", p, fixtureNow)
	a, b := usageJSON(1000, 0, 0, 100), usageJSON(2000, 1000, 0, 0)
	put(t, tp, codexCount(1, a, a), codexCount(2, a, a), codexCount(3, b, usageJSON(3000, 1000, 0, 100)))
	Hook(h, "jim", "Stop", p, fixtureNow)
	want := (1000*1.75 + 100*14 + 1000*1.75 + 1000*0.175) / 1e6
	if s := LoadState(h, "jim"); !near(s.USD, want) || s.Work != 2100 {
		t.Fatalf("%+v want %v", s, want)
	}
}

// Codex's folder is the agent's own to write: a link there is not followed.
func TestCodexSessionsLinkRefused(t *testing.T) {
	h, _ := fixture(t)
	out := t.TempDir()
	put(t, filepath.Join(out, "rollout-x.jsonl"), codexMeta("aaa", ""), codexRecord(1, "aaa", "r1", usageJSON(1000, 0, 0, 0)))
	home := filepath.Join(h.AgentDir("jim"), ".codex")
	_ = os.MkdirAll(home, 0o755)
	_ = os.Symlink(out, filepath.Join(home, "sessions"))
	Hook(h, "jim", "Stop", map[string]any{"transcript_path": filepath.Join(home, "sessions", "rollout-x.jsonl")}, fixtureNow)
	if s := LoadState(h, "jim"); s.Work != 0 {
		t.Fatalf("read through a link: %+v", s)
	}
}

// Gemini CLI: a message is written again as its tool calls come in, at first
// without tokens; a subagent's file sits in a folder named after the session.
func TestGeminiSession(t *testing.T) {
	h, _ := fixture(t)
	root := filepath.Join(t.TempDir(), "tmp")
	old := GeminiRoot
	GeminiRoot = func() string { return root }
	t.Cleanup(func() { GeminiRoot = old })
	chats := filepath.Join(root, "proj", "chats")
	tp := filepath.Join(chats, "session-2026-12-10T10-00-5e551011.jsonl")
	msg := func(id, model, tokens string) string {
		return `{"id":"` + id + `","timestamp":"2026-12-10T10:00:01.000Z","type":"gemini","content":"hi","model":"` + model + `","tokens":` + tokens + `}`
	}
	tok := `{"input":10000,"output":100,"cached":4000,"thoughts":50,"tool":10,"total":10160}`
	put(t, tp, `{"sessionId":"5e551011-1","projectHash":"p","startTime":"2026-12-10T10:00:00.000Z","lastUpdated":"2026-12-10T10:00:00.000Z"}`,
		`{"id":"u1","timestamp":"2026-12-10T10:00:00.000Z","type":"user","content":"say \"tokens\""}`,
		msg("m1", "gemini-3.8-flash", "null"), msg("m1", "gemini-3.8-flash", tok), msg("m1", "gemini-3.8-flash", tok),
		`{"$set":{"lastUpdated":"2026-12-10T10:00:02.000Z"}}`)
	sub := filepath.Join(chats, "5e551011-1", "sub.jsonl")
	put(t, sub, msg("s1", "gemini-9-unknown", `{"input":7,"output":3,"cached":0,"total":10}`))
	_ = os.Chtimes(sub, fixtureNow, fixtureNow)
	p := map[string]any{"transcript_path": tp, "session_id": "5e551011-1"}
	Hook(h, "jim", "PostToolUse", map[string]any{"transcript_path": tp, "tool_name": "x"}, fixtureNow)
	Hook(h, "jim", "Stop", p, fixtureNow)
	want := (6010*0.75 + 150*3.75 + 4000*0.075) / 1e6
	s := LoadState(h, "jim")
	r := row(t, h.Root, "jim")
	if !near(s.USD, want) || r.Usage != (Usage{Input: 6017, Output: 153, CacheRead: 4000}) {
		t.Fatalf("%v want %v; %+v", s.USD, want, r)
	}
	// No published price: tokens, no dollars, and it says which model.
	if len(r.Unpriced) != 1 || r.Unpriced[0] != "gemini-9-unknown" || s.Work != 6170 {
		t.Fatalf("%+v %+v", r, s)
	}
}

// Prices with a date, and ids that must not fall into a neighbour's rule.
func TestOtherPrices(t *testing.T) {
	tb := Builtin()
	m := Usage{Input: 1e5}
	at := func(model, day string) float64 {
		d, _ := time.Parse("2006-01-02T15", day+"T12")
		return tb.price(Record{Model: model, Usage: m, Strict: true}, d) * 10
	}
	for _, c := range []struct {
		model, day string
		want       float64
	}{{"gemini-3.8-flash", "2026-12-30", 0.75}, {"gemini-3.8-flash", "2027-01-02", 1.5}, {"gpt-5.4", "2026-12-14", 2.5},
		{"gpt-5.4-mini", "2026-12-14", 0.75}, {"gpt-5.4-pro", "2026-12-14", 0}, {"gpt-5.5-2026-04-01", "2026-12-14", 5}, {"gpt-7", "2026-12-14", 0}} {
		if got := at(c.model, c.day); !near(got, c.want) {
			t.Errorf("%s on %s: %v, want %v", c.model, c.day, got, c.want)
		}
	}
}

// In the OS sandbox the hooks cannot write the ledger: they leave the
// session's path in the agent's folder, and the router counts it and halts.
func TestSweepFromOutsideTheSandbox(t *testing.T) {
	h, _ := fixture(t)
	setCaps(t, h, func(c *hive.Caps) { c.CostCapUSD = 0.01 })
	tp := filepath.Join(h.AgentDir("jim"), ".codex", "sessions", "2026", "12", "10", "rollout-x.jsonl")
	put(t, tp, codexMeta("aaa", ""), codexRecord(1, "aaa", "r1", usageJSON(4500, 0, 0, 0)))
	for _, p := range []string{".cost", "cost.db", ".locks"} { // what the sandbox leaves read-only
		_ = os.RemoveAll(filepath.Join(h.Root, p))
	}
	_ = os.WriteFile(filepath.Join(h.Root, ".cost"), nil, 0o444) // a file: nothing can be saved below it
	_ = os.Mkdir(filepath.Join(h.Root, "cost.db"), 0o555)
	for range 2 { // at 90 % of the cap: no note that would repeat for ever
		if r := Hook(h, "jim", "PostToolUse", map[string]any{"transcript_path": tp, "session_id": "aaa", "tool_name": "x"}, fixtureNow); r.Context != "" {
			t.Fatalf("%+v", r)
		}
	}
	_ = os.Remove(filepath.Join(h.Root, ".cost"))
	_ = os.Remove(filepath.Join(h.Root, "cost.db"))

	Sweep(h, "jim", fixtureNow)
	if s := LoadState(h, "jim"); !near(s.USD, 0.009) || s.Halted {
		t.Fatalf("%+v", s)
	}
	put(t, tp, codexRecord(2, "aaa", "r2", usageJSON(1000, 0, 0, 0)))
	Sweep(h, "jim", fixtureNow.Add(time.Second)) // too soon
	if s := LoadState(h, "jim"); !near(s.USD, 0.009) {
		t.Fatalf("%+v", s)
	}
	Sweep(h, "jim", fixtureNow.Add(time.Minute))
	if s := LoadState(h, "jim"); !near(s.USD, 0.011) || !s.Halted {
		t.Fatalf("%+v", s)
	}
	if r := Hook(h, "jim", "PreToolUse", map[string]any{"transcript_path": tp}, fixtureNow); r.Deny == "" {
		t.Fatal("halted, but the next tool call runs")
	}
	// The note is the agent's: it cannot name a file elsewhere.
	out := filepath.Join(t.TempDir(), "x.jsonl")
	put(t, out, codexMeta("zzz", ""), codexRecord(3, "zzz", "r7", usageJSON(1000, 0, 0, 0)))
	_ = os.WriteFile(sessionPath(h, "jim"), []byte(`{"path":"`+out+`"}`), 0o644)
	Sweep(h, "jim", fixtureNow.Add(time.Hour))
	if s := LoadState(h, "jim"); !near(s.USD, 0.011) {
		t.Fatalf("%+v", s)
	}
}
