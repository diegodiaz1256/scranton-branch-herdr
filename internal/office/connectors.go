package office

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"

	"scranton-branch-herdr/internal/hive"
)

// Connector is one external MCP server the office offers to its agents
// (GitHub, Slack, a database, any MCP server). It is written into each
// allowed agent's own MCP config so the CLI loads it natively: sb never
// proxies connector traffic.
type Connector struct {
	Command string            `json:"command,omitempty"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	URL     string            `json:"url,omitempty"`  // remote (http) MCP server
	Type    string            `json:"type,omitempty"` // stdio | http | sse
	Headers map[string]string `json:"headers,omitempty"`
	Agents  []string          `json:"agents,omitempty"` // who gets it; empty or "*" = everyone
	Note    string            `json:"note,omitempty"`
}

// ConnectorsPath is the office's connector list.
func ConnectorsPath(h *hive.Hive) string { return filepath.Join(h.Root, "connectors.json") }

// LoadConnectors reads connectors.json ({"<id>": Connector}).
func LoadConnectors(h *hive.Hive) (map[string]Connector, error) {
	b, err := os.ReadFile(ConnectorsPath(h))
	if os.IsNotExist(err) {
		return map[string]Connector{}, nil
	}
	if err != nil {
		return nil, err
	}
	var m map[string]Connector
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	return m, nil
}

// SaveConnectors writes connectors.json.
func SaveConnectors(h *hive.Hive, m map[string]Connector) error {
	return hive.WriteJSONAtomic(ConnectorsPath(h), m)
}

// ConnectorIDs sorted.
func ConnectorIDs(m map[string]Connector) []string {
	ids := make([]string, 0, len(m))
	for id := range m {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// Allowed reports whether agent may use connector c.
func (c Connector) Allowed(agent string) bool {
	if len(c.Agents) == 0 {
		return true
	}
	for _, a := range c.Agents {
		if a == "*" || a == agent {
			return true
		}
	}
	return false
}

// ConnectorServers are the mcpServers entries for one agent. Ids get an
// `sb-` prefix so they never clobber a server of the same name in the
// user's own config.
func ConnectorServers(h *hive.Hive, agent string) map[string]any {
	m, err := LoadConnectors(h)
	if err != nil {
		return nil
	}
	out := map[string]any{}
	for id, c := range m {
		if !c.Allowed(agent) || id == "sb" {
			continue
		}
		e := map[string]any{}
		switch {
		case c.URL != "":
			t := c.Type
			if t == "" {
				t = "http"
			}
			e["type"], e["url"] = t, c.URL
			if len(c.Headers) > 0 {
				e["headers"] = c.Headers
			}
		default:
			e["type"], e["command"] = "stdio", c.Command
			if len(c.Args) > 0 {
				e["args"] = c.Args
			}
			if len(c.Env) > 0 {
				e["env"] = c.Env
			}
		}
		out["sb-"+id] = e
	}
	return out
}
