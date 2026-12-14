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
	run("add", "db", "--agent", "jim", "--", "my-server")
	if level("jim") != "readwrite" || level("pam") != "none" {
		t.Fatal("a plain grant is full")
	}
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
	if level("pam") != "readwrite" {
		t.Fatal("a new grant kept the revoked one's level")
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
	c := office.Connector{Access: map[string]string{"jim": "Read"}}
	if c.Level("jim") != "read" {
		t.Fatal("an unknown level must not give full access")
	}
}
