package transfer

// Office templates: how an office is set up, without what is in it. Its
// settings (god powers, house rules, models, caps), its policy, its
// connectors without their secrets, and the git rules new agents start with.
// A new office takes one with `sb office new NAME --template T`.

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
	"scranton-branch-herdr/internal/policy"
)

// Template is one, as stored.
type Template struct {
	Name       string           `json:"name"`
	Note       string           `json:"note,omitempty"`
	From       string           `json:"from"` // the office it was saved from
	At         time.Time        `json:"at"`
	Settings   hive.Office      `json:"settings"`
	Policy     *policy.Policy   `json:"policy,omitempty"`
	Connectors []Connector      `json:"connectors,omitempty"`
	Git        []office.GitRule `json:"git,omitempty"` // of every new agent
	SSHHosts   []string         `json:"ssh_hosts,omitempty"`
}

// templatesDir is beside the offices' secrets, which no agent can read: a
// policy says what the company wants kept in.
func templatesDir() string { return filepath.Join(hive.StateBase(), "secrets", "office-templates") }

func templatePath(name string) (string, error) {
	if !hive.NameRe.MatchString(name) {
		return "", errors.New("template name must match [a-z][a-z0-9_-]{0,31}")
	}
	return filepath.Join(templatesDir(), name+".json"), nil
}

// Templates lists them by name.
func Templates() []Template {
	fs, _ := filepath.Glob(filepath.Join(templatesDir(), "*.json"))
	sort.Strings(fs)
	var out []Template
	for _, f := range fs {
		if t, err := LoadTemplate(strings.TrimSuffix(filepath.Base(f), ".json")); err == nil {
			out = append(out, *t)
		}
	}
	return out
}

// LoadTemplate reads one.
func LoadTemplate(name string) (*Template, error) {
	p, err := templatePath(name)
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(p)
	if os.IsNotExist(err) {
		return nil, fmt.Errorf("no template %q (sb office template list)", name)
	}
	if err != nil {
		return nil, err
	}
	var t Template
	if err := json.Unmarshal(b, &t); err != nil {
		return nil, fmt.Errorf("template %s: %w", name, err)
	}
	t.Name = name
	return &t, nil
}

// RemoveTemplate deletes one.
func RemoveTemplate(name string) error {
	p, err := templatePath(name)
	if err != nil {
		return err
	}
	if err := os.Remove(p); os.IsNotExist(err) {
		return fmt.Errorf("no template %q", name)
	} else if err != nil {
		return err
	}
	return nil
}

// instance keeps in to what belongs to one office only.
func instance(to *hive.Office, from hive.Office) {
	to.Orchestrator, to.AllowUnsandboxed, to.Name, to.Project, to.Projects = from.Orchestrator, from.AllowUnsandboxed, from.Name, from.Project, from.Projects
	to.Workspace, to.LastUsed, to.AgentOrder, to.Phone = from.Workspace, from.LastUsed, from.AgentOrder, from.Phone
}

// SaveTemplate makes template name of h. gitFrom: the agent whose git rules
// new agents get ("": the ones h gives its own).
func SaveTemplate(h *hive.Hive, name, note, gitFrom string, force bool) (*Template, error) {
	p, err := templatePath(name)
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(p); err == nil && !force {
		return nil, fmt.Errorf("template %s exists (--force replaces it)", name)
	}
	o := h.Office()
	t := &Template{Name: name, Note: hive.Clean(note, 200), From: h.Name(), At: time.Now().UTC(), Settings: o}
	instance(&t.Settings, hive.Office{})
	if t.Policy, err = policy.Load(h); err != nil {
		return nil, fmt.Errorf("its policy cannot be read: %w", err)
	}
	conns, err := office.LoadConnectors(h)
	if err != nil {
		return nil, err
	}
	red := &Redactor{}
	seedRedactor(conns, red)
	for _, id := range slices.Sorted(maps.Keys(conns)) {
		c := exportConnector(id, conns[id], nil, red, map[string]bool{})
		c.Agents, c.Access = templateGrants(conns[id], o.Orchestrator)
		t.Connectors = append(t.Connectors, c)
	}
	acc := office.LoadAccess(h)
	t.SSHHosts, t.Git = acc.SSHHosts, acc.GitNew
	if gitFrom != "" {
		if t.Git = acc.Git[gitFrom]; len(t.Git) == 0 {
			return nil, fmt.Errorf("%s has no git rules", hive.Clean(gitFrom, 32))
		}
		t.Git = forAnyAgent(t.Git, gitFrom)
	}
	if err := os.MkdirAll(templatesDir(), 0o700); err != nil {
		return nil, err
	}
	b, err := json.MarshalIndent(t, "", "  ")
	if err != nil {
		return nil, err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return nil, err
	}
	return t, os.Rename(tmp, p)
}

