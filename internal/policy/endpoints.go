package policy

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"scranton-branch-herdr/internal/hive"
)

// The human's own word on where an agent's model API is, for the cases sb
// cannot read from the engine's configuration. Kept in the secrets folder
// next to the clearances: no agent reads or writes it.

func endpointsPath(h *hive.Hive) string { return filepath.Join(Dir(h), "endpoints.json") }

// LoadEndpoints: agent -> model API base URL set by the human.
func LoadEndpoints(h *hive.Hive) map[string]string {
	out := map[string]string{}
	if b, err := os.ReadFile(endpointsPath(h)); err == nil {
		_ = json.Unmarshal(b, &out)
	}
	return out
}

// EndpointOverride is the URL the human set for agent ("" : none).
func EndpointOverride(h *hive.Hive, agent string) string { return LoadEndpoints(h)[agent] }

// SetEndpoint sets (or with "" or "auto" removes) agent's endpoint override.
// Refused from an agent's own environment.
func SetEndpoint(h *hive.Hive, agent, raw, who string) error {
	if os.Getenv("SB_AGENT") != "" {
		return ErrAgent
	}
	if _, err := h.Role(agent); err != nil {
		return fmt.Errorf("%s is not an agent of this office", agent)
	}
	raw = strings.TrimSpace(raw)
	if raw == "auto" {
		raw = ""
	}
	if raw != "" {
		if u, err := url.Parse(raw); err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
			return errors.New("an endpoint is an http(s) URL (https://llm.internal.example/v1), or auto")
		}
	}
	defer h.Lock("policy")()
	m := LoadEndpoints(h)
	prev := m[agent]
	if raw == "" {
		delete(m, agent)
	} else {
		m[agent] = raw
	}
	b, _ := json.MarshalIndent(m, "", "  ")
	if err := writeFile(endpointsPath(h), append(b, '\n'), 0o600); err != nil {
		return err
	}
	Audit(h, map[string]any{"kind": "endpoint", "agent": agent, "from": prev, "to": raw, "by": who})
	h.Log(map[string]any{"kind": "endpoint", "agent": agent, "by": who})
	return nil
}
