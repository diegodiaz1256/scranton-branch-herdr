package office

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"scranton-branch-herdr/internal/hive"
)

// noValueIn fails when the value is in any file of the hive or in s.
func noValueIn(t *testing.T, h *hive.Hive, value string, s ...string) {
	t.Helper()
	for _, x := range s {
		if strings.Contains(x, value) {
			t.Fatalf("value in %q", x)
		}
	}
	_ = filepath.Walk(h.Root, func(p string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			if b, _ := os.ReadFile(p); strings.Contains(string(b), value) {
				t.Fatalf("value in %s", p)
			}
		}
		return nil
	})
}

func TestSecretMetaRenameCopy(t *testing.T) {
	t.Setenv("SB_HOME", t.TempDir())
	h, _ := testHive(t)
	_ = h.EnsureAgent(hive.Role{Name: "jim", Kind: "codex"})
	_ = h.EnsureAgent(hive.Role{Name: "pam", Kind: "codex"})
	if err := SetSecret(h, "TOK", vaultSecret, nil, "first"); err != nil {
		t.Fatal(err)
	}
	before, _ := SecretByName(h, "TOK")
	time.Sleep(10 * time.Millisecond)
	if err := UpdateSecretMeta(h, "TOK", []string{"jim"}, "second"); err != nil {
		t.Fatal(err)
	}
	v, _ := SecretByName(h, "TOK")
	if SecretValue(h, "TOK") != vaultSecret || v.Note != "second" || !v.For("jim") || v.For("pam") || !v.Changed.Equal(before.Changed) {
		t.Fatalf("meta: %+v", v)
	}
	if err := UpdateSecretMeta(h, "TOK", []string{"bad name!"}, ""); err == nil {
		t.Fatal("a bad agent name")
	}
	runners, agents := SecretUsers(h, "TOK")
	if len(runners) != 0 || !slices.Equal(agents, []string{"jim"}) {
		t.Fatalf("users %v %v", runners, agents)
	}
	_ = SetRunner(h, Runner{Name: "deploy", Command: "make deploy", Secrets: []string{"TOK"}})
	r, _ := RunnerByName(h, "deploy")
	_ = grantRun(h, "jim", r, "fp", true)
	if err := RenameSecret(h, "TOK", "API_TOKEN"); err != nil {
		t.Fatal(err)
	}
	if _, ok := SecretByName(h, "TOK"); ok || SecretValue(h, "API_TOKEN") != vaultSecret || SecretValue(h, "TOK") != "" {
		t.Fatal("renamed: the value moves")
	}
	r2, _ := RunnerByName(h, "deploy")
	if !slices.Equal(r2.Secrets, []string{"API_TOKEN"}) || RunAllowed(h, r2, "jim", "fp") {
		t.Fatal("the runner follows, and is asked again")
	}
	_ = SetEnv(h, "NODE_ENV", "dev", nil)
	if RenameSecret(h, "API_TOKEN", "NODE_ENV") == nil || RenameSecret(h, "API_TOKEN", "PATH") == nil {
		t.Fatal("rename onto a plain variable or a system one")
	}
	// Copy to another office: the value goes along, nothing else changes.
	h2, err := hive.Open(filepath.Join(t.TempDir(), "hive2"))
	if err != nil {
		t.Fatal(err)
	}
	if err := CopySecretTo(h, h2, "API_TOKEN", false); err != nil {
		t.Fatal(err)
	}
	if SecretValue(h2, "API_TOKEN") != vaultSecret || CopySecretTo(h, h2, "API_TOKEN", false) == nil || CopySecretTo(h, h2, "API_TOKEN", true) != nil {
		t.Fatal("copy, then refused without overwrite")
	}
	if CopySecretTo(h, h, "API_TOKEN", true) == nil {
		t.Fatal("copy onto itself")
	}
	// An env reference keeps nothing.
	if err := SetEnvRefSecret(h, "CI", "env:bad-name", nil, ""); err == nil {
		t.Fatal("a bad env name")
	}
	if err := SetSecretSource(h, "CI", "env:CI_TOKEN", nil, ""); err != nil {
		t.Fatal(err)
	}
	if v, _ := SecretByName(h, "CI"); v.Kind != "env" || v.Ref != "env:CI_TOKEN" || HasSecretValue(h, "CI") {
		t.Fatalf("env ref: %+v", v)
	}
	if err := RunnerUsable(h, Runner{Name: "x", Command: "y", Secrets: []string{"CI"}}, ""); err != nil {
		t.Fatal("an env ref is usable:", err)
	}
	noValueIn(t, h, vaultSecret)
}

