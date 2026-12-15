package office

// The environment vault (the app's envVault.ts): secrets agents can USE
// but never SEE.
//
//   plain   NODE_ENV=development: env.go, in every agent's environment.
//   secret  STRIPE_KEY: its value in secrets/<office>/vault-values.json
//           (0600, hidden from every agent with the rest of secrets/),
//           written once by the human, never shown again.
//   op      DATABASE_URL = op://Vault/Item/field: a 1Password reference,
//           read with `op` at the moment it is used; nothing kept.
//   env     CI_TOKEN = env:CI_TOKEN: read from the environment of the
//           office's gateway (the human's shell) at the moment it is
//           used; nothing kept.
//
// Secret and op values never enter an agent's environment (AgentEnv reads
// env.json only), files, prompt or output. An agent uses them through a
// RUNNER: a command the human defined, with the secrets it gets. The agent
// asks for it by name (MCP runner_run); the office's gateway, outside every
// sandbox, runs it in the agent's folder, inside a sandbox like the
// agent's own, with the secrets in that process's environment only, and
// returns its output with every secret masked (connect/runners.go). It
// cannot change the command, add arguments or read the environment.
//
// The human's answers (a run to approve, a runner an agent proposes) are
// files in secrets/<office>/runner-asks/: no agent can read or write them.

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/policy"
)

// SecretVar is one secret or 1Password variable. Never its value.
type SecretVar struct {
	Name    string    `json:"name"`
	Kind    string    `json:"kind"`          // secret | op | env
	Ref     string    `json:"ref,omitempty"` // op: the op:// reference, env: env:NAME (neither is secret)
	Agents  []string  `json:"agents,omitempty"`
	Note    string    `json:"note,omitempty"`
	Changed time.Time `json:"changed"`
}

// For: may agent use it?
func (v SecretVar) For(agent string) bool {
	return len(v.Agents) == 0 || slices.Contains(v.Agents, agent)
}

// Approval modes of a runner.
const (
	ApproveAlways   = "always"
	ApproveOnChange = "on-change"
	ApproveNever    = "never"
)

// Runner is a command the human defined.
type Runner struct {
	Name        string   `json:"name"`
	Command     string   `json:"command"`
	Description string   `json:"description,omitempty"`
	Secrets     []string `json:"secrets,omitempty"`
	Approval    string   `json:"approval"`
	TimeoutSec  int      `json:"timeout_sec,omitempty"`
	// Disabled: the human switched it off; nobody runs it (not even the
	// human) until it is switched on. Not part of Def: switching it back
	// on keeps what was approved.
	Disabled bool `json:"disabled,omitempty"`
}

// Timeout is the runner's limit (default 10 minutes, at most an hour).
func (r Runner) Timeout() time.Duration {
	s := r.TimeoutSec
	if s <= 0 {
		s = 600
	}
	return time.Duration(min(s, 3600)) * time.Second
}

// Def identifies what the human approved: a changed command or set of
// secrets is asked about again.
func (r Runner) Def() string {
	s := append([]string{}, r.Secrets...)
	sort.Strings(s)
	sum := sha256.Sum256([]byte(r.Command + "\x00" + strings.Join(s, ",")))
	return hex.EncodeToString(sum[:8])
}

var (
	runnerNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,39}$`)
	opRefRe      = regexp.MustCompile(`^op://[^\s/][^\s]*/[^\s]+/[^\s]+$`)
)

func vaultPath(h *hive.Hive) string       { return filepath.Join(SecretsDir(h), "vault.json") }
func vaultValuesPath(h *hive.Hive) string { return filepath.Join(SecretsDir(h), "vault-values.json") }
func runnersPath(h *hive.Hive) string     { return filepath.Join(SecretsDir(h), "runners.json") }
func grantsPath(h *hive.Hive) string      { return filepath.Join(SecretsDir(h), "runner-grants.json") }
func runnerAsksDir(h *hive.Hive) string   { return filepath.Join(SecretsDir(h), "runner-asks") }

// VaultFiles: where the vault keeps its state (tests, e2e).
func VaultFiles(h *hive.Hive) []string {
	return []string{vaultPath(h), vaultValuesPath(h), runnersPath(h), grantsPath(h)}
}

