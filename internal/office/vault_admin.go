package office

// The vault from the human's side, beyond adding and removing (the
// dashboard's Secrets view and `sb secret` / `sb runner`): a secret's
// metadata changed without its value, renamed, copied to another office,
// imported from a .env file; a runner switched off, renamed, duplicated;
// what was approved, listed and revoked; every runner of the office
// locked at once; the vault's metadata exported. No function here returns,
// logs or writes a value anywhere but the vault's own files.

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"scranton-branch-herdr/internal/hive"
)

func vaultSettingsPath(h *hive.Hive) string {
	return filepath.Join(SecretsDir(h), "vault-settings.json")
}

type vaultSettings struct {
	Locked bool `json:"locked,omitempty"`
}

// RunnersLocked: the human locked every runner of the office (none runs,
// for an agent or the human, until unlocked).
func RunnersLocked(h *hive.Hive) bool {
	var s vaultSettings
	readSecretJSON(vaultSettingsPath(h), &s)
	return s.Locked
}

// SetRunnersLocked locks or unlocks every runner of the office.
func SetRunnersLocked(h *hive.Hive, on bool) error {
	var s vaultSettings
	readSecretJSON(vaultSettingsPath(h), &s)
	s.Locked = on
	if err := writeSecret(vaultSettingsPath(h), s); err != nil {
		return err
	}
	h.Log(map[string]any{"kind": "runner-lock", "agent": "human", "locked": on})
	return nil
}

// SetEnvRefSecret stores a variable read from the gateway's environment
// ($envName, where the office runs) when a runner uses it: nothing kept.
func SetEnvRefSecret(h *hive.Hive, name, envName string, agents []string, note string) error {
	if err := checkVarName(h, name, agents); err != nil {
		return err
	}
	if slices.ContainsFunc(LoadEnv(h), func(v EnvVar) bool { return v.Name == name }) {
		return fmt.Errorf("%s is a plain variable: remove it first (sb env unset %s)", name, name)
	}
	envName = strings.TrimPrefix(strings.TrimSpace(envName), "$")
	if !envNameRe.MatchString(envName) {
		return errors.New("an environment reference is env:NAME (letters, digits and _)")
	}
	if err := dropValue(h, name); err != nil {
		return err
	}
	return putSecretVar(h, SecretVar{Name: name, Kind: "env", Ref: "env:" + envName, Agents: agents, Note: hive.Clean(note, 200), Changed: time.Now().UTC()})
}

// SetSecretSource stores a variable from what the human typed: "op://…"
// a 1Password reference, "env:NAME" a gateway variable, anything else the
// value itself (empty keeps the stored one).
func SetSecretSource(h *hive.Hive, name, value string, agents []string, note string) error {
	v := strings.TrimSpace(value)
	switch {
	case strings.HasPrefix(v, "op://"):
		return SetOpSecret(h, name, v, agents, note)
	case strings.HasPrefix(v, "env:"):
		return SetEnvRefSecret(h, name, strings.TrimPrefix(v, "env:"), agents, note)
	}
	return SetSecret(h, name, value, agents, note)
}

// UpdateSecretMeta changes who may use a secret and its note. Its value,
// kind, reference and last-changed time stay.
func UpdateSecretMeta(h *hive.Hive, name string, agents []string, note string) error {
	v, ok := SecretByName(h, name)
	if !ok {
		return fmt.Errorf("no secret named %s", hive.Clean(name, 40))
	}
	if err := checkVarName(h, name, agents); err != nil {
		return err
	}
	v.Agents, v.Note = agents, hive.Clean(note, 200)
	return putSecretVar(h, v)
}