func TestImportDotEnv(t *testing.T) {
	t.Setenv("SB_HOME", t.TempDir())
	h, proj := testHive(t)
	_ = SetEnv(h, "NODE_ENV", "dev", nil)
	_ = SetSecret(h, "KEEP", "old-value-1234", nil, "")
	f := filepath.Join(proj, ".env")
	_ = os.WriteFile(f, []byte("# comment\nexport STRIPE_KEY=\""+vaultSecret+"\"\nDB_URL=op://Vault/Db/url\nKEEP=new-value-5678\nNODE_ENV=prod\nbad-name=x\nEMPTY=\nPLAIN='quoted value' \nTRAIL=abc # note\n"), 0o600)
	added, skipped, err := ImportDotEnv(h, f, []string{"jim"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(added, []string{"STRIPE_KEY", "DB_URL", "PLAIN", "TRAIL"}) || len(skipped) != 4 {
		t.Fatalf("added %v skipped %v", added, skipped)
	}
	if SecretValue(h, "STRIPE_KEY") != vaultSecret || SecretValue(h, "PLAIN") != "quoted value" || SecretValue(h, "TRAIL") != "abc" || SecretValue(h, "KEEP") != "old-value-1234" {
		t.Fatal("values")
	}
	if v, _ := SecretByName(h, "DB_URL"); v.Kind != "op" || !v.For("jim") || v.For("pam") {
		t.Fatalf("op ref: %+v", v)
	}
	noValueIn(t, h, vaultSecret, strings.Join(skipped, "\n"), strings.Join(added, " "))
	noValueIn(t, h, "new-value-5678", strings.Join(skipped, "\n"))
	if _, _, err := ImportDotEnv(h, f, nil, true); err != nil || SecretValue(h, "KEEP") != "new-value-5678" {
		t.Fatal("overwrite", err)
	}
}

func TestRunnerAdmin(t *testing.T) {
	t.Setenv("SB_HOME", t.TempDir())
	h, _ := testHive(t)
	_ = SetSecret(h, "TOK", vaultSecret, nil, "")
	_ = SetRunner(h, Runner{Name: "deploy", Command: "make deploy", Secrets: []string{"TOK"}})
	r, _ := RunnerByName(h, "deploy")
	_ = grantRun(h, "jim", r, "fp", true)
	_ = grantRun(h, "pam", r, "fp", false)
	// Off: nobody runs it; its approvals stay for when it is on again.
	if err := SetRunnerDisabled(h, "deploy", true); err != nil {
		t.Fatal(err)
	}
	r, _ = RunnerByName(h, "deploy")
	if RunnerUsable(h, r, "") == nil || !r.Disabled {
		t.Fatal("a switched-off runner is usable")
	}
	_ = SetRunnerDisabled(h, "deploy", false)
	r, _ = RunnerByName(h, "deploy")
	if RunnerUsable(h, r, "") != nil || !RunAllowed(h, r, "jim", "x") {
		t.Fatal("on again, with its approvals")
	}
	// Locked: no runner is usable.
	_ = SetRunnersLocked(h, true)
	if !RunnersLocked(h) || RunnerUsable(h, r, "") == nil {
		t.Fatal("locked")
	}
	_ = SetRunnersLocked(h, false)
	// Rename keeps the approvals; a duplicate has none.
	if err := RenameRunner(h, "deploy", "ship"); err != nil {
		t.Fatal(err)
	}
	s, ok := RunnerByName(h, "ship")
	if _, old := RunnerByName(h, "deploy"); !ok || old || !RunAllowed(h, s, "jim", "x") {
		t.Fatal("renamed with its approvals")
	}
	if RenameRunner(h, "ship", "Bad Name") == nil {
		t.Fatal("bad name")
	}
	if err := DuplicateRunner(h, "ship", "ship-copy"); err != nil {
		t.Fatal(err)
	}
	c, _ := RunnerByName(h, "ship-copy")
	if c.Command != s.Command || RunAllowed(h, c, "jim", "x") || DuplicateRunner(h, "ship", "ship-copy") == nil {
		t.Fatal("duplicate")
	}
	// Grants: listed, revoked one, by agent, by runner.
	gs := Grants(h)
	if len(gs) != 2 || gs[0].Agent != "jim" || !gs[0].Always || !gs[0].Current || gs[1].Agent != "pam" || !gs[1].Once {
		t.Fatalf("grants %+v", gs)
	}
	if _, ok := GrantFor(h, "pam", "ship"); !ok {
		t.Fatal("grant for pam")
	}
	_ = grantRun(h, "jim", c, "fp", true)
	if n, _ := RevokeGrants(h, "pam", "ship"); n != 1 {
		t.Fatal("revoke one", n)
	}
	if n, _ := RevokeGrants(h, "", "ship"); n != 1 || len(Grants(h)) != 1 {
		t.Fatal("revoke for a runner", n)
	}
	if n, _ := RevokeGrants(h, "jim", ""); n != 1 || len(Grants(h)) != 0 {
		t.Fatal("revoke for an agent", n)
	}
	if _, err := RevokeGrants(h, "", ""); err == nil {
		t.Fatal("revoke everything at once without saying so")
	}
	// A changed runner's grant is stale.
	_ = grantRun(h, "jim", s, "fp", true)
	s.Command = "make ship"
	_ = SetRunner(h, s)
	if g, _ := GrantFor(h, "jim", "ship"); g.Current {
		t.Fatal("stale grant shows as current")
	}
	noValueIn(t, h, vaultSecret)
}

// The export has the metadata, never a value, and never lands in the
// secret folder.
func TestExportVaultMeta(t *testing.T) {
	t.Setenv("SB_HOME", t.TempDir())
	h, proj := testHive(t)
	_ = SetSecret(h, "TOK", vaultSecret, []string{"jim"}, "live")
	_ = SetOpSecret(h, "DB", "op://Vault/Db/url", nil, "")
	_ = SetRunner(h, Runner{Name: "deploy", Command: "make deploy", Secrets: []string{"TOK"}})
	p := filepath.Join(proj, "vault.json")
	if err := ExportVaultMeta(h, p); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(p)
	if strings.Contains(string(b), vaultSecret) {
		t.Fatal("a value in the export")
	}
	var ex VaultExport
	if err := json.Unmarshal(b, &ex); err != nil || len(ex.Secrets) != 2 || len(ex.Runners) != 1 || !ex.Secrets[1].HasValue || ex.Secrets[0].Ref != "op://Vault/Db/url" {
		t.Fatalf("export %+v %v", ex, err)
	}
	if ExportVaultMeta(h, filepath.Join(SecretsDir(h), "x.json")) == nil {
		t.Fatal("an export into the secret folder")
	}
}
