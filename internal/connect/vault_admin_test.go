package connect

import (
	"errors"
	"os"
	"strings"
	"testing"

	"scranton-branch-herdr/internal/office"
)

// A test of a secret says whether it resolves and how long it is: never
// the value, never a part of it.
func TestTestSecretNeverShowsValue(t *testing.T) {
	h := testHive(t)
	_ = office.SetSecret(h, "TOK", secret, nil, "")
	txt, err := TestSecret(h, "TOK")
	if err != nil || strings.Contains(txt, secret) || !strings.Contains(txt, "23 characters") {
		t.Fatalf("%q %v", txt, err)
	}
	old := OpRead
	OpRead = func(string) (string, error) { return secret, nil }
	t.Cleanup(func() { OpRead = old })
	_ = office.SetOpSecret(h, "DB", "op://Vault/Item/field", nil, "")
	if txt, err := TestSecret(h, "DB"); err != nil || strings.Contains(txt, secret) || !strings.Contains(txt, "resolves") {
		t.Fatalf("op: %q %v", txt, err)
	}
	OpRead = func(string) (string, error) { return "", errors.New("op read: not signed in") }
	if _, err := TestSecret(h, "DB"); err == nil || !strings.Contains(err.Error(), "does not resolve") {
		t.Fatal("a failing reference", err)
	}
	_ = office.SetEnvRefSecret(h, "CI", "SB_TEST_CI_TOKEN_UNSET", nil, "")
	os.Unsetenv("SB_TEST_CI_TOKEN_UNSET")
	if _, err := TestSecret(h, "CI"); err == nil {
		t.Fatal("an unset env:NAME resolves")
	}
}

// An env:NAME secret reaches the command from the gateway's environment
// and is masked in its output; a switched-off or locked runner does not run.
func TestEnvSecretRunnerAndSwitches(t *testing.T) {
	h := testHive(t)
	t.Setenv("SB_TEST_CI_TOKEN", secret)
	if err := office.SetEnvRefSecret(h, "CI", "SB_TEST_CI_TOKEN", nil, ""); err != nil {
		t.Fatal(err)
	}
	r := office.Runner{Name: "ci", Command: `echo "tok=$CI"`, Secrets: []string{"CI"}, Approval: office.ApproveNever}
	if err := office.SetRunner(h, r); err != nil {
		t.Fatal(err)
	}
	place := office.RunnerPlace{Cwd: t.TempDir(), Mode: "none"}
	res, err := ExecRunner(h, r, place, "")
	if err != nil || strings.Contains(res.Output, secret) || !strings.Contains(res.Output, "tok=***") {
		t.Fatalf("%q %v", res.Output, err)
	}
	_ = office.SetRunnerDisabled(h, "ci", true)
	r, _ = office.RunnerByName(h, "ci")
	if _, err := ExecRunner(h, r, place, ""); err == nil || !strings.Contains(err.Error(), "switched it off") {
		t.Fatal("a switched-off runner ran:", err)
	}
	if l := RunnerList(h, "jim"); !strings.Contains(l, "not usable now") {
		t.Fatalf("list: %s", l)
	}
	_ = office.SetRunnerDisabled(h, "ci", false)
	_ = office.SetRunnersLocked(h, true)
	r, _ = office.RunnerByName(h, "ci")
	if _, err := ExecRunner(h, r, place, ""); err == nil || !strings.Contains(err.Error(), "locked") {
		t.Fatal("a locked office ran a runner:", err)
	}
	_ = office.SetRunnersLocked(h, false)
	if _, err := ExecRunner(h, r, place, ""); err != nil {
		t.Fatal("unlocked:", err)
	}
	if b, _ := os.ReadFile(h.Root + "/log.jsonl"); strings.Contains(string(b), secret) {
		t.Fatal("a value in the office log")
	}
}
