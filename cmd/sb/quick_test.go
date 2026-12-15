package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"scranton-branch-herdr/internal/hive"
)

// quickTUI is a model over a hive with jim (codex) and pam (claude), and
// sb's per-user files in a temporary folder.
func quickTUI(t *testing.T) *tuiModel {
	t.Helper()
	t.Setenv("SB_HOME", t.TempDir())
	m := liveTUI(t)
	if err := m.h.EnsureAgent(hive.Role{Name: "pam", Kind: "claude"}); err != nil {
		t.Fatal(err)
	}
	return m
}

func quickIDs(items []qItem) []string {
	var out []string
	for _, it := range items {
		out = append(out, it.id)
	}
	return out
}

func wantIDs(t *testing.T, got []string, want, not []string) {
	t.Helper()
	for _, w := range want {
		if !slices.Contains(got, w) {
			t.Fatalf("missing %s in %v", w, got)
		}
	}
	for _, w := range not {
		if slices.Contains(got, w) {
			t.Fatalf("%s should not be there: %v", w, got)
		}
	}
}

func TestQuickMenuPerContext(t *testing.T) {
	m := quickTUI(t)
	jim := quickIDs(m.quickItems("jim"))
	wantIDs(t, jim, []string{"agent.message", "agent.steer", "agent.interrupt", "agent.halt", "agent.pause", "agent.restart", "agent.fresh",
		"agent.model", "agent.effort", "agent.rename", "agent.role", "agent.engine", "agent.task", "agent.schedule", "agent.inbox", "agent.tasks",
		"agent.deliverables", "agent.memory", "agent.cost", "agent.shell", "agent.folder", "agent.access", "agent.secrets", "agent.up", "agent.fire",
		"go.pam", "msg.pam", "edit.pam", "office.pause", "office.broadcast", "office.rename", "office.apply-update", "office.keys-install",
		"view.tasks", "view.cost", "menu.customize", "menu.edit-file"},
		[]string{"go.jim", "agent.perm-ask", "agent.sandbox", "agent.send-selection", "office.hire-here"}) // codex: no claude permissions
	pam := quickIDs(m.quickItems("pam"))
	wantIDs(t, pam, []string{"agent.perm-ask", "agent.perm-edits", "agent.perm-never", "agent.sandbox", "go.jim"}, []string{"agent.perm-auto", "go.pam"})

	none := quickIDs(m.quickItems(""))
	wantIDs(t, none, []string{"office.hire-here", "go.jim", "go.pam"}, []string{"agent.message"})

	m.ctx.SelectedText = "fix this"
	wantIDs(t, quickIDs(m.quickItems("jim")), []string{"agent.send-selection"}, nil)

	bare := newTUIModel(nil, nil, pluginCtx{}, false)
	nohive := quickIDs(bare.quickItems(""))
	wantIDs(t, nohive, []string{"office.offices", "office.new-office", "office.keys", "menu.customize"}, []string{"view.tasks", "office.pause", "go.jim"})

	// Every id is stable and unique.
	seen := map[string]bool{}
	for _, id := range jim {
		if seen[id] || !quickIDRe.MatchString(id) {
			t.Fatalf("id %q twice or malformed", id)
		}
		seen[id] = true
	}
}

func TestQuickMenuFilterAndSections(t *testing.T) {
	m := quickTUI(t)
	m.solo = true
	m.openQuick("jim")
	md := m.modal
	out := ansi.Strip(m.View())
	for _, h := range []string{"─ Focused agent", "Message jim"} {
		if !strings.Contains(out, h) {
			t.Fatalf("no %q in\n%s", h, out)
		}
	}
	pressAll(m, "text:model")
	if idx := md.shownIdx(); len(idx) == 0 || md.ids[idx[0]] != "agent.model" {
		t.Fatalf("model: %v", idx)
	}
	md.filter.SetValue("pam go")
	if idx := md.shownIdx(); len(idx) == 0 || md.ids[idx[0]] != "go.pam" {
		t.Fatalf("pam go first: %v", idx)
	}
	md.filter.SetValue("agents")
	if idx := md.shownIdx(); len(idx) == 0 || md.secs[idx[0]] != secAgents {
		t.Fatal("a section's name finds its items")
	}
	if out := ansi.Strip(m.View()); !strings.Contains(out, "· Agents") {
		t.Fatalf("filtered rows say their section:\n%s", out)
	}
	// Picking counts the use.
	md.filter.SetValue("open tasks")
	md.msel = 0
	m.submitModal()
	if u := loadQuickUsage(); u["view.tasks"].N != 1 {
		t.Fatalf("usage %v", u)
	}
}

