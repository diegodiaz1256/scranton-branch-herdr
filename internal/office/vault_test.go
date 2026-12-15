package office

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"scranton-branch-herdr/internal/hive"
)

const vaultSecret = "sk-live-VAULT-0123456789"

// A secret is stored 0600 under the secret folder, never in vault.json,
// AgentEnv, a listing or the hive; a plain variable cannot shadow it.
func TestSecretStorage(t *testing.T) {
	t.Setenv("SB_HOME", t.TempDir())
	h, _ := testHive(t)
	if err := SetSecret(h, "STRIPE_KEY", "", nil, ""); err == nil {
		t.Fatal("a new secret needs a value")
	}
	if err := SetSecret(h, "PATH", "x", nil, ""); err == nil {
		t.Fatal("PATH is the system's")
	}
	if err := SetSecret(h, "STRIPE_KEY", vaultSecret+"\n", []string{"jim"}, "live key"); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(vaultValuesPath(h)); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("values file: %v %v", st, err)
	}
	if st, _ := os.Stat(SecretsDir(h)); st.Mode().Perm() != 0o700 {
		t.Fatalf("secret folder mode %v", st.Mode().Perm())
	}
	if b, _ := os.ReadFile(vaultPath(h)); strings.Contains(string(b), vaultSecret) {
		t.Fatal("the value is in vault.json")
	}
	if got := SecretValue(h, "STRIPE_KEY"); got != vaultSecret {
		t.Fatalf("stored %q (trailing newline dropped)", got)
	}
	v, ok := SecretByName(h, "STRIPE_KEY")
	if !ok || v.Kind != "secret" || v.Changed.IsZero() || !v.For("jim") || v.For("pam") {
		t.Fatalf("listing: %+v", v)
	}
	// Changing who may use it keeps the value.
	if err := SetSecret(h, "STRIPE_KEY", "", nil, ""); err != nil || SecretValue(h, "STRIPE_KEY") != vaultSecret {
		t.Fatal("empty keeps the value", err)
	}
	if err := SetEnv(h, "STRIPE_KEY", "plain", nil); err == nil {
		t.Fatal("a plain variable cannot shadow a secret")
	}
	_ = SetEnv(h, "NODE_ENV", "dev", nil)
	if err := SetSecret(h, "NODE_ENV", "x", nil, ""); err == nil {
		t.Fatal("a secret cannot take a plain variable's name")
	}
	for _, a := range []string{"jim", "pam"} {
		for k, val := range AgentEnv(h, a, "opencode", "") {
			if k == "STRIPE_KEY" || strings.Contains(val, vaultSecret) {
				t.Fatalf("secret in %s's environment", a)
			}
		}
	}
	// Even a hand-edited env.json cannot put a secret's name in it.
	_ = writeSecret(EnvPath(h), []EnvVar{{Name: "STRIPE_KEY", Value: "leak"}})
	if _, in := AgentEnv(h, "jim", "claude", "")["STRIPE_KEY"]; in {
		t.Fatal("a secret's name came through env.json")
	}
	_ = writeSecret(EnvPath(h), []EnvVar{{Name: "NODE_ENV", Value: "dev"}})
	// Nothing in the hive.
	_ = filepath.Walk(h.Root, func(p string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			if b, _ := os.ReadFile(p); strings.Contains(string(b), vaultSecret) {
				t.Fatalf("secret in %s", p)
			}
		}
		return nil
	})
	if err := SetOpSecret(h, "DB_URL", "op://Vault/only-two", nil, ""); err == nil {
		t.Fatal("a bad 1Password reference")
	}
	if err := SetOpSecret(h, "DB_URL", "op://Vault/Item/field", nil, ""); err != nil {
		t.Fatal(err)
	}
	// Turning a secret into a reference forgets its value.
	if err := SetOpSecret(h, "STRIPE_KEY", "op://Vault/Stripe/key", nil, ""); err != nil || SecretValue(h, "STRIPE_KEY") != "" {
		t.Fatal("the stored value survived", err)
	}
	if err := RemoveSecret(h, "DB_URL"); err != nil {
		t.Fatal(err)
	}
	if _, ok := SecretByName(h, "DB_URL"); ok {
		t.Fatal("not removed")
	}
}

