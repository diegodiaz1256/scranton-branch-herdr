package office

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"scranton-branch-herdr/internal/hive"
)

func TestParseRoleDefaults(t *testing.T) {
	m, err := ParseRoleDefaults(" claude=opus/high, codex=gpt-6-sol/low, pi=ollama/qwen3:30b , gemini=/x")
	if err == nil {
		t.Fatal("an effort gemini does not have reads as a model with a slash; /x alone is a bad model")
	}
	m, err = ParseRoleDefaults("claude=opus/high, codex=gpt-6-sol/low, pi=ollama/qwen3:30b, kimi=")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]hive.RoleModel{"claude": {Model: "opus", Effort: "high"}, "codex": {Model: "gpt-6-sol", Effort: "low"}, "pi": {Model: "ollama/qwen3:30b"}}
	if len(m) != len(want) {
		t.Fatalf("%v", m)
	}
	for k, v := range want {
		if m[k] != v {
			t.Fatalf("%s: %v", k, m[k])
		}
	}
	if s := FormatRoleDefaults(m); s != "claude=opus/high, codex=gpt-6-sol/low, pi=ollama/qwen3:30b" {
		t.Fatal(s)
	}
	if m, _ := ParseRoleDefaults("claude=/low"); m["claude"] != (hive.RoleModel{Effort: "low"}) {
		t.Fatalf("effort only: %v", m)
	}
	for _, bad := range []string{"claude", "Claude=opus", "claude=two words", "crush=some-model"} {
		if _, err := ParseRoleDefaults(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

// A new agent takes its kind's defaults; what the hire says and an agent
// that exists stay.
func TestRoleDefaultsAppliedAtHire(t *testing.T) {
	h, proj := testHive(t)
	for c, s := range map[string]string{ClassGod: "claude=opus/max", ClassHire: "claude=sonnet/medium, codex=gpt-6-terra/high", ClassTemp: "claude=haiku/low"} {
		if err := SetRoleDefaults(h, c, s); err != nil {
			t.Fatal(err)
		}
	}
	apply := func(o HireOpts) HireOpts { applyRoleDefaults(h, &o); return o }
	for _, tc := range []struct {
		o             HireOpts
		model, effort string
	}{
		{HireOpts{Name: "god", Kind: "claude", Orchestrator: true}, "opus", "max"},
		{HireOpts{Name: "jim", Kind: "claude"}, "sonnet", "medium"},
		{HireOpts{Name: "cody", Kind: "codex"}, "gpt-6-terra", "high"},
		{HireOpts{Name: "t1", Kind: "claude", Temp: true}, "haiku", "low"},
		{HireOpts{Name: "pam", Kind: "claude", Model: "opus"}, "opus", "medium"},
		{HireOpts{Name: "gem", Kind: "gemini"}, "", ""},
	} {
		got := apply(tc.o)
		if got.Model != tc.model || got.Effort != tc.effort {
			t.Errorf("%s: %s/%s, want %s/%s", tc.o.Name, got.Model, got.Effort, tc.model, tc.effort)
		}
	}
	if args := engineArgs(apply(HireOpts{Name: "jim", Kind: "claude"})); strings.Join(args, " ") != "--model sonnet --effort medium" {
		t.Fatalf("args %v", args)
	}
	_ = h.EnsureAgent(hive.Role{Name: "dwight", Kind: "claude", Cwd: proj})
	if got := apply(HireOpts{Name: "dwight", Kind: "claude"}); got.Model != "" {
		t.Fatal("an agent that exists took a default")
	}
	if err := SetRoleDefaults(h, ClassHire, ""); err != nil || RoleDefault(h, ClassHire, "claude").Model != "" {
		t.Fatal("clear")
	}
	if SetRoleDefaults(h, "boss", "claude=opus") == nil {
		t.Fatal("unknown kind of agent")
	}
}

// A temp is marked so (its defaults are the temps').
func TestTempIsMarked(t *testing.T) {
	c, f, h := openTestOffice(t)
	got := fakeHire(t, f)
	if _, err := StartTemp(c, h, "", TempJob{Objective: "job"}, "human", "", "sb"); err != nil {
		t.Fatal(err)
	}
	if len(*got) != 1 || !(*got)[0].Temp {
		t.Fatalf("%+v", *got)
	}
}

func TestLocalModels(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/tags" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"models": []map[string]string{{"name": "qwen3:30b"}, {"name": "gpt-oss:20b"}}})
	}))
	defer srv.Close()
	t.Setenv("SB_OLLAMA_URL", srv.URL)
	t.Setenv("SB_LMSTUDIO_URL", "http://127.0.0.1:9") // nothing there
	t.Setenv("SB_VLLM_URL", "http://127.0.0.1:9")
	ForgetLocalModels()
	t.Cleanup(ForgetLocalModels)
	ms := LocalModels("pi")
	if len(ms) != 2 || ms[0].ID != "ollama/qwen3:30b" || !strings.Contains(ms[0].Label, "Ollama") {
		t.Fatalf("%v", ms)
	}
	if LocalModels("claude") != nil {
		t.Fatal("claude takes no local endpoint")
	}
	if a := strings.Join(engineArgs(HireOpts{Kind: "codex", Model: "ollama/qwen3:30b"}), " "); !strings.Contains(a, `model_providers.sb-local.base_url="`+srv.URL+`/v1"`) ||
		!strings.HasSuffix(a, `-c model_provider="sb-local" --model qwen3:30b`) {
		t.Fatalf("codex args: %s", a)
	}
	if a := engineArgs(HireOpts{Kind: "codex", Model: "gpt-6-sol"}); !slices.Equal(a, []string{"--model", "gpt-6-sol"}) {
		t.Fatalf("a cloud model: %v", a)
	}
}

// pi and opencode get the local server in their own config only.
func TestLocalModelConfig(t *testing.T) {
	h, _ := testHive(t)
	t.Setenv("SB_OLLAMA_URL", "http://127.0.0.1:11434")
	pi := filepath.Join(h.AgentDir("pam"), ".pi-agent")
	_ = os.MkdirAll(pi, 0o700)
	_ = os.WriteFile(filepath.Join(pi, "models.json"), []byte(`{"providers":{"groq":{"baseUrl":"https://api.groq.com/openai/v1"}}}`), 0o600)
	env := map[string]string{"PI_CODING_AGENT_DIR": pi}
	if err := writeLocalModel(h, HireOpts{Name: "pam", Kind: "pi", Model: "ollama/qwen3:30b"}, env); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(pi, "models.json"))
	if !strings.Contains(string(b), `"baseUrl": "http://127.0.0.1:11434/v1"`) || !strings.Contains(string(b), `"id": "qwen3:30b"`) || !strings.Contains(string(b), "groq") {
		t.Fatalf("pi models.json: %s", b)
	}
	env = map[string]string{}
	if err := writeLocalModel(h, HireOpts{Name: "oscar", Kind: "opencode", Model: "lmstudio/qwen3-coder"}, env); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(env["OPENCODE_CONFIG"])
	if !strings.Contains(string(b), `"baseURL": "http://127.0.0.1:1234/v1"`) || !strings.Contains(string(b), `"qwen3-coder"`) {
		t.Fatalf("opencode config %s: %s", env["OPENCODE_CONFIG"], b)
	}
	env = map[string]string{}
	if err := writeLocalModel(h, HireOpts{Name: "oscar", Kind: "opencode", Model: "anthropic/claude-sonnet"}, env); err != nil || env["OPENCODE_CONFIG"] != "" {
		t.Fatal("a cloud model writes nothing")
	}
}
