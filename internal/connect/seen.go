package connect

// What a connector has that an agent does not see. A read-only grant hides
// the tools that change things, a connector may not be given to the agent
// at all, and a server may keep tools behind a setting of its own. An agent
// that only misses a tool guesses ("the integration cannot do it"); here it
// is told what there is and what would open it. Only names go to agents.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
	"scranton-branch-herdr/internal/policy"
)

// ToolSeen is a tool a server listed.
type ToolSeen struct {
	Name string `json:"name"`
	Read bool   `json:"read"`
}

// ToolsSeen is a server's last full list.
type ToolsSeen struct {
	At    time.Time  `json:"at"`
	Tools []ToolSeen `json:"tools"`
}

func seenPath(h *hive.Hive) string { return filepath.Join(office.SecretsDir(h), "tools.json") }

// LoadSeen reads the last lists, by connector.
func LoadSeen(h *hive.Hive) map[string]ToolsSeen {
	m := map[string]ToolsSeen{}
	if b, err := os.ReadFile(seenPath(h)); err == nil {
		_ = json.Unmarshal(b, &m)
	}
	return m
}

var seenMu sync.Mutex

// saveSeen keeps id's list. From inside a sandbox it cannot: no matter.
func saveSeen(h *hive.Hive, id string, tools []ToolSeen) {
	if h == nil || len(tools) == 0 {
		return
	}
	sort.Slice(tools, func(i, j int) bool { return tools[i].Name < tools[j].Name })
	seenMu.Lock()
	defer seenMu.Unlock()
	m := LoadSeen(h)
	if slices.Equal(m[id].Tools, tools) {
		return
	}
	m[id] = ToolsSeen{At: time.Now().UTC(), Tools: tools}
	b, _ := json.Marshal(m)
	if os.MkdirAll(office.SecretsDir(h), 0o700) == nil {
		_ = hive.WriteAtomic(seenPath(h), b)
	}
}

// seenFrom reads a tools/list answer.
func seenFrom(preset string, reply []byte) []ToolSeen {
	var r struct {
		Result struct {
			Tools []struct {
				Name        string `json:"name"`
				Annotations hints  `json:"annotations"`
			} `json:"tools"`
		} `json:"result"`
	}
	if json.Unmarshal(reply, &r) != nil {
		return nil
	}
	var out []ToolSeen
	for _, t := range r.Result.Tools {
		out = append(out, ToolSeen{t.Name, IsReadTool(preset, t.Name, t.Annotations)})
	}
	return out
}

// readOnlyEnv: the settings that make a server itself read-only.
var readOnlyEnv = map[string]string{"READ_ONLY_MODE": "true", "BITBUCKET_READ_ONLY": "true", "GITLAB_PERMISSION_MODE": "readonly", "GITLAB_READ_ONLY_MODE": "true"}

// serverLimits are what the server's own settings keep hidden, and how the
// human opens it.
func serverLimits(id string, c office.Connector) []string {
	var out []string
	for _, k := range sortedKeys(c.Env) {
		if v, ok := readOnlyEnv[k]; ok && strings.EqualFold(c.Env[k], v) {
			out = append(out, fmt.Sprintf("its server is set to read only (%s=%s): no tool that changes things exists until the human runs sb connectors edit %s --set %s=", k, v, id, k))
		}
	}
	if p, ok := Preset(c.Preset); ok && p.More != "" {
		out = append(out, strings.ReplaceAll(p.More, "<id>", id))
	}
	return out
}

func grantCmd(id, agent, level string) string {
	return fmt.Sprintf("sb connectors grant %s %s %s", id, agent, level)
}

// readOnlyNote is what an agent with a read-only grant is told.
func readOnlyNote(id, agent string) string {
	return fmt.Sprintf("Your access to %s is read-only: its tools that change things exist but are not listed to you. If a task needs one, do not work around it: ask the human for it (%s).", id, grantCmd(id, agent, "--read-write"))
}

// ConnectorTools is the connector_tools answer for agent: every connector
// of the office, what it holds of it, and what it does not see.
func ConnectorTools(h *hive.Hive, agent string) (string, error) {
	all, err := office.LoadConnectors(h)
	if err != nil {
		return "", err
	}
	if len(all) == 0 {
		return "This office has no connectors. The human adds them: sb connectors catalog.", nil
	}
	seen := LoadSeen(h)
	var b strings.Builder
	for _, id := range office.ConnectorIDs(all) {
		c := all[id]
		name := id
		if p, ok := Preset(c.Preset); ok {
			name += " (" + p.Name + ")"
		}
		if !c.Allowed(agent) {
			fmt.Fprintf(&b, "%s: exists, not given to you. Ask the human: %s\n", name, grantCmd(id, agent, "[--read-only|--read-write]"))
			continue
		}
		if why := policy.ConnectorOK(h, agent, id); why != "" {
			fmt.Fprintf(&b, "%s: given to you, but the office's sensitivity policy refuses it: %s\n", name, why)
			continue
		}
		full := c.Level(agent) == office.AccessFull
		if c.Kind() == "rest" {
			fmt.Fprintf(&b, "%s: a REST API, through integration_request: %s\n", name, integrationMethods(c, agent))
			if !full {
				fmt.Fprintf(&b, "  read-only grant. For more, ask the human: %s\n", grantCmd(id, agent, "--read-write"))
			}
			continue
		}
		var yours, hidden []string
		for _, t := range seen[id].Tools {
			if full || t.Read {
				yours = append(yours, hive.Clean(t.Name, 80))
			} else {
				hidden = append(hidden, hive.Clean(t.Name, 80))
			}
		}
		level := "full access"
		if !full {
			level = "read-only grant"
		}
		if len(yours)+len(hidden) == 0 {
			fmt.Fprintf(&b, "%s: %s (its tools have not been listed yet)\n", name, level)
		} else {
			fmt.Fprintf(&b, "%s: %s, %d tool(s) you can use\n", name, level, len(yours))
		}
		if len(hidden) > 0 {
			fmt.Fprintf(&b, "  exist, not listed to you: %s\n", strings.Join(hidden, ", "))
		}
		if !full {
			fmt.Fprintf(&b, "  to use them, ask the human: %s\n", grantCmd(id, agent, "--read-write"))
		}
		for _, l := range serverLimits(id, c) {
			fmt.Fprintf(&b, "  %s\n", l)
		}
	}
	b.WriteString("A new grant, or tools that a wider grant opens, are listed to you from your next start.\n")
	return b.String(), nil
}
