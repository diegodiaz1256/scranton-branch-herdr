package office

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/policy"
)

const testPolicy = `
name: T
default_label: internal
levels:
  - name: public
  - name: internal
  - name: confidential
    gateway: {required: true, actions: {email: pseudonymize}}
    egress: {deny_web: true}
  - name: restricted
    require_zero_retention: true
    providers:
      - endpoint: local
        zero_retention: true
`

func policyOffice(t *testing.T) (*hive.Hive, string, *policy.Policy) {
	t.Helper()
	t.Setenv("SB_HOME", t.TempDir())
	t.Setenv("SB_AGENT", "")
	h, proj := testHive(t)
	p, err := policy.Parse([]byte(testPolicy))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := policy.Save(h, p, "t"); err != nil {
		t.Fatal(err)
	}
	p, _ = policy.Load(h)
	return h, proj, p
}

func TestSecretsDirMatchesPolicy(t *testing.T) {
	t.Setenv("SB_HOME", t.TempDir())
	h, _ := testHive(t)
	if SecretsDir(h) != policy.SecretsDir(h) {
		t.Fatalf("%s != %s", SecretsDir(h), policy.SecretsDir(h))
	}
}

func TestPrepareEnforcesClearance(t *testing.T) {
	h, proj, p := policyOffice(t)
	hidden := filepath.Join(t.TempDir(), "finance")
	_ = os.MkdirAll(hidden, 0o755)
	p.Labels.Paths = []policy.PathLabel{{Glob: proj, Level: "internal"}, {Glob: hidden, Level: "restricted"}}
	if _, err := policy.Save(h, p, "t"); err != nil {
		t.Fatal(err)
	}
	for _, a := range []string{"ann", "bob", "rex"} {
		if err := h.EnsureAgent(hive.Role{Name: a, Kind: "claude", Cwd: proj, Sandbox: "claude-native"}); err != nil {
			t.Fatal(err)
		}
	}
	p, _ = policy.Load(h)
	_ = policy.SetClearance(h, p, "ann", "confidential", "t")
	_ = policy.SetClearance(h, p, "rex", "restricted", "t")

	// bob has the default clearance (public) but proj is internal: no start.
	if _, err := Prepare(h, HireOpts{Name: "bob", Kind: "claude", Cwd: proj, SbBin: "/opt/sb"}); err == nil || !strings.Contains(err.Error(), "labelled internal") {
		t.Fatalf("bob: %v", err)
	}
	// ann: confidential on the public API with the gateway required: fine for claude.
	pr, err := Prepare(h, HireOpts{Name: "ann", Kind: "claude", Cwd: proj, SbBin: "/opt/sb"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(pr.Prompt, "SENSITIVITY POLICY") || !strings.Contains(pr.Prompt, "AI GATEWAY") {
		t.Fatalf("prompt lacks the policy block: %s", pr.Prompt)
	}
	st := readJSON(t, filepath.Join(h.AgentDir("ann"), "settings.json"))
	b, _ := os.ReadFile(filepath.Join(h.AgentDir("ann"), "settings.json"))
	if !strings.Contains(string(b), hidden) {
		t.Fatalf("the restricted folder is not hidden from ann: %s", b)
	}
	if !strings.Contains(string(b), "WebFetch") { // deny_web
		t.Fatalf("web tools not denied: %s", b)
	}
	_ = st
	g := readJSON(t, filepath.Join(h.AgentDir("ann"), "guard.json"))
	if !strings.Contains(strings.Join(anyStrings(g["policy"].(map[string]any)["deny"]), " "), hidden) {
		t.Fatalf("guard does not deny %s", hidden)
	}
	// rex: restricted only on local models.
	if _, err := Prepare(h, HireOpts{Name: "rex", Kind: "claude", Cwd: proj, SbBin: "/opt/sb"}); err == nil || !strings.Contains(err.Error(), "restricted allows only") {
		t.Fatalf("rex: %v", err)
	}
	// no OS sandbox above the lowest level.
	if _, err := Prepare(h, HireOpts{Name: "ann", Kind: "claude", Cwd: proj, SbBin: "/opt/sb", Unsafe: true}); err == nil || !strings.Contains(err.Error(), "OS sandbox") {
		t.Fatalf("unsafe: %v", err)
	}
	// a login-based non-claude engine would bypass the gateway.
	if _, err := Prepare(h, HireOpts{Name: "ann", Kind: "codex", Cwd: proj, SbBin: "/opt/sb"}); err == nil || !strings.Contains(err.Error(), "bypass") {
		t.Fatalf("codex without a key: %v", err)
	}
	// gemini has no endpoint the gateway can take over.
	if _, err := Prepare(h, HireOpts{Name: "ann", Kind: "gemini", Cwd: proj, SbBin: "/opt/sb"}); err == nil || !strings.Contains(err.Error(), "gateway") {
		t.Fatalf("gemini: %v", err)
	}
}

func anyStrings(v any) []string {
	var out []string
	if l, ok := v.([]any); ok {
		for _, x := range l {
			if s, ok := x.(string); ok {
				out = append(out, s)
			}
		}
	}
	return out
}

func TestConnectorsRunnersAboveClearance(t *testing.T) {
	h, proj, p := policyOffice(t)
	p.Labels.Connectors = map[string]string{"crm": "confidential", "wiki": "public"}
	p.DefaultLabel = "public"
	if _, err := policy.Save(h, p, "t"); err != nil {
		t.Fatal(err)
	}
	p, _ = policy.Load(h)
	for _, a := range []string{"ann", "bob"} {
		_ = h.EnsureAgent(hive.Role{Name: a, Kind: "claude", Cwd: proj, Sandbox: "claude-native"})
	}
	_ = policy.SetClearance(h, p, "ann", "confidential", "t")
	if err := SaveConnectors(h, map[string]Connector{
		"crm":  {Command: "echo", Args: []string{"x"}},
		"wiki": {Command: "echo", Args: []string{"y"}},
	}); err != nil {
		t.Fatal(err)
	}
	if s := ConnectorServers(h, "bob", "/opt/sb"); s["sb-crm"] != nil || s["sb-wiki"] == nil {
		t.Fatalf("bob: %v", s)
	}
	if s := ConnectorServers(h, "ann", "/opt/sb"); s["sb-crm"] == nil {
		t.Fatalf("ann: %v", s)
	}
	// a runner labelled confidential, a secret labelled restricted.
	p.Labels.Runners = map[string]string{"deploy": "confidential"}
	p.Labels.Secrets = map[string]string{"TOKEN": "restricted"}
	if _, err := policy.Save(h, p, "t"); err != nil {
		t.Fatal(err)
	}
	if err := SetSecret(h, "TOKEN", "s3cretvalue", nil, ""); err != nil {
		t.Fatal(err)
	}
	r := Runner{Name: "deploy", Command: "echo", Secrets: []string{"TOKEN"}}
	if err := RunnerUsable(h, r, "bob"); err == nil || !strings.Contains(err.Error(), "policy") {
		t.Fatalf("bob: %v", err)
	}
	if err := RunnerUsable(h, r, "ann"); err == nil || !strings.Contains(err.Error(), "TOKEN") {
		t.Fatalf("ann must not use a restricted secret: %v", err)
	}
	if err := RunnerUsable(h, r, ""); err != nil && strings.Contains(err.Error(), "policy") {
		t.Fatalf("the human is not subject to clearance: %v", err)
	}
	// the vault's values reach the redactor.
	found := false
	for _, v := range policy.SecretValues(h) {
		if v == "s3cretvalue" {
			found = true
		}
	}
	if !found {
		t.Fatal("vault values not known to the policy")
	}
}
