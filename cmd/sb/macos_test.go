package main

import (
	"errors"
	"strings"
	"testing"
	"time"

	"scranton-branch-herdr/internal/procinfo"
	"scranton-branch-herdr/internal/sandbox"
)

// macOS doctor: seatbelt is the sandbox, and Claude's login is the
// Keychain (never looked for in a file, never a warning).
func TestDoctorMacOS(t *testing.T) {
	e, _ := fakeDoctor(t)
	e.goos = "darwin"
	e.probe = func() (sandbox.Kind, error) { return sandbox.Seatbelt, nil }
	checks := runDoctor(e)
	if got := level(checks, "sandbox"); got != docOK {
		t.Fatal("sandbox", got)
	}
	for _, c := range checks {
		if c.Name == "sandbox" && !strings.Contains(c.Detail, "seatbelt") {
			t.Fatal(c.Detail)
		}
		if c.Name == "engine claude" && (c.Level != docOK || !strings.Contains(c.Detail, "Keychain")) {
			t.Fatalf("%+v", c)
		}
	}
	e.probe = func() (sandbox.Kind, error) { return sandbox.None, nil }
	if level(runDoctor(e), "sandbox") != docFail {
		t.Fatal("no sandbox-exec must fail")
	}
	e.probe = func() (sandbox.Kind, error) {
		return sandbox.Seatbelt, errors.New("sandbox_apply: Operation not permitted")
	}
	for _, c := range runDoctor(e) {
		if c.Name == "sandbox" && (c.Level != docFail || !strings.Contains(c.Detail, "another sandbox")) {
			t.Fatalf("%+v", c)
		}
	}
}

// macOS sb update: old sb processes come from ps, by start time.
func TestOldFrom(t *testing.T) {
	inst := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	ps := []procinfo.Proc{
		{PID: 10, Start: inst.Add(-time.Hour), Args: []string{"/Users/me/.local/bin/sb", "mcp-gateway"}},           // old
		{PID: 11, Start: inst.Add(-time.Hour), Args: []string{"sb", "manage", "--dashboard"}},                      // old, by PATH
		{PID: 12, Start: inst.Add(time.Minute), Args: []string{"/Users/me/.local/bin/sb", "mcp-gateway"}},          // new
		{PID: 13, Start: inst.Add(-time.Hour), Args: []string{"/usr/bin/vim", "x"}},                                // not sb
		{PID: 14, Start: inst.Add(-time.Hour), Args: []string{"/Users/me/.local/bin/sb", "manage", "--dashboard"}}, // this one
	}
	got := oldFrom(ps, "/Users/me/.local/bin/sb", inst, 14)
	if len(got) != 2 || got[0].pid != 10 || got[1].pid != 11 {
		t.Fatalf("%+v", got)
	}
	if got[0].envKnown || !got[0].is("mcp-gateway", "") || !got[1].is("manage", "--dashboard") {
		t.Fatalf("%+v", got)
	}
}
