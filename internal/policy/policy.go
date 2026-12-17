// Package policy holds an office's sensitivity zones: ordered confidentiality
// levels, what each level allows (engines, egress, mail, gateway rules), the
// labels on folders, connectors, secrets and runners, and each agent's
// clearance. It decides; the callers enforce (sandbox, connectors, router,
// supervisor).
//
// The full policy (dictionary terms, custom regexes) lives in the office's
// secrets folder, which no agent can read. What agents may read is the
// derived, term-free public view under <hive>/policy/ (public.go).
package policy

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"scranton-branch-herdr/internal/anon"
)

// Mail actions for a message that goes down a level (sender above recipient).
const (
	MailBlock   = "block"   // not delivered, the sender is told
	MailRedact  = "redact"  // delivered with the sensitive values taken out
	MailSignoff = "signoff" // held for the human, who sees the redacted text
	MailAllow   = "allow"   // delivered as written
	// MailPseudonymize: delivered with the sensitive values swapped for
	// office-wide placeholders («MAIL-EMAIL_1», mailmap.go) that are put back
	// when mail reaches an agent cleared for them again.
	MailPseudonymize = "pseudonymize"
)

// Policy is the file the human keeps (policy.json or policy.yaml to import).
type Policy struct {
	Version int    `json:"version"`
	Name    string `json:"name,omitempty"`
	// Levels, lowest first: the order is the hierarchy.
	Levels []Level `json:"levels"`
	// DefaultClearance: an agent with none set. Default: the lowest level.
	DefaultClearance string `json:"default_clearance,omitempty"`
	// DefaultLabel: what is not labelled (a folder, a connector, a secret...).
	// Default: the lowest level.
	DefaultLabel string     `json:"default_label,omitempty"`
	Labels       Labels     `json:"labels,omitempty"`
	Dictionary   Dictionary `json:"dictionary,omitempty"`
	// Intake: which incoming work is held for the human's review before it
	// reaches its recipient (intake.go). Empty: nothing is held.
	Intake []IntakeRule `json:"intake,omitempty"`
}

// Level is one confidentiality zone.
type Level struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	// Providers: what an agent cleared for this level may run on. Empty: any.
	Providers []Provider `json:"providers,omitempty"`
	// RequireZeroRetention: only providers marked zero_retention count.
	RequireZeroRetention bool    `json:"require_zero_retention,omitempty"`
	Gateway              Gateway `json:"gateway,omitempty"`
	Egress               Egress  `json:"egress,omitempty"`
	// MailDown: a message from this level to a recipient cleared lower
	// (block | redact | pseudonymize | signoff | allow). Default block.
	MailDown  string    `json:"mail_down,omitempty"`
	Retention Retention `json:"retention,omitempty"`
	// Prompt: the policy text the agent is given, in the human's words.
	Prompt string `json:"prompt,omitempty"`
}

// Provider is one allowed way to reach a model.
type Provider struct {
	Engine string `json:"engine,omitempty"` // claude, codex... ("" or *: any)
	// Models: glob patterns ("claude-sonnet-*"); empty: any.
	Models []string `json:"models,omitempty"`
	// Endpoint: "default" (the engine's public API), "local" (loopback), or a
	// URL glob ("https://*.corp.example/*").
	Endpoint      string `json:"endpoint,omitempty"`
	ZeroRetention bool   `json:"zero_retention,omitempty"`
	// GatewayExempt: an on-prem endpoint (a URL pattern) whose traffic does
	// not go through the AI gateway at a level that requires it, as a
	// loopback model does not. Only with an explicit URL pattern.
	GatewayExempt bool `json:"gateway_exempt,omitempty"`
}

// Gateway: the AI gateway between the CLI and its model API.
type Gateway struct {
	Required bool `json:"required,omitempty"`
	// Actions: entity -> pseudonymize | mask | generalize | block | allow.
	Actions map[string]string `json:"actions,omitempty"`
	Default string            `json:"default,omitempty"` // default pseudonymize
	// Allow: values and domains that are public and left alone.
	Allow []string `json:"allow,omitempty"`
}

// Egress: what leaves the office.
type Egress struct {
	DenyWeb        bool `json:"deny_web,omitempty"`        // web search and fetch
	DenyConnectors bool `json:"deny_connectors,omitempty"` // every external connector
	DenyTriggers   bool `json:"deny_triggers,omitempty"`   // schedules and triggers that post outside
}

// Retention: how long what an agent at this level leaves behind is kept.
type Retention struct {
	AuditDays int `json:"audit_days,omitempty"` // the policy audit log
	MailDays  int `json:"mail_days,omitempty"`  // filed mail (inbox/.done, outbox/.sent) of its agents
}