// readSecretJSON reads a secret-store file without following a link.
func readSecretJSON(p string, v any) {
	f, err := os.OpenFile(p, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return
	}
	defer f.Close()
	_ = json.NewDecoder(f).Decode(v)
}

// LoadSecrets lists the secret and 1Password variables, by name.
func LoadSecrets(h *hive.Hive) []SecretVar {
	var vs []SecretVar
	readSecretJSON(vaultPath(h), &vs)
	sort.Slice(vs, func(i, j int) bool { return vs[i].Name < vs[j].Name })
	return vs
}

// SecretByName finds one.
func SecretByName(h *hive.Hive, name string) (SecretVar, bool) {
	for _, v := range LoadSecrets(h) {
		if v.Name == name {
			return v, true
		}
	}
	return SecretVar{}, false
}

func loadValues(h *hive.Hive) map[string]string {
	m := map[string]string{}
	readSecretJSON(vaultValuesPath(h), &m)
	return m
}

// HasSecretValue: a secret variable's value is stored.
func HasSecretValue(h *hive.Hive, name string) bool { return loadValues(h)[name] != "" }

// SecretValue is a stored secret's value: for the gateway that runs a
// runner and for masking. Never shown, never given to an agent.
func SecretValue(h *hive.Hive, name string) string { return loadValues(h)[name] }

func checkVarName(h *hive.Hive, name string, agents []string) error {
	if !envNameRe.MatchString(name) {
		return fmt.Errorf("%q: letters, digits and _, not starting with a digit", hive.Clean(name, 40))
	}
	if reservedEnv(name) {
		return fmt.Errorf("%s is sb's or the system's: not settable", name)
	}
	for _, a := range agents {
		if !hive.NameRe.MatchString(a) {
			return fmt.Errorf("bad agent name %q", hive.Clean(a, 40))
		}
	}
	return nil
}

// SetSecret stores a secret variable. value empty keeps the stored one
// (to change who may use it); a new secret needs one.
func SetSecret(h *hive.Hive, name, value string, agents []string, note string) error {
	if err := checkVarName(h, name, agents); err != nil {
		return err
	}
	if slices.ContainsFunc(LoadEnv(h), func(v EnvVar) bool { return v.Name == name }) {
		return fmt.Errorf("%s is a plain variable: remove it first (sb env unset %s)", name, name)
	}
	value = strings.TrimRight(value, "\r\n")
	if strings.ContainsRune(value, 0) || len(value) > 64<<10 {
		return errors.New("the value is too long or not text")
	}
	vals := loadValues(h)
	if value == "" && vals[name] == "" {
		return errors.New("give the secret's value")
	}
	if value != "" {
		vals[name] = value
		if err := writeSecret(vaultValuesPath(h), vals); err != nil {
			return err
		}
	}
	return putSecretVar(h, SecretVar{Name: name, Kind: "secret", Agents: agents, Note: hive.Clean(note, 200), Changed: time.Now().UTC()})
}

// SetOpSecret stores a 1Password reference (read when used, never kept).
func SetOpSecret(h *hive.Hive, name, ref string, agents []string, note string) error {
	if err := checkVarName(h, name, agents); err != nil {
		return err
	}
	if slices.ContainsFunc(LoadEnv(h), func(v EnvVar) bool { return v.Name == name }) {
		return fmt.Errorf("%s is a plain variable: remove it first (sb env unset %s)", name, name)
	}
	ref = strings.TrimSpace(ref)
	if !opRefRe.MatchString(ref) {
		return errors.New("a 1Password reference looks like op://Vault/Item/field")
	}
	if err := dropValue(h, name); err != nil {
		return err
	}
	return putSecretVar(h, SecretVar{Name: name, Kind: "op", Ref: ref, Agents: agents, Note: hive.Clean(note, 200), Changed: time.Now().UTC()})
}

func putSecretVar(h *hive.Hive, v SecretVar) error {
	vs := slices.DeleteFunc(LoadSecrets(h), func(x SecretVar) bool { return x.Name == v.Name })
	return writeSecret(vaultPath(h), append(vs, v))
}