func TestRunnersAndApprovals(t *testing.T) {
	t.Setenv("SB_HOME", t.TempDir())
	h, proj := testHive(t)
	_ = h.EnsureAgent(hive.Role{Name: "jim", Kind: "codex", Cwd: proj, Sandbox: "none"})
	if err := SetRunner(h, Runner{Name: "deploy", Command: "make deploy", Secrets: []string{"NOPE"}}); err == nil {
		t.Fatal("a runner with an unknown secret")
	}
	_ = SetSecret(h, "TOK", vaultSecret, []string{"pam"}, "")
	if err := SetRunner(h, Runner{Name: "Bad Name", Command: "x"}); err == nil {
		t.Fatal("bad name")
	}
	r := Runner{Name: "deploy", Command: "make deploy", Secrets: []string{"TOK"}}
	if err := SetRunner(h, r); err != nil {
		t.Fatal(err)
	}
	r, _ = RunnerByName(h, "deploy")
	if r.Approval != ApproveOnChange || r.Timeout() != 10*time.Minute {
		t.Fatalf("defaults: %+v", r)
	}
	if err := RunnerUsable(h, r, "jim"); err == nil {
		t.Fatal("TOK is pam's only")
	}
	if RunAllowed(h, r, "jim", "fp1") {
		t.Fatal("on-change: never approved")
	}
	a, err := FileRunnerAsk(h, RunnerAsk{Kind: "run", Agent: "jim", Runner: r, Fingerprint: "fp1"})
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := FileRunnerAsk(h, RunnerAsk{Kind: "run", Agent: "jim", Runner: r, Fingerprint: "fp1"}); b.ID != a.ID {
		t.Fatal("the same question twice")
	}
	if err := AnswerRun(h, a.ID, true, false); err != nil {
		t.Fatal(err)
	}
	if !RunAllowed(h, r, "jim", "fp1") || !RunAllowed(h, r, "jim", "fp1") {
		t.Fatal("on-change: allowed while the folder is the same")
	}
	if RunAllowed(h, r, "jim", "fp2") || RunAllowed(h, r, "pam", "fp1") {
		t.Fatal("asked again after a change, and per agent")
	}
	if !RunnerChanged(h, r, "jim") {
		t.Fatal("jim was allowed before")
	}
	if len(h.Pending("jim")) != 1 || !strings.Contains(h.Pending("jim")[0].Subject, "approved") {
		t.Fatalf("jim hears of it: %+v", h.Pending("jim"))
	}
	// A changed command is asked about again.
	r2 := r
	r2.Command = "make deploy-prod"
	_ = SetRunner(h, r2)
	if RunAllowed(h, r2, "jim", "fp1") {
		t.Fatal("the approval was for another command")
	}
	// approval always: one run per answer.
	r2.Approval = ApproveAlways
	_ = SetRunner(h, r2)
	a, _ = FileRunnerAsk(h, RunnerAsk{Kind: "run", Agent: "jim", Runner: r2, Fingerprint: "fp1"})
	_ = AnswerRun(h, a.ID, true, false)
	if !RunAllowed(h, r2, "jim", "fp1") || RunAllowed(h, r2, "jim", "fp1") {
		t.Fatal("always: exactly one run per yes")
	}
	a, _ = FileRunnerAsk(h, RunnerAsk{Kind: "run", Agent: "jim", Runner: r2, Fingerprint: "fp9"})
	_ = AnswerRun(h, a.ID, true, true)
	if !RunAllowed(h, r2, "jim", "fp1") || !RunAllowed(h, r2, "jim", "fp2") {
		t.Fatal("always for jim until the runner changes")
	}
	a, _ = FileRunnerAsk(h, RunnerAsk{Kind: "run", Agent: "pam", Runner: r2, Fingerprint: "fp1"})
	_ = AnswerRun(h, a.ID, false, false)
	if RunAllowed(h, r2, "pam", "fp1") || len(RunnerAsks(h)) != 0 {
		t.Fatal("declined, and nothing left waiting")
	}
	if err := RemoveRunner(h, "deploy"); err != nil || len(loadGrants(h)) != 0 {
		t.Fatal("removing a runner forgets its approvals", err)
	}
}

