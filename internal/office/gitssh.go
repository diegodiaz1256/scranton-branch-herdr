package office

// Git over SSH through the office (connect/gitssh.go): the agent's git
// runs `sb git-ssh` as its ssh; the shim talks to its supervisor, outside
// the sandbox, which checks the request against the agent's git rules and
// only then runs the human's real ssh for that one git service. The keys,
// the ssh-agent and ~/.ssh never enter the sandbox.
//
// The rules (host + repository glob + read|write, and for pushes the refs
// it may touch) live in the office's secret folder (access.json), next to
// the SSH hosts: no agent reads or writes them. The per-agent switch is in
// its launch spec (Opts.GitSSH). With the switch on and no rule, the
// agent's project remotes are readable (GitDefaultRules).

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"scranton-branch-herdr/internal/hive"
)

// Git access modes of a rule.
const (
	GitRead  = "read"  // upload-pack, upload-archive, lfs download
	GitWrite = "write" // read, receive-pack, lfs upload
)

// GitRule is one thing an agent's git may do over SSH.
type GitRule struct {
	Host string `json:"host"`           // a bare hostname (NormalizeSSHHost)
	Port int    `json:"port,omitempty"` // 0: 22
	Repo string `json:"repo"`           // glob of the repository path: org/proj, team/*, org/** (no .git)
	Mode string `json:"mode"`           // GitRead | GitWrite
	// Pushes (write rules): the refs it may update. Globs on the branch
	// name (sb/<agent>/*; <agent> is replaced), or on the full ref when they
	// start with refs/. Empty: any branch or tag but the protected ones.
	Refs               []string `json:"refs,omitempty"`
	AllowDefaultBranch bool     `json:"allow_default_branch,omitempty"` // main and master may be pushed
	AllowDelete        bool     `json:"allow_delete,omitempty"`         // refs may be deleted
}

// ProtectedBranches: pushed to only by a rule with AllowDefaultBranch.
var ProtectedBranches = []string{"main", "master"}

// Key identifies a rule for replacement and removal.
func (r GitRule) Key() string {
	return fmt.Sprintf("%s:%d:%s", r.Host, r.port(), strings.ToLower(r.Repo))
}

func (r GitRule) port() int {
	if r.Port == 0 {
		return 22
	}
	return r.Port
}

// String is the rule on one line, as the TUI edits it and
// ParseGitRuleLine reads it back: host:repo mode [port=N] [refs=a,b]
// [+default-branch] [+delete].
func (r GitRule) String() string {
	s := r.Host + ":" + r.Repo + " " + r.Mode
	if r.port() != 22 {
		s += fmt.Sprintf(" port=%d", r.port())
	}
	if len(r.Refs) > 0 {
		s += " refs=" + strings.Join(r.Refs, ",")
	}
	if r.AllowDefaultBranch {
		s += " +default-branch"
	}
	if r.AllowDelete {
		s += " +delete"
	}
	return s
}

// ParseGitRuleLine reads a line as String writes it (mode defaults to read).
func ParseGitRuleLine(line string) (GitRule, error) {
	f := strings.Fields(line)
	if len(f) == 0 {
		return GitRule{}, errors.New("empty rule")
	}
	host, repo, err := ParseGitSpec(f[0])
	if err != nil {
		return GitRule{}, err
	}
	r := GitRule{Host: host, Repo: repo, Mode: GitRead}
	for _, w := range f[1:] {
		switch {
		case w == GitRead || w == GitWrite:
			r.Mode = w
		case w == "+default-branch":
			r.AllowDefaultBranch = true
		case w == "+delete":
			r.AllowDelete = true
		case strings.HasPrefix(w, "port="):
			if r.Port, err = strconv.Atoi(w[5:]); err != nil {
				return r, fmt.Errorf("%q: not a port", w)
			}
		case strings.HasPrefix(w, "refs="):
			for _, g := range strings.Split(w[5:], ",") {
				if g != "" {
					r.Refs = append(r.Refs, g)
				}
			}
		default:
			return r, fmt.Errorf("%q: read, write, port=N, refs=GLOB,GLOB, +default-branch or +delete", hive.Clean(w, 40))
		}
	}
	return r.Check()
}

// SetGitRules replaces agent's rules (the edit form).
func SetGitRules(h *hive.Hive, agent string, rules []GitRule) error {
	defer h.Lock("access")()
	a := LoadAccess(h)
	if a.Git == nil {
		a.Git = map[string][]GitRule{}
	}
	if len(rules) == 0 {
		delete(a.Git, agent)
	} else {
		a.Git[agent] = rules
	}
	h.Log(map[string]any{"kind": "git-rules-set", "agent": agent, "count": len(rules)})
	return SaveAccess(h, a)
}