func dropValue(h *hive.Hive, name string) error {
	vals := loadValues(h)
	if _, ok := vals[name]; !ok {
		return nil
	}
	delete(vals, name)
	return writeSecret(vaultValuesPath(h), vals)
}

// RemoveSecret forgets a variable and its value. A runner that used it
// stops working until it is set again.
func RemoveSecret(h *hive.Hive, name string) error {
	if _, ok := SecretByName(h, name); !ok {
		return fmt.Errorf("no secret named %s", hive.Clean(name, 40))
	}
	if err := dropValue(h, name); err != nil {
		return err
	}
	vs := slices.DeleteFunc(LoadSecrets(h), func(x SecretVar) bool { return x.Name == name })
	return writeSecret(vaultPath(h), vs)
}

// ---- runners ----

// LoadRunners lists the office's runners, by name.
func LoadRunners(h *hive.Hive) []Runner {
	var rs []Runner
	readSecretJSON(runnersPath(h), &rs)
	sort.Slice(rs, func(i, j int) bool { return rs[i].Name < rs[j].Name })
	return rs
}

// RunnerByName finds one.
func RunnerByName(h *hive.Hive, name string) (Runner, bool) {
	for _, r := range LoadRunners(h) {
		if r.Name == name {
			return r, true
		}
	}
	return Runner{}, false
}

// checkRunner validates a runner (secrets must exist unless missingOK).
func checkRunner(h *hive.Hive, r *Runner, missingOK bool) error {
	r.Name, r.Command = strings.TrimSpace(r.Name), strings.TrimSpace(r.Command)
	if !runnerNameRe.MatchString(r.Name) {
		return fmt.Errorf("runner name %q: lowercase letters, digits, - and _ (up to 40)", hive.Clean(r.Name, 40))
	}
	if r.Command == "" || len(r.Command) > 1000 || strings.ContainsRune(r.Command, 0) {
		return errors.New("give the runner a command (up to 1000 characters)")
	}
	switch r.Approval {
	case "":
		r.Approval = ApproveOnChange
	case ApproveAlways, ApproveOnChange, ApproveNever:
	default:
		return fmt.Errorf("approval is always, on-change or never (not %q)", hive.Clean(r.Approval, 20))
	}
	if r.TimeoutSec < 0 || r.TimeoutSec > 3600 {
		return errors.New("timeout is 1 to 3600 seconds")
	}
	r.Description = hive.Clean(r.Description, 200)
	var secrets []string
	for _, s := range r.Secrets {
		if s = strings.TrimSpace(s); s == "" || slices.Contains(secrets, s) {
			continue
		}
		if !envNameRe.MatchString(s) {
			return fmt.Errorf("secret name %q: letters, digits and _", hive.Clean(s, 40))
		}
		if _, ok := SecretByName(h, s); !ok && !missingOK {
			if slices.ContainsFunc(LoadEnv(h), func(v EnvVar) bool { return v.Name == s }) {
				return fmt.Errorf("%s is a plain variable, not a secret", s)
			}
			return fmt.Errorf("no secret named %s (sb secret set %s)", s, s)
		}
		secrets = append(secrets, s)
	}
	r.Secrets = secrets
	return nil
}

// SetRunner adds or replaces a runner.
func SetRunner(h *hive.Hive, r Runner) error {
	if err := checkRunner(h, &r, false); err != nil {
		return err
	}
	rs := slices.DeleteFunc(LoadRunners(h), func(x Runner) bool { return x.Name == r.Name })
	return writeSecret(runnersPath(h), append(rs, r))
}

// RemoveRunner deletes one (and what was approved for it).
func RemoveRunner(h *hive.Hive, name string) error {
	rs := LoadRunners(h)
	n := len(rs)
	rs = slices.DeleteFunc(rs, func(x Runner) bool { return x.Name == name })
	if len(rs) == n {
		return fmt.Errorf("no runner named %s", hive.Clean(name, 40))
	}
	if err := writeSecret(runnersPath(h), rs); err != nil {
		return err
	}
	g := loadGrants(h)
	for k := range g {
		if strings.HasSuffix(k, "|"+name) {
			delete(g, k)
		}
	}
	return writeSecret(grantsPath(h), g)
}

