package memory

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"scranton-branch-herdr/internal/hive"
)

// fakeClaude puts a stand-in for the claude CLI alone on PATH: it records
// its arguments, environment and input, and answers with $FAKE_ANSWER.
func fakeClaude(t *testing.T) (dir string) {
	t.Helper()
	dir = t.TempDir()
	script := `#!/bin/sh
d="${0%/*}"
for a in "$@"; do printf '[%s]\n' "$a"; done >> "$d/args"
/usr/bin/env > "$d/env"; /bin/cat > "$d/input"; pwd > "$d/cwd"
[ -f "$d/hook" ] && . "$d/hook"
/bin/cat "$d/answer"
`
	if err := os.WriteFile(filepath.Join(dir, "claude"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	t.Setenv("HOME", t.TempDir())
	return dir
}

func answer(t *testing.T, dir, text string) {
	t.Helper()
	_ = os.WriteFile(filepath.Join(dir, "answer"), []byte(fmt.Sprintf(`{"type":"result","is_error":false,"result":%q,"total_cost_usd":0.0123}`, text)), 0o644)
}

const goodAnswer = "<<<CONDENSED>>>\nThe first weeks: RS256 was chosen.\n<<<HOIST>>>\n- The API signs with RS256\n- Old fact\n<<<END>>>"

func longNotes(sections int) string {
	var b strings.Builder
	b.WriteString("# Memory of jim\n\n" + pinnedHeading + "\n\n- Old fact\n\n")
	for i := range sections {
		fmt.Fprintf(&b, "## Day %d\n\n%s\n\n### detail\nline\n\n", i, strings.Repeat("word ", 300))
	}
	return b.String()
}

func TestCondense(t *testing.T) {
	dir := fakeClaude(t)
	t.Setenv("SB_AGENT", "jim")
	t.Setenv("CLAUDECODE", "1")
	h := newHive(t, "jim")
	mem := filepath.Join(h.AgentDir("jim"), "memory.md")
	old := longNotes(20)
	_ = os.WriteFile(mem, []byte(old), 0o644)
	answer(t, dir, goodAnswer)

	r := Condense(h, "jim")
	if !r.Done || r.USD != 0.0123 || r.NewBytes >= r.OldBytes {
		t.Fatalf("%+v", r)
	}
	if b, _ := os.ReadFile(r.Backup); string(b) != old {
		t.Fatal("the backup is not the old file")
	}
	b, _ := os.ReadFile(mem)
	p := parseMemory(string(b))
	if p.header != "# Memory of jim" || *p.pinned != "- Old fact\n- The API signs with RS256" || !strings.Contains(*p.condensed, "RS256 was chosen") {
		t.Fatalf("%q %q %q", p.header, *p.pinned, *p.condensed)
	}
	if len(p.recent) != condenseKeep || p.recent[0].heading != "## Day 8" || p.recent[11].text() != parseMemory(old).recent[19].text() {
		t.Fatalf("%d recent, first %q", len(p.recent), p.recent[0].heading)
	}
	if !strings.Contains(string(b), "## Day 8\n\nword word") {
		t.Fatal("a kept section changed")
	}
	// The call: no tools, no hooks, no servers, nobody's identity, the old
	// sections on stdin and only those.
	args, _ := os.ReadFile(filepath.Join(dir, "args"))
	for _, want := range []string{"[-p]\n", "[--tools]\n[]\n", "[--strict-mcp-config]\n", "[{\"disableAllHooks\":true}]\n", "[--no-session-persistence]\n", "[" + condenseModel + "]\n"} {
		if !strings.Contains(string(args), want) {
			t.Errorf("no %q in the arguments:\n%s", want, args)
		}
	}
	env, _ := os.ReadFile(filepath.Join(dir, "env"))
	if strings.Contains(string(env), "SB_AGENT=") || strings.Contains(string(env), "CLAUDECODE=") {
		t.Error("the agent's environment went along")
	}
	in, _ := os.ReadFile(filepath.Join(dir, "input"))
	if !strings.Contains(string(in), "## Day 7\n") || strings.Contains(string(in), "## Day 8\n") {
		t.Error("wrong sections sent")
	}
	// Again: nothing older than the newest 12, so no call.
	_ = os.Remove(filepath.Join(dir, "args"))
	if r := Condense(h, "jim"); r.Done || !strings.Contains(r.Reason, "nothing to condense") {
		t.Fatalf("%+v", r)
	}
	if _, err := os.Stat(filepath.Join(dir, "args")); err == nil {
		t.Fatal("called the model for nothing")
	}
}

// Whatever goes wrong, memory.md stays as it was.
func TestCondenseLeavesTheFileAlone(t *testing.T) {
	old := longNotes(20)
	for _, c := range []struct{ name, answer, hook, why string }{
		{"no frame", "Here is your summary: all fine.", "", "format"},
		{"two frames", goodAnswer + "\n" + goodAnswer, "", "format"},
		{"empty summary", "<<<CONDENSED>>>\n\n<<<HOIST>>>\n<<<END>>>", "", "format"},
		{"longer than before", "<<<CONDENSED>>>\n" + strings.Repeat("blah ", 8000) + "\n<<<HOIST>>>\n<<<END>>>", "", "not smaller"},
		{"a heading in the summary", "<<<CONDENSED>>>\nx\n## Day 99\ny\n<<<HOIST>>>\n<<<END>>>", "", "recent sections changed"},
		{"the CLI fails", goodAnswer, "echo 'not logged in' >&2; exit 1", "summary failed"},
		{"the agent writes meanwhile", goodAnswer, `echo "new note" >> "$MEM"`, "meanwhile"},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := fakeClaude(t)
			h := newHive(t, "jim")
			mem := filepath.Join(h.AgentDir("jim"), "memory.md")
			_ = os.WriteFile(mem, []byte(old), 0o644)
			t.Setenv("MEM", mem)
			answer(t, dir, c.answer)
			if c.hook != "" {
				_ = os.WriteFile(filepath.Join(dir, "hook"), []byte(c.hook+"\n"), 0o644)
			}
			r := Condense(h, "jim")
			if r.Done || !strings.Contains(r.Reason, c.why) {
				t.Fatalf("%+v", r)
			}
			if b, _ := os.ReadFile(mem); !strings.HasPrefix(string(b), old) || (c.why != "meanwhile" && string(b) != old) {
				t.Fatal("memory.md changed")
			}
		})
	}
}

