package policy

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"scranton-branch-herdr/internal/hive"
)

// SecretsDir is the office's secrets folder (the same as office.SecretsDir:
// a test in office keeps them equal). No agent can read it.
func SecretsDir(h *hive.Hive) string {
	sum := sha256.Sum256([]byte(filepath.Clean(h.Root)))
	return filepath.Join(hive.StateBase(), "secrets", hex.EncodeToString(sum[:8]))
}

// Dir is where the office's policy state lives (inside the secrets folder).
func Dir(h *hive.Hive) string { return filepath.Join(SecretsDir(h), "policy") }

func policyPath(h *hive.Hive) string    { return filepath.Join(Dir(h), "policy.json") }
func clearancePath(h *hive.Hive) string { return filepath.Join(Dir(h), "clearance.json") }
func historyDir(h *hive.Hive) string    { return filepath.Join(Dir(h), "history") }

// UserDefaultPath is the user-level template: `sb policy init` starts from it.
func UserDefaultPath() string { return filepath.Join(hive.StateBase(), "policy", "default.json") }

// AfterChange hooks run after a policy or clearance change (office marks
// the live agents to be told their new policy prompt).
var AfterChange []func(h *hive.Hive)

type cached struct {
	mod  time.Time
	size int64
	p    *Policy
}

var (
	cacheMu sync.Mutex
	cache   = map[string]cached{}
)

// Load reads the office's policy. nil, nil: there is none (zones are off).
func Load(h *hive.Hive) (*Policy, error) {
	path := policyPath(h)
	st, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	cacheMu.Lock()
	defer cacheMu.Unlock()
	if c, ok := cache[path]; ok && c.mod.Equal(st.ModTime()) && c.size == st.Size() {
		return clone(c.p), nil
	}
	p, err := ReadFile(path)
	if err != nil {
		return nil, err
	}
	cache[path] = cached{st.ModTime(), st.Size(), p}
	return clone(p), nil
}

// clone: callers edit what they Load; the cache must not change under them.
func clone(p *Policy) *Policy {
	var c Policy
	b, _ := json.Marshal(p)
	_ = json.Unmarshal(b, &c)
	return &c
}

// Active: the office has a policy.
func Active(h *hive.Hive) bool {
	_, err := os.Stat(policyPath(h))
	return err == nil
}

func writeFile(path string, b []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, mode); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Save validates and stores p as the next version, keeps the old one in the
// history, and logs the change. It returns the diff (values included: show
// it to the human, never to an agent). A no-change save returns no lines and
// keeps the version.
func Save(h *hive.Hive, p *Policy, who string) ([]string, error) {
	if err := p.Validate(); err != nil {
		return nil, err
	}
	defer h.Lock("policy")()
	old, err := Load(h)
	if err != nil {
		return nil, fmt.Errorf("the current policy is broken: %w (fix or remove %s)", err, policyPath(h))
	}
	cp := *p
	if old != nil {
		cp.Version = old.Version
	}
	diff := Diff(old, &cp)
	if old != nil && len(diff) == 0 {
		return nil, nil
	}
	cp.Version++
	if cp.Version < 1 {
		cp.Version = 1
	}
	if err := writeFile(filepath.Join(historyDir(h), fmt.Sprintf("v%04d.json", cp.Version)), canonical(&cp), 0o600); err != nil {
		return nil, err
	}
	if err := writeFile(policyPath(h), canonical(&cp), 0o600); err != nil {
		return nil, err
	}
	paths := DiffPaths(old, &cp)
	Audit(h, map[string]any{"kind": "policy-change", "version": cp.Version, "by": who, "changed": paths})
	h.Log(map[string]any{"kind": "policy-change", "version": cp.Version, "by": who, "changes": len(diff)})
	WriteView(h)
	notifyChanged(h)
	for _, f := range AfterChange {
		f(h)
	}
	return diff, nil
}

// History lists the stored versions, newest first.
func History(h *hive.Hive) []int {
	ents, _ := os.ReadDir(historyDir(h))
	var out []int
	for _, e := range ents {
		var n int
		if _, err := fmt.Sscanf(e.Name(), "v%04d.json", &n); err == nil {
			out = append(out, n)
		}
	}
	sort.Sort(sort.Reverse(sort.IntSlice(out)))
	return out
}