// RunnerUsable: every secret the runner needs exists and agent may use it
// ("" = the human: all of them). The error names what is missing.
func RunnerUsable(h *hive.Hive, r Runner, agent string) error {
	if RunnersLocked(h) {
		return errors.New("the human locked every runner of this office")
	}
	if r.Disabled {
		return errors.New("the human switched it off")
	}
	if agent != "" {
		if why := policy.RunnerOK(h, agent, r.Name); why != "" {
			return errors.New(why + " (sensitivity policy)")
		}
	}
	for _, s := range r.Secrets {
		v, ok := SecretByName(h, s)
		switch {
		case !ok:
			return fmt.Errorf("its secret %s is not set", s)
		case agent != "" && !v.For(agent):
			return fmt.Errorf("its secret %s is not for %s", s, agent)
		case agent != "" && policy.SecretOK(h, agent, s) != "":
			return fmt.Errorf("its secret %s: %s (sensitivity policy)", s, policy.SecretOK(h, agent, s))
		case v.Kind == "secret" && !HasSecretValue(h, s):
			return fmt.Errorf("its secret %s has no value", s)
		}
	}
	return nil
}

// ---- approvals ----

// runnerGrant is what the human allowed for one agent and runner.
type runnerGrant struct {
	Def         string `json:"def"`         // the runner as approved
	Fingerprint string `json:"fingerprint"` // the folder as approved
	Always      bool   `json:"always,omitempty"`
	Once        bool   `json:"once,omitempty"` // one run left (approval always)
}

func loadGrants(h *hive.Hive) map[string]runnerGrant {
	g := map[string]runnerGrant{}
	readSecretJSON(grantsPath(h), &g)
	return g
}

func grantKey(agent, runner string) string { return agent + "|" + runner }

// RunAllowed says whether agent may run r now, the folder being in state
// fp, without asking (and spends a one-run approval).
func RunAllowed(h *hive.Hive, r Runner, agent, fp string) bool {
	if r.Approval == ApproveNever {
		return true
	}
	g, ok := loadGrants(h)[grantKey(agent, r.Name)]
	if !ok || g.Def != r.Def() {
		return false
	}
	if g.Always {
		return true
	}
	if g.Fingerprint != fp {
		return false
	}
	if r.Approval == ApproveOnChange {
		return true
	}
	if !g.Once { // approval always: one run per answer
		return false
	}
	all := loadGrants(h)
	g.Once = false
	all[grantKey(agent, r.Name)] = g
	return writeSecret(grantsPath(h), all) == nil
}

// grantRun records the human's yes.
func grantRun(h *hive.Hive, agent string, r Runner, fp string, always bool) error {
	g := loadGrants(h)
	g[grantKey(agent, r.Name)] = runnerGrant{Def: r.Def(), Fingerprint: fp, Always: always, Once: true}
	return writeSecret(grantsPath(h), g)
}

// RunnerAsk is a question for the human: a run to approve or a runner an
// agent proposes.
type RunnerAsk struct {
	ID          string    `json:"id"`
	Kind        string    `json:"kind"` // run | propose | ssh (officeaccess.go) | git (gitssh.go) | docker (dockeraccess.go)
	Agent       string    `json:"agent"`
	Runner      Runner    `json:"runner"`
	Fingerprint string    `json:"fingerprint,omitempty"`
	Changed     bool      `json:"changed,omitempty"` // run: the folder changed since the last yes
	Why         string    `json:"why,omitempty"`
	Missing     []string  `json:"missing,omitempty"` // propose: secrets that do not exist yet
	Cwd         string    `json:"cwd,omitempty"`
	Host        string    `json:"host,omitempty"` // ssh: the host to sign in to; docker: the image (or "build")
	Key         string    `json:"key,omitempty"`  // ssh: the key's SHA256 fingerprint; docker: run or build
	At          time.Time `json:"at"`
}

// RunnerAnswer is the human's.
type RunnerAnswer struct {
	Allow  bool      `json:"allow"`
	Always bool      `json:"always,omitempty"`
	At     time.Time `json:"at"`
}

func askFile(h *hive.Hive, id, ext string) (string, error) {
	if !strings.HasPrefix(id, "run-") || len(id) != 16 || strings.ContainsAny(id, `/\.`) {
		return "", fmt.Errorf("no request %q", hive.Clean(id, 40))
	}
	return filepath.Join(runnerAsksDir(h), id+ext), nil
}

