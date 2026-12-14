package main

import (
	"io"
	"strings"
	"testing"

	"scranton-branch-herdr/internal/office"
)

func TestConnectorsGrantReadOnly(t *testing.T) {
	t.Setenv("SB_HOME", t.TempDir())
	h := memHive(t)
	run := func(args ...string) string {
		t.Helper()
		var b strings.Builder
		if err := connectorsCmd(h, args, &b); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		return b.String()
	}
	level := func(agent string) string {
		m, err := office.LoadConnectors(h)
		if err != nil {
			t.Fatal(err)
		}
		return m["db"].Level(agent)
	}
	run("add", "all", "--", "my-server")
	if m, _ := office.LoadConnectors(h); m["all"].Level("jim") != "read" {
		t.Fatal("a new connector for everyone must be read-only")
	}
	run("add", "rw", "--agent", "jim", "--read-write", "--", "my-server")
	if m, _ := office.LoadConnectors(h); m["rw"].Level("jim") != "readwrite" {
		t.Fatal("--read-write")
	}
	run("add", "db", "--agent", "jim", "--", "my-server")
	if level("jim") != "read" || level("pam") != "none" {
		t.Fatal("a new grant is read-only")
	}
	run("grant", "db", "jim", "--read-write")
	if out := run("grant", "db", "pam", "--read-only"); !strings.Contains(out, "jim,pam(read-only)") || level("pam") != "read" || level("jim") != "readwrite" {
		t.Fatal(out)
	}
	run("grant", "db", "pam") // no flag: the level stays
	if level("pam") != "read" {
		t.Fatal(level("pam"))
	}
	if out := run("show", "db"); !strings.Contains(out, "pam(read-only)") {
		t.Fatal(out)
	}
	run("revoke", "db", "pam")
	run("grant", "db", "pam")
	if level("pam") != "read" || level("jim") != "readwrite" {
		t.Fatal("a new grant is read-only and the others keep theirs")
	}
	run("grant", "db", "*") // who could write still can
	if level("new") != "read" || level("jim") != "readwrite" {
		t.Fatal(level("new"), level("jim"))
	}
	if out := run("grant", "db", "--read-only", "*"); !strings.Contains(out, "everyone(read-only)") || level("jim") != "read" || level("new") != "read" {
		t.Fatal(out)
	}
	if out := run("grant", "db", "jim", "--read-write"); !strings.Contains(out, "jim(read-write)") || level("jim") != "readwrite" || level("pam") != "read" {
		t.Fatal(out)
	}
	run("grant", "db", "*", "--read-write")
	if level("pam") != "readwrite" {
		t.Fatal(level("pam"))
	}
	if err := connectorsCmd(h, []string{"grant", "db", "--readonly"}, io.Discard); err == nil {
		t.Fatal("a mistyped flag was taken as an agent")
	}
	old := office.Connector{Agents: []string{"jim"}} // saved before: no levels
	old.SetAgents([]string{"jim", "pam"})
	if old.Level("jim") != "readwrite" || old.Level("pam") != "read" {
		t.Fatalf("%+v", old)
	}
	c := office.Connector{Access: map[string]string{"jim": "Read"}}
	if c.Level("jim") != "read" {
		t.Fatal("an unknown level must not give full access")
	}
}
