package main

// The Setup view's API keys and variables (office/env.go).

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

func keysSummary() string {
	var have []string
	keys := office.LoadKeys()
	for _, b := range office.Backends {
		if keys[b.ID] != "" {
			have = append(have, b.Label)
		}
	}
	if len(have) == 0 {
		return "none"
	}
	return strings.Join(have, ", ")
}

func envSummary(h *hive.Hive) string {
	var ns []string
	for _, v := range office.LoadEnv(h) {
		ns = append(ns, v.Name)
	}
	if len(ns) == 0 {
		return "none"
	}
	return strings.Join(ns, ", ")
}

// openKeys: one box per provider. Empty keeps the key; "-" removes it.
func (m *tuiModel) openKeys() {
	keys := office.LoadKeys()
	var fs []field
	for _, b := range office.Backends {
		ph := "not set"
		if keys[b.ID] != "" {
			ph = "set (empty keeps it, - removes it)"
		}
		fs = append(fs, withHint(secretField(b.Label, "", ph), b.EnvVar+": the key, env:NAME or op://vault/item/field"))
	}
	m.modal = newForm("API keys (this computer)", fs, func(m *tuiModel, v []string) tea.Cmd {
		for i, b := range office.Backends {
			val := strings.TrimSpace(v[i])
			switch val {
			case "":
				continue
			case "-":
				val = ""
			}
			if err := office.SetKey(b.ID, val); err != nil {
				return m.modal.fail(b.Label, err.Error())
			}
		}
		m.modal = nil
		m.status = "keys saved: agents get them at their next start"
		return nil
	})
	m.modal.ok = "Save"
}

// openEnv: NAME=value per line, @a,b limits one to those agents.
func (m *tuiModel) openEnv() {
	if m.h == nil {
		return
	}
	var lines []string
	for _, v := range office.LoadEnv(m.h) {
		l := v.Name + "=" + v.Value
		if len(v.Agents) > 0 {
			l += " @" + strings.Join(v.Agents, ",")
		}
		lines = append(lines, l)
	}
	was := strings.Join(lines, "\n")
	m.modal = newForm("Variables of office "+hive.Clean(m.h.Name(), 32), []field{
		withHint(areaField("Variables", was, "NODE_ENV=development\nAPI_URL=http://localhost:3000 @jim,pam"), "not secret: every agent (or the ones after @) can read them"),
	}, func(m *tuiModel, v []string) tea.Cmd {
		want := map[string]office.EnvVar{}
		for _, l := range strings.Split(v[0], "\n") {
			l = strings.TrimSpace(l)
			if l == "" || strings.HasPrefix(l, "#") {
				continue
			}
			var agents []string
			if i := strings.LastIndex(l, " @"); i >= 0 {
				for _, a := range strings.Split(l[i+2:], ",") {
					if a = strings.TrimSpace(a); a != "" {
						agents = append(agents, a)
					}
				}
				l = strings.TrimSpace(l[:i])
			}
			k, val, ok := strings.Cut(l, "=")
			if !ok || strings.TrimSpace(k) == "" {
				return m.modal.fail("Variables", "each line is NAME=value: "+hive.Clean(l, 40))
			}
			want[strings.TrimSpace(k)] = office.EnvVar{Name: strings.TrimSpace(k), Value: val, Agents: agents}
		}
		for _, old := range office.LoadEnv(m.h) {
			if _, keep := want[old.Name]; !keep {
				_ = office.SetEnv(m.h, old.Name, "", nil)
			}
		}
		for _, e := range want {
			if err := office.SetEnv(m.h, e.Name, e.Value, e.Agents); err != nil {
				return m.modal.fail("Variables", err.Error())
			}
		}
		m.modal = nil
		m.status = "variables saved: agents get them at their next start"
		return nil
	})
	m.modal.ok = "Save"
}
