package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/sandbox"
)

// A fake machine: a temp home, a checkout with bin/sb, herdr's config.
func fakeDoctor(t *testing.T) (doctorEnv, string) {
	t.Helper()
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CODEX_HOME", "")
	home := t.TempDir()
	co := filepath.Join(t.TempDir(), "checkout")
	_ = os.MkdirAll(filepath.Join(co, "bin"), 0o755)
	_ = os.WriteFile(filepath.Join(co, "herdr-plugin.toml"), []byte("id = \"scranton-branch\"\n"), 0o644)
	exe := filepath.Join(co, "bin", "sb")
	_ = os.WriteFile(exe, []byte("build-1"), 0o755)
	_ = os.MkdirAll(filepath.Join(home, ".local", "bin"), 0o755)
	_ = os.WriteFile(filepath.Join(home, ".local", "bin", "sb"), []byte("build-1"), 0o755)
	cfg := filepath.Join(home, ".config", "herdr")
	_ = os.MkdirAll(cfg, 0o755)
	_ = os.WriteFile(filepath.Join(cfg, "plugins.json"), []byte(`[{"plugin_id":"scranton-branch","plugin_root":"`+co+`","enabled":true}]`), 0o644)
	_ = os.WriteFile(filepath.Join(cfg, "config.toml"), []byte(withKeys("[ui.toast]\ndelivery = \"herdr\"\n")), 0o644)
	_ = os.MkdirAll(filepath.Join(home, ".claude"), 0o700)
	_ = os.WriteFile(filepath.Join(home, ".claude", ".credentials.json"), []byte("{}"), 0o600)
	onPath := map[string]string{"herdr": "/usr/bin/herdr", "claude": "/usr/bin/claude", "codex": "/usr/bin/codex", "sb": filepath.Join(home, ".local", "bin", "sb")}
	return doctorEnv{
		home: home, goos: "linux", selfExe: exe, configDir: cfg,
		lookPath: func(b string) (string, error) {
			if p, ok := onPath[b]; ok {
				return p, nil
			}
			return "", errors.New("not found")
		},
		herdrVer: func() (string, error) { return "herdr 0.9.5", nil },
		ping:     func() error { return nil },
		probe:    func() (sandbox.Kind, error) { return sandbox.Bwrap, nil },
		offices:  func() []*hive.Hive { return nil },
	}, co
}

func level(checks []docCheck, name string) string {
	for _, c := range checks {
		if c.Name == name {
			return c.Level
		}
	}
	return "-"
}

func TestDoctor(t *testing.T) {
	e, co := fakeDoctor(t)
	checks := runDoctor(e)
	for name, want := range map[string]string{"sandbox": docOK, "herdr": docOK, "herdr socket": docOK, "plugin": docOK, "shortcuts": docOK,
		"engine claude": docOK, "engine codex": docWarn, "engine gemini": docInfo, "sb on PATH": docOK, "agents' sb": "-"} {
		if got := level(checks, name); got != want {
			var b bytes.Buffer
			printDoctor(&b, checks)
			t.Fatalf("%s: %s, want %s\n%s", name, got, want, b.String())
		}
	}
	// Breakage: each one shows, and a failure fails.
	e.probe = func() (sandbox.Kind, error) { return sandbox.Bwrap, errors.New("userns blocked") }
	e.herdrVer = func() (string, error) { return "herdr 0.9.1", nil }
	e.ping = func() error { return errors.New("connection refused") }
	_ = os.WriteFile(filepath.Join(e.home, ".local", "bin", "sb"), []byte("build-0"), 0o755)
	_ = os.Remove(filepath.Join(e.home, ".claude", ".credentials.json"))
	checks = runDoctor(e)
	for name, want := range map[string]string{"sandbox": docFail, "herdr": docFail, "herdr socket": docFail, "engine claude": docWarn,
		"sb on PATH": docWarn, "agents' sb": docWarn} {
		if got := level(checks, name); got != want {
			t.Fatalf("broken %s: %s, want %s", name, got, want)
		}
	}
	// Linked to another checkout: a warning that says which.
	other := t.TempDir()
	_ = os.WriteFile(filepath.Join(e.configDir, "plugins.json"), []byte(`[{"plugin_id":"scranton-branch","plugin_root":"`+other+`","enabled":true}]`), 0o644)
	checks = runDoctor(e)
	if level(checks, "plugin") != docWarn {
		t.Fatalf("other checkout: %s", level(checks, "plugin"))
	}
	for _, c := range checks {
		if c.Name == "plugin" && !strings.Contains(c.Detail, co) {
			t.Fatalf("detail: %s", c.Detail)
		}
	}
	_ = os.Remove(filepath.Join(e.configDir, "plugins.json"))
	if level(runDoctor(e), "plugin") != docFail {
		t.Fatal("unlinked plugin passes")
	}
	if !versionLess("0.9.4", "0.9.5") || versionLess("0.10.0", "0.9.5") || versionLess("0.9.5", "0.9.5") {
		t.Fatal("versionLess")
	}
}