// Labels put levels on things. The first matching glob wins.
type Labels struct {
	Paths        []PathLabel       `json:"paths,omitempty"`
	Deliverables []PathLabel       `json:"deliverables,omitempty"` // relative to research/
	Connectors   map[string]string `json:"connectors,omitempty"`
	Secrets      map[string]string `json:"secrets,omitempty"`
	Runners      map[string]string `json:"runners,omitempty"`
	Triggers     map[string]string `json:"triggers,omitempty"` // trigger id -> level (intake rules read it)
}

// PathLabel: a folder (or glob) and its level.
type PathLabel struct {
	Glob  string `json:"glob"`
	Level string `json:"level"`
}

// Dictionary: what the company calls sensitive.
type Dictionary struct {
	People    []string     `json:"people,omitempty"`
	Customers []string     `json:"customers,omitempty"`
	Projects  []string     `json:"projects,omitempty"` // codenames
	Terms     []anon.Term  `json:"terms,omitempty"`
	Regexes   []anon.Regex `json:"regexes,omitempty"`
	// InternalDomains: the company's own domains. Hosts under them, and the
	// URLs that name them, become «GITLAB_HOST_1», «ATLASSIAN_HOST_2»…
	// (anon/hosts.go): the kind comes from HostKinds, then a built-in table.
	InternalDomains []string        `json:"internal_domains,omitempty"`
	HostKinds       []anon.HostKind `json:"host_kinds,omitempty"`
	// HostKeepPath: keep a URL's scheme, port and path visible and replace
	// only its host (the model keeps the context). Off: the whole URL is
	// one placeholder.
	HostKeepPath bool `json:"host_keep_path,omitempty"`
}