// FileRunnerAsk files a question, or returns the same one still waiting.
func FileRunnerAsk(h *hive.Hive, a RunnerAsk) (RunnerAsk, error) {
	for _, w := range RunnerAsks(h) {
		if w.Kind == a.Kind && w.Agent == a.Agent && w.Runner.Name == a.Runner.Name &&
			(a.Kind == "propose" || w.Fingerprint == a.Fingerprint && w.Runner.Def() == a.Runner.Def()) {
			return w, nil
		}
	}
	if a.Kind == "propose" && len(proposalsOf(h, a.Agent)) >= 5 {
		return a, errors.New("you have 5 proposals waiting for the human already")
	}
	var id [6]byte
	_, _ = rand.Read(id[:])
	a.ID, a.At = "run-"+hex.EncodeToString(id[:]), time.Now().UTC()
	p, _ := askFile(h, a.ID, ".json")
	if err := writeSecret(p, a); err != nil {
		return a, err
	}
	return a, nil
}

func proposalsOf(h *hive.Hive, agent string) []RunnerAsk {
	var out []RunnerAsk
	for _, a := range RunnerAsks(h) {
		if a.Kind == "propose" && a.Agent == agent {
			out = append(out, a)
		}
	}
	return out
}

// RunnerAsks are the questions not answered yet, oldest first. A run
// question older than a day is dropped (the agent asks again).
func RunnerAsks(h *hive.Hive) []RunnerAsk {
	fs, _ := filepath.Glob(filepath.Join(runnerAsksDir(h), "run-*.json"))
	var out []RunnerAsk
	for _, f := range fs {
		var a RunnerAsk
		readSecretJSON(f, &a)
		if a.ID+".json" != filepath.Base(f) {
			continue
		}
		if _, err := os.Lstat(strings.TrimSuffix(f, ".json") + ".answer"); err == nil {
			continue
		}
		if a.Kind != "propose" && time.Since(a.At) > 24*time.Hour {
			_ = os.Remove(f)
			continue
		}
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].At.Before(out[j].At) })
	return out
}

// RunnerAskByID finds a waiting question.
func RunnerAskByID(h *hive.Hive, id string) (RunnerAsk, bool) {
	for _, a := range RunnerAsks(h) {
		if a.ID == id {
			return a, true
		}
	}
	return RunnerAsk{}, false
}

// RunnerAnswerOf is the human's answer to a question (false: none yet).
func RunnerAnswerOf(h *hive.Hive, id string) (RunnerAnswer, bool) {
	p, err := askFile(h, id, ".answer")
	if err != nil {
		return RunnerAnswer{}, false
	}
	var a RunnerAnswer
	if _, err := os.Lstat(p); err != nil {
		return a, false
	}
	readSecretJSON(p, &a)
	return a, true
}

// WaitRunnerAnswer is the gateway waiting for the human's answer to a run
// question, up to wait: the answer, or false. While it waits, a .wait file
// tells AnswerRun that the agent gets the result from here.
func WaitRunnerAnswer(h *hive.Hive, id string, wait time.Duration) (RunnerAnswer, bool) {
	p, err := askFile(h, id, ".wait")
	if err != nil {
		return RunnerAnswer{}, false
	}
	end := time.Now().Add(wait)
	for time.Now().Before(end) {
		now := time.Now()
		if f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|syscall.O_NOFOLLOW, 0o600); err == nil {
			f.Close()
			_ = os.Chtimes(p, now, now)
		}
		if a, ok := RunnerAnswerOf(h, id); ok {
			_ = os.Remove(p)
			CloseRunnerAsk(h, id)
			return a, true
		}
		time.Sleep(askEvery)
	}
	_ = os.Remove(p)
	if a, ok := RunnerAnswerOf(h, id); ok { // answered just now
		CloseRunnerAsk(h, id)
		return a, true
	}
	return RunnerAnswer{}, false
}

// CloseRunnerAsk removes a question and its answer.
func CloseRunnerAsk(h *hive.Hive, id string) {
	for _, ext := range []string{".json", ".answer", ".wait"} {
		if p, err := askFile(h, id, ext); err == nil {
			_ = os.Remove(p)
		}
	}
}

