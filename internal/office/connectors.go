package office

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/policy"
)

// Connector is one external service the office offers to its agents: an
// MCP server (stdio or remote http) or a REST API reached through the
// integration broker (Type "rest"). A connector without secrets is written
// into each allowed agent's own MCP config and runs as the agent's child.
// A keyed one (a secret env var, an auth header, a REST credential) runs
// behind the office's MCP gateway (`sb mcp-gateway`, outside every
// sandbox): the agent's config names `sb connector-exec <id>`, a stdio
// bridge to the gateway holding a per-agent token, so the agent uses the
// tools and never sees the key (mcpGateway.ts, integrationBroker.ts).
//
// A secret value is a literal (kept in the 0600 list), `env:NAME` (read
// from the gateway's environment when used) or a 1Password reference
// `op://vault/item/field` (`op read` when used, never stored or logged).
type Connector struct {
	Preset  string            `json:"preset,omitempty"` // catalog id it was added from
	Command string            `json:"command,omitempty"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	URL     string            `json:"url,omitempty"`  // remote (http) MCP server
	Type    string            `json:"type,omitempty"` // stdio | http | sse | rest
	Headers map[string]string `json:"headers,omitempty"`
	Agents  []string          `json:"agents,omitempty"` // who gets it; empty or "*" = everyone
	// Access is the level of each grant: agent name (or "*") to "read" or
	// "readwrite". A grant with no entry is "readwrite".
	Access map[string]string `json:"access,omitempty"`
	Note   string            `json:"note,omitempty"`
	// Secret names the env vars and headers whose values are secrets (also
	// any that look like one, LooksSecret, and every reference).
	Secret []string `json:"secret,omitempty"`
	// UVOverrides: requirement lines for a uvx server whose pins no longer
	// install (handed to uv through UV_OVERRIDE).
	UVOverrides []string `json:"uv_overrides,omitempty"`

	// REST integration (Type "rest"): the broker forwards
	// <BaseURL>/<path> with the credential added.
	BaseURL    string   `json:"base_url,omitempty"`
	Auth       string   `json:"auth,omitempty"`        // none | bearer | header | basic | github
	AuthHeader string   `json:"auth_header,omitempty"` // for auth "header"
	Token      string   `json:"token,omitempty"`       // the credential (or a reference)
	Methods    []string `json:"methods,omitempty"`     // allowed methods; empty: reads only
	Hosts      []string `json:"hosts,omitempty"`       // extra https hosts a full URL may name

	// Via is set only in an agent's own copy: "gateway" (bridge to it).
	Via string `json:"via,omitempty"`
}

// Kind is stdio, http or rest.
func (c Connector) Kind() string {
	switch {
	case c.Type == "rest":
		return "rest"
	case c.URL != "":
		return "http"
	}
	return "stdio"
}

var (
	secretName  = regexp.MustCompile(`(?i)(KEY|TOKEN|SECRET|PASSWORD|PASSWD|PASS|AUTH|CREDENTIAL|PAT|PRIVATE|COOKIE)`)
	secretValue = regexp.MustCompile(`^(ghp_|gho_|ghs_|github_pat_|sk-|sk_live_|sk_test_|rk_live_|xox[abpe]-|AKIA|AIza|glpat-|ntn_|secret_|lin_api_|sntrys_|sntryu_)`)
	authValue   = regexp.MustCompile(`^(Bearer|Basic|Token) \S+`)
	urlUserinfo = regexp.MustCompile(`://[^/\s:@]+:[^/\s@]+@`)
)

// LooksSecret: does this env var or header hold a secret (mcpServers.ts)?
func LooksSecret(name, value string) bool {
	return secretName.MatchString(name) || secretValue.MatchString(value) || authValue.MatchString(value) ||
		urlUserinfo.MatchString(value) || hasRef(value)
}

// IsSecretRef: a value resolved when used (1Password or an env var).
func IsSecretRef(v string) bool {
	return strings.HasPrefix(v, "op://") || (strings.HasPrefix(v, "env:") && len(v) > 4)
}

// hasRef: the value is a reference or ends in one ("Bearer op://…").
func hasRef(v string) bool {
	if i := strings.LastIndexByte(v, ' '); i >= 0 {
		v = v[i+1:]
	}
	return IsSecretRef(v)
}