func writeQuick(t *testing.T, s string) {
	t.Helper()
	if err := os.MkdirAll(hive.StateBase(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(quickConfigPath(), []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestQuickConfigPinHideRenameCustom(t *testing.T) {
	m := quickTUI(t)
	writeQuick(t, `{
  "pin": ["view.cost", "custom.review"],
  "hide": ["agent.fire", "office.*", "menu.customize"],
  "rename": {"agent.restart": "Reboot {agent}"},
  "custom": [
    {"id": "review", "title": "Review with {agent}", "prompt": "Review {selection}"},
    {"id": "tests", "title": "Tests", "shell": "make test", "section": "Mine"},
    {"id": "mytasks", "title": "Mine", "view": "tasks", "filter": "{agent}"},
    {"id": "upd", "title": "Update", "action": "apply-update"},
    {"id": "bad", "title": "Two", "shell": "a", "view": "tasks"},
    {"id": "Bad id", "title": "x", "action": "apply-update"},
    {"id": "noact", "title": "x", "action": "rm-rf"}
  ]}`)
	items := m.quickItems("jim")
	ids := quickIDs(items)
	if ids[0] != "menu.problems" || ids[1] != "view.cost" || ids[2] != "custom.review" {
		t.Fatalf("problems, then the pins in order: %v", ids[:4])
	}
	if items[1].sec != secPinned {
		t.Fatal("a pin is in Pinned")
	}
	wantIDs(t, ids, []string{"custom.tests", "custom.mytasks", "custom.upd", "menu.customize"},
		[]string{"agent.fire", "office.pause", "office.rename", "custom.bad", "custom.noact"})
	for _, it := range items {
		switch it.id {
		case "agent.restart":
			if it.title != "Reboot jim" {
				t.Fatalf("rename: %q", it.title)
			}
		case "custom.review":
			if it.title != "Review with jim" {
				t.Fatalf("custom title: %q", it.title)
			}
		case "custom.tests":
			if it.sec != "Mine" {
				t.Fatal("section")
			}
		}
	}
	_, probs := loadQuickConfig()
	if len(probs) != 3 {
		t.Fatalf("problems: %v", probs)
	}
	// A file that does not parse: ignored, said, never fatal.
	writeQuick(t, `{"pin": [`)
	ids = quickIDs(m.quickItems("jim"))
	if ids[0] != "menu.problems" || !slices.Contains(ids, "agent.fire") {
		t.Fatalf("broken file: %v", ids[:3])
	}
	if err := updateQuickConfig(func(c *quickConfig) {}); err == nil {
		t.Fatal("a broken file was overwritten")
	}
}

// The in-menu customizing changes pin, hide and rename only: custom
// items stay as written, even one sb leaves out.
func TestQuickCustomizeKeepsTheRest(t *testing.T) {
	quickTUI(t)
	writeQuick(t, `{"custom": [{"id": "x", "title": "X", "shell": "true", "view": "tasks"}], "recent": 2}`)
	if err := updateQuickConfig(func(c *quickConfig) { c.Pin = append(c.Pin, "agent.model"); c.Hide = []string{"agent.fire"} }); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(quickConfigPath())
	for _, w := range []string{`"agent.model"`, `"agent.fire"`, `"id": "x"`, `"view": "tasks"`, `"recent": 2`} {
		if !strings.Contains(string(b), w) {
			t.Fatalf("missing %s in %s", w, b)
		}
	}
}

func TestQuickRecentFirst(t *testing.T) {
	m := quickTUI(t)
	now := time.Now()
	for i := 0; i < 3; i++ {
		countQuickUse("view.schedules", now)
	}
	countQuickUse("agent.model", now)
	countQuickUse("menu.ids", now) // the menu's own never moves
	items := m.quickItems("jim")
	if items[0].id != "view.schedules" || items[1].id != "agent.model" || items[0].sec != secRecent {
		t.Fatalf("recent: %v", quickIDs(items)[:3])
	}
	writeQuick(t, `{"recent": 0}`)
	if m.quickItems("jim")[0].sec == secRecent {
		t.Fatal("recent 0 turns it off")
	}
}

func TestQuickPlaceholders(t *testing.T) {
	v := quickVars{Agent: "jim", Office: "acme", Selection: `a "b" $(x)`, Cwd: "/p"}
	if got := expandPrompt("{agent}@{office}: {selection} in {cwd}", v); got != `jim@acme: a "b" $(x) in /p` {
		t.Fatal(got)
	}
	for in, want := range map[string]string{
		"echo {selection}":          `echo "${SB_SELECTION}"`,
		`echo "sel: {selection}!"`:  `echo "sel: ${SB_SELECTION}!"`,
		`echo 'sel: {selection}'`:   `echo 'sel: '"${SB_SELECTION}"''`,
		`echo \"{agent}`:            `echo \""${SB_AGENT}"`,
		"echo {nope} {cwd}{office}": `echo {nope} "${SB_CWD}""${SB_OFFICE}"`,
	} {
		if got := expandShell(in); got != want {
			t.Fatalf("expandShell(%q) = %q, want %q", in, got, want)
		}
	}
}

// A selected text with quotes, $(...) and backticks reaches a custom
// shell item as data: it is printed, never run.
func TestQuickShellSelectionNeverRuns(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	dir := t.TempDir()
	pwned := filepath.Join(dir, "pwned")
	evil := `"; touch ` + pwned + `; echo "` + " $(touch " + pwned + ") `touch " + pwned + "` '; touch " + pwned + "; '"
	for _, tmpl := range []string{"printf '%s' {selection}", `printf '%s' "{selection}"`, `printf '%s' '{selection}'`, "printf '%s' x{selection}x"} {
		v := quickVars{Agent: "jim", Office: "acme", Selection: evil, Cwd: dir}
		cmd := exec.Command(sh, "-c", expandShell(tmpl))
		cmd.Env = os.Environ()
		for k, val := range v.env() {
			cmd.Env = append(cmd.Env, k+"="+val)
		}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v %s", tmpl, err, out)
		}
		if _, err := os.Stat(pwned); err == nil {
			t.Fatalf("%s ran the selection", tmpl)
		}
		if !strings.Contains(string(out), evil) {
			t.Fatalf("%s: the selection did not arrive whole: %q", tmpl, out)
		}
	}
	run, then := shellArgv("echo hi")
	if len(run) != 3 || run[0] != "/bin/sh" || then == "" {
		t.Fatal(run, then)
	}
	if run, _ := shellArgv("  "); run != nil {
		t.Fatal("no command: just the shell")
	}
}

// A custom shell item leaves its command and values for after the popup:
// the selection is in the environment, not in the command.
func TestQuickCustomShellDo(t *testing.T) {
	m := quickTUI(t)
	m.ctx.SelectedText = "$(boom)"
	writeQuick(t, `{"custom": [{"id": "t", "title": "T", "shell": "echo {selection}"}]}`)
	t.Setenv("SB_QUICK_DO", "")
	for _, it := range m.quickItems("jim") {
		if it.id == "custom.t" {
			it.run(m)
		}
	}
	d := os.Getenv("SB_QUICK_DO")
	if m.after != "quick-do" || !strings.Contains(d, `"SB_SHELL_CMD":"echo \"${SB_SELECTION}\""`) || !strings.Contains(d, `"SB_SELECTION":"$(boom)"`) {
		t.Fatalf("after %q do %s", m.after, d)
	}
}