// RenameSecret gives a secret a new name, its value and metadata with it.
// The runners that use it follow: their command gets the new variable,
// so what was approved for them is asked again.
func RenameSecret(h *hive.Hive, from, to string) error {
	v, ok := SecretByName(h, from)
	if !ok {
		return fmt.Errorf("no secret named %s", hive.Clean(from, 40))
	}
	to = strings.TrimSpace(to)
	if to == from {
		return nil
	}
	if err := checkVarName(h, to, v.Agents); err != nil {
		return err
	}
	if _, taken := SecretByName(h, to); taken {
		return fmt.Errorf("a secret named %s exists already", to)
	}
	if slices.ContainsFunc(LoadEnv(h), func(e EnvVar) bool { return e.Name == to }) {
		return fmt.Errorf("%s is a plain variable", to)
	}
	vals := loadValues(h)
	if val, ok := vals[from]; ok {
		vals[to] = val
		delete(vals, from)
		if err := writeSecret(vaultValuesPath(h), vals); err != nil {
			return err
		}
	}
	vs := slices.DeleteFunc(LoadSecrets(h), func(x SecretVar) bool { return x.Name == from })
	v.Name = to
	if err := writeSecret(vaultPath(h), append(vs, v)); err != nil {
		return err
	}
	rs := LoadRunners(h)
	changed := false
	for i := range rs {
		if j := slices.Index(rs[i].Secrets, from); j >= 0 {
			rs[i].Secrets[j], changed = to, true
		}
	}
	if changed {
		if err := writeSecret(runnersPath(h), rs); err != nil {
			return err
		}
	}
	h.Log(map[string]any{"kind": "secret-renamed", "agent": "human", "from": from, "to": to})
	return nil
}

// SecretUsers: the runners that use a secret and the agents who may.
func SecretUsers(h *hive.Hive, name string) (runners, agents []string) {
	for _, r := range LoadRunners(h) {
		if slices.Contains(r.Secrets, name) {
			runners = append(runners, r.Name)
		}
	}
	v, ok := SecretByName(h, name)
	if !ok {
		return runners, nil
	}
	for _, a := range h.Members() {
		if v.For(a) {
			agents = append(agents, a)
		}
	}
	sort.Strings(agents)
	return runners, agents
}

// CopySecretTo copies a secret (its value, or its reference) to another
// office's vault. An existing one there is kept unless overwrite.
func CopySecretTo(src, dst *hive.Hive, name string, overwrite bool) error {
	v, ok := SecretByName(src, name)
	if !ok {
		return fmt.Errorf("no secret named %s", hive.Clean(name, 40))
	}
	if filepath.Clean(src.Root) == filepath.Clean(dst.Root) {
		return errors.New("that is this office")
	}
	if _, there := SecretByName(dst, name); there && !overwrite {
		return fmt.Errorf("the other office has a secret named %s already", name)
	}
	switch v.Kind {
	case "op":
		return SetOpSecret(dst, name, v.Ref, v.Agents, v.Note)
	case "env":
		return SetEnvRefSecret(dst, name, strings.TrimPrefix(v.Ref, "env:"), v.Agents, v.Note)
	}
	val := SecretValue(src, name)
	if val == "" {
		return fmt.Errorf("%s has no value to copy", name)
	}
	return SetSecret(dst, name, val, v.Agents, v.Note)
}

// DotEnvEntry is one NAME=value line of a .env file.
type DotEnvEntry struct {
	Name, Value string
	Line        int
}

