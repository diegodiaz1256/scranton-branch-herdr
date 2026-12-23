package office

// Office access: what reaches the world through the office, outside every
// sandbox, per agent and only when the human says so.
//
//   - Raw SSH through the office (connect/sshrelay.go; off by default, any
//     command and any of the human's keys: prefer git over SSH): an agent's supervisor
//     serves it an ssh-agent socket (SSH_AUTH_SOCK) that forwards to the
//     human's ssh-agent, but signs only for the configured hosts, only for
//     an agent the human switched it on for, and only after the human
//     approved that agent for that host (once or always). The keys never
//     enter the sandbox, nor does the real agent socket.
//   - Git over SSH (gitssh.go, connect/gitssh.go): the agent's git runs
//     `sb git-ssh`, which asks its supervisor to run the human's real ssh
//     for one git service of one repository the agent's rules allow (for
//     pushes: only the refs they allow). No key, no ssh-agent, no shell.
//   - The office web tools (connect/web.go): web_fetch and web_search, run
//     by the gateway.
//   - Docker through the office (dockeraccess.go, connect/docker.go): a
//     per-agent filtering proxy of the Docker API, served by its supervisor.
//
// The settings (the SSH hosts, the search backend) and the SSH grants live
// in the office's secret folder: no agent reads or writes them. The
// per-agent switches are in its launch spec (hive/.launch, outside every
// agent's reach).

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/policy"
)

// WebID is the gateway's web service (web_fetch, web_search).
const WebID = "@web"

// DefaultSSHHosts: where SSH through the office signs when the human set
// no hosts.
var DefaultSSHHosts = []string{"github.com"}

// SearchConfig is the web_search backend.
type SearchConfig struct {
	Backend string `json:"backend,omitempty"` // brave | tavily | searxng ("" none)
	URL     string `json:"url,omitempty"`     // searxng: its base URL; others: an override of the API's
	Secret  string `json:"secret,omitempty"`  // the vault secret with the API key (brave, tavily)
}

// AccessSettings is secrets/<office>/access.json.
type AccessSettings struct {
	SSHHosts []string       `json:"ssh_hosts,omitempty"` // nil: DefaultSSHHosts
	Search   SearchConfig   `json:"search,omitempty"`
	Docker   DockerSettings `json:"docker,omitempty"` // dockeraccess.go
	// Git: each agent's git-over-SSH rules (gitssh.go), by agent name.
	Git map[string][]GitRule `json:"git,omitempty"`
	// GitNew: the rules a new agent starts with (<agent> in refs is its name).
	GitNew []GitRule `json:"git_new,omitempty"`
}

func accessPath(h *hive.Hive) string    { return filepath.Join(SecretsDir(h), "access.json") }
func sshGrantsPath(h *hive.Hive) string { return filepath.Join(SecretsDir(h), "ssh-grants.json") }

// LoadAccess reads the office's access settings.
func LoadAccess(h *hive.Hive) AccessSettings {
	var a AccessSettings
	readSecretJSON(accessPath(h), &a)
	return a
}

// SaveAccess writes them (0600, in the secret folder).
func SaveAccess(h *hive.Hive, a AccessSettings) error {
	for i, s := range a.SSHHosts {
		n, err := NormalizeSSHHost(s)
		if err != nil {
			return err
		}
		a.SSHHosts[i] = n
	}
	a.SSHHosts = uniq(a.SSHHosts)
	switch a.Search.Backend {
	case "", "brave", "tavily", "searxng":
	default:
		return fmt.Errorf("search backend %q: brave, tavily or searxng", a.Search.Backend)
	}
	if a.Search.Backend == "searxng" && strings.TrimSpace(a.Search.URL) == "" {
		return errors.New("searxng needs its URL (e.g. http://127.0.0.1:8888)")
	}
	if a.Search.Secret != "" && !envNameRe.MatchString(a.Search.Secret) {
		return fmt.Errorf("search secret %q: the name of a vault secret", a.Search.Secret)
	}
	if err := a.Docker.Check(); err != nil {
		return err
	}
	for i, r := range a.GitNew {
		c, err := r.Check()
		if err != nil {
			return fmt.Errorf("git rule of new agents: %w", err)
		}
		a.GitNew[i] = c
	}
	for ag, rs := range a.Git {
		for i, r := range rs {
			c, err := r.Check()
			if err != nil {
				return fmt.Errorf("git rule of %s: %w", ag, err)
			}
			rs[i] = c
		}
	}
	return writeSecret(accessPath(h), a)
}

