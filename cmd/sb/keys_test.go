package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// install writes one marked block (idempotent, a backup first), keeps the
// user's own [keys.indexed], restores the config when the check fails;
// uninstall removes only the block.
func TestKeysInstall(t *testing.T) {
	checks := 0
	fail := false
	configReload = func() error { return nil }
	configCheck = func(string) error {
		checks++
		if fail {
			return errors.New("bad")
		}
		return nil
	}
	defer func() { configCheck = func(string) error { return nil } }()
	p := filepath.Join(t.TempDir(), "config.toml")
	user := "onboarding = false\n\n[[keys.command]]\nkey = \"prefix+d\"\ntype = \"plugin_action\"\ncommand = \"scranton-branch.manage\"\n"
	_ = os.WriteFile(p, []byte(user), 0o644)
	backup, changed, err := editConfig(p, withKeys)
	if err != nil || !changed || backup == "" {
		t.Fatalf("install: %v %v %q", err, changed, backup)
	}
	if b, _ := os.ReadFile(backup); string(b) != user {
		t.Fatal("backup differs")
	}
	got, _ := os.ReadFile(p)
	if !strings.HasPrefix(string(got), user) || !strings.Contains(string(got), `key = "alt+d"`) || !strings.Contains(string(got), `command = "scranton-branch.agent-9"`) {
		t.Fatalf("config:\n%s", got)
	}
	if _, changed, _ := editConfig(p, withKeys); changed {
		t.Fatal("second install changed the file")
	}
	if strings.Count(withKeys(string(got)), keysBegin) != 1 {
		t.Fatal("block twice")
	}
	// The user's own indexed keys win.
	if strings.Contains(withKeys(user+"\n[keys.indexed]\nagents = \"alt\"\n"), "agent-1") {
		t.Fatal("Alt+1 bound twice")
	}
	// A failing check restores the file.
	fail = true
	before, _ := os.ReadFile(p)
	if _, _, err := editConfig(p, stripKeysBlock); err == nil {
		t.Fatal("check failure not reported")
	}
	if after, _ := os.ReadFile(p); string(after) != string(before) {
		t.Fatal("not restored")
	}
	fail = false
	if _, changed, err := editConfig(p, stripKeysBlock); err != nil || !changed {
		t.Fatal(err)
	}
	if after, _ := os.ReadFile(p); string(after) != user {
		t.Fatalf("uninstall left:\n%q", after)
	}
	if checks != 3 {
		t.Fatalf("checks %d", checks)
	}
}

// The shortcut table in docs/herdr-ui.md is the code's.
// install names the window after the office: in the block without a [ui]
// table, in the user's [ui] with one, never over the user's own title;
// uninstall takes it out again.
func TestKeysWindowTitle(t *testing.T) {
	noUI := "onboarding = false\n"
	got := withKeys(noUI)
	if !strings.Contains(got, "[ui]\n"+titleLine+"\n"+barLine()+"\n"+spacesTable+keysEnd) || withKeys(got) != got || stripKeysBlock(got) != noUI {
		t.Fatalf("no [ui]:\n%s", got)
	}
	ui := "[ui]\nstatus_indicators = \"symbols\"\n"
	got = withKeys(ui)
	if !strings.HasPrefix(got, "[ui]\n"+titleLine+"\n"+barLine()+"\nstatus_indicators") || strings.Count(got, "[ui]") != 1 || withKeys(got) != got || stripKeysBlock(got) != ui {
		t.Fatalf("with [ui]:\n%s", got)
	}
	own := "[ui]\nwindow_title = \"{workspace}\"\ntab_bar_right = [\n  { type = \"zoom\" },\n]\n[ui.sidebar.spaces]\nrow_gap = 1\n"
	if got = withKeys(own); strings.Contains(got, titleLine) || strings.Contains(got, "sb_waiting") || strings.Contains(got, "waiting --line") || !strings.Contains(keysHint(got), "sb_waiting") || stripKeysBlock(got) != own {
		t.Fatalf("own title:\n%s", got)
	}
}

func TestKeysReadme(t *testing.T) {
	b, err := os.ReadFile("../../docs/herdr-ui.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), keysMarkdown()) {
		t.Fatalf("docs/herdr-ui.md shortcut table out of date; paste `sb keys --markdown`:\n%s", keysMarkdown())
	}
	for _, k := range keyTable {
		if !contains(actionIDs, k.Action) && k.Action != "agent-" {
			t.Fatalf("key %s: unknown action %s", k.Key, k.Action)
		}
	}
}

func contains(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

func TestLauncherFilter(t *testing.T) {
	titles := map[string]string{"halt": "Office: halt the focused agent", "hire": "Office: hire an agent"}
	if got := launcherItems("agent halt", titles); len(got) != 1 || got[0] != "halt" {
		t.Fatalf("%v", got)
	}
	if got := launcherItems("alt+d", titles); len(got) != 1 || got[0] != "dashboard" {
		t.Fatalf("%v", got)
	}
	if n := len(launcherItems("", titles)); n != len(actionIDs)-11 { // not itself, open-link, nor agent-1..9
		t.Fatalf("all: %d", n)
	}
}

// Setup and the doctor read the shortcuts the same way: installed right
// after an install, whatever tables the config had before (the block then
// carries [ui.sidebar.spaces], and [ui] too).
func TestSetupSaysKeysInstalled(t *testing.T) {
	old := configCheck
	configCheck = func(string) error { return nil }
	defer func() { configCheck = old }()
	state := func() string {
		for _, it := range checkMachine(t.TempDir()) {
			if it.name == "Alt shortcuts" {
				return it.value
			}
		}
		return "?"
	}
	for _, user := range []string{"", "onboarding = false\n", "[ui]\nstatus_indicators = true\n", "[ui.sidebar.spaces]\nrows = [[\"workspace\"]]\n"} {
		p := filepath.Join(t.TempDir(), "config.toml")
		t.Setenv("HERDR_CONFIG_PATH", p)
		_ = os.WriteFile(p, []byte(user), 0o644)
		if got := state(); got != keysNone {
			t.Fatalf("%q before: %s", user, got)
		}
		if _, _, err := editConfig(p, withKeys); err != nil {
			t.Fatal(err)
		}
		if got := state(); got != keysInstalled {
			t.Fatalf("%q installed: Setup says %q", user, got)
		}
		b, _ := os.ReadFile(p)
		_ = os.WriteFile(p, []byte(strings.Replace(string(b), `"alt+d"`, `"alt+x"`, 1)), 0o644)
		if got := state(); got != keysOld {
			t.Fatalf("%q changed block: %s", user, got)
		}
	}
}