// ParseDotEnv reads a .env file's text: NAME=value lines (an `export `
// before is fine), # comments, quotes around a value dropped.
func ParseDotEnv(text string) []DotEnvEntry {
	var out []DotEnvEntry
	sc := bufio.NewScanner(strings.NewReader(text))
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	n := 0
	for sc.Scan() {
		n++
		l := strings.TrimSpace(strings.TrimSuffix(sc.Text(), "\r"))
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		l = strings.TrimPrefix(l, "export ")
		k, v, ok := strings.Cut(l, "=")
		if !ok {
			continue
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if len(v) >= 2 && (v[0] == '"' && v[len(v)-1] == '"' || v[0] == '\'' && v[len(v)-1] == '\'') {
			v = v[1 : len(v)-1]
		} else if i := strings.Index(v, " #"); i >= 0 {
			v = strings.TrimSpace(v[:i])
		}
		out = append(out, DotEnvEntry{Name: k, Value: v, Line: n})
	}
	return out
}

// ImportDotEnv stores every NAME=value of a .env file as a secret
// ("op://…" and "env:NAME" as references). added and skipped name the
// variables (skipped with why); no value is ever returned.
func ImportDotEnv(h *hive.Hive, path string, agents []string, overwrite bool) (added, skipped []string, err error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, fmt.Errorf("cannot read %s", hive.Clean(path, 200))
	}
	defer f.Close()
	b, _ := io.ReadAll(io.LimitReader(f, 1<<20+1))
	if len(b) > 1<<20 {
		return nil, nil, errors.New("the file is larger than 1 MB")
	}
	for _, e := range ParseDotEnv(string(b)) {
		name := hive.Clean(e.Name, 40)
		if _, there := SecretByName(h, e.Name); there && !overwrite {
			skipped = append(skipped, name+": exists already")
			continue
		}
		if e.Value == "" {
			skipped = append(skipped, name+": empty")
			continue
		}
		if err := SetSecretSource(h, e.Name, e.Value, agents, "imported from "+filepath.Base(path)); err != nil {
			skipped = append(skipped, name+": "+err.Error())
			continue
		}
		added = append(added, e.Name)
	}
	if len(added) > 0 {
		h.Log(map[string]any{"kind": "secret-import", "agent": "human", "names": added})
	}
	return added, skipped, nil
}

// ---- runners ----

func putRunners(h *hive.Hive, rs []Runner) error { return writeSecret(runnersPath(h), rs) }

// SetRunnerDisabled switches a runner off (or back on).
func SetRunnerDisabled(h *hive.Hive, name string, off bool) error {
	rs := LoadRunners(h)
	i := slices.IndexFunc(rs, func(r Runner) bool { return r.Name == name })
	if i < 0 {
		return fmt.Errorf("no runner named %s", hive.Clean(name, 40))
	}
	rs[i].Disabled = off
	if err := putRunners(h, rs); err != nil {
		return err
	}
	h.Log(map[string]any{"kind": "runner-switch", "agent": "human", "runner": name, "disabled": off})
	return nil
}

// RenameRunner renames one; what was approved for it follows (its command
// and secrets are the same).
func RenameRunner(h *hive.Hive, from, to string) error {
	to = strings.TrimSpace(to)
	rs := LoadRunners(h)
	i := slices.IndexFunc(rs, func(r Runner) bool { return r.Name == from })
	if i < 0 {
		return fmt.Errorf("no runner named %s", hive.Clean(from, 40))
	}
	if to == from {
		return nil
	}
	if !runnerNameRe.MatchString(to) {
		return fmt.Errorf("runner name %q: lowercase letters, digits, - and _ (up to 40)", hive.Clean(to, 40))
	}
	if _, taken := RunnerByName(h, to); taken {
		return fmt.Errorf("a runner named %s exists already", to)
	}
	rs[i].Name = to
	if err := putRunners(h, rs); err != nil {
		return err
	}
	g := loadGrants(h)
	for k, v := range g {
		if a, r, _ := strings.Cut(k, "|"); r == from {
			delete(g, k)
			g[grantKey(a, to)] = v
		}
	}
	return writeSecret(grantsPath(h), g)
}

// DuplicateRunner copies one under a new name (nothing approved for it).
func DuplicateRunner(h *hive.Hive, from, to string) error {
	r, ok := RunnerByName(h, from)
	if !ok {
		return fmt.Errorf("no runner named %s", hive.Clean(from, 40))
	}
	if _, taken := RunnerByName(h, strings.TrimSpace(to)); taken {
		return fmt.Errorf("a runner named %s exists already", hive.Clean(to, 40))
	}
	r.Name = to
	if err := checkRunner(h, &r, true); err != nil {
		return err
	}
	return putRunners(h, append(LoadRunners(h), r))
}

// ---- approvals ----

