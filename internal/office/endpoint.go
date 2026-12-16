package office

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/policy"
)

// Where an agent's model API is, for the policy (provider rules, gateway).
//
// Order, first answer wins:
//  1. the human's override (sb policy endpoint AGENT URL), kept in the
//     secrets folder;
//  2. a local model server of sb (ollama/..., lmstudio/...);
//  3. the engine's own configuration, read by that engine's resolver in
//     engineEndpoints (a new engine or config shape is one entry there);
//  4. the base URL variable in the office's variables (the agent's own
//     environment: the human's process variables do not reach it);
//  5. the engine's public API.
//
// Trust: every source is sb's own state or the human's own files (their
// ~/.pi, ~/.codex, ~/.claude, ~/.config/opencode and process environment).
// Never the copies under the agent's folder (.pi-agent/models.json, its
// settings.json...): those are control files the sandbox keeps read-only and
// sb rewrites at each start, but a policy decision must not depend on a file
// an agent's process could ever write. Nor the project's own .claude or
// opencode.json: the agent works in that folder.

// Endpoint sources (ResolveEndpoint's second result).
const (
	SrcOverride = "override"
	SrcLocal    = "local"
	SrcEngine   = "engine config"
	SrcEnv      = "environment"
	SrcDefault  = "default"
)

// engineEndpoints: per engine, the base URL its own configuration gives the
// agent's model ("" : nothing there).
var engineEndpoints = map[string]func(h *hive.Hive, o HireOpts) string{
	"pi":       piEndpoint,
	"codex":    codexEndpoint,
	"opencode": opencodeEndpoint,
	"claude":   claudeEndpoint,
}

// ResolveEndpoint is EndpointOf with where the answer came from.
func ResolveEndpoint(h *hive.Hive, o HireOpts) (policy.Endpoint, string) {
	if u := policy.EndpointOverride(h, o.Name); u != "" {
		return policy.Classify(u), SrcOverride
	}
	if s, _, ok := localModel(o.Model); ok {
		return policy.Classify(s.Base), SrcLocal
	}
	if f := engineEndpoints[o.Kind]; f != nil {
		if u := f(h, o); u != "" {
			return policy.Classify(u), SrcEngine
		}
	}
	if v := BaseURLVar(o.Kind); v != "" {
		if u := AgentEnv(h, o.Name, o.Kind, o.Model)[v]; u != "" {
			return policy.Classify(u), SrcEnv
		}
	}
	return policy.Endpoint{Kind: "default"}, SrcDefault
}

// humanDir is env's value, else ~/fallback; env being env's value or else ~/fallback.
func humanDir(env string, fallback ...string) string {
	if v := os.Getenv(env); v != "" {
		return v
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(append([]string{home}, fallback...)...)
}

func readJSONFile(path string, v any) bool {
	b, err := os.ReadFile(path)
	return err == nil && json.Unmarshal(b, v) == nil
}

// pickProvider: the provider that serves model ("provider/model", or a bare
// id some provider lists), "" when none does.
func pickProvider(model string, names []string, has func(prov, id string) bool) string {
	sort.Strings(names)
	if prov, _, ok := strings.Cut(model, "/"); ok {
		for _, n := range names {
			if n == prov {
				return n
			}
		}
	}
	for _, n := range names {
		if has(n, model) {
			return n
		}
	}
	return ""
}

// piEndpoint: pi's models.json provider of the model (piUserDir).
func piEndpoint(h *hive.Hive, o HireOpts) string {
	_, u := PiProviderOf(h, o.Model)
	return u
}

// codexEndpoint: ~/.codex/config.toml, the base_url of the selected
// model_provider (or openai_base_url).
func codexEndpoint(h *hive.Hive, o HireOpts) string {
	b, err := os.ReadFile(filepath.Join(humanDir("CODEX_HOME", ".codex"), "config.toml"))
	if err != nil {
		return ""
	}
	return codexBaseURL(string(b))
}

// codexBaseURL reads the few TOML keys that matter (no TOML dependency).
func codexBaseURL(src string) string {
	section, provider, openaiURL := "", "", ""
	urls := map[string]string{}
	for _, ln := range strings.Split(src, "\n") {
		ln = strings.TrimSpace(ln)
		if ln == "" || ln[0] == '#' {
			continue
		}
		if ln[0] == '[' {
			section = strings.Trim(strings.TrimSpace(strings.Trim(ln, "[]")), " ")
			continue
		}
		k, v, ok := strings.Cut(ln, "=")
		if !ok {
			continue
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		v = tomlValue(v)
		switch {
		case section == "" && k == "model_provider":
			provider = v
		case section == "" && k == "openai_base_url":
			openaiURL = v
		case strings.HasPrefix(section, "model_providers.") && k == "base_url":
			urls[strings.Trim(strings.TrimPrefix(section, "model_providers."), `"'`)] = v
		}
	}
	if provider != "" {
		return urls[provider]
	}
	return openaiURL
}

// opencodeEndpoint: opencode.json (OPENCODE_CONFIG, else ~/.config/opencode),
// provider.<p>.options.baseURL of the model's provider.
func opencodeEndpoint(h *hive.Hive, o HireOpts) string {
	path := os.Getenv("OPENCODE_CONFIG")
	if path == "" || strings.HasPrefix(path, h.Root+string(filepath.Separator)) { // sb's own per-agent file is not the source
		path = filepath.Join(humanDir("XDG_CONFIG_HOME", ".config"), "opencode", "opencode.json")
	}
	var cfg struct {
		Model    string `json:"model"`
		Provider map[string]struct {
			Options struct {
				BaseURL string `json:"baseURL"`
			} `json:"options"`
			Models map[string]json.RawMessage `json:"models"`
		} `json:"provider"`
	}
	if !readJSONFile(path, &cfg) {
		return ""
	}
	model := o.Model
	if model == "" {
		model = cfg.Model
	}
	var names []string
	for n := range cfg.Provider {
		names = append(names, n)
	}
	n := pickProvider(model, names, func(p, id string) bool { _, ok := cfg.Provider[p].Models[id]; return ok })
	if n == "" {
		return ""
	}
	return cfg.Provider[n].Options.BaseURL
}

// claudeEndpoint: env.ANTHROPIC_BASE_URL in the human's Claude settings.
func claudeEndpoint(h *hive.Hive, o HireOpts) string {
	var st struct {
		Env map[string]any `json:"env"`
	}
	if !readJSONFile(filepath.Join(humanDir("CLAUDE_CONFIG_DIR", ".claude"), "settings.json"), &st) {
		return ""
	}
	u, _ := st.Env["ANTHROPIC_BASE_URL"].(string)
	return u
}

// tomlValue: a scalar's text: quoted (up to the closing quote) or bare (up
// to a comment).
func tomlValue(v string) string {
	if v == "" {
		return v
	}
	if q := v[0]; q == '"' || q == '\'' {
		if i := strings.IndexByte(v[1:], q); i >= 0 {
			return v[1 : 1+i]
		}
		return v[1:]
	}
	if i := strings.Index(v, "#"); i >= 0 {
		v = v[:i]
	}
	return strings.TrimSpace(v)
}
