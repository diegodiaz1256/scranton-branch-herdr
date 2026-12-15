package policy

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"

	"scranton-branch-herdr/internal/hive"
)

func jsonUnmarshal(b []byte, v any) error { return json.Unmarshal(b, v) }

func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return writeFile(path, append(b, '\n'), 0o600)
}

// ---- engines, models, endpoints ----

// Endpoint describes where an agent's model API is.
type Endpoint struct {
	Kind string // default (the engine's own public API), local (loopback), custom
	URL  string
}

// Classify says what a base URL is ("" : the engine's default API).
func Classify(baseURL string) Endpoint {
	baseURL = strings.TrimSpace(baseURL)
	if baseURL == "" {
		return Endpoint{Kind: "default"}
	}
	u, err := url.Parse(baseURL)
	if err != nil || u.Host == "" {
		return Endpoint{Kind: "custom", URL: baseURL}
	}
	switch h := strings.ToLower(u.Hostname()); {
	case h == "localhost" || h == "::1" || strings.HasPrefix(h, "127."):
		return Endpoint{Kind: "local", URL: baseURL}
	}
	return Endpoint{Kind: "custom", URL: baseURL}
}

func wildcard(pattern, s string) bool {
	re := "^" + strings.ReplaceAll(regexp.QuoteMeta(pattern), `\*`, ".*") + "$"
	ok, _ := regexp.MatchString("(?i)"+re, s)
	return ok
}

// endpointMatch: does a provider's endpoint rule accept ep? (url may be "".)
func endpointMatch(rule, kind, u string) (bool, error) {
	switch rule {
	case "", "default":
		return kind == "default", nil
	case "local":
		return kind == "local", nil
	case "any", "*":
		return true, nil
	}
	if !strings.Contains(rule, "://") {
		return false, fmt.Errorf("an endpoint is default, local, any or a URL pattern (https://…)")
	}
	return u != "" && wildcard(rule, u), nil
}

// ProviderOK says whether an agent of this engine, model and endpoint may
// work at level, and why not.
func (p *Policy) ProviderOK(level, engine, model string, ep Endpoint) error {
	l := p.Level(level)
	if l == nil {
		return fmt.Errorf("unknown level %q", level)
	}
	if len(l.Providers) == 0 && !l.RequireZeroRetention {
		return nil
	}
	for _, pr := range l.Providers {
		if pr.Engine != "" && pr.Engine != "*" && pr.Engine != engine {
			continue
		}
		if len(pr.Models) > 0 {
			ok := false
			for _, m := range pr.Models {
				if wildcard(m, model) {
					ok = true
				}
			}
			if !ok {
				continue
			}
		}
		if ok, _ := endpointMatch(pr.Endpoint, ep.Kind, ep.URL); !ok {
			continue
		}
		if l.RequireZeroRetention && !pr.ZeroRetention {
			continue
		}
		return nil
	}
	where := ep.Kind
	if ep.URL != "" {
		where = ep.URL
	}
	if model == "" {
		model = "the default model"
	}
	return fmt.Errorf("level %s allows only the providers its policy lists: %s on %s (%s) is not one of them", level, engine, model, where)
}

// ---- launch ----

// ErrRefused wraps every refusal to start: a supervisor never falls back to an
// older launch spec after one.
var ErrRefused = errors.New("policy")

// LaunchInfo is what a start is checked on.
type LaunchInfo struct {
	Agent    string
	Engine   string
	Model    string
	Endpoint Endpoint
	Cwd      string
	Folders  []string
	Sandbox  string // claude-native | bwrap | seatbelt | none | off
}

// CheckLaunch refuses a start that does not satisfy the clearance: engine and
// model, the OS sandbox, the gateway, and folders above the clearance. nil
// when the office has no policy.
func CheckLaunch(h *hive.Hive, in LaunchInfo) error {
	p, err := Load(h)
	if err != nil {
		return fmt.Errorf("the office policy cannot be read (%v): refusing to start %s without it", err, in.Agent)
	}
	if p == nil {
		return nil
	}
	lv := ClearanceOf(h, p, in.Agent)
	var errs []string
	if err := p.ProviderOK(lv, in.Engine, in.Model, in.Endpoint); err != nil {
		errs = append(errs, err.Error())
	}
	if p.Rank(lv) > 0 && (in.Sandbox == "none" || in.Sandbox == "off") {
		errs = append(errs, "an agent cleared above "+p.Lowest()+" must run inside an OS sandbox (not --unsafe-no-sandbox, not \"run without sandbox\")")
	}
	if l := p.Level(lv); l != nil && l.Gateway.Required && in.Endpoint.Kind != "local" {
		if err := GatewaySupported(in.Engine, in.Endpoint); err != nil {
			errs = append(errs, "level "+lv+" requires the AI gateway: "+err.Error())
		}
	}
	for _, d := range append([]string{in.Cwd}, in.Folders...) {
		if d == "" {
			continue
		}
		if l := p.LevelOfPath(d); p.Above(l, lv) {
			errs = append(errs, fmt.Sprintf("%s is labelled %s, above %s's clearance %s (label it lower, or change the clearance)", d, l, in.Agent, lv))
		}
	}
	if len(errs) > 0 {
		h.Log(map[string]any{"kind": "policy-refused-start", "agent": in.Agent, "level": lv, "reasons": len(errs)})
		Audit(h, map[string]any{"kind": "start-refused", "agent": in.Agent, "level": lv, "reasons": errs})
		return fmt.Errorf("%w: %s (cleared %s) cannot start:\n  - %s", ErrRefused, in.Agent, lv, strings.Join(errs, "\n  - "))
	}
	return nil
}