// Version loads a stored version.
func Version(h *hive.Hive, n int) (*Policy, error) {
	return ReadFile(filepath.Join(historyDir(h), fmt.Sprintf("v%04d.json", n)))
}

// Audit appends to the policy audit log: counts and names, never values.
func Audit(h *hive.Hive, ev map[string]any) {
	ev["ts"] = time.Now().UTC().Format(time.RFC3339Nano)
	b, err := json.Marshal(ev)
	if err != nil {
		return
	}
	p := filepath.Join(Dir(h), "audit.jsonl")
	if os.MkdirAll(filepath.Dir(p), 0o700) != nil {
		return
	}
	f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(append(b, '\n'))
}

// AuditTail returns the last n audit events (raw JSON lines).
func AuditTail(h *hive.Hive, n int) []string {
	b, err := os.ReadFile(filepath.Join(Dir(h), "audit.jsonl"))
	if err != nil {
		return nil
	}
	lines := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return lines
}

// ---- clearance ----

// LoadClearance reads the agents' clearances (agent -> level).
func LoadClearance(h *hive.Hive) map[string]string {
	out := map[string]string{}
	if b, err := os.ReadFile(clearancePath(h)); err == nil {
		_ = json.Unmarshal(b, &out)
	}
	return out
}

// ErrAgent is returned when an agent (or a process running as one) tries to
// change clearance: only the human does.
var ErrAgent = errors.New("clearance is the human's to change: an agent cannot set or raise it")

// SetClearance gives agent a level ("" removes the entry: the default
// applies). Refused when called from an agent's own environment (SB_AGENT
// set): the orchestrator included.
func SetClearance(h *hive.Hive, p *Policy, agent, level, who string) error {
	return setClearance(h, p, agent, level, who, true)
}

// PresetClearance gives a clearance to an agent that is about to be hired
// (its folder does not exist yet). Same rules as SetClearance.
func PresetClearance(h *hive.Hive, p *Policy, agent, level, who string) error {
	if !hive.NameRe.MatchString(agent) || hive.Reserved(agent) {
		return fmt.Errorf("bad agent name %q", agent)
	}
	return setClearance(h, p, agent, level, who, false)
}

func setClearance(h *hive.Hive, p *Policy, agent, level, who string, mustExist bool) error {
	if os.Getenv("SB_AGENT") != "" {
		return ErrAgent
	}
	if p == nil {
		return errors.New("this office has no policy yet: sb policy init")
	}
	if level != "" && p.Rank(level) < 0 {
		return fmt.Errorf("unknown level %q (levels: %s)", level, strings.Join(p.names(), ", "))
	}
	if _, err := h.Role(agent); err != nil && mustExist {
		return fmt.Errorf("%s is not an agent of this office", agent)
	}
	defer h.Lock("policy")()
	m := LoadClearance(h)
	prev := m[agent]
	if level == "" {
		delete(m, agent)
	} else {
		m[agent] = level
	}
	b, _ := json.MarshalIndent(m, "", "  ")
	if err := writeFile(clearancePath(h), append(b, '\n'), 0o600); err != nil {
		return err
	}
	Audit(h, map[string]any{"kind": "clearance", "agent": agent, "from": prev, "to": level, "by": who})
	h.Log(map[string]any{"kind": "clearance", "agent": agent, "from": prev, "to": level, "by": who})
	WriteView(h)
	notifyChanged(h)
	for _, f := range AfterChange {
		f(h)
	}
	return nil
}

// ClearanceOf is agent's level under p ("" when the office has no policy).
// An unknown stored level (the policy lost it) counts as the lowest.
func ClearanceOf(h *hive.Hive, p *Policy, agent string) string {
	if p == nil {
		return ""
	}
	if lv, ok := LoadClearance(h)[agent]; ok && p.Rank(lv) >= 0 {
		return lv
	}
	return p.DefaultClear()
}

// Above: is level a strictly above b? An unknown a is above everything.
func (p *Policy) Above(a, b string) bool {
	ra, rb := p.Rank(a), p.Rank(b)
	if ra < 0 {
		return true
	}
	return ra > rb
}