// SecretKeys are the env var and header names whose values are secret.
func (c Connector) SecretKeys() map[string]bool {
	out := map[string]bool{}
	for _, k := range c.Secret {
		out[k] = true
	}
	for k, v := range c.Env {
		if LooksSecret(k, v) {
			out[k] = true
		}
	}
	for k, v := range c.Headers {
		if LooksSecret(k, v) || strings.EqualFold(k, "authorization") {
			out[k] = true
		}
	}
	return out
}

// ViaGateway: the connector holds a key, so it runs behind the gateway.
func (c Connector) ViaGateway() bool {
	switch c.Kind() {
	case "rest":
		return true
	case "http":
		return len(c.Headers) > 0
	}
	for k := range c.SecretKeys() {
		if _, ok := c.Env[k]; ok {
			return true
		}
	}
	return false
}

// Public is the connector without its secret values (what an agent's own
// copy and every display show): secrets become "" and references stay
// (a reference is not a secret).
func (c Connector) Public() Connector {
	sec := c.SecretKeys()
	strip := func(m map[string]string) map[string]string {
		if m == nil {
			return nil
		}
		out := map[string]string{}
		for k, v := range m {
			if sec[k] && !hasRef(v) {
				v = ""
			}
			out[k] = v
		}
		return out
	}
	c.Env, c.Headers = strip(c.Env), strip(c.Headers)
	if c.Token != "" && !IsSecretRef(c.Token) {
		c.Token = ""
	}
	return c
}

// IntegrationsID is the gateway's built-in REST broker (integration_request).
const IntegrationsID = "@integrations"

// RunnersID is the gateway's runner service (runner_run, runner_propose).
const RunnersID = "@runners"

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

// Access levels of a grant (connectionAccess.ts).
const (
	AccessNone = "none"
	AccessRead = "read"
	AccessFull = "readwrite"
)

// Level is what agent may do with connector c: none, read or readwrite. An
// unknown level in the file counts as read.
func (c Connector) Level(agent string) string {
	if !c.Allowed(agent) {
		return AccessNone
	}
	l, ok := c.Access[agent]
	if !ok {
		l, ok = c.Access["*"]
	}
	if !ok || l == AccessFull {
		return AccessFull
	}
	return AccessRead
}

// SetLevel changes the level of agent's grant ("*": everyone's, and it
// replaces the levels set per agent).
func (c *Connector) SetLevel(agent, level string) {
	m := map[string]string{}
	if agent != "*" {
		for k, v := range c.Access {
			m[k] = v
		}
	}
	m[agent] = level
	if m["*"] == AccessFull {
		delete(m, "*")
	}
	if level == AccessFull && m["*"] == "" {
		delete(m, agent)
	}
	if len(m) == 0 {
		m = nil
	}
	c.Access = m
}

// Everyone: the grant is for every agent, also the ones hired later.
func (c Connector) Everyone() bool {
	if len(c.Agents) == 0 {
		return true
	}
	for _, a := range c.Agents {
		if a == "*" {
			return true
		}
	}
	return false
}

// NewGrants makes every grant of a connector just added read-only, the
// app's default (DEFAULT_CEILING).
func (c *Connector) NewGrants() {
	c.Access = nil
	if c.Everyone() {
		c.SetLevel("*", AccessRead)
		return
	}
	for _, a := range c.Agents {
		if a != "-" {
			c.SetLevel(a, AccessRead)
		}
	}
}

// SetAgents changes who may use c. Who could before keeps their level; a
// new grant starts read-only.
func (c *Connector) SetAgents(agents []string) {
	was := *c
	c.Agents = agents
	if !c.Everyone() {
		c.NewGrants()
		for _, a := range agents {
			if was.Allowed(a) {
				c.SetLevel(a, was.Level(a))
			}
		}
		return
	}
	star := AccessRead
	if was.Everyone() && was.Access["*"] == "" {
		star = AccessFull
	}
	c.SetLevel("*", star)
	old := append([]string{}, was.Agents...)
	for a := range was.Access {
		old = append(old, a)
	}
	for _, a := range old {
		if a != "*" && a != "-" && was.Allowed(a) && was.Level(a) != star {
			c.SetLevel(a, was.Level(a))
		}
	}
}

// GatewayStarter starts the office's MCP gateway when it is not running
// (set by cmd/sb; nil in tests). Called whenever an agent's config names a
// gateway-routed connector.
var GatewayStarter func(h *hive.Hive, sbBin string)