// Off by default: long notes alone never call the model. On: only the long
// ones, and after a failure not again for a day.
func TestCondensePassIsOptIn(t *testing.T) {
	dir := fakeClaude(t)
	h := newHive(t, "jim", "pam")
	_ = os.WriteFile(filepath.Join(h.AgentDir("jim"), "memory.md"), []byte(longNotes(60)), 0o644)
	_ = os.WriteFile(filepath.Join(h.AgentDir("pam"), "memory.md"), []byte(longNotes(9)), 0o644)
	answer(t, dir, "no frame")
	if h.Office().MemoryCondense || MaybeCondense(h, "/bin/true") || len(CondensePass(h)) != 0 {
		t.Fatal("it ran in an office that did not ask")
	}
	_ = h.UpdateOffice(func(o *hive.Office) { o.MemoryCondense = true })
	if !MaybeCondense(h, "/bin/true") || MaybeCondense(h, "/bin/true") {
		t.Fatal("the router starts one pass per interval")
	}
	_, _ = h.SetOfficePaused(true)
	if out := CondensePass(h); len(out) != 0 {
		t.Fatalf("it ran in a paused office: %+v", out)
	}
	_, _ = h.SetOfficePaused(false)
	if out := CondensePass(h); len(out) != 1 || out[0].Agent != "jim" || out[0].Done {
		t.Fatalf("%+v", out)
	}
	answer(t, dir, goodAnswer)
	if out := CondensePass(h); len(out) != 0 {
		t.Fatalf("tried again at once: %+v", out)
	}
	s := loadCondense(h.Root)
	s.Failed["jim"] = time.Now().Add(-time.Minute)
	_ = hive.WriteJSONAtomic(condensePath(h.Root), s)
	if out := CondensePass(h); len(out) != 1 || !out[0].Done || len(loadCondense(h.Root).Failed) != 0 {
		t.Fatalf("%+v", out)
	}
}
