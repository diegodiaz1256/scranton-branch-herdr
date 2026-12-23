package main

// Default model and effort per kind of agent (office/rolemodels.go): the
// office settings form's rows and `sb office settings`.

import (
	"fmt"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

var roleModelLabels = map[string]string{office.ClassGod: "Default model, god", office.ClassHire: "Default model, hires", office.ClassTemp: "Default model, temps"}

// roleModelFields are the settings form's rows, one per kind of agent.
func roleModelFields(o hive.Office) []field {
	var fs []field
	for _, c := range office.RoleClasses {
		fs = append(fs, withHint(textField(roleModelLabels[c], office.FormatRoleDefaults(o.RoleModels[c]), "engine default"),
			"engine=model/effort, comma separated, e.g. claude=sonnet/medium, pi=ollama/qwen3:30b; for new agents"))
	}
	return fs
}

// roleModelValues reads them back (v: the rows' values, in order); on an
// error, the row's label.
func roleModelValues(v []string) (map[string]map[string]hive.RoleModel, string, error) {
	out := map[string]map[string]hive.RoleModel{}
	for i, c := range office.RoleClasses {
		if i >= len(v) {
			break
		}
		m, err := office.ParseRoleDefaults(v[i])
		if err != nil {
			return nil, roleModelLabels[c], err
		}
		if len(m) > 0 {
			out[c] = m
		}
	}
	if len(out) == 0 {
		return nil, "", nil
	}
	return out, "", nil
}

// cmdOfficeSettings is `sb office settings`.
func capText(v float64) string {
	if v == 0 {
		return "none"
	}
	return fmt.Sprintf("$%g", v)
}