// SetNewAgentGit sets the rules a new agent starts with.
func SetNewAgentGit(h *hive.Hive, rules []GitRule) error {
	defer h.Lock("access")()
	a := LoadAccess(h)
	a.GitNew = slices.Clone(rules)
	h.Log(map[string]any{"kind": "git-rules-new", "count": len(rules)})
	return SaveAccess(h, a)
}

// SetSSHHosts sets where SSH through the office signs.
func SetSSHHosts(h *hive.Hive, hosts []string) error {
	defer h.Lock("access")()
	a := LoadAccess(h)
	a.SSHHosts = slices.Clone(hosts)
	return SaveAccess(h, a)
}

// seedNewAgentGit gives them to an agent that is hired for the first time.
func seedNewAgentGit(h *hive.Hive, agent string) error {
	a := LoadAccess(h)
	if len(a.GitNew) == 0 || len(a.Git[agent]) > 0 {
		return nil
	}
	return SetGitRules(h, agent, slices.Clone(a.GitNew))
}

var (
	gitSegRe   = regexp.MustCompile(`^[A-Za-z0-9._+*@-]+$`)
	gitRefGlob = regexp.MustCompile(`^[A-Za-z0-9._/*<>@+-]+$`)
)

// NormalizeGitRepo cleans a repository path as git sends it or a human types
// it: quotes, leading / and ~/, trailing .git. It refuses ".." and anything
// that is not a plain path. Globs (*) pass for rules; the caller says so.
func NormalizeGitRepo(s string, glob bool) (string, error) {
	p := strings.TrimSpace(s)
	if len(p) >= 2 && p[0] == '\'' && p[len(p)-1] == '\'' {
		p = p[1 : len(p)-1]
	}
	for strings.HasPrefix(p, "/") {
		p = p[1:]
	}
	p = strings.TrimPrefix(p, "~/")
	p = strings.TrimSuffix(p, "/")
	p = strings.TrimSuffix(p, ".git")
	bad := func() (string, error) {
		return "", fmt.Errorf("repository %q: a path such as org/proj", hive.Clean(s, 80))
	}
	if p == "" || len(p) > 200 {
		return bad()
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "" || seg == "." || seg == ".." || strings.HasPrefix(seg, "-") || !gitSegRe.MatchString(seg) || (!glob && strings.Contains(seg, "*")) {
			return bad()
		}
		if strings.Contains(seg, "..") {
			return bad()
		}
	}
	return p, nil
}

// globRe turns a repo or ref glob into a regexp: * stays in one path
// segment, ** crosses them. Case-insensitive when ci.
func globRe(g string, ci bool) *regexp.Regexp {
	var b strings.Builder
	if ci {
		b.WriteString("(?i)")
	}
	b.WriteString("^")
	for i := 0; i < len(g); i++ {
		switch {
		case g[i] == '*' && i+1 < len(g) && g[i+1] == '*':
			b.WriteString(".*")
			i++
		case g[i] == '*':
			b.WriteString("[^/]*")
		default:
			b.WriteString(regexp.QuoteMeta(string(g[i])))
		}
	}
	b.WriteString("$")
	return regexp.MustCompile(b.String())
}

// GlobMatch says whether a repository path matches a repo glob.
func GlobMatch(glob, repo string) bool { return globRe(glob, true).MatchString(repo) }

// Check validates a rule and makes it canonical.
func (r GitRule) Check() (GitRule, error) {
	var err error
	if r.Host, err = NormalizeSSHHost(r.Host); err != nil {
		return r, err
	}
	if r.Port < 0 || r.Port > 65535 {
		return r, fmt.Errorf("port %d", r.Port)
	}
	if r.Port == 22 {
		r.Port = 0
	}
	if r.Repo, err = NormalizeGitRepo(r.Repo, true); err != nil {
		return r, err
	}
	switch r.Mode {
	case "":
		r.Mode = GitRead
	case GitRead, GitWrite:
	default:
		return r, fmt.Errorf("mode %q: read or write", r.Mode)
	}
	if r.Mode == GitRead && (len(r.Refs) > 0 || r.AllowDefaultBranch || r.AllowDelete) {
		return r, errors.New("--refs, --allow-default-branch and --allow-delete are for write rules")
	}
	for _, g := range r.Refs {
		if g == "" || len(g) > 200 || !gitRefGlob.MatchString(g) || strings.Contains(g, "..") || strings.HasPrefix(g, "/") {
			return r, fmt.Errorf("refs glob %q: such as sb/<agent>/*", hive.Clean(g, 60))
		}
	}
	return r, nil
}