// GatewaySocket is the office's gateway socket: outside the secret folder
// (an agent's bridge must reach it from inside its sandbox), short enough
// for a unix socket path.
func GatewaySocket(h *hive.Hive) string {
	sum := sha256.Sum256([]byte(filepath.Clean(h.Root)))
	return filepath.Join(hive.StateBase(), "run", hex.EncodeToString(sum[:8])+".sock")
}

// AgentTokenPath: the agent's gateway capability (a handle, never a key).
func AgentTokenPath(h *hive.Hive, agent string) string {
	return filepath.Join(SecretsDir(h), "agents", agent+".token")
}

// AgentToken returns the agent's gateway token, minting one (0600) the
// first time. It stays the same across config rewrites so a running
// session keeps working; RevokeAgentToken ends it.
func AgentToken(h *hive.Hive, agent string) (string, error) {
	if !hive.NameRe.MatchString(agent) {
		return "", fmt.Errorf("bad agent name %q", agent)
	}
	p := AgentTokenPath(h, agent)
	if f, err := os.OpenFile(p, os.O_RDONLY|syscall.O_NOFOLLOW, 0); err == nil {
		b := make([]byte, 128)
		n, _ := f.Read(b)
		f.Close()
		if t := strings.TrimSpace(string(b[:n])); len(t) >= 32 {
			return t, nil
		}
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	t := hex.EncodeToString(raw)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return "", err
	}
	tmp := fmt.Sprintf("%s.tmp-%d", p, os.Getpid())
	_ = os.Remove(tmp)
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return "", err
	}
	_, _ = f.WriteString(t + "\n")
	f.Close()
	return t, os.Rename(tmp, p)
}

// RevokeAgentToken ends an agent's gateway capability (fire).
func RevokeAgentToken(h *hive.Hive, agent string) {
	if hive.NameRe.MatchString(agent) {
		_ = os.Remove(AgentTokenPath(h, agent))
	}
}

// ConnectorServers are the mcpServers entries for one agent, and it writes
// that agent's own copy (no secret values in it). Ids get an `sb-` prefix
// so they never clobber a server of the same name in the user's own
// config. Every local or keyed connector runs as `sb connector-exec <id>`:
// a keyless stdio server is exec'd from the agent's copy; a keyed one
// (and a remote one with auth headers) is reached through the gateway with
// the agent's token, so its key never enters the agent's process, files
// or config. A keyless remote server is named by URL (through the gateway
// when the grant is read-only). The REST APIs the
// agent may use come as one server, sb-integrations (integration_request).
func ConnectorServers(h *hive.Hive, agent, sbBin string) map[string]any {
	// Every agent has a token, connectors or not: its runner tools
	// (runner_run...) reach the gateway with it, started on demand.
	_, _ = AgentToken(h, agent)
	m, err := LoadConnectors(h)
	if err != nil {
		return nil
	}
	own := map[string]Connector{}
	out := map[string]any{}
	bridge := func(id string) map[string]any {
		return map[string]any{"type": "stdio", "command": sbBin, "args": []string{"connector-exec", id},
			"env": map[string]string{"SB_HIVE": h.Root, "SB_AGENT": agent}}
	}
	gateway, rest := false, false
	for id, c := range m {
		if !c.Allowed(agent) || id == "sb" || policy.ConnectorOK(h, agent, id) != "" {
			continue // not granted, or above its clearance (policy)
		}
		switch {
		case c.Kind() == "rest":
			rest, gateway = true, true
			continue
		case c.ViaGateway(), c.Kind() == "http" && c.Level(agent) != AccessFull:
			// A read-only grant on a keyless remote server goes through the
			// gateway too: that is where the tools are filtered.
			gateway = true
			p := c.Public()
			p.Via = "gateway"
			own[id] = p
			out["sb-"+id] = bridge(id)
		case c.Kind() == "http":
			t := c.Type
			if t == "" || t == "rest" {
				t = "http"
			}
			out["sb-"+id] = map[string]any{"type": t, "url": c.URL}
		default:
			own[id] = c.Public()
			out["sb-"+id] = bridge(id)
		}
	}
	if rest {
		out["sb-integrations"] = bridge(IntegrationsID)
	}
	if len(own) > 0 {
		_ = writeSecret(AgentConnectorsPath(h, agent), own)
	} else {
		_ = os.Remove(AgentConnectorsPath(h, agent))
	}
	if gateway {
		if _, err := AgentToken(h, agent); err == nil && GatewayStarter != nil {
			GatewayStarter(h, sbBin)
		}
	}
	return out
}