// GatewaySupported says whether the AI gateway can sit in front of this
// engine, or why not. Only engines whose model endpoint the supervisor can
// set by environment are supported; the rest are refused at levels that
// require the gateway rather than run around it.
func GatewaySupported(engine string, ep Endpoint) error {
	switch engine {
	case "claude", "codex", "opencode", "pi":
		return nil
	case "":
		return nil
	}
	return fmt.Errorf("engine %q has no endpoint setting the gateway can take over (supported: claude, codex, opencode, pi)", engine)
}

// ---- things above clearance: connectors, secrets, runners ----

func (p *Policy) labelOf(m map[string]string, name string) string {
	if lv, ok := m[name]; ok && p.Rank(lv) >= 0 {
		return lv
	}
	return p.DefaultLab()
}

// ConnectorOK: may agent use connector id? "" when it may, else why not.
func ConnectorOK(h *hive.Hive, agent, id string) string {
	p, _ := Load(h)
	if p == nil {
		return ""
	}
	lv := ClearanceOf(h, p, agent)
	if l := p.Level(lv); l != nil && l.Egress.DenyConnectors {
		return "level " + lv + " may not use external connectors (policy egress)"
	}
	if cl := p.labelOf(p.Labels.Connectors, id); p.Above(cl, lv) {
		return fmt.Sprintf("connector %s is %s, above clearance %s", id, cl, lv)
	}
	return ""
}

// SecretOK: may agent use secret/env variable name?
func SecretOK(h *hive.Hive, agent, name string) string {
	p, _ := Load(h)
	if p == nil {
		return ""
	}
	lv := ClearanceOf(h, p, agent)
	if sl := p.labelOf(p.Labels.Secrets, name); p.Above(sl, lv) {
		return fmt.Sprintf("secret %s is %s, above clearance %s", name, sl, lv)
	}
	return ""
}

// RunnerOK: may agent use runner name?
func RunnerOK(h *hive.Hive, agent, name string) string {
	p, _ := Load(h)
	if p == nil {
		return ""
	}
	lv := ClearanceOf(h, p, agent)
	if rl := p.labelOf(p.Labels.Runners, name); p.Above(rl, lv) {
		return fmt.Sprintf("runner %s is %s, above clearance %s", name, rl, lv)
	}
	return ""
}

// WebDenied: agent's level takes the web tools away.
func WebDenied(h *hive.Hive, agent string) bool {
	p, _ := Load(h)
	if p == nil {
		return false
	}
	l := p.Level(ClearanceOf(h, p, agent))
	return l != nil && l.Egress.DenyWeb
}

// TriggersDenied: agent's level may not be the target of what posts outside
// (schedules and triggers with an outside destination).
func TriggersDenied(h *hive.Hive, agent string) bool {
	p, _ := Load(h)
	if p == nil {
		return false
	}
	l := p.Level(ClearanceOf(h, p, agent))
	return l != nil && l.Egress.DenyTriggers
}

// GatewayLevel is the level whose rules the gateway applies for agent, and
// whether the gateway is required there. Off when the office has no policy.
func GatewayLevel(h *hive.Hive, agent string) (p *Policy, level string, required bool) {
	p, _ = Load(h)
	if p == nil {
		return nil, "", false
	}
	level = ClearanceOf(h, p, agent)
	l := p.Level(level)
	return p, level, l != nil && l.Gateway.Required
}

// ReadableTopic: may agent read research/<topic>?
func ReadableTopic(h *hive.Hive, agent, topic string) bool {
	p, _ := Load(h)
	if p == nil {
		return true
	}
	return !p.Above(p.DeliverableLevel(h, topic), ClearanceOf(h, p, agent))
}

// ReadablePath: may agent read this file? (memory search results, listings.)
func ReadablePath(h *hive.Hive, agent, path string) bool {
	p, _ := Load(h)
	if p == nil {
		return true
	}
	lv := ClearanceOf(h, p, agent)
	if t := topicOf(h, path); t != "" && p.Above(p.DeliverableLevel(h, t), lv) {
		return false
	}
	for _, hp := range p.HiddenPaths(lv) {
		if rel, err := filepath.Rel(hp, path); err == nil && !strings.HasPrefix(rel, "..") {
			return false
		}
	}
	return true
}

// SecretLabelledAbove is SecretOK only for a name the policy labels
// explicitly: office variables (provider keys, PATH-like settings) are not
// "unlabelled secrets" and keep working under the default label.
func SecretLabelledAbove(h *hive.Hive, agent, name string) string {
	p, _ := Load(h)
	if p == nil {
		return ""
	}
	if _, ok := p.Labels.Secrets[name]; !ok {
		return ""
	}
	return SecretOK(h, agent, name)
}