// ParseGitSpec reads `host:repo-glob` (as typed in sb access git allow).
func ParseGitSpec(s string) (host, repo string, err error) {
	host, repo, ok := strings.Cut(strings.TrimSpace(s), ":")
	if !ok || host == "" || repo == "" {
		return "", "", fmt.Errorf("%q: use host:repo, such as github.com:org/proj or gitlab.example.org:team/*", hive.Clean(s, 80))
	}
	return host, repo, nil
}

// RefAllowed says whether the rule lets agent update ref (a full name,
// refs/heads/x); deleting says it is a deletion. why is the reason when not.
func (r GitRule) RefAllowed(agent, ref string, deleting bool) (ok bool, why string) {
	if deleting && !r.AllowDelete {
		return false, "deleting " + ref + " is not allowed by the rule (--allow-delete)"
	}
	branch, isBranch := strings.CutPrefix(ref, "refs/heads/")
	if isBranch && !r.AllowDefaultBranch {
		for _, p := range ProtectedBranches {
			if branch == p {
				return false, ref + " is a protected branch (the rule needs --allow-default-branch)"
			}
		}
	}
	if len(r.Refs) == 0 {
		if !isBranch && !strings.HasPrefix(ref, "refs/tags/") {
			return false, ref + " is neither a branch nor a tag"
		}
		return true, ""
	}
	for _, g := range r.Refs {
		g = strings.ReplaceAll(g, "<agent>", agent)
		target := ref
		if !strings.HasPrefix(g, "refs/") {
			if !isBranch {
				continue
			}
			target = branch
		}
		if globRe(g, false).MatchString(target) {
			return true, ""
		}
	}
	return false, ref + " is outside the rule's refs (" + strings.Join(r.Refs, ", ") + ")"
}

// GitPolicy is an agent's rules.
type GitPolicy struct {
	Rules []GitRule `json:"rules,omitempty"`
}

// Match finds the rule that covers host:port/repo and lets the mode through
// (a write rule covers read). The most specific rule that does wins; none:
// ok false and, when a rule covers the repo with less, said in why.
func (p GitPolicy) Match(host string, port int, repo, mode string) (GitRule, bool, string) {
	if port == 0 {
		port = 22
	}
	var best GitRule
	found, readOnly := false, false
	var other []string // ports of rules for this repository on another port
	for _, r := range p.Rules {
		if r.Host != host || !GlobMatch(r.Repo, strings.ToLower(repo)) {
			continue
		}
		if r.port() != port {
			if pp := strconv.Itoa(r.port()); !slices.Contains(other, pp) {
				other = append(other, pp)
			}
			continue
		}
		if mode == GitWrite && r.Mode != GitWrite {
			readOnly = true
			continue
		}
		if !found || (r.Mode == GitWrite && best.Mode != GitWrite) {
			best, found = r, true
		}
	}
	if found {
		return best, true, ""
	}
	if readOnly {
		return GitRule{}, false, "the rules allow only reading " + host + ":" + repo
	}
	if len(other) > 0 {
		return GitRule{}, false, fmt.Sprintf("the agent's rule for %s:%s is for port %s, and this remote uses port %d", host, repo, strings.Join(other, " and "), port)
	}
	return GitRule{}, false, host + ":" + repo + " is not in the agent's git rules"
}

// ---- storage (access.json) ----

// GitRules are agent's explicit rules.
func GitRules(h *hive.Hive, agent string) []GitRule {
	return append([]GitRule{}, LoadAccess(h).Git[agent]...)
}

// AddGitRule adds (or replaces, same host, port and repo) a rule.
func AddGitRule(h *hive.Hive, agent string, r GitRule) (GitRule, error) {
	r, err := r.Check()
	if err != nil {
		return r, err
	}
	defer h.Lock("access")()
	a := LoadAccess(h)
	if a.Git == nil {
		a.Git = map[string][]GitRule{}
	}
	rules := a.Git[agent][:0:0]
	for _, o := range a.Git[agent] {
		if o.Key() != r.Key() {
			rules = append(rules, o)
		}
	}
	a.Git[agent] = append(rules, r)
	h.Log(map[string]any{"kind": "git-rule", "agent": agent, "rule": r.String()})
	return r, SaveAccess(h, a)
}