// GrantInfo is one approval the human gave: agent may run runner.
type GrantInfo struct {
	Agent, Runner string
	Always        bool // until the runner changes
	Once          bool // one run left (approval always)
	Current       bool // for the runner as it is now (else: stale)
	Fingerprint   string
}

// Grants lists what was approved, by agent then runner.
func Grants(h *hive.Hive) []GrantInfo {
	var out []GrantInfo
	for k, g := range loadGrants(h) {
		a, rn, _ := strings.Cut(k, "|")
		r, ok := RunnerByName(h, rn)
		out = append(out, GrantInfo{Agent: a, Runner: rn, Always: g.Always, Once: g.Once, Current: ok && r.Def() == g.Def, Fingerprint: g.Fingerprint})
	}
	// Docker approvals (dockeraccess.go), as runner "docker:<image>" or "docker:build".
	for _, d := range DockerGrants(h) {
		out = append(out, GrantInfo{Agent: d.Agent, Runner: DockerAskPrefix + d.Object, Always: d.Always, Once: !d.Always, Current: true})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Agent != out[j].Agent {
			return out[i].Agent < out[j].Agent
		}
		return out[i].Runner < out[j].Runner
	})
	return out
}

// GrantFor is the approval of agent for runner, if any.
func GrantFor(h *hive.Hive, agent, runner string) (GrantInfo, bool) {
	for _, g := range Grants(h) {
		if g.Agent == agent && g.Runner == runner {
			return g, true
		}
	}
	return GrantInfo{}, false
}

// RevokeGrants forgets approvals: of agent for runner, or every one of
// agent (runner ""), or every one for runner (agent ""). The count of
// those forgotten.
func RevokeGrants(h *hive.Hive, agent, runner string) (int, error) {
	if agent == "" && runner == "" {
		return 0, errors.New("say whose or for which runner")
	}
	nd := 0
	if runner == "" || strings.HasPrefix(runner, DockerAskPrefix) {
		nd, _ = RevokeDocker(h, agent, strings.TrimPrefix(runner, DockerAskPrefix))
		if runner != "" {
			return nd, nil
		}
	}
	g := loadGrants(h)
	n := 0
	for k := range g {
		a, r, _ := strings.Cut(k, "|")
		if (agent == "" || a == agent) && (runner == "" || r == runner) {
			delete(g, k)
			n++
		}
	}
	if n == 0 {
		return nd, nil
	}
	if err := writeSecret(grantsPath(h), g); err != nil {
		return 0, err
	}
	h.Log(map[string]any{"kind": "runner-revoke", "agent": orStr(agent, "*"), "runner": orStr(runner, "*"), "count": n})
	return n + nd, nil
}

func orStr(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

// ---- export ----

// VaultExport is the vault's metadata: never a value.
type VaultExport struct {
	Office   string         `json:"office"`
	Exported time.Time      `json:"exported"`
	Locked   bool           `json:"runners_locked,omitempty"`
	Secrets  []SecretExport `json:"secrets"`
	Runners  []Runner       `json:"runners"`
}

// SecretExport is one secret's metadata.
type SecretExport struct {
	SecretVar
	HasValue bool `json:"has_value"`
}

// ExportVaultMeta writes the vault's metadata (names, kinds, references,
// who may use them, the runners) to path: no value.
func ExportVaultMeta(h *hive.Hive, path string) error {
	ex := VaultExport{Office: h.Name(), Exported: time.Now().UTC(), Locked: RunnersLocked(h), Runners: LoadRunners(h)}
	for _, v := range LoadSecrets(h) {
		ex.Secrets = append(ex.Secrets, SecretExport{SecretVar: v, HasValue: v.Kind != "secret" || HasSecretValue(h, v.Name)})
	}
	if ex.Runners == nil {
		ex.Runners = []Runner{}
	}
	b, err := json.MarshalIndent(ex, "", "  ")
	if err != nil {
		return err
	}
	if inside, _ := filepath.Rel(SecretsDir(h), path); filepath.IsLocal(inside) {
		return errors.New("choose a file outside the secret folder")
	}
	return os.WriteFile(path, append(b, '\n'), 0o600)
}
