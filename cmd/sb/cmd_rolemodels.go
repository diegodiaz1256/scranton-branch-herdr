package main

// Default model and effort per kind of agent (office/rolemodels.go): the
// office settings form's rows and `sb office settings`.

import (
	"errors"
	"flag"
	"fmt"
	"strings"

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
func cmdOfficeSettings(args []string) error {
	fs := flag.NewFlagSet("office settings", flag.ContinueOnError)
	set := map[string]*string{}
	for _, c := range office.RoleClasses {
		set[c] = fs.String(c, "\x00", "default model and effort for "+c+": \"engine=model/effort, …\" (\"\" clears)")
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return errors.New("usage: sb office settings [--god|--hire|--temp \"claude=opus/high, codex=gpt-6-sol\"]")
	}
	_, h, err := openHive()
	if err != nil {
		return err
	}
	for _, c := range office.RoleClasses {
		if *set[c] != "\x00" {
			if err := office.SetRoleDefaults(h, c, *set[c]); err != nil {
				return err
			}
		}
	}
	fmt.Print(officeSettingsText(h))
	return nil
}

func officeSettingsText(h *hive.Hive) string {
	o := h.Office()
	var b strings.Builder
	fmt.Fprintf(&b, "office %s\n", h.Name())
	fmt.Fprintf(&b, "  project            %s\n", orDefaultStr(o.Project, "(none)"))
	fmt.Fprintf(&b, "  hire without asking %v\n", o.AutoApproveHires)
	fmt.Fprintf(&b, "  daily cap, agent   %s\n", capText(o.CostCapUSD))
	fmt.Fprintf(&b, "  daily cap, office  %s\n", capText(o.OfficeCapUSD))
	for _, c := range office.RoleClasses {
		fmt.Fprintf(&b, "  %-18s %s\n", strings.ToLower(roleModelLabels[c]), orDefaultStr(office.FormatRoleDefaults(o.RoleModels[c]), "engine default"))
	}
	return b.String()
}

func capText(v float64) string {
	if v == 0 {
		return "none"
	}
	return fmt.Sprintf("$%g", v)
}