// RemoveGitRules drops agent's rules for host:repo (port 22) or, with
// spec "", all of them. How many.
func RemoveGitRules(h *hive.Hive, agent, spec string) (int, error) {
	defer h.Lock("access")()
	a := LoadAccess(h)
	var keep []GitRule
	n := 0
	var host, repo string
	if spec != "" {
		var err error
		if host, repo, err = ParseGitSpec(spec); err != nil {
			return 0, err
		}
		if host, err = NormalizeSSHHost(host); err != nil {
			return 0, err
		}
		if repo, err = NormalizeGitRepo(repo, true); err != nil {
			return 0, err
		}
	}
	for _, r := range a.Git[agent] {
		if spec == "" || (r.Host == host && strings.EqualFold(r.Repo, repo)) {
			n++
			continue
		}
		keep = append(keep, r)
	}
	if n == 0 {
		return 0, nil
	}
	if len(keep) == 0 {
		delete(a.Git, agent)
	} else {
		a.Git[agent] = keep
	}
	h.Log(map[string]any{"kind": "git-rule-removed", "agent": agent, "spec": spec, "count": n})
	return n, SaveAccess(h, a)
}

// GitRulePort is the port of a rule typed without one: the port of the
// agent's project remote for that host and repository, else 22. note says
// where it came from, or that a rule for the same repository is kept for
// another port. An error when the remotes use more than one.
func GitRulePort(h *hive.Hive, agent, host, repo string) (port int, note string, err error) {
	if host, err = NormalizeSSHHost(host); err != nil {
		return 0, "", err
	}
	if repo, err = NormalizeGitRepo(repo, true); err != nil {
		return 0, "", err
	}
	var ports []int
	for _, r := range GitDefaultRules(GitCwd(h, agent)) {
		if r.Host == host && GlobMatch(repo, r.Repo) && !slices.Contains(ports, r.port()) {
			ports = append(ports, r.port())
		}
	}
	sort.Ints(ports)
	switch {
	case len(ports) > 1:
		return 0, "", fmt.Errorf("the project's remotes for %s:%s use ports %s: say which with --port", host, repo, joinInts(ports, " and "))
	case len(ports) == 1:
		if ports[0] != 22 {
			note = fmt.Sprintf("port %d, the one of the project's remote for %s:%s", ports[0], host, repo)
		}
		return ports[0], note, nil
	}
	var other []int
	for _, r := range GitRules(h, agent) {
		if r.Host == host && strings.EqualFold(r.Repo, repo) && r.port() != 22 {
			other = append(other, r.port())
		}
	}
	if len(other) > 0 {
		note = fmt.Sprintf("note: %s also has a rule for %s:%s on port %s; this one is for port 22 (--port changes that)", agent, host, repo, joinInts(other, " and "))
	}
	return 22, note, nil
}

func joinInts(n []int, sep string) string {
	s := make([]string, len(n))
	for i, v := range n {
		s[i] = strconv.Itoa(v)
	}
	return strings.Join(s, sep)
}

// RemoveGitRule drops agent's one rule for host:repo (the repository
// glob as the rule has it) on port: 22 is port 22, even beside a rule on
// another port; GitPortUnset, the only port it has a rule on (an error
// when it has several). It never switches git over SSH off.
// left: how many rules agent keeps.
func RemoveGitRule(h *hive.Hive, agent, spec string, port int) (removed GitRule, left int, err error) {
	host, repo, err := ParseGitSpec(spec)
	if err != nil {
		return removed, 0, err
	}
	if host, err = NormalizeSSHHost(host); err != nil {
		return removed, 0, err
	}
	if repo, err = NormalizeGitRepo(repo, true); err != nil {
		return removed, 0, err
	}
	defer h.Lock("access")()
	a := LoadAccess(h)
	var hits []GitRule
	for _, r := range a.Git[agent] {
		if r.Host == host && strings.EqualFold(r.Repo, repo) {
			hits = append(hits, r)
		}
	}
	var ports []int
	for _, r := range hits {
		ports = append(ports, r.port())
	}
	sort.Ints(ports)
	var target *GitRule
	for i, r := range hits {
		if (port == GitPortUnset && len(hits) == 1) || (port != GitPortUnset && r.port() == port) {
			target = &hits[i]
		}
	}
	switch {
	case len(hits) == 0:
		return removed, len(a.Git[agent]), fmt.Errorf("%s has no rule for %s:%s (sb access git rules %s)", agent, host, repo, agent)
	case target == nil && port == GitPortUnset:
		return removed, len(a.Git[agent]), fmt.Errorf("%s has rules for %s:%s on ports %s: say which with --port", agent, host, repo, joinInts(ports, " and "))
	case target == nil:
		return removed, len(a.Git[agent]), fmt.Errorf("%s has no rule for %s:%s on port %d (it has one on port %s)", agent, host, repo, port, joinInts(ports, " and "))
	}
	removed = *target
	var keep []GitRule
	for _, r := range a.Git[agent] {
		if r.Key() != removed.Key() {
			keep = append(keep, r)
		}
	}
	if len(keep) == 0 {
		delete(a.Git, agent)
	} else {
		a.Git[agent] = keep
	}
	h.Log(map[string]any{"kind": "git-rule-removed", "agent": agent, "rule": removed.String(), "left": len(keep)})
	return removed, len(keep), SaveAccess(h, a)
}