func TestRunnerProposal(t *testing.T) {
	t.Setenv("SB_HOME", t.TempDir())
	h, proj := testHive(t)
	_ = h.EnsureAgent(hive.Role{Name: "jim", Kind: "codex", Cwd: proj})
	_ = SetEnv(h, "NODE_ENV", "dev", nil)
	_ = SetSecret(h, "TOK", vaultSecret, nil, "")
	if _, err := CheckProposal(h, &Runner{Name: "x", Command: "y", Secrets: []string{"NODE_ENV"}}); err == nil {
		t.Fatal("a plain variable named as a secret")
	}
	p := Runner{Name: "migrate", Command: "node migrate.js", Secrets: []string{"TOK", "DB_URL"}, Approval: ApproveNever}
	missing, err := CheckProposal(h, &p)
	if err != nil || len(missing) != 1 || missing[0] != "DB_URL" || p.Approval != ApproveOnChange {
		t.Fatalf("missing %v, %v, %+v", missing, err, p)
	}
	a, err := FileRunnerAsk(h, RunnerAsk{Kind: "propose", Agent: "jim", Runner: p, Missing: missing})
	if err != nil {
		t.Fatal(err)
	}
	if err := AnswerProposal(h, a.ID, true, nil, nil); err == nil {
		t.Fatal("the missing secret has no value")
	}
	if _, ok := RunnerByName(h, "migrate"); ok {
		t.Fatal("added without its secret")
	}
	if err := AnswerProposal(h, a.ID, true, nil, map[string]string{"DB_URL": "postgres://u:pw@db/x"}); err != nil {
		t.Fatal(err)
	}
	r, ok := RunnerByName(h, "migrate")
	if !ok || r.Approval != ApproveOnChange || SecretValue(h, "DB_URL") != "postgres://u:pw@db/x" {
		t.Fatalf("runner %+v", r)
	}
	if m := h.Pending("jim"); len(m) != 1 || strings.Contains(m[0].Body, "pw@db") {
		t.Fatalf("jim hears yes, never the value: %+v", m)
	}
	if _, err := CheckProposal(h, &Runner{Name: "migrate", Command: "rm -rf /"}); err == nil {
		t.Fatal("an existing runner is never replaced by a proposal")
	}
}

// On-change: any edit, new file or deleted file changes the folder's
// fingerprint (same size and mtime included); git's own churn does not.
func TestFingerprint(t *testing.T) {
	dir := t.TempDir()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	run := func(args ...string) {
		c := exec.Command("git", args...)
		c.Dir = dir
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatal(string(out))
		}
	}
	run("init", "-q")
	_ = os.WriteFile(filepath.Join(dir, "a.sh"), []byte("echo one\n"), 0o644)
	f0 := Fingerprint(dir)
	if Fingerprint(dir) != f0 {
		t.Fatal("not stable")
	}
	run("status", "--porcelain") // refreshes .git/index
	_ = os.WriteFile(filepath.Join(dir, ".git", "FETCH_HEAD"), []byte("x"), 0o644)
	if Fingerprint(dir) != f0 {
		t.Fatal("git's churn changed it")
	}
	st, _ := os.Stat(filepath.Join(dir, "a.sh"))
	time.Sleep(20 * time.Millisecond)
	_ = os.WriteFile(filepath.Join(dir, "a.sh"), []byte("echo two\n"), 0o644) // same size
	_ = os.Chtimes(filepath.Join(dir, "a.sh"), st.ModTime(), st.ModTime())    // same mtime
	f1 := Fingerprint(dir)
	if f1 == f0 {
		t.Fatal("an edit with the same size and mtime went unseen")
	}
	_ = os.WriteFile(filepath.Join(dir, "new.js"), nil, 0o644)
	f2 := Fingerprint(dir)
	if f2 == f1 {
		t.Fatal("a new file")
	}
	_ = os.WriteFile(filepath.Join(dir, ".git", "config"), []byte("[core]\n\tfsmonitor = evil\n"), 0o644)
	if Fingerprint(dir) == f2 {
		t.Fatal("a change to .git/config")
	}
	old := maxFingerprintEntries
	maxFingerprintEntries = 1
	defer func() { maxFingerprintEntries = old }()
	if a, b := Fingerprint(dir), Fingerprint(dir); a == b {
		t.Fatal("too big to tell: always changed")
	}
}
