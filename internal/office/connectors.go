package office

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"syscall"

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

// Connector secrets (tokens in env and headers) never live in the hive,
// which every agent can read. The office's list is kept 0600 under
// <state>/secrets/<office id>/, a folder the sandboxes and the tool guard
// hide from agents; each agent's MCP config names `sb connector-exec <id>`,
// which reads that agent's own 0600 copy (only the connectors it may use)
// and starts the server with the env injected.

// SecretsDir is this office's secret folder (outside the hive).
func SecretsDir(h *hive.Hive) string {
	sum := sha256.Sum256([]byte(filepath.Clean(h.Root)))
	return filepath.Join(hive.StateBase(), "secrets", hex.EncodeToString(sum[:8]))
}

// ConnectorsPath is the office's connector list.
func ConnectorsPath(h *hive.Hive) string { return filepath.Join(SecretsDir(h), "connectors.json") }

// legacyConnectorsPath: where older versions kept it, in the hive.
func legacyConnectorsPath(h *hive.Hive) string { return filepath.Join(h.Root, "connectors.json") }

// AgentConnectorsPath: one agent's own connectors (what connector-exec reads).
func AgentConnectorsPath(h *hive.Hive, agent string) string {
	return filepath.Join(SecretsDir(h), "agents", agent+".json")
}

func writeSecret(p string, v any) error {
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	_ = os.Chmod(filepath.Dir(p), 0o700)
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := fmt.Sprintf("%s.tmp-%d", p, os.Getpid())
	_ = os.Remove(tmp)
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(append(b, '\n')); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	f.Close()
	return os.Rename(tmp, p)
}

func readConnectors(p string) (map[string]Connector, error) {
	f, err := os.OpenFile(p, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if os.IsNotExist(err) {
		return map[string]Connector{}, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var m map[string]Connector
	if err := json.NewDecoder(f).Decode(&m); err != nil {
		return nil, err
	}
	if m == nil {
		m = map[string]Connector{}
	}
	return m, nil
}

// LoadConnectors reads the office's connectors ({"<id>": Connector}). A
// list left in the hive by an older version is moved out first.
func LoadConnectors(h *hive.Hive) (map[string]Connector, error) {
	if old := legacyConnectorsPath(h); fileExists(old) {
		if b, err := hive.ReadNoFollow(h.Root, old); err == nil {
			var m map[string]Connector
			if json.Unmarshal(b, &m) == nil {
				cur, _ := readConnectors(ConnectorsPath(h))
				for id, c := range m {
					if _, ok := cur[id]; !ok {
						cur[id] = c
					}
				}
				if writeSecret(ConnectorsPath(h), cur) == nil {
					_ = os.Remove(old)
				}
			}
		}
	}
	return readConnectors(ConnectorsPath(h))
}

func fileExists(p string) bool { _, err := os.Lstat(p); return err == nil }

// SaveConnectors writes the office's connector list (0600).
func SaveConnectors(h *hive.Hive, m map[string]Connector) error {
	return writeSecret(ConnectorsPath(h), m)
}

// LoadAgentConnectors reads one agent's own connectors (connector-exec).
func LoadAgentConnectors(h *hive.Hive, agent string) (map[string]Connector, error) {
	if !hive.NameRe.MatchString(agent) {
		return nil, fmt.Errorf("bad agent name %q", agent)
	}
	return readConnectors(AgentConnectorsPath(h, agent))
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

// ConnectorServers are the mcpServers entries for one agent, and it writes
// that agent's own secret copy. Ids get an `sb-` prefix so they never
// clobber a server of the same name in the user's own config. A local
// (stdio) server runs as `sb connector-exec <id>`: its env (tokens) is
// injected at start and never written into the hive. A remote server's
// headers go into the agent's own mcp.json (0600, hidden from the others).
func ConnectorServers(h *hive.Hive, agent, sbBin string) map[string]any {
	m, err := LoadConnectors(h)
	if err != nil {
		return nil
	}
	own := map[string]Connector{}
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
			own[id] = c
			e["type"], e["command"] = "stdio", sbBin
			e["args"] = []string{"connector-exec", id}
			e["env"] = map[string]string{"SB_HIVE": h.Root, "SB_AGENT": agent}
		}
		out["sb-"+id] = e
	}
	if len(own) > 0 {
		_ = writeSecret(AgentConnectorsPath(h, agent), own)
	} else {
		_ = os.Remove(AgentConnectorsPath(h, agent))
	}
	return out
}
