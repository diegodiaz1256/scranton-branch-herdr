package main

// The Memory view's dialog for condensing long memory.md files: on or off,
// and its settings (`sb memory condense`).

import (
	"fmt"

	tea "github.com/charmbracelet/bubbletea"

	"scranton-branch-herdr/internal/memory"
)

func (m *tuiModel) condenseLabel() string {
	if m.h != nil && !memory.Settings(m.h).On {
		return "Condense: off"
	}
	return "Condense: on"
}

func (m *tuiModel) openCondense() {
	if m.h == nil {
		return
	}
	s := memory.Settings(m.h)
	num := func(label string, v int, hint string) field {
		f := textField(label, fmt.Sprint(v), "")
		f.hint = hint
		return f
	}
	model := modelField("claude", s.Model)
	model.opts, model.labels = model.opts[1:], model.labels[1:] // it has its own default
	if s.Model != "" {
		model.opt--
	}
	model.hint = "a small one is enough; it spends your tokens"
	fs := []field{
		toggleField("Condense long notes", s.On, "older sections of a long memory.md become one summary; a copy is kept"),
		model,
		num("Over KB", s.OverKB, "condense a memory.md bigger than this"),
		num("Or sections", s.Sections, "or with more sections than this"),
		num("Keep newest", s.Keep, "sections kept word for word"),
		num("Every minutes", s.Every, "how often long files are looked for"),
	}
	m.modal = newForm("Condense long memory.md files", fs, func(m *tuiModel, v []string) tea.Cmd {
		set := map[string]string{}
		for i, k := range memory.CondenseKeys {
			set[k] = v[i+1]
		}
		err := memory.SetCondense(m.h, set)
		if err == nil {
			err = memory.TurnCondense(m.h, v[0] == "y")
		}
		if err != nil {
			m.modal.err = err.Error()
			return nil
		}
		m.modal = nil
		m.status = m.condenseLabel()
		return nil
	})
}
