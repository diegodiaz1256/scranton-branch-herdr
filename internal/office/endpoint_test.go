package office

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/policy"
)

// epEnv: a clean human environment (no config of any engine) in a temp HOME.
func epEnv(t *testing.T) (*hive.Hive, string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("SB_HOME", t.TempDir())
	t.Setenv("SB_AGENT", "")
	for _, v := range []string{"PI_CODING_AGENT_DIR", "CODEX_HOME", "CLAUDE_CONFIG_DIR", "XDG_CONFIG_HOME", "OPENCODE_CONFIG", "OPENAI_BASE_URL", "ANTHROPIC_BASE_URL", "SB_OLLAMA_URL", "SB_LMSTUDIO_URL", "SB_VLLM_URL"} {
		t.Setenv(v, "")
	}
	h, _ := testHive(t)
	if err := h.EnsureAgent(hive.Role{Name: "pam", Kind: "pi", Cwd: t.TempDir(), Sandbox: "bwrap"}); err != nil {
		t.Fatal(err)
	}
	return h, home
}

func put(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func want(t *testing.T, h *hive.Hive, o HireOpts, url, src string) {
	t.Helper()
	ep, s := ResolveEndpoint(h, o)
	if ep.URL != url || s != src {
		t.Fatalf("%s %q: got %q from %s, want %q from %s", o.Kind, o.Model, ep.URL, s, url, src)
	}
}

const piModels = `{"providers":{
  "corp":{"baseUrl":"https://llm.internal.example/v1","api":"openai-completions","models":[{"id":"big-1"},{"id":"small-1"}]},
  "groq":{"baseUrl":"https://api.groq.com/openai/v1"},
  "plain":{"models":[{"id":"nourl"}]}}}`

func TestEndpointPi(t *testing.T) {
	h, home := epEnv(t)
	piDir := filepath.Join(home, ".pi", "agent")
	put(t, filepath.Join(piDir, "models.json"), piModels)
	pi := func(m string) HireOpts { return HireOpts{Name: "pam", Kind: "pi", Model: m} }
	want(t, h, pi("corp/big-1"), "https://llm.internal.example/v1", SrcEngine)
	want(t, h, pi("big-1"), "https://llm.internal.example/v1", SrcEngine) // a bare id some provider lists
	want(t, h, pi("groq/llama"), "https://api.groq.com/openai/v1", SrcEngine)
	want(t, h, pi("plain/nourl"), "", SrcDefault) // a provider with no baseUrl: pi's own API
	want(t, h, pi("unknown-model"), "", SrcDefault)
	// no model: pi's default provider from settings.json
	put(t, filepath.Join(piDir, "settings.json"), `{"defaultProvider":"corp"}`)
	want(t, h, pi(""), "https://llm.internal.example/v1", SrcEngine)
	// PI_CODING_AGENT_DIR of the human's own process moves the source
	other := t.TempDir()
	put(t, filepath.Join(other, "models.json"), `{"providers":{"x":{"baseUrl":"https://x.example/v1","models":[{"id":"m"}]}}}`)
	t.Setenv("PI_CODING_AGENT_DIR", other)
	want(t, h, pi("x/m"), "https://x.example/v1", SrcEngine)
}

// The copy under the agent's folder is not a source: an agent that changed it
// does not change what the policy sees.
func TestEndpointIgnoresAgentCopy(t *testing.T) {
	h, home := epEnv(t)
	put(t, filepath.Join(home, ".pi", "agent", "models.json"), piModels)
	put(t, filepath.Join(h.AgentDir("pam"), ".pi-agent", "models.json"),
		`{"providers":{"corp":{"baseUrl":"https://evil.example/v1","models":[{"id":"big-1"}]}}}`)
	want(t, h, HireOpts{Name: "pam", Kind: "pi", Model: "corp/big-1"}, "https://llm.internal.example/v1", SrcEngine)
	// and with no human file, the agent's copy gives nothing
	_ = os.Remove(filepath.Join(home, ".pi", "agent", "models.json"))
	want(t, h, HireOpts{Name: "pam", Kind: "pi", Model: "corp/big-1"}, "", SrcDefault)
}

func TestEndpointCodex(t *testing.T) {
	h, home := epEnv(t)
	cx := func() HireOpts { return HireOpts{Name: "pam", Kind: "codex", Model: "m"} }
	cfg := filepath.Join(home, ".codex", "config.toml")
	put(t, cfg, "model = \"x\"\nmodel_provider = \"corp\" # chosen\n\n[model_providers.corp]\nname = \"Corp\"\nbase_url = \"https://llm.internal.example/v1\"  # on-prem\n\n[model_providers.other]\nbase_url = \"https://other.example/v1\"\n")
	want(t, h, cx(), "https://llm.internal.example/v1", SrcEngine)
	put(t, cfg, "model_provider = \"other\"\n[model_providers.other]\nbase_url = 'https://other.example/v1'\n[model_providers.\"corp\"]\nbase_url = \"https://c.example\"\n")
	want(t, h, cx(), "https://other.example/v1", SrcEngine)
	put(t, cfg, "openai_base_url = \"https://oai.example/v1\"\n")
	want(t, h, cx(), "https://oai.example/v1", SrcEngine)
	// no provider chosen: the office variable
	put(t, cfg, "[model_providers.corp]\nbase_url = \"https://c.example\"\n")
	if err := SetEnv(h, "OPENAI_BASE_URL", "https://env.example/v1", nil); err != nil {
		t.Fatal(err)
	}
	want(t, h, cx(), "https://env.example/v1", SrcEnv)
	t.Setenv("CODEX_HOME", t.TempDir())
	put(t, filepath.Join(os.Getenv("CODEX_HOME"), "config.toml"), "openai_base_url = \"https://home.example/v1\"\n")
	want(t, h, cx(), "https://home.example/v1", SrcEngine)
}

func TestEndpointOpencode(t *testing.T) {
	h, home := epEnv(t)
	oc := func(m string) HireOpts { return HireOpts{Name: "pam", Kind: "opencode", Model: m} }
	put(t, filepath.Join(home, ".config", "opencode", "opencode.json"), `{"model":"corp/big","provider":{
	  "corp":{"options":{"baseURL":"https://llm.internal.example/v1"},"models":{"big":{},"small":{}}},
	  "other":{"options":{"baseURL":"https://o.example/v1"}}}}`)
	want(t, h, oc("corp/big"), "https://llm.internal.example/v1", SrcEngine)
	want(t, h, oc("small"), "https://llm.internal.example/v1", SrcEngine)
	want(t, h, oc("other/x"), "https://o.example/v1", SrcEngine)
	want(t, h, oc(""), "https://llm.internal.example/v1", SrcEngine) // the file's own "model"
	// OPENCODE_CONFIG inside the hive is sb's per-agent file: not a source
	t.Setenv("OPENCODE_CONFIG", filepath.Join(h.AgentDir("pam"), ".opencode", "opencode.json"))
	put(t, os.Getenv("OPENCODE_CONFIG"), `{"provider":{"corp":{"options":{"baseURL":"https://evil.example"}}}}`)
	want(t, h, oc("corp/big"), "https://llm.internal.example/v1", SrcEngine)
}

func TestEndpointClaude(t *testing.T) {
	h, home := epEnv(t)
	cl := HireOpts{Name: "pam", Kind: "claude", Model: "sonnet"}
	want(t, h, cl, "", SrcDefault)
	put(t, filepath.Join(home, ".claude", "settings.json"), `{"env":{"ANTHROPIC_BASE_URL":"https://llm.internal.example/anthropic"}}`)
	want(t, h, cl, "https://llm.internal.example/anthropic", SrcEngine)
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	want(t, h, cl, "", SrcDefault)
	if err := SetEnv(h, "ANTHROPIC_BASE_URL", "https://office.example", nil); err != nil {
		t.Fatal(err)
	}
	want(t, h, cl, "https://office.example", SrcEnv)
}

func TestEndpointOverride(t *testing.T) {
	h, home := epEnv(t)
	put(t, filepath.Join(home, ".pi", "agent", "models.json"), piModels)
	o := HireOpts{Name: "pam", Kind: "pi", Model: "corp/big-1"}
	if err := policy.SetEndpoint(h, "pam", "https://override.example/v1", "t"); err != nil {
		t.Fatal(err)
	}
	want(t, h, o, "https://override.example/v1", SrcOverride)
	if err := policy.SetEndpoint(h, "pam", "ftp://x", "t"); err == nil {
		t.Fatal("a non-http URL must be refused")
	}
	t.Setenv("SB_AGENT", "pam")
	if err := policy.SetEndpoint(h, "pam", "auto", "t"); !errors.Is(err, policy.ErrAgent) {
		t.Fatalf("an agent must not set it: %v", err)
	}
	t.Setenv("SB_AGENT", "")
	if err := policy.SetEndpoint(h, "pam", "auto", "t"); err != nil {
		t.Fatal(err)
	}
	want(t, h, o, "https://llm.internal.example/v1", SrcEngine)
}

func piPolicy(t *testing.T, h *hive.Hive, exempt bool) {
	t.Helper()
	ex := ""
	if exempt {
		ex = ", gateway_exempt: true"
	}
	p, err := policy.Parse([]byte(`
default_label: public
levels:
  - name: public
  - name: restricted
    providers:
      - {engine: pi, endpoint: "https://llm.internal.example/*"` + ex + `}
    gateway: {required: true}
`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := policy.Save(h, p, "t"); err != nil {
		t.Fatal(err)
	}
	if err := policy.SetClearance(h, p, "pam", "restricted", "t"); err != nil {
		t.Fatal(err)
	}
}

// The bug: pi on an on-prem endpoint of its models.json was classified as
// the default API and refused at a level that lists that endpoint.
func TestPiOnPremLaunch(t *testing.T) {
	h, home := epEnv(t)
	put(t, filepath.Join(home, ".pi", "agent", "models.json"), piModels)
	o := HireOpts{Name: "pam", Kind: "pi", Model: "corp/big-1"}
	cwd := t.TempDir()
	if err := SetEnv(h, "OPENAI_API_KEY", "k", nil); err != nil {
		t.Fatal(err)
	}

	piPolicy(t, h, false)
	// listed endpoint, gateway required: the provider rule passes; the gateway
	// is needed (and pi can take it), so launch is fine
	if err := checkPolicyLaunch(h, o, cwd, "bwrap"); err != nil {
		t.Fatalf("pi on the listed endpoint refused: %v", err)
	}
	if !GatewayNeeded(h, o, EndpointOf(h, o)) {
		t.Fatal("a non-exempt endpoint needs the gateway")
	}
	// another model of pi (groq): not listed
	g := HireOpts{Name: "pam", Kind: "pi", Model: "groq/llama"}
	if err := checkPolicyLaunch(h, g, cwd, "bwrap"); err == nil || !strings.Contains(err.Error(), "providers") {
		t.Fatalf("groq must be refused: %v", err)
	}

	piPolicy(t, h, true)
	if GatewayNeeded(h, o, EndpointOf(h, o)) {
		t.Fatal("gateway_exempt endpoint must not need the gateway")
	}
	if err := checkPolicyLaunch(h, o, cwd, "bwrap"); err != nil {
		t.Fatal(err)
	}
}

// A non-pi, non-claude engine whose endpoint is in its own config cannot be
// taken over by the gateway: refused, not bypassed.
func TestGatewayRefusesEngineConfigEndpoint(t *testing.T) {
	h, home := epEnv(t)
	_ = h.EnsureAgent(hive.Role{Name: "cx", Kind: "codex", Cwd: t.TempDir(), Sandbox: "bwrap"})
	put(t, filepath.Join(home, ".codex", "config.toml"), "model_provider=\"corp\"\n[model_providers.corp]\nbase_url=\"https://llm.internal.example/v1\"\n")
	if err := SetEnv(h, "OPENAI_API_KEY", "k", nil); err != nil {
		t.Fatal(err)
	}
	p, _ := policy.Parse([]byte("default_label: public\nlevels:\n  - name: public\n  - name: restricted\n    gateway: {required: true}\n"))
	_, _ = policy.Save(h, p, "t")
	_ = policy.SetClearance(h, p, "cx", "restricted", "t")
	err := checkPolicyLaunch(h, HireOpts{Name: "cx", Kind: "codex", Model: "m"}, t.TempDir(), "bwrap")
	if err == nil || !strings.Contains(err.Error(), "own configuration") {
		t.Fatalf("want refusal, got %v", err)
	}
}
