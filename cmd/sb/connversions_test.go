package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"

	"scranton-branch-herdr/internal/connect"
	"scranton-branch-herdr/internal/office"
)

// No test asks a package registry.
func init() {
	latestVersion = func(connect.Package, time.Duration) (string, error) { return "", errors.New("offline") }
}

func TestConnectorVersions(t *testing.T) {
	old := latestVersion
	t.Cleanup(func() { latestVersion = old })
	latestVersion = func(p connect.Package, _ time.Duration) (string, error) { return "2.0.1", nil }
	_, h, _ := delivsModel(t, map[string]string{"a.md": "x"})
	run := func(args ...string) (string, error) {
		var b bytes.Buffer
		err := connectorsCmd(h, args, &b)
		return b.String(), err
	}
	args := func(id string) string {
		m, err := office.LoadConnectors(h)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(m[id].Args, " ")
	}
	out, err := run("add", "docs", "--preset", "context7")
	if err != nil || !strings.Contains(out, "pinned to @upstash/context7-mcp 2.0.1") || args("docs") != "-y @upstash/context7-mcp@2.0.1" {
		t.Fatal(out, err, args("docs"))
	}
	latestVersion = func(p connect.Package, _ time.Duration) (string, error) { return "3.1.0", nil }
	if out, err := run("versions"); err != nil || !strings.Contains(out, "newer: 3.1.0 (a big step)") {
		t.Fatal(out, err)
	}
	// Without a yes nothing moves, and the warning is there.
	if out, err := run("update", "docs"); err == nil || !strings.Contains(out, "from 2.0.1 to 3.1.0") || !strings.Contains(out, "big step") || !strings.Contains(args("docs"), "@2.0.1") {
		t.Fatal(out, err, args("docs"))
	}
	// One that does not start goes back (npx is not run here: the command
	// is replaced by one that fails).
	m, _ := office.LoadConnectors(h)
	c := m["docs"]
	c.Command = t.TempDir() + "/npx"
	if err := saveConnector(h, "docs", &c); err != nil {
		t.Fatal(err)
	}
	if _, err := run("update", "docs", "--yes"); err == nil || !strings.Contains(err.Error(), "is back") || !strings.Contains(args("docs"), "@2.0.1") {
		t.Fatal(err, args("docs"))
	}
	if _, err := run("unpin", "docs"); err != nil || !strings.HasSuffix(args("docs"), "@latest") {
		t.Fatal(err, args("docs"))
	}
	if _, err := run("update", "docs", "--registry=x", "--yes"); err == nil {
		t.Fatal("a flag is not a version")
	}
}
