package main

// The AI gateway of one agent (internal/aigw), served by its supervisor
// while the agent's clearance requires it: a loopback proxy between the CLI
// and its model API that swaps sensitive values for placeholders on the way
// out and back on the way in. The supervisor owns its life: it starts before
// the CLI, the CLI's base URL points at it, and when it cannot start the CLI
// does not start (fail closed).

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"scranton-branch-herdr/internal/aigw"
	"scranton-branch-herdr/internal/anon"
	"scranton-branch-herdr/internal/connect"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
	"scranton-branch-herdr/internal/policy"
)

type aiGateway struct {
	h    *hive.Hive
	name string
	mu   sync.Mutex
	ln   net.Listener
	gw   *aigw.Gateway
	base string
	st   policy.GatewayState
	last time.Time
	// The rules in force (reload): the session keeps its mapping when they
	// change; stamp is what they were read from.
	sess   *anon.Session
	stamp  string
	reload sync.Mutex
}

// defaultUpstream is where an engine's CLI talks when nothing says otherwise.
func defaultUpstream(kind string) string {
	if kind == "claude" {
		return "https://api.anthropic.com"
	}
	return "https://api.openai.com/v1"
}

// upstreamFor: the API the gateway forwards to: the base URL set in the
// office's variables, else the human's own environment, else the default.
func upstreamFor(h *hive.Hive, spec *office.LaunchSpec) (*url.URL, error) {
	v := office.BaseURLVar(spec.Kind)
	raw := ""
	o := spec.Opts
	o.Name, o.Kind = spec.Name, spec.Kind
	if ep, src := office.ResolveEndpoint(h, o); src == office.SrcEngine || src == office.SrcOverride {
		raw = ep.URL // what the engine's own config (or the human) says beats the variable
	}
	if x := office.AgentEnv(h, spec.Name, spec.Kind, spec.Opts.Model)[v]; x != "" && raw == "" {
		if r, err := connect.Resolve(x); err == nil {
			raw = r
		}
	}
	if raw == "" {
		raw = os.Getenv(v)
	}
	if raw == "" {
		raw = defaultUpstream(spec.Kind)
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("%s=%q is not a URL", v, raw)
	}
	if u.Scheme != "https" && policy.Classify(raw).Kind != "local" {
		return nil, fmt.Errorf("the model API %s is not https: the gateway will not forward values over plain http", u.Host)
	}
	return u, nil
}

// ensure starts the gateway when the agent's clearance needs it (once; it
// lives as long as the supervisor) and returns the environment for the CLI.
// nil, nil: this agent needs none (and any running one is stopped).
func (s *aiGateway) ensure(spec *office.LaunchSpec) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, level, _ := policy.GatewayLevel(s.h, s.name)
	o := spec.Opts
	o.Name, o.Kind = s.name, spec.Kind
	ep := office.EndpointOf(s.h, o)
	if !office.GatewayNeeded(s.h, o, ep) {
		s.stopLocked()
		return nil, nil
	}
	if err := policy.GatewaySupported(spec.Kind, ep); err != nil {
		return nil, err
	}
	v := office.BaseURLVar(spec.Kind)
	if s.ln != nil {
		return s.envLocked(v), s.healthLocked()
	}
	up, err := upstreamFor(s.h, spec)
	if err != nil {
		return nil, err
	}
	// The mapping, the rules and the vault's values are read here, from the
	// secrets folder only the human's processes reach.
	stamp := policy.RulesStamp(s.h)
	rules := p.AnonRules(level, policy.SecretValues(s.h))
	eng, err := anon.NewEngine(rules)
	if err != nil {
		return nil, fmt.Errorf("policy rules: %w", err)
	}
	sess, err := anon.NewSession(eng, policy.MapPath(s.h, s.name))
	if err != nil {
		return nil, err
	}
	s.sess, s.stamp = sess, stamp
	s.st = policy.GatewayState{Agent: s.name, Level: level, PID: os.Getpid(), Started: time.Now().UTC().Format(time.RFC3339), Upstream: up.Host, Entities: map[string]int{},
		PolicyVersion: p.Version, RulesSum: policy.RulesSum(rules)}
	gw, err := aigw.New(aigw.Config{Upstream: up, Session: sess, OnEvent: s.onEvent, Before: s.refresh})
	if err != nil {
		return nil, err
	}
	ln, base, err := gw.Listen()
	if err != nil {
		return nil, fmt.Errorf("gateway cannot listen: %w", err)
	}
	s.ln, s.gw, s.base = ln, gw, base
	s.st.Addr = ln.Addr().String()
	go s.watch(ln) // an idle gateway shows the version it would use too
	policy.WriteGatewayState(s.h, s.st)
	policy.Audit(s.h, map[string]any{"kind": "gateway-start", "agent": s.name, "level": level, "upstream": up.Host})
	s.h.Log(map[string]any{"kind": "ai-gateway", "agent": s.name, "level": level, "upstream": up.Host})
	if err := s.healthLocked(); err != nil {
		s.stopLocked()
		return nil, err
	}
	return s.envLocked(v), nil
}

func (s *aiGateway) envLocked(v string) []string { return []string{v + "=" + s.base} }

// RulesCheck is how often an idle gateway looks for new rules (a request
// always looks first).
var RulesCheck = 2 * time.Second

