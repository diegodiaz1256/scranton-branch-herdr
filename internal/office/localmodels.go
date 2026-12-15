package office

// Local and open models (the app's shared/ossModels.ts and piModelHosts.ts):
// an OpenAI-compatible server on this machine (Ollama, LM Studio, vLLM)
// for the engines that take a custom endpoint: pi, opencode and codex.
// The hire and edit model pickers list what a local server has (sb asks
// it when the list is shown); a model named "<server>/<model>" is written
// into that agent's own engine config only (pi models.json, opencode
// OPENCODE_CONFIG, codex -c flags). The sandboxes share the machine's
// network (bwrap without --unshare-net), so an agent reaches 127.0.0.1
// without anything opened for it; nothing else learns the endpoint.

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"scranton-branch-herdr/internal/hive"
)

// LocalServer is one local model server sb looks for.
type LocalServer struct {
	ID, Name string
	Base     string // its OpenAI-compatible base URL (…/v1)
	List     string // where it lists its models
}

// LocalServers: Ollama, LM Studio, vLLM at their usual ports. Tests and an
// unusual setup change it (SB_OLLAMA_URL, SB_LMSTUDIO_URL, SB_VLLM_URL:
// the server's root, e.g. http://127.0.0.1:11434).
var LocalServers = func() []LocalServer {
	root := func(env, def string) string { return strings.TrimRight(orDefault(os.Getenv(env), def), "/") }
	o, l, v := root("SB_OLLAMA_URL", "http://127.0.0.1:11434"), root("SB_LMSTUDIO_URL", "http://127.0.0.1:1234"), root("SB_VLLM_URL", "http://127.0.0.1:8000")
	return []LocalServer{
		{"ollama", "Ollama", o + "/v1", o + "/api/tags"},
		{"lmstudio", "LM Studio", l + "/v1", l + "/v1/models"},
		{"vllm", "vLLM", v + "/v1", v + "/v1/models"},
	}
}

// TakesLocalModels: the engine can use a local OpenAI-compatible server.
func TakesLocalModels(kind string) bool { return kind == "pi" || kind == "opencode" || kind == "codex" }

var (
	localMu    sync.Mutex
	localAt    time.Time
	localFound map[string][]string // server id → model names
)

// localModelNames asks each local server for its models (cached briefly;
// a server that is not running answers at once on loopback).
func localModelNames() map[string][]string {
	localMu.Lock()
	defer localMu.Unlock()
	if localFound != nil && time.Since(localAt) < 30*time.Second {
		return localFound
	}
	out := map[string][]string{}
	c := &http.Client{Timeout: 400 * time.Millisecond}
	for _, s := range LocalServers() {
		resp, err := c.Get(s.List)
		if err != nil {
			continue
		}
		var body struct {
			Models []struct{ Name string } `json:"models"` // ollama
			Data   []struct{ ID string }   `json:"data"`   // OpenAI
		}
		ok := resp.StatusCode == http.StatusOK && json.NewDecoder(http.MaxBytesReader(nil, resp.Body, 1<<20)).Decode(&body) == nil
		resp.Body.Close()
		if !ok {
			continue
		}
		for _, m := range body.Models {
			out[s.ID] = append(out[s.ID], m.Name)
		}
		for _, m := range body.Data {
			out[s.ID] = append(out[s.ID], m.ID)
		}
	}
	localFound, localAt = out, time.Now()
	return out
}

// ForgetLocalModels makes the next list ask the servers again.
func ForgetLocalModels() { localMu.Lock(); localFound = nil; localMu.Unlock() }

// LocalModels are the local servers' models for this engine, as picker rows
// ("ollama/qwen3:30b"). None for an engine without custom endpoints.
func LocalModels(kind string) []ModelChoice {
	if !TakesLocalModels(kind) {
		return nil
	}
	found := localModelNames()
	var out []ModelChoice
	for _, s := range LocalServers() {
		for _, m := range found[s.ID] {
			if m = strings.TrimSpace(m); m != "" && modelRe.MatchString(s.ID+"/"+m) {
				out = append(out, ModelChoice{ID: s.ID + "/" + m, Label: m + " · local " + s.Name})
			}
		}
	}
	return out
}

// localModel splits "ollama/qwen3:30b" into its server and model.
func localModel(model string) (LocalServer, string, bool) {
	id, m, ok := strings.Cut(model, "/")
	if !ok || m == "" {
		return LocalServer{}, "", false
	}
	for _, s := range LocalServers() {
		if s.ID == id {
			return s, m, true
		}
	}
	return LocalServer{}, "", false
}

// localModelArgs: codex's flags for a local model (its own provider entry,
// on the command line only); nil for another model or engine.
func localModelArgs(o HireOpts) []string {
	s, m, ok := localModel(o.Model)
	if o.Kind != "codex" || !ok {
		return nil
	}
	return []string{"-c", `model_providers.sb-local.name=` + tomlStr(s.Name+" (local)"),
		"-c", `model_providers.sb-local.base_url=` + tomlStr(s.Base),
		"-c", `model_provider="sb-local"`, "--model", m}
}

// writeLocalModel puts a local model's server into the agent's own engine
// config (pi, opencode). env gets what the engine needs to find it.
func writeLocalModel(h *hive.Hive, o HireOpts, env map[string]string) error {
	s, m, ok := localModel(o.Model)
	if !ok {
		return nil
	}
	switch o.Kind {
	case "pi":
		home := env["PI_CODING_AGENT_DIR"]
		if home == "" {
			return nil
		}
		p := filepath.Join(home, "models.json")
		cfg := map[string]any{}
		if b, err := os.ReadFile(p); err == nil {
			_ = json.Unmarshal(b, &cfg)
		}
		provs, _ := cfg["providers"].(map[string]any)
		if provs == nil {
			provs = map[string]any{}
		}
		prov, _ := provs[s.ID].(map[string]any)
		if prov == nil {
			prov = map[string]any{"baseUrl": s.Base, "api": "openai-completions", "apiKey": s.ID}
		}
		models, _ := prov["models"].([]any)
		have := slices.ContainsFunc(models, func(x any) bool { mm, _ := x.(map[string]any); return mm["id"] == m })
		if !have {
			models = append(models, map[string]any{"id": m, "name": m + " (local " + s.Name + ")"})
		}
		prov["models"] = models
		provs[s.ID] = prov
		cfg["providers"] = provs
		b, _ := json.MarshalIndent(cfg, "", "  ")
		return hive.WriteNoFollow(h.Root, p, append(b, '\n'), 0o600)
	case "opencode":
		dir := filepath.Join(h.AgentDir(o.Name), ".opencode")
		if err := hive.SafeDir(h.Root, dir, true); err != nil {
			return err
		}
		cfg := map[string]any{"$schema": "https://opencode.ai/config.json", "provider": map[string]any{
			s.ID: map[string]any{"npm": "@ai-sdk/openai-compatible", "name": s.Name + " (local)",
				"options": map[string]any{"baseURL": s.Base}, "models": map[string]any{m: map[string]any{"name": m}}},
		}}
		b, _ := json.MarshalIndent(cfg, "", "  ")
		p := filepath.Join(dir, "opencode.json")
		if err := hive.WriteNoFollow(h.Root, p, append(b, '\n'), 0o644); err != nil {
			return err
		}
		env["OPENCODE_CONFIG"] = p
	}
	return nil
}
