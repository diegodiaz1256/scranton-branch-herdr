package main

// "Apply the sb update" as a dialog: every agent on an old sb, what a
// restart now would make it lose, and what to do with each one: restart it
// now, when it is free, or not.

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

type staleMsg struct {
	list []office.StaleAgent
	err  error
}

var updateWords = map[string]string{office.UpdateNow: "restart now", office.UpdateLater: "when it is free", office.UpdateLeave: "leave it"}

func (m *tuiModel) openUpdate() tea.Cmd {
	m.modal = newText("Apply the sb update", []string{"looking at the agents…"})
	m.modal.tag = "update"
	c, h := m.c, m.h
	if c == nil || h == nil {
		return nil
	}
	return func() tea.Msg {
		l, err := office.StaleAgents(c, h)
		return staleMsg{l, err}
	}
}

func (m *tuiModel) updateLoaded(msg staleMsg) {
	if m.modal == nil || m.modal.tag != "update" {
		return // closed meanwhile
	}
	switch {
	case msg.err != nil:
		m.modal.text = []string{"herdr did not answer: " + msg.err.Error()}
		return
	case len(msg.list) == 0:
		m.modal.text = []string{"Every agent runs this sb.", "", "Its gateways and dashboards reload by themselves."}
		return
	}
	m.modal = newUpdateDialog(msg.list)
}

func newUpdateDialog(list []office.StaleAgent) *modal {
	do := map[string]string{}
	for _, s := range list {
		do[s.Name] = office.UpdateNow
		if len(s.Blockers) > 0 {
			do[s.Name] = office.UpdateLater
		}
	}
	sel := 0
	md := &modal{kind: mCustom, title: "Apply the sb update", wide: 100, tag: "update"}
	set := func(w string) { do[list[sel].Name] = w }
	apply := func(m *tuiModel) tea.Cmd {
		c, h := m.c, m.h
		m.modal = nil
		m.status = "applying the update…"
		return m.soloBusy(m.run(func() statusMsg {
			return statusMsg{text: applyUpdate(c, h, func(s office.StaleAgent) string {
				w := do[s.Name]
				if w == "" || w == office.UpdateNow && len(s.Blockers) > 0 && !hadBlockers(list, s.Name) {
					return office.UpdateLater // new here, or it started something while the dialog was open
				}
				return w
			}), reload: true}
		}))
	}
	md.body = func(m *tuiModel, cw, room int) ([]string, []bz) {
		var body []string
		var zs []bz
		add := func(s string) {
			for _, l := range wrapText(s, cw, 0) {
				body = append(body, stCream.Render(l))
			}
		}
		add("These agents run the sb from before the update. A restart keeps the session, not what runs at that moment.")
		body = append(body, "")
		per := max((room-len(body)-3)/2, 1)
		top := listTop(sel, len(list), per)
		for i := top; i < min(top+per, len(list)); i++ {
			s := list[i]
			l := "  " + fit(hive.Clean(s.Name, 32), 16) + stGold.Render(updateWords[do[s.Name]])
			if i == sel {
				l = selLine(l, cw)
			}
			why := "free"
			if !s.Live {
				why = "not running"
			} else if len(s.Blockers) > 0 {
				why = strings.Join(s.Blockers, "; ")
			}
			zs = append(zs, bz{len(body), 0, cw, "up:" + itoa(i)})
			body = append(body, l, "    "+stDim.Render(clip(hive.Clean(why, 200), cw-4)))
		}
		body = append(body, "")
		btns, bzs := flowButtons([]btnSpec{{"⏎", "Apply", "up:go", true}, {"n", "Now", "up:n", false}, {"f", "When free", "up:f", false}, {"l", "Leave", "up:l", false}, {"Esc", "Cancel", "cancel", false}}, cw)
		for _, z := range bzs {
			z.line += len(body)
			zs = append(zs, z)
		}
		return append(body, btns...), zs
	}
	act := func(m *tuiModel, k string) tea.Cmd {
		switch k {
		case "up", "k":
			sel = max(sel-1, 0)
		case "down", "j":
			sel = min(sel+1, len(list)-1)
		case "n":
			set(office.UpdateNow)
		case "f":
			set(office.UpdateLater)
		case "l":
			set(office.UpdateLeave)
		case "enter", "go":
			return apply(m)
		case "esc", "q", "cancel":
			m.closeModal()
		}
		return nil
	}
	md.onKey = act
	md.onHit = func(m *tuiModel, id string, _ bool) tea.Cmd {
		id = strings.TrimPrefix(id, "up:")
		if id[0] >= '0' && id[0] <= '9' {
			sel = clampInt(atoiSafe(id), 0, len(list)-1)
			return nil
		}
		return act(m, id)
	}
	return md
}

func hadBlockers(list []office.StaleAgent, name string) bool {
	for _, s := range list {
		if s.Name == name {
			return len(s.Blockers) > 0
		}
	}
	return false
}
