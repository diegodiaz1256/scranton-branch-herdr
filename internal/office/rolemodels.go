package office

// Default model and effort per kind of agent (the app's shared/roleModels.ts):
// the orchestrator (god), the agents hired (hire) and temps (temp), per
// engine. Applied when an agent is created without a model or an effort of
// its own; never to an agent that exists (its launch spec keeps what it has).

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"scranton-branch-herdr/internal/hive"
)

// Kinds of agent for the defaults.
const (
	ClassGod  = "god"
	ClassHire = "hire"
	ClassTemp = "temp"
)

// RoleClasses in the order they are shown.
var RoleClasses = []string{ClassGod, ClassHire, ClassTemp}

// RoleDefault is the office's default for an agent of this class and engine.
func RoleDefault(h *hive.Hive, class, kind string) hive.RoleModel {
	return h.Office().RoleModels[class][orDefault(kind, "claude")]
}

// classOf: which defaults a new agent takes.
func classOf(h *hive.Hive, o HireOpts) string {
	switch {
	case o.Orchestrator || o.Name == h.Office().Orchestrator:
		return ClassGod
	case o.Temp:
		return ClassTemp
	}
	return ClassHire
}

// applyRoleDefaults fills a new agent's model and effort from the office's
// defaults when the hire did not say. An agent that exists keeps its own.
func applyRoleDefaults(h *hive.Hive, o *HireOpts) {
	if _, err := h.Role(o.Name); err == nil {
		return
	}
	d := RoleDefault(h, classOf(h, *o), o.Kind)
	if o.Model == "" && d.Model != "" && TakesModel(o.Kind) {
		o.Model = d.Model
	}
	if o.Effort == "" && d.Effort != "" && slices.Contains(Efforts(o.Kind), d.Effort) {
		o.Effort = d.Effort
	}
}

// ParseRoleDefaults reads "claude=opus/high, codex=gpt-6-sol, pi=ollama/qwen3:30b":
// engine=model, /effort after the model (an effort the engine has; a model
// with a / in it keeps it). "claude=/low" sets only the effort.
func ParseRoleDefaults(s string) (map[string]hive.RoleModel, error) {
	out := map[string]hive.RoleModel{}
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		kind, v, ok := strings.Cut(part, "=")
		kind, v = strings.TrimSpace(kind), strings.TrimSpace(v)
		if !ok || !KindRe.MatchString(kind) {
			return nil, fmt.Errorf("%q: engine=model[/effort], e.g. claude=opus/high", hive.Clean(part, 60))
		}
		var d hive.RoleModel
		if i := strings.LastIndex(v, "/"); i >= 0 && slices.Contains(Efforts(kind), v[i+1:]) {
			d.Effort, v = v[i+1:], v[:i]
		}
		d.Model = v
		if d.Model != "" && !modelRe.MatchString(d.Model) {
			return nil, fmt.Errorf("model %q: a model name or alias, without spaces", hive.Clean(d.Model, 60))
		}
		if d.Model != "" && !TakesModel(kind) {
			return nil, fmt.Errorf("%s takes its model from its own config, not from sb", kind)
		}
		if d != (hive.RoleModel{}) {
			out[kind] = d
		}
	}
	return out, nil
}

// FormatRoleDefaults is ParseRoleDefaults' input for these defaults.
func FormatRoleDefaults(m map[string]hive.RoleModel) string {
	var kinds []string
	for k := range m {
		kinds = append(kinds, k)
	}
	sort.Strings(kinds)
	var parts []string
	for _, k := range kinds {
		v := m[k].Model
		if m[k].Effort != "" {
			v += "/" + m[k].Effort
		}
		parts = append(parts, k+"="+v)
	}
	return strings.Join(parts, ", ")
}

// SetRoleDefaults replaces one class's defaults (text as ParseRoleDefaults).
func SetRoleDefaults(h *hive.Hive, class, text string) error {
	if !slices.Contains(RoleClasses, class) {
		return fmt.Errorf("kind of agent %q: god, hire or temp", class)
	}
	m, err := ParseRoleDefaults(text)
	if err != nil {
		return err
	}
	return h.UpdateOffice(func(o *hive.Office) {
		if o.RoleModels == nil {
			o.RoleModels = map[string]map[string]hive.RoleModel{}
		}
		if len(m) == 0 {
			delete(o.RoleModels, class)
		} else {
			o.RoleModels[class] = m
		}
		if len(o.RoleModels) == 0 {
			o.RoleModels = nil
		}
	})
}