// AnswerRun is the human's answer to a run question: yes records the
// approval (once, or always for this agent until the runner changes), and
// the agent hears of it either way.
func AnswerRun(h *hive.Hive, id string, allow, always bool) error {
	a, ok := RunnerAskByID(h, id)
	if ok && a.Kind == "ssh" {
		return answerSSH(h, a, allow, always)
	}
	if ok && a.Kind == "git" {
		return answerGit(h, a, allow, always)
	}
	if ok && a.Kind == "docker" {
		return answerDocker(h, a, allow, always)
	}
	if !ok || a.Kind != "run" {
		return fmt.Errorf("no run waiting with id %s", hive.Clean(id, 40))
	}
	r, ok := RunnerByName(h, a.Runner.Name)
	if !ok || r.Def() != a.Runner.Def() {
		CloseRunnerAsk(h, id)
		return errors.New("that runner was changed or removed since: nothing approved")
	}
	if allow {
		if err := grantRun(h, a.Agent, r, a.Fingerprint, always); err != nil {
			return err
		}
	}
	p, _ := askFile(h, id, ".answer")
	if err := writeSecret(p, RunnerAnswer{Allow: allow, Always: always, At: time.Now().UTC()}); err != nil {
		return err
	}
	h.Log(map[string]any{"kind": "runner-answer", "agent": a.Agent, "runner": r.Name, "allow": allow, "always": always})
	// The gateway may still be waiting for it: then it runs (or refuses)
	// and answers the agent itself. Otherwise the agent is told.
	if st, err := os.Lstat(strings.TrimSuffix(p, ".answer") + ".wait"); err == nil && time.Since(st.ModTime()) < 5*time.Second {
		return nil
	}
	CloseRunnerAsk(h, id)
	if allow {
		informSystem(h, a.Agent, "[runner] "+r.Name+" approved", "The human approved runner "+r.Name+". Call runner_run(name=\""+r.Name+"\") again if it has not run yet.")
	} else {
		informSystem(h, a.Agent, "[runner] "+r.Name+" declined", "The human declined to run "+r.Name+". Do not ask again for the same thing; say what you needed it for.")
	}
	return nil
}

// AnswerProposal is the human's answer to a proposed runner. yes: edited
// is the runner as the human left it (they may change the command, the
// secrets and the approval); values are the secrets they entered for the
// ones missing ("op://…" stores a 1Password reference, "env:NAME" a
// variable of the gateway's environment). The agent never
// sees a value: it hears only yes or no.
func AnswerProposal(h *hive.Hive, id string, allow bool, edited *Runner, values map[string]string) error {
	a, ok := RunnerAskByID(h, id)
	if !ok || a.Kind != "propose" {
		return fmt.Errorf("no proposal waiting with id %s", hive.Clean(id, 40))
	}
	r := a.Runner
	if edited != nil {
		r = *edited
	}
	if allow {
		if _, exists := RunnerByName(h, r.Name); exists {
			return fmt.Errorf("a runner named %s exists already: rename this one", r.Name)
		}
		if err := checkRunner(h, &r, true); err != nil {
			return err
		}
		for _, s := range r.Secrets {
			if _, ok := SecretByName(h, s); ok {
				continue
			}
			v := strings.TrimSpace(values[s])
			var err error
			switch {
			case v == "":
				err = fmt.Errorf("give a value for the secret %s (or remove it from the runner)", s)
			case strings.HasPrefix(v, "op://"):
				err = SetOpSecret(h, s, v, nil, "added for runner "+r.Name)
			case strings.HasPrefix(v, "env:"):
				err = SetEnvRefSecret(h, s, strings.TrimPrefix(v, "env:"), nil, "added for runner "+r.Name)
			default:
				err = SetSecret(h, s, values[s], nil, "added for runner "+r.Name)
			}
			if err != nil {
				return err
			}
		}
		if err := SetRunner(h, r); err != nil {
			return err
		}
	}
	p, _ := askFile(h, id, ".answer")
	_ = writeSecret(p, RunnerAnswer{Allow: allow, At: time.Now().UTC()})
	CloseRunnerAsk(h, id)
	h.Log(map[string]any{"kind": "runner-proposal", "agent": a.Agent, "runner": r.Name, "allow": allow})
	if allow {
		informSystem(h, a.Agent, "[runner] "+r.Name+" added", "The human added the runner you proposed as "+r.Name+". Run it with runner_run(name=\""+r.Name+"\").")
	} else {
		informSystem(h, a.Agent, "[runner] "+a.Runner.Name+" refused", "The human did not add the runner "+a.Runner.Name+". Do not propose it again; say what you needed it for.")
	}
	return nil
}