func (s *aiGateway) watch(ln net.Listener) {
	for {
		time.Sleep(RulesCheck)
		s.mu.Lock()
		live := s.ln == ln
		s.mu.Unlock()
		if !live {
			return
		}
		s.refresh()
	}
}

// refresh loads the policy's rules again when the policy or the vault
// changed: same level (a clearance change still waits for the agent's
// restart), same mapping (every value keeps its token). New rules that do
// not compile leave the old ones in force, and say so.
func (s *aiGateway) refresh() {
	s.reload.Lock()
	defer s.reload.Unlock()
	stamp := policy.RulesStamp(s.h)
	s.mu.Lock()
	sess, level, same := s.sess, s.st.Level, stamp == s.stamp
	s.mu.Unlock()
	if sess == nil || same {
		return
	}
	p, err := policy.Load(s.h)
	if err != nil || p == nil {
		return // a policy file that is gone or broken: keep what is in force
	}
	rules := p.AnonRules(level, policy.SecretValues(s.h))
	sum := policy.RulesSum(rules)
	s.mu.Lock()
	unchanged := sum == s.st.RulesSum
	s.mu.Unlock()
	var eng *anon.Engine
	if !unchanged {
		if eng, err = anon.NewEngine(rules); err != nil {
			s.mu.Lock()
			s.stamp, s.st.ReloadError = stamp, hive.Clean(err.Error(), 200)
			st := s.st
			s.mu.Unlock()
			policy.WriteGatewayState(s.h, st)
			policy.Audit(s.h, map[string]any{"kind": "gateway-reload-failed", "agent": s.name, "level": level, "version": p.Version, "error": hive.Clean(err.Error(), 200)})
			return
		}
		sess.SetEngine(eng)
	}
	s.mu.Lock()
	old := s.st.PolicyVersion
	s.stamp, s.st.PolicyVersion, s.st.RulesSum, s.st.ReloadError = stamp, p.Version, sum, ""
	if !unchanged {
		s.st.Reloaded = time.Now().UTC().Format(time.RFC3339)
	}
	st := s.st
	s.mu.Unlock()
	policy.WriteGatewayState(s.h, st)
	if !unchanged {
		policy.Audit(s.h, map[string]any{"kind": "gateway-reload", "agent": s.name, "level": level, "from": old, "version": p.Version})
	}
}

func (s *aiGateway) healthLocked() error {
	c := http.Client{Timeout: 3 * time.Second}
	resp, err := c.Get(s.base + aigw.HealthPath)
	if err != nil {
		return fmt.Errorf("the AI gateway does not answer (%v): the agent is not started without it", err)
	}
	resp.Body.Close()
	return nil
}

func (s *aiGateway) onEvent(e aigw.Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.st.Requests++
	if len(e.Blocked) > 0 {
		s.st.Blocked++
	}
	if e.Err != "" {
		s.st.Errors++
	}
	for k, v := range e.Counts {
		s.st.Entities[k] += v
	}
	if len(e.Counts) > 0 || len(e.Blocked) > 0 || e.Err != "" {
		policy.Audit(s.h, map[string]any{"kind": "gateway", "agent": s.name, "level": s.st.Level, "status": e.Status, "counts": e.Counts, "blocked": e.Blocked, "error": e.Err})
	}
	if time.Since(s.last) > time.Second {
		s.last = time.Now()
		policy.WriteGatewayState(s.h, s.st)
	}
}

func (s *aiGateway) stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopLocked()
}

func (s *aiGateway) stopLocked() {
	if s.ln != nil {
		_ = s.ln.Close()
		s.ln, s.gw, s.sess = nil, nil, nil
		policy.ClearGatewayState(s.h, s.name)
	}
}

// pinClaudeSettings writes the gateway's base URL into the agent's own
// settings.json too: a settings file of the human's with another
// ANTHROPIC_BASE_URL must not win over the environment.
func pinClaudeSettings(h *hive.Hive, name, base string) error {
	path := filepath.Join(h.AgentDir(name), "settings.json")
	b, err := hive.ReadNoFollow(h.Root, path)
	if err != nil {
		return err
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		return err
	}
	env, _ := m["env"].(map[string]any)
	if env == nil {
		env = map[string]any{}
	}
	env["ANTHROPIC_BASE_URL"] = base
	m["env"] = env
	return hive.WriteJSONAtomic(path, m)
}

// startGateway is what the supervisor calls before every CLI start.
func startGateway(gw *aiGateway, spec *office.LaunchSpec) ([]string, error) {
	env, err := gw.ensure(spec)
	if err != nil {
		return nil, err
	}
	if len(env) == 0 {
		return nil, nil
	}
	if spec.Kind == "pi" {
		_, base, _ := strings.Cut(env[0], "=")
		if err := office.PinPiGateway(gw.h, gw.name, spec.Opts.Model, base); err != nil {
			return nil, errors.New("cannot pin the gateway in the agent's pi models.json: " + err.Error())
		}
	}
	if spec.Kind == "claude" {
		_, base, _ := strings.Cut(env[0], "=")
		if err := pinClaudeSettings(gw.h, gw.name, base); err != nil {
			return nil, errors.New("cannot pin the gateway in the agent's settings: " + err.Error())
		}
	}
	return env, nil
}
