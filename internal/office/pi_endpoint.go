package office

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"scranton-branch-herdr/internal/hive"
)

// piUserDir is the human's own pi folder (the source installPi copies the
// login, settings and models.json from).
func piUserDir(h *hive.Hive) string {
	user, _ := os.UserHomeDir()
	userPi := filepath.Join(user, ".pi", "agent")
	if v := os.Getenv("PI_CODING_AGENT_DIR"); v != "" && !strings.HasPrefix(v, h.Root+string(filepath.Separator)) {
		userPi = v
	}
	return userPi
}

// PiProviderOf finds, in pi's models.json, the provider that serves model
// ("provider/model", or a bare model id listed under a provider; empty:
// pi's default from settings.json) and returns its name and baseUrl ("" when
// it sets none: pi's own API for it).
//
// Trust: this reads the human's models.json (piUserDir), the file sb copies
// into the agent's .pi-agent at every start, never the copy under the agent's
// folder. That copy is a control file (read-only inside the sandbox, wiped
// and rewritten at each start), but a policy decision must not rest on a
// file the agent's process could ever write; the human's own file is outside
// everything an agent may write.
func PiProviderOf(h *hive.Hive, model string) (provider, baseURL string) {
	dir := piUserDir(h)
	var cfg struct {
		Providers map[string]struct {
			BaseURL string `json:"baseUrl"`
			Models  []struct {
				ID string `json:"id"`
			} `json:"models"`
		} `json:"providers"`
	}
	b, err := os.ReadFile(filepath.Join(dir, "models.json"))
	if err != nil || json.Unmarshal(b, &cfg) != nil {
		return "", ""
	}
	if model == "" {
		var st struct {
			P string `json:"defaultProvider"`
			M string `json:"defaultModel"`
		}
		if sb, err := os.ReadFile(filepath.Join(dir, "settings.json")); err == nil && json.Unmarshal(sb, &st) == nil && st.P != "" {
			if pr, ok := cfg.Providers[st.P]; ok {
				return st.P, pr.BaseURL
			}
		}
		return "", ""
	}
	if name, _, ok := strings.Cut(model, "/"); ok {
		if pr, ok := cfg.Providers[name]; ok {
			return name, pr.BaseURL
		}
	}
	names := make([]string, 0, len(cfg.Providers))
	for n := range cfg.Providers {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		for _, m := range cfg.Providers[n].Models {
			if m.ID == model {
				return n, cfg.Providers[n].BaseURL
			}
		}
	}
	return "", ""
}

// PinPiGateway points the provider of the agent's model, in the agent's own
// models.json, at the gateway's base URL: a baseUrl there wins over
// OPENAI_BASE_URL, so without this a pi on a custom provider would go round
// the gateway. The supervisor calls it after Prepare, before the CLI starts
// (the file is a control file: read-only for the agent, rewritten each start).
func PinPiGateway(h *hive.Hive, name, model, base string) error {
	prov, u := PiProviderOf(h, model)
	if prov == "" || u == "" {
		return nil
	}
	p := filepath.Join(h.AgentDir(name), ".pi-agent", "models.json")
	b, err := hive.ReadNoFollow(h.Root, p)
	if err != nil {
		return err
	}
	var cfg map[string]any
	if err := json.Unmarshal(b, &cfg); err != nil {
		return err
	}
	provs, _ := cfg["providers"].(map[string]any)
	pr, _ := provs[prov].(map[string]any)
	if pr == nil {
		return nil
	}
	pr["baseUrl"] = base
	out, _ := json.MarshalIndent(cfg, "", "  ")
	return hive.WriteNoFollow(h.Root, p, append(out, '\n'), 0o600)
}