// GitPortUnset: no port given (RemoveGitRule). Never a real port.
const GitPortUnset = 0

// GitSSHEnabled: git over SSH is on for agent now.
func GitSSHEnabled(h *hive.Hive, agent string) bool {
	s, err := LoadSpec(h, agent)
	return err == nil && s.Opts.GitSSH
}

// GitSocket is where agent's supervisor serves its git-ssh socket.
func GitSocket(h *hive.Hive, name string) string {
	sum := sha256.Sum256([]byte(filepath.Clean(h.Root) + "\x00git\x00" + name))
	return filepath.Join(hive.RunDir(), "g"+hex.EncodeToString(sum[:7])+".sock")
}

// ---- the default: its project's remotes, read ----

var scpURLRe = regexp.MustCompile(`^(?:([A-Za-z0-9._-]+)@)?([A-Za-z0-9.-]+):(.+)$`)

// ParseRemoteURL reads a git remote URL into host, port and repo path
// (scp-like git@host:org/proj.git, ssh://, git+ssh://, https://). ok false
// for local paths and what it cannot read.
func ParseRemoteURL(u string) (host string, port int, repo string, ok bool) {
	u = strings.TrimSpace(u)
	var raw string
	switch {
	case strings.Contains(u, "://"):
		pu, err := url.Parse(u)
		if err != nil || pu.Hostname() == "" {
			return
		}
		switch pu.Scheme {
		case "ssh", "git+ssh", "ssh+git":
			if p := pu.Port(); p != "" {
				port, _ = strconv.Atoi(p)
			}
		case "https", "http":
		default:
			return
		}
		host, raw = pu.Hostname(), pu.Path
	default:
		m := scpURLRe.FindStringSubmatch(u)
		if m == nil || strings.HasPrefix(u, "/") || strings.HasPrefix(u, ".") {
			return
		}
		host, raw = m[2], m[3]
	}
	h, err := NormalizeSSHHost(host)
	if err != nil {
		return
	}
	repo, err = NormalizeGitRepo(raw, false)
	if err != nil {
		return
	}
	return h, port, repo, true
}

// GitSeedRemotes gives an agent without rules read rules for its project's
// remotes, as they are now. It runs when the human switches git over SSH
// on: the rules are kept with the office's, never read again from the
// project's .git/config, which the agent can edit (a remote it adds there
// opens nothing).
func GitSeedRemotes(h *hive.Hive, agent string) ([]GitRule, error) {
	if len(GitRules(h, agent)) > 0 {
		return nil, nil
	}
	defs := GitDefaultRules(GitCwd(h, agent))
	if len(defs) == 0 {
		return nil, nil
	}
	return defs, SetGitRules(h, agent, defs)
}

// GitSetRemotes gives agent rules for its project's remotes in mode (read
// or write; what God's Git power grants). A remote without a rule gets one;
// a read rule becomes a write one with the office's default protections
// (main and master are not pushed, nothing is deleted); a write rule kept
// as it is for write, made read for read. The remotes of the office's
// other project folders (Office.ProjectDirs: the backend beside the
// frontend) get read rules where it has none. Its other rules are not
// touched.
func GitSetRemotes(h *hive.Hive, agent, mode string) ([]GitRule, error) {
	if mode != GitRead && mode != GitWrite {
		return nil, fmt.Errorf("git %q: read or write", hive.Clean(mode, 20))
	}
	have := map[string]GitRule{}
	for _, r := range GitRules(h, agent) {
		have[r.Key()] = r
	}
	var set []GitRule
	for _, r := range GitDefaultRules(GitCwd(h, agent)) {
		if old, ok := have[r.Key()]; ok && old.Mode == mode {
			continue
		}
		r.Mode = mode
		nr, err := AddGitRule(h, agent, r)
		if err != nil {
			return set, err
		}
		set = append(set, nr)
		have[nr.Key()] = nr
	}
	for _, dir := range h.Office().ProjectDirs() {
		for _, r := range GitDefaultRules(dir) {
			if _, ok := have[r.Key()]; ok {
				continue // its own remote, or a rule the human set
			}
			nr, err := AddGitRule(h, agent, r) // read
			if err != nil {
				return set, err
			}
			set = append(set, nr)
			have[nr.Key()] = nr
		}
	}
	return set, nil
}