// templateGrants keeps the grants that mean something in another office:
// everyone's and the orchestrator's (as "@orchestrator"). An agent's own
// name says nothing there: another agent of that name must not get them.
func templateGrants(c office.Connector, god string) ([]string, map[string]string) {
	if len(c.Agents) == 0 || slices.Contains(c.Agents, "*") {
		return nil, map[string]string{"*": c.Level("*")}
	}
	if god != "" && c.Allowed(god) {
		return []string{"@orchestrator"}, map[string]string{"@orchestrator": c.Level(god)}
	}
	return []string{"-"}, nil // nobody, until you grant it
}

// forAnyAgent turns the refs of one agent's branches into <agent>'s.
func forAnyAgent(rules []office.GitRule, agent string) []office.GitRule {
	out := slices.Clone(rules)
	for i := range out {
		out[i].Refs = slices.Clone(out[i].Refs)
		for j, r := range out[i].Refs {
			parts := strings.Split(r, "/")
			for k := range parts {
				if parts[k] == agent {
					parts[k] = "<agent>"
				}
			}
			out[i].Refs[j] = strings.Join(parts, "/")
		}
	}
	return out
}

// ApplyTemplate sets h up as t says. What h already has stays when t says
// nothing of it: its connectors are kept, and the policy is a new version
// (sb policy history). It returns what is left for the human.
func ApplyTemplate(h *hive.Hive, t *Template, who string) (notes []string, err error) {
	warn := func(f string, a ...any) { notes = append(notes, fmt.Sprintf(f, a...)) }
	have, err := office.LoadConnectors(h)
	if err != nil {
		return nil, err
	}
	// The policy first: with it in force nothing of the rest can be used
	// by an agent it does not let.
	if t.Policy != nil {
		if _, err := policy.Save(h, t.Policy, who); err != nil {
			return nil, fmt.Errorf("policy: %w", err)
		}
	}
	if err := h.UpdateOffice(func(o *hive.Office) {
		was := *o
		*o = t.Settings
		instance(o, was)
	}); err != nil {
		return notes, err
	}
	god := h.Office().Orchestrator
	add := importConnectors(t.Connectors, func(a string) string {
		if a == "@orchestrator" {
			return god
		}
		return a
	}, warn)
	for id, c := range add {
		if _, ok := have[id]; ok {
			warn("connector %s: this office has one already, kept", id)
			continue
		}
		have[id] = c
	}
	if len(add) > 0 {
		if err := office.SaveConnectors(h, have); err != nil {
			return notes, err
		}
	}
	if len(t.Git) > 0 {
		if err := office.SetNewAgentGit(h, t.Git); err != nil {
			return notes, err
		}
	}
	if len(t.SSHHosts) > 0 {
		if err := office.SetSSHHosts(h, t.SSHHosts); err != nil {
			return notes, err
		}
	}
	h.Log(map[string]any{"kind": "template-applied", "template": t.Name})
	sort.Strings(notes)
	return notes, nil
}

// Lines describe a template to the human.
func (t *Template) Lines() []string {
	o := t.Settings
	out := []string{t.Name + "   from office " + t.From + ", " + t.At.Local().Format("2006-01-02 15:04")}
	add := func(k, v string) {
		if v != "" {
			out = append(out, fmt.Sprintf("  %-12s %s", k, v))
		}
	}
	add("note", t.Note)
	if t.Policy != nil {
		add("policy", strings.TrimSpace(t.Policy.Name+" ("+fmt.Sprint(len(t.Policy.Levels))+" levels)"))
	}
	var ms []string
	for _, c := range office.RoleClasses {
		if s := office.FormatRoleDefaults(o.RoleModels[c]); s != "" {
			ms = append(ms, c+": "+s)
		}
	}
	add("models", strings.Join(ms, "; "))
	var cs []string
	for _, c := range t.Connectors {
		cs = append(cs, c.ID)
	}
	add("connectors", strings.Join(cs, ", "))
	for i, r := range t.Git {
		k := ""
		if i == 0 {
			k = "git rules"
		}
		add(k, r.String())
	}
	if o.Instructions != "" {
		add("house rules", hive.Clean(strings.ReplaceAll(o.Instructions, "\n", " · "), 160))
	}
	p, _ := json.Marshal(o.Powers())
	add("god powers", strings.NewReplacer("{", "", "}", "", `"`, "", ",", ", ").Replace(string(p)))
	return out
}