var levelRe = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,23}$`)

// Rank is the level's place (0 = lowest), -1 if unknown.
func (p *Policy) Rank(level string) int {
	for i, l := range p.Levels {
		if l.Name == level {
			return i
		}
	}
	return -1
}

// Level returns a level by name.
func (p *Policy) Level(name string) *Level {
	if i := p.Rank(name); i >= 0 {
		return &p.Levels[i]
	}
	return nil
}

// Lowest is the first level's name.
func (p *Policy) Lowest() string {
	if len(p.Levels) == 0 {
		return ""
	}
	return p.Levels[0].Name
}

// DefaultClear is the clearance of an agent with none set.
func (p *Policy) DefaultClear() string {
	if p.DefaultClearance != "" {
		return p.DefaultClearance
	}
	return p.Lowest()
}

// DefaultLab is the label of what is not labelled.
func (p *Policy) DefaultLab() string {
	if p.DefaultLabel != "" {
		return p.DefaultLabel
	}
	return p.Lowest()
}

// Higher is the higher of two levels (an unknown one counts as the top).
func (p *Policy) Higher(a, b string) string {
	ra, rb := p.Rank(a), p.Rank(b)
	if ra < 0 {
		return a
	}
	if rb < 0 || ra >= rb {
		return a
	}
	return b
}

// Validate says what is wrong with the policy, all of it.
func (p *Policy) Validate() error {
	var errs []string
	bad := func(f string, a ...any) { errs = append(errs, fmt.Sprintf(f, a...)) }
	if len(p.Levels) < 2 {
		bad("levels: at least two (lowest first), e.g. public, internal, confidential, restricted")
	}
	seen := map[string]bool{}
	for i, l := range p.Levels {
		switch {
		case !levelRe.MatchString(l.Name):
			bad("levels[%d].name %q: lowercase letters, digits, - and _ (max 24)", i, l.Name)
		case seen[l.Name]:
			bad("levels[%d]: %q twice", i, l.Name)
		}
		seen[l.Name] = true
		switch l.MailDown {
		case "", MailBlock, MailRedact, MailPseudonymize, MailSignoff, MailAllow:
		default:
			bad("level %s: mail_down %q: block, redact, pseudonymize, signoff or allow", l.Name, l.MailDown)
		}
		for ent, a := range l.Gateway.Actions {
			if !anon.ValidAction(a) {
				bad("level %s: gateway.actions.%s: %q is not pseudonymize, mask, generalize, block or allow", l.Name, ent, a)
			}
		}
		if l.Gateway.Default != "" && !anon.ValidAction(l.Gateway.Default) {
			bad("level %s: gateway.default %q", l.Name, l.Gateway.Default)
		}
		for j, pr := range l.Providers {
			for _, m := range pr.Models {
				if _, err := filepath.Match(m, "x"); err != nil {
					bad("level %s: providers[%d].models %q: %v", l.Name, j, m, err)
				}
			}
			if _, err := endpointMatch(pr.Endpoint, "default", ""); err != nil {
				bad("level %s: providers[%d].endpoint %q: %v", l.Name, j, pr.Endpoint, err)
			}
			if pr.GatewayExempt && !strings.Contains(pr.Endpoint, "://") {
				bad("level %s: providers[%d].gateway_exempt needs an explicit endpoint URL pattern (https://llm.internal.example/*), not %q", l.Name, j, pr.Endpoint)
			}
		}
		if l.Retention.AuditDays < 0 || l.Retention.MailDays < 0 {
			bad("level %s: retention days cannot be negative", l.Name)
		}
	}
	chk := func(what, lv string) {
		if lv != "" && p.Rank(lv) < 0 {
			bad("%s: unknown level %q (levels: %s)", what, lv, strings.Join(p.names(), ", "))
		}
	}
	chk("default_clearance", p.DefaultClearance)
	chk("default_label", p.DefaultLabel)
	for i, l := range p.Labels.Paths {
		chk(fmt.Sprintf("labels.paths[%d]", i), l.Level)
		if l.Glob == "" {
			bad("labels.paths[%d]: empty glob", i)
		} else if _, err := globRe(l.Glob); err != nil {
			bad("labels.paths[%d].glob %q: %v", i, l.Glob, err)
		}
	}
	for i, l := range p.Labels.Deliverables {
		chk(fmt.Sprintf("labels.deliverables[%d]", i), l.Level)
	}
	for _, m := range []struct {
		n string
		v map[string]string
	}{{"connectors", p.Labels.Connectors}, {"secrets", p.Labels.Secrets}, {"runners", p.Labels.Runners}, {"triggers", p.Labels.Triggers}} {
		for k, lv := range m.v {
			chk("labels."+m.n+"."+k, lv)
		}
	}
	for i, r := range p.Intake {
		if err := r.validate(p); err != nil {
			bad("intake[%d]: %v", i, err)
		}
	}
	if _, err := anon.NewEngine(p.AnonRules(p.Lowest(), nil)); err != nil {
		bad("dictionary: %v", err)
	}
	if len(errs) > 0 {
		return errors.New("policy: " + strings.Join(errs, "; "))
	}
	return nil
}

func (p *Policy) names() []string {
	var n []string
	for _, l := range p.Levels {
		n = append(n, l.Name)
	}
	return n
}

// AnonRules is what the gateway applies for an agent cleared at level:
// that level's actions, the whole dictionary, and the vault's values.
func (p *Policy) AnonRules(level string, secrets []string) anon.Rules {
	r := anon.Rules{Secrets: secrets}
	if l := p.Level(level); l != nil {
		r.Actions, r.Default, r.Allow = l.Gateway.Actions, l.Gateway.Default, l.Gateway.Allow
	}
	d := p.Dictionary
	for _, v := range d.People {
		r.Terms = append(r.Terms, anon.Term{Value: v, Entity: "person"})
	}
	for _, v := range d.Customers {
		r.Terms = append(r.Terms, anon.Term{Value: v, Entity: "customer"})
	}
	for _, v := range d.Projects {
		r.Terms = append(r.Terms, anon.Term{Value: v, Entity: "project"})
	}
	r.Terms = append(r.Terms, d.Terms...)
	r.Regexes = d.Regexes
	if len(d.InternalDomains) > 0 {
		r.Hosts = &anon.HostRules{Internal: d.InternalDomains, Kinds: d.HostKinds, KeepPath: d.HostKeepPath}
	}
	r.Reserved = p.ExampleTokens()
	return r
}

// ExampleTokens: the placeholders the policy's own texts cite (a level's
// prompt), which no value is ever given: an agent that copies an example
// gets nothing real back in its place. Write examples as «PERSON_n».
func (p *Policy) ExampleTokens() []string {
	var out []string
	for _, l := range p.Levels {
		out = append(out, anon.FindTokens(l.Prompt+" "+l.Description)...)
	}
	return out
}

// Template is the starting policy of `sb policy init`.
func Template() *Policy {
	return &Policy{
		Name: "Company AI policy",
		Levels: []Level{
			{Name: "public", Description: "Published or publishable information.",
				Prompt: "Public material. You may use and share it freely, but never mix in anything from a higher zone."},
			{Name: "internal", Description: "Internal business information, not for outside the company.",
				MailDown: MailRedact,
				Prompt:   "Internal material. Keep it inside the office: do not post it to outside services or publish it."},
			{Name: "confidential", Description: "Customer, personal and financial data.",
				MailDown: MailSignoff,
				Gateway: Gateway{Required: true, Actions: map[string]string{
					"email": "pseudonymize", "phone": "pseudonymize", "iban": "mask", "card": "mask",
					"national_id": "mask", "ip": "generalize", "secret": "mask", "person": "pseudonymize"}},
				Egress: Egress{DenyWeb: true, DenyTriggers: true},
				Prompt: "Confidential material: customer, personal and financial data. Placeholders such as «PERSON_n» stand for real people or values: use them as they are and never try to guess or reconstruct what is behind one."},
			{Name: "restricted", Description: "Regulated or secret data; only local or zero-retention models.",
				MailDown:             MailBlock,
				RequireZeroRetention: true,
				Providers:            []Provider{{Endpoint: "local", ZeroRetention: true}, {Endpoint: "https://*.corp.example/*", ZeroRetention: true}},
				Gateway:              Gateway{Required: true, Default: "pseudonymize", Actions: map[string]string{"card": "block", "secret": "block", "iban": "block"}},
				Egress:               Egress{DenyWeb: true, DenyConnectors: true, DenyTriggers: true},
				Retention:            Retention{AuditDays: 365},
				Prompt:               "Restricted material: regulated or secret data. Work only with what the task needs, say nothing about it outside this session, and ask the human when in doubt."},
		},
		DefaultClearance: "public",
		DefaultLabel:     "internal",
		Labels: Labels{
			Paths:      []PathLabel{{Glob: "~/work/finance/**", Level: "restricted"}},
			Connectors: map[string]string{},
		},
		Dictionary: Dictionary{Customers: []string{"Example Customer SA"}, Projects: []string{"Project Falcon"}},
	}
}

// canonical is the policy as stable JSON (sorted, indented).
func canonical(p *Policy) []byte {
	b, _ := json.MarshalIndent(p, "", "  ")
	return append(b, '\n')
}

// Parse reads a policy from JSON or YAML (a company policy file).
func Parse(data []byte) (*Policy, error) {
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	trim := bytes.TrimSpace(data)
	if len(trim) == 0 {
		return nil, errors.New("policy: empty file")
	}
	if trim[0] != '{' {
		v, err := parseYAML(string(data))
		if err != nil {
			return nil, fmt.Errorf("policy: yaml: %w", err)
		}
		b, err := json.Marshal(v)
		if err != nil {
			return nil, err
		}
		trim = b
	}
	var p Policy
	d := json.NewDecoder(bytes.NewReader(trim))
	d.DisallowUnknownFields()
	if err := d.Decode(&p); err != nil {
		return nil, fmt.Errorf("policy: %w", err)
	}
	return &p, p.Validate()
}

// ReadFile parses a policy file.
func ReadFile(path string) (*Policy, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Parse(b)
}

// Diff lists what changed from old to new as readable lines ("" paths use
// dots; list items by index). Values of the dictionary are named, not shown,
// when quiet is set (audit log).
func Diff(old, nw *Policy) []string {
	flat := func(p *Policy) map[string]string {
		m := map[string]string{}
		if p == nil {
			return m
		}
		var v any
		b, _ := json.Marshal(p)
		_ = json.Unmarshal(b, &v)
		flatten("", v, m)
		return m
	}
	a, b := flat(old), flat(nw)
	delete(a, "version")
	delete(b, "version")
	var keys []string
	for k := range a {
		keys = append(keys, k)
	}
	for k := range b {
		if _, ok := a[k]; !ok {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	var out []string
	for _, k := range slices.Compact(keys) {
		x, inA := a[k]
		y, inB := b[k]
		switch {
		case inA && !inB:
			out = append(out, "- "+k+" = "+x)
		case !inA && inB:
			out = append(out, "+ "+k+" = "+y)
		case x != y:
			out = append(out, "~ "+k+": "+x+" -> "+y)
		}
	}
	return out
}

func flatten(prefix string, v any, out map[string]string) {
	switch t := v.(type) {
	case map[string]any:
		for k, x := range t {
			flatten(join(prefix, k), x, out)
		}
	case []any:
		for i, x := range t {
			// Named levels are keyed by name so reordering shows as a move,
			// not as every field changing.
			key := fmt.Sprint(i)
			if m, ok := x.(map[string]any); ok {
				if n, ok := m["name"].(string); ok && prefix == "levels" {
					key = n
				}
			}
			flatten(join(prefix, key), x, out)
		}
		if prefix == "levels" {
			var names []string
			for _, x := range t {
				if m, ok := x.(map[string]any); ok {
					names = append(names, fmt.Sprint(m["name"]))
				}
			}
			out["levels.order"] = strings.Join(names, " < ")
		}
	default:
		b, _ := json.Marshal(t)
		out[prefix] = string(b)
	}
}

func join(a, b string) string {
	if a == "" {
		return b
	}
	return a + "." + b
}

// DiffPaths is Diff without the values: what changed, not what it says.
func DiffPaths(old, nw *Policy) []string {
	var out []string
	for _, l := range Diff(old, nw) {
		if i := strings.IndexAny(l[2:], " :"); i >= 0 {
			l = l[:2+i]
		}
		out = append(out, l)
	}
	return out
}