// ---- the folder's state ----

// maxFingerprintEntries: past this many files the folder counts as
// changed every time (an on-change runner then always asks).
var maxFingerprintEntries = 300_000

// Fingerprint describes a folder's state for an on-change runner: every
// entry's path, type, size, mtime, ctime and inode (a link: its target).
// The ctime moves on every write, rename or touch, and no agent can set it
// back, so any edit, new or deleted file changes it. Inside .git only what
// changes what git runs is counted (config, hooks, info, HEAD): its index
// moves on every status. Links are never followed and no git or other
// program runs: a repository's config is the agent's to write.
func Fingerprint(dir string) string {
	hs := sha256.New()
	n := 0
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			fmt.Fprintf(hs, "E %s\n", p)
			return nil
		}
		rel, _ := filepath.Rel(dir, p)
		if parts := strings.Split(rel, string(filepath.Separator)); parts[0] == ".git" && d.IsDir() && len(parts) == 2 &&
			!slices.Contains([]string{"hooks", "info"}, parts[1]) {
			return filepath.SkipDir
		}
		if parts := strings.Split(rel, string(filepath.Separator)); parts[0] == ".git" && !d.IsDir() && len(parts) == 2 &&
			!slices.Contains([]string{"config", "HEAD", "config.worktree"}, parts[1]) {
			return nil
		}
		if n++; n > maxFingerprintEntries {
			return errors.New("too many")
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		if d.IsDir() { // its entries say what changed in it
			fmt.Fprintf(hs, "D %s\n", rel)
			return nil
		}
		fmt.Fprintf(hs, "%s\x00%o\x00%d\x00%d", rel, info.Mode(), info.Size(), info.ModTime().UnixNano())
		if st, ok := info.Sys().(*syscall.Stat_t); ok {
			fmt.Fprintf(hs, "\x00%d\x00%d", statCtime(st), st.Ino)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			t, _ := os.Readlink(p)
			fmt.Fprintf(hs, "\x00%s", t)
		}
		hs.Write([]byte{'\n'})
		return nil
	})
	if err != nil { // too big to tell: always "changed"
		var r [8]byte
		_, _ = rand.Read(r[:])
		return "big-" + hex.EncodeToString(r[:])
	}
	return hex.EncodeToString(hs.Sum(nil)[:12])
}

// RunnerChanged: the human approved this runner for agent before (so a
// new question means the folder changed since).
func RunnerChanged(h *hive.Hive, r Runner, agent string) bool {
	g, ok := loadGrants(h)[grantKey(agent, r.Name)]
	return ok && g.Def == r.Def()
}

// CheckProposal validates a runner an agent proposes: the secrets it names
// that do not exist yet are returned (the human creates them when
// approving); a plain variable named as a secret, or an existing runner's
// name, is refused.
func CheckProposal(h *hive.Hive, r *Runner) (missing []string, err error) {
	if _, ok := RunnerByName(h, strings.TrimSpace(r.Name)); ok {
		return nil, fmt.Errorf("a runner named %s exists already: run it, or propose another name", hive.Clean(r.Name, 40))
	}
	r.Approval, r.TimeoutSec = ApproveOnChange, 0
	if err := checkRunner(h, r, true); err != nil {
		return nil, err
	}
	for _, s := range r.Secrets {
		if slices.ContainsFunc(LoadEnv(h), func(v EnvVar) bool { return v.Name == s }) {
			return nil, fmt.Errorf("%s is a plain variable, not a secret", s)
		}
		if _, ok := SecretByName(h, s); !ok {
			missing = append(missing, s)
		}
	}
	return missing, nil
}