// SSHHosts are the hosts SSH through the office signs for.
func (a AccessSettings) Hosts() []string {
	if a.SSHHosts == nil {
		return append([]string{}, DefaultSSHHosts...)
	}
	return append([]string{}, a.SSHHosts...)
}

var hostLabelRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// NormalizeSSHHost: a bare lowercase hostname (github.com, gitlab.example.org);
// no user, port, wildcard or path.
func NormalizeSSHHost(s string) (string, error) {
	h := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(s)), ".")
	if h == "" || len(h) > 253 {
		return "", fmt.Errorf("SSH host %q: a hostname such as github.com", hive.Clean(s, 60))
	}
	for _, l := range strings.Split(h, ".") {
		if !hostLabelRe.MatchString(l) {
			return "", fmt.Errorf("SSH host %q: a hostname such as github.com (no user, port, wildcard or path)", hive.Clean(s, 60))
		}
	}
	return h, nil
}

// ---- per agent ----

// webDefaultOn: engines without web tools of their own get the office's
// by default; the others only when the human grants them.
var webDefaultOn = []string{"pi", "opencode", "crush"}

// Web tool switch values (HireOpts.Web).
const (
	WebDefault = ""
	WebOn      = "on"
	WebOff     = "off"
)

// WebToolsOn says whether an agent of this engine with this switch has
// the office web tools.
func WebToolsOn(kind, setting string) bool {
	switch setting {
	case WebOn:
		return true
	case WebOff:
		return false
	}
	return slices.Contains(webDefaultOn, orDefault(kind, "claude"))
}

// WebEnabled: agent has the office web tools now (its launch spec).
func WebEnabled(h *hive.Hive, agent string) bool {
	s, err := LoadSpec(h, agent)
	return err == nil && WebToolsOn(s.Kind, s.Opts.Web) && !policy.WebDenied(h, agent)
}

// SSHEnabled: SSH through the office is on for agent now.
func SSHEnabled(h *hive.Hive, agent string) bool {
	s, err := LoadSpec(h, agent)
	return err == nil && s.Opts.SSH
}

// SSHAgentSocket is where agent's supervisor serves its ssh-agent relay
// (short: a unix socket path has ~100 bytes).
func SSHAgentSocket(h *hive.Hive, name string) string {
	sum := sha256.Sum256([]byte(filepath.Clean(h.Root) + "\x00ssh\x00" + name))
	return filepath.Join(hive.RunDir(), "k"+hex.EncodeToString(sum[:7])+".sock")
}

// UserSSHAgent is the human's ssh-agent socket (where the supervisor runs):
// $SSH_AUTH_SOCK, else 1Password's usual one. "" when none.
func UserSSHAgent() string {
	if s := os.Getenv("SSH_AUTH_SOCK"); s != "" {
		return s
	}
	if home, err := os.UserHomeDir(); err == nil {
		p := filepath.Join(home, ".1password", "agent.sock")
		if st, err := os.Stat(p); err == nil && st.Mode()&os.ModeSocket != 0 {
			return p
		}
	}
	return ""
}

// ---- SSH grants (agent × host) ----

type sshGrant struct {
	Always bool      `json:"always,omitempty"`
	Once   bool      `json:"once,omitempty"` // one signature left
	At     time.Time `json:"at"`
}

func sshKey(agent, host string) string { return agent + "|" + host }

func loadSSHGrants(h *hive.Hive) map[string]sshGrant {
	g := map[string]sshGrant{}
	readSecretJSON(sshGrantsPath(h), &g)
	return g
}

// SSHAllowed says whether agent may have a signature for host without
// asking (and spends a one-time approval).
func SSHAllowed(h *hive.Hive, agent, host string) bool {
	defer h.Lock("ssh-grants")()
	all := loadSSHGrants(h)
	g, ok := all[sshKey(agent, host)]
	switch {
	case !ok:
		return false
	case g.Always:
		return true
	case !g.Once:
		return false
	}
	delete(all, sshKey(agent, host))
	return writeSecret(sshGrantsPath(h), all) == nil
}

