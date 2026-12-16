package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/policy"
	"strings"
	"testing"
)

// capture runs f and returns what it printed.
func capture(t *testing.T, f func()) string {
	t.Helper()
	old := os.Stdout
	r, w, _ := os.Pipe()
	os.Stdout = w
	f()
	w.Close()
	os.Stdout = old
	b, _ := io.ReadAll(r)
	return string(b)
}

const flagPolicy = `
default_label: public
levels:
  - name: public
  - name: secret
    providers: [{engine: claude, endpoint: "https://llm.internal.example/*"}]
`

func TestPolicyImportFlagsAnywhere(t *testing.T) {
	h := intakeOffice(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("ANTHROPIC_BASE_URL", "")
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	f := filepath.Join(t.TempDir(), "p.yaml")
	_ = os.WriteFile(f, []byte(flagPolicy), 0o600)

	for _, args := range [][]string{{"import", f, "--dry-run"}, {"import", "--dry-run", f}, {"import", "-dry-run", f}} {
		var err error
		out := capture(t, func() { err = policyImport(h, args[1:]) })
		if err != nil || !strings.Contains(out, "dry run") {
			t.Fatalf("%v: %v %q", args, err, out)
		}
	}
	if p, _ := os.Stat(f); p == nil {
		t.Fatal()
	}
	// nothing was stored by the dry runs
	if out := capture(t, func() { _ = policyHistoryForTest(h) }); strings.TrimSpace(out) != "" {
		t.Fatalf("dry run saved: %q", out)
	}
	// help anywhere: usage, never a file called --help
	for _, args := range [][]string{{"validate", "--help"}, {"import", f, "-h"}, {"label", "path", "x", "--help"}} {
		var err error
		out := capture(t, func() { err = cmdPolicy(args) })
		if err != nil || !strings.Contains(out, "usage:") {
			t.Fatalf("%v: %v %q", args, err, out)
		}
	}
	// import for real, then the agent that would be refused is reported
	if err := policyClear(h, []string{"ann", "secret"}); err == nil {
		// no policy yet: clear is refused until import
		t.Fatal("clear without a policy must fail")
	}
	out := capture(t, func() { _ = policyImport(h, []string{f}) })
	if !strings.Contains(out, "saved") || strings.Contains(out, "would be refused") {
		t.Fatalf("%q", out)
	}
	out = capture(t, func() { _ = policyClear(h, []string{"ann", "secret"}) })
	if !strings.Contains(out, "would be refused") || !strings.Contains(out, "ann") || !strings.Contains(out, "providers") {
		t.Fatalf("clear must report ann refused: %q", out)
	}
	// the human's endpoint override fixes it, and is reported as ok
	out = capture(t, func() { _ = policyEndpoint(h, []string{"ann", "https://llm.internal.example/v1"}) })
	if strings.Contains(out, "would be refused") {
		t.Fatalf("%q", out)
	}
	out = capture(t, func() { _ = policyCheck(h) })
	if !strings.Contains(out, "ann") || !strings.Contains(out, "ok") {
		t.Fatalf("%q", out)
	}
}

func policyHistoryForTest(h *hive.Hive) error {
	for _, v := range policy.History(h) {
		fmt.Printf("v%d\n", v)
	}
	return nil
}