// GitDefaultRules are read rules for the remotes of the repository at cwd:
// what GitSeedRemotes and the edit form suggest, never applied on their own.
func GitDefaultRules(cwd string) []GitRule {
	if cwd == "" {
		return nil
	}
	out, err := exec.Command("git", "-C", cwd, "config", "--get-regexp", `^remote\..*\.(push)?url$`).Output()
	if err != nil {
		return nil
	}
	var rules []GitRule
	seen := map[string]bool{}
	for _, line := range strings.Split(string(out), "\n") {
		_, v, ok := strings.Cut(strings.TrimSpace(line), " ")
		if !ok {
			continue
		}
		host, port, repo, ok := ParseRemoteURL(v)
		if !ok {
			continue
		}
		r := GitRule{Host: host, Port: port, Repo: repo, Mode: GitRead}
		if r, err = r.Check(); err == nil && !seen[r.Key()] {
			seen[r.Key()] = true
			rules = append(rules, r)
		}
	}
	sort.Slice(rules, func(i, j int) bool { return rules[i].Key() < rules[j].Key() })
	return rules
}

// GitEffective: the default rules plus agent's own (which win on a tie).
func GitEffective(h *hive.Hive, agent string, defaults []GitRule) GitPolicy {
	return GitPolicy{Rules: append(append([]GitRule{}, defaults...), GitRules(h, agent)...)}
}

// ---- one-time approvals (an answer "once" to a git question) ----

type gitGrant struct {
	At time.Time `json:"at"`
	// Always: an "always" to a write question. The push it lets through
	// leaves a rule for the branches it updates (GitRuleFromPush); only
	// GitAlwaysSpend spends it.
	Always bool `json:"always,omitempty"`
}

func gitGrantsPath(h *hive.Hive) string { return filepath.Join(SecretsDir(h), "git-grants.json") }

func gitGrantKey(agent, host string, port int, repo, mode string) string {
	return fmt.Sprintf("%s|%s|%d|%s|%s", agent, host, port, strings.ToLower(repo), mode)
}

// GitOnceSpend uses up a one-time approval; false when there is none. A
// write one also covers the read of the same repository.
func GitOnceSpend(h *hive.Hive, agent, host string, port int, repo, mode string) bool {
	if port == 0 {
		port = 22
	}
	defer h.Lock("git-grants")()
	all := map[string]gitGrant{}
	readSecretJSON(gitGrantsPath(h), &all)
	modes := []string{mode}
	if mode == GitRead {
		modes = append(modes, GitWrite)
	}
	for _, m := range modes {
		k := gitGrantKey(agent, host, port, repo, m)
		if g, ok := all[k]; ok && !g.Always {
			delete(all, k)
			return writeSecret(gitGrantsPath(h), all) == nil
		}
	}
	return false
}

func grantGitOnce(h *hive.Hive, agent, host string, port int, repo, mode string) error {
	return grantGit(h, agent, host, port, repo, mode, false)
}

// GitAlwaysGrant leaves (again) an "always" write approval for the next
// push: a git-lfs-authenticate before it does not use it up.
func GitAlwaysGrant(h *hive.Hive, agent, host string, port int, repo string) error {
	return grantGit(h, agent, host, port, repo, GitWrite, true)
}

func grantGit(h *hive.Hive, agent, host string, port int, repo, mode string, always bool) error {
	if port == 0 {
		port = 22
	}
	defer h.Lock("git-grants")()
	all := map[string]gitGrant{}
	readSecretJSON(gitGrantsPath(h), &all)
	all[gitGrantKey(agent, host, port, repo, mode)] = gitGrant{At: time.Now().UTC(), Always: always}
	return writeSecret(gitGrantsPath(h), all)
}