func grantSSH(h *hive.Hive, agent, host string, always bool) error {
	defer h.Lock("ssh-grants")()
	all := loadSSHGrants(h)
	all[sshKey(agent, host)] = sshGrant{Always: always, Once: !always, At: time.Now().UTC()}
	return writeSecret(sshGrantsPath(h), all)
}

// SSHGrantInfo is one standing approval, for the Secrets view and the CLI.
type SSHGrantInfo struct {
	Agent, Host string
	Always      bool
	At          time.Time
}

// SSHGrants lists the approvals, by agent then host.
func SSHGrants(h *hive.Hive) []SSHGrantInfo {
	var out []SSHGrantInfo
	for k, g := range loadSSHGrants(h) {
		a, host, _ := strings.Cut(k, "|")
		out = append(out, SSHGrantInfo{Agent: a, Host: host, Always: g.Always, At: g.At})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Agent != out[j].Agent {
			return out[i].Agent < out[j].Agent
		}
		return out[i].Host < out[j].Host
	})
	return out
}

// RevokeSSH drops agent's approvals (host "": every host). How many.
func RevokeSSH(h *hive.Hive, agent, host string) (int, error) {
	defer h.Lock("ssh-grants")()
	all := loadSSHGrants(h)
	n := 0
	for k := range all {
		a, hst, _ := strings.Cut(k, "|")
		if a == agent && (host == "" || hst == host) {
			delete(all, k)
			n++
		}
	}
	if n == 0 {
		return 0, nil
	}
	h.Log(map[string]any{"kind": "ssh-revoke", "agent": agent, "host": host, "count": n})
	return n, writeSecret(sshGrantsPath(h), all)
}

// SSHAskName is the runner-ask name of an SSH question (Kind "ssh").
func SSHAskName(host string) string { return "ssh:" + host }

// FileSSHAsk asks the human whether agent may sign in to host with the
// key fp (a question in the Secrets view, like a runner run).
func FileSSHAsk(h *hive.Hive, agent, host, fp string) (RunnerAsk, error) {
	return FileRunnerAsk(h, RunnerAsk{Kind: "ssh", Agent: agent, Host: host, Key: fp, Fingerprint: fp,
		Runner: Runner{Name: SSHAskName(host), Command: "SSH sign-in to " + host + " with key " + fp}})
}

// answerSSH is AnswerRun for an SSH question.
func answerSSH(h *hive.Hive, a RunnerAsk, allow, always bool) error {
	if allow {
		if err := grantSSH(h, a.Agent, a.Host, always); err != nil {
			return err
		}
	}
	p, _ := askFile(h, a.ID, ".answer")
	if err := writeSecret(p, RunnerAnswer{Allow: allow, Always: always, At: time.Now().UTC()}); err != nil {
		return err
	}
	h.Log(map[string]any{"kind": "ssh-answer", "agent": a.Agent, "host": a.Host, "key": a.Key, "allow": allow, "always": always})
	if st, err := os.Lstat(strings.TrimSuffix(p, ".answer") + ".wait"); err == nil && time.Since(st.ModTime()) < 5*time.Second {
		return nil // the relay still waits: it signs (or refuses) itself
	}
	CloseRunnerAsk(h, a.ID)
	if allow {
		informSystem(h, a.Agent, "[ssh] "+a.Host+" approved", "The human approved SSH to "+a.Host+". Run the git command again.")
	} else {
		informSystem(h, a.Agent, "[ssh] "+a.Host+" declined", "The human declined SSH to "+a.Host+". Do not try again; say what you needed it for.")
	}
	return nil
}

// realSSHAgent is the human's real ssh-agent socket, to hide from an agent
// (a sandbox could connect to it otherwise). Not one under /tmp: every
// sandbox has its own /tmp already.
func realSSHAgent() []string {
	s := UserSSHAgent()
	if s == "" || !filepath.IsAbs(s) || strings.HasPrefix(s, "/tmp/") || strings.HasPrefix(s, filepath.Clean(os.TempDir())+string(filepath.Separator)) {
		return nil
	}
	return []string{s}
}