// GitAlwaysSpend uses up an "always" write approval; false when there is
// none. The push it lets through then calls GitRuleFromPush.
func GitAlwaysSpend(h *hive.Hive, agent, host string, port int, repo string) bool {
	if port == 0 {
		port = 22
	}
	defer h.Lock("git-grants")()
	all := map[string]gitGrant{}
	readSecretJSON(gitGrantsPath(h), &all)
	k := gitGrantKey(agent, host, port, repo, GitWrite)
	if g, ok := all[k]; ok && g.Always {
		delete(all, k)
		return writeSecret(gitGrantsPath(h), all) == nil
	}
	return false
}

// GitRefsOf are the refs globs a push of refs (full names) asks for: a
// branch by its name, sb/<agent>/… as sb/<agent>/* (the office's pattern
// for an agent's branches), a tag or another ref by its full name.
// Protected branches (main, master) never: skipped lists them.
func GitRefsOf(agent string, refs []string) (globs, skipped []string) {
	add := func(g string) {
		if !slices.Contains(globs, g) {
			globs = append(globs, g)
		}
	}
	for _, ref := range refs {
		b, isBranch := strings.CutPrefix(ref, "refs/heads/")
		switch {
		case !isBranch:
			add(ref)
		case slices.Contains(ProtectedBranches, b):
			if !slices.Contains(skipped, b) {
				skipped = append(skipped, b)
			}
		case strings.HasPrefix(b, "sb/"+agent+"/"):
			add("sb/<agent>/*")
		default:
			add(b)
		}
	}
	return globs, skipped
}

// GitRuleFromPush keeps the rule an "always" approval asked for: write on
// exactly host:repo, for the refs the push updated (GitRefsOf), added to
// the refs of a write rule already there. Never a rule without refs (any
// branch): with nothing to keep (only main or master) no rule is made.
func GitRuleFromPush(h *hive.Hive, agent, host string, port int, repo string, refs []string) (GitRule, []string, error) {
	globs, skipped := GitRefsOf(agent, refs)
	if len(globs) == 0 {
		return GitRule{}, skipped, nil
	}
	r := GitRule{Host: host, Port: port, Repo: repo, Mode: GitWrite, Refs: globs}
	if c, err := r.Check(); err == nil {
		for _, o := range GitRules(h, agent) {
			if o.Key() == c.Key() && o.Mode == GitWrite && len(o.Refs) > 0 {
				o.Refs = append(o.Refs, slices.DeleteFunc(globs, func(g string) bool { return slices.Contains(o.Refs, g) })...)
				r = o
			}
		}
	}
	nr, err := AddGitRule(h, agent, r)
	return nr, skipped, err
}

// FileGitAsk asks the human whether agent may use host:repo in mode
// (Host: the host, Why: the repository, Key: the mode, Fingerprint: the port).
func FileGitAsk(h *hive.Hive, agent, host string, port int, repo, mode string) (RunnerAsk, error) {
	return FileRunnerAsk(h, RunnerAsk{Kind: "git", Agent: agent, Host: host, Why: repo, Key: mode, Fingerprint: strconv.Itoa(port),
		Runner: Runner{Name: "git:" + host + ":" + repo, Command: "git over SSH (" + mode + ") to " + GitTarget(host, port, repo)}})
}

// GitTarget is host:repo (host:port/repo off port 22), for messages.
func GitTarget(host string, port int, repo string) string {
	if port != 0 && port != 22 {
		return fmt.Sprintf("%s:%d/%s", host, port, repo)
	}
	return host + ":" + repo
}

// answerGit is AnswerRun for a git question: always adds a rule for the
// exact repository (a write one, at the push, for the branches it updates:
// never main or master, never any branch), once a single use.
func answerGit(h *hive.Hive, a RunnerAsk, allow, always bool) error {
	host, repo := a.Host, a.Why
	port, _ := strconv.Atoi(a.Fingerprint)
	if allow {
		var err error
		switch {
		case always && a.Key == GitWrite:
			// The refs are not known yet (git sends them once connected):
			// the push this lets through leaves the rule, for its branches.
			err = GitAlwaysGrant(h, a.Agent, host, port, repo)
		case always:
			_, err = AddGitRule(h, a.Agent, GitRule{Host: host, Port: port, Repo: repo, Mode: a.Key})
		default:
			err = grantGitOnce(h, a.Agent, host, port, repo, a.Key)
		}
		if err != nil {
			return err
		}
	}
	target := GitTarget(host, port, repo)
	p, _ := askFile(h, a.ID, ".answer")
	if err := writeSecret(p, RunnerAnswer{Allow: allow, Always: always, At: time.Now().UTC()}); err != nil {
		return err
	}
	h.Log(map[string]any{"kind": "git-answer", "agent": a.Agent, "target": target, "mode": a.Key, "allow": allow, "always": always})
	if st, err := os.Lstat(strings.TrimSuffix(p, ".answer") + ".wait"); err == nil && time.Since(st.ModTime()) < 5*time.Second {
		return nil // the gateway still waits: it goes on (or refuses) itself
	}
	CloseRunnerAsk(h, a.ID)
	if allow {
		msg := "The human approved git (" + a.Key + ") over SSH for " + target + ". Run the git command again."
		if always && a.Key == GitWrite {
			msg += " Your next push there leaves a rule for the branches it updates (main and master stay protected)."
		}
		informSystem(h, a.Agent, "[git] "+target+" approved", msg)
	} else {
		informSystem(h, a.Agent, "[git] "+target+" declined", "The human declined git over SSH for "+target+". Do not try again; say what you needed it for.")
	}
	return nil
}

// GitSSHEnv adds to an agent's environment what git over SSH needs: git's
// ssh is `sb git-ssh` (never probed: GIT_SSH_VARIANT), which finds the
// supervisor's socket. GIT_SSH_COMMAND alone is not enough: Claude Code's
// native sandbox replaces it in its shell with its own `ssh -o
// ProxyCommand=…`, which never reaches the office. So shimDir (GitSSHShim),
// with an `ssh` that is `sb git-ssh`, goes first in PATH, which the CLI
// keeps: whichever GIT_SSH_COMMAND git sees, its `ssh` is the office's.
func GitSSHEnv(env []string, sbBin, sock, shimDir string) []string {
	env = append(env,
		"GIT_SSH_COMMAND="+shellQuote(sbBin)+" git-ssh",
		"GIT_SSH_VARIANT=ssh",
		"SB_GITSSH_SOCK="+sock,
	)
	if shimDir == "" {
		return env
	}
	path := ""
	out := env[:0:0]
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok {
			path = v // the last one is the one the CLI gets
			continue
		}
		out = append(out, kv)
	}
	if path == "" {
		path = os.Getenv("PATH")
	}
	if path == "" {
		return append(out, "PATH="+shimDir)
	}
	return append(out, "PATH="+shimDir+string(os.PathListSeparator)+path)
}

// GitSSHShimDir is the folder of agent's `ssh` shim, next to its git-ssh
// socket in the run folder: readable in its sandbox, never writable.
func GitSSHShimDir(h *hive.Hive, name string) string {
	return strings.TrimSuffix(GitSocket(h, name), ".sock") + ".bin"
}

// GitSSHShim writes dir/ssh, a script that runs `sb git-ssh` as ssh (with
// AsSSHFlag: the sandbox's own transport options are dropped).
//
// sock, the agent's gateway, is written into it as the default of
// SB_GITSSH_SOCK: a shell that drops the variable (a sandbox's own ssh
// wrapper) still reaches the office, instead of git being told git over
// SSH is off.
func GitSSHShim(sbBin, dir, sock string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	_ = os.Chmod(dir, 0o700)
	script := "#!/bin/sh\n# sb: git over SSH through the office (sb access git). Not a real ssh.\n"
	if sock != "" {
		script += `[ -n "$SB_GITSSH_SOCK" ] || SB_GITSSH_SOCK=` + shellQuote(sock) + "\nexport SB_GITSSH_SOCK\n"
	}
	script += "exec " + shellQuote(sbBin) + " git-ssh " + GitSSHAsSSHFlag + ` "$@"` + "\n"
	tmp := filepath.Join(dir, ".ssh.tmp")
	if err := os.WriteFile(tmp, []byte(script), 0o700); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0o700); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, "ssh"))
}

// GitSSHAsSSHFlag is connect.AsSSHFlag (office cannot import connect).
const GitSSHAsSSHFlag = "--as-ssh"

// WithoutSSHAgent drops SSH_AUTH_SOCK from an environment: an agent on git
// over SSH never gets an ssh-agent.
func WithoutSSHAgent(env []string) []string {
	var out []string
	for _, kv := range env {
		if !strings.HasPrefix(kv, "SSH_AUTH_SOCK=") {
			out = append(out, kv)
		}
	}
	return out
}

// GitCwd is where agent's repository is (its launch spec).
func GitCwd(h *hive.Hive, agent string) string {
	s, err := LoadSpec(h, agent)
	if err != nil {
		return ""
	}
	return orDefault(s.Cwd, s.Opts.Cwd)
}
