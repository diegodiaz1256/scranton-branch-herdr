package main

// The quick menu (Alt+Shift+.): the focused agent's own actions first,
// then every office action (launcherMenu).

import (
	"slices"

	tea "github.com/charmbracelet/bubbletea"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

func (m *tuiModel) quickMenu(target string) []menuItem {
	if m.h == nil {
		return nil
	}
	if target == "" {
		return []menuItem{{"Hire an agent here", "", func(m *tuiModel) tea.Cmd { m.openHire(); return nil }}}
	}
	row := func() manageRow {
		r := manageRow{Name: target}
		if a, _ := office.LiveAgent(m.c, m.h, target); a != nil {
			r.Live, r.Pane, r.State = true, a.PaneID, a.Status
		}
		r.HumanHalted = office.HumanHalted(m.h, target)
		return r
	}
	act := func(k string) func(m *tuiModel) tea.Cmd {
		return func(m *tuiModel) tea.Cmd { return m.agentAction(k, row()) }
	}
	move := func(d int) func(m *tuiModel) tea.Cmd {
		return func(m *tuiModel) tea.Cmd {
			return m.run(func() statusMsg {
				order, err := office.MoveAgent(m.h, target, d)
				if err != nil {
					return failed(err.Error())
				}
				_, _ = office.RouteAndWake(m.c, m.h)
				return statusMsg{text: target + " is now Alt+" + itoa(slices.Index(order, target)+1)}
			})
		}
	}
	n := hive.Clean(office.DisplayName(m.h, target), 24)
	halt := "Halt " + n
	if office.HumanHalted(m.h, target) {
		halt = "Unhalt " + n
	}
	return []menuItem{
		{"Message " + n, "m", func(m *tuiModel) tea.Cmd { m.openMessage(target, ""); return nil }},
		{"Steer " + n + " mid-turn", "t", func(m *tuiModel) tea.Cmd { m.openSteer(target); return nil }},
		{"Edit " + n + " (name, role, model, sandbox…)", "e", func(m *tuiModel) tea.Cmd { m.openEdit(target); return nil }},
		{halt, "h", act("h")},
		{"Restart " + n + " (resumed)", "r", act("r")},
		{n + "'s inbox", "i", func(m *tuiModel) tea.Cmd { return m.openInbox(target) }},
		{"Move " + n + " up (Alt number)", "<", move(-1)},
		{"Move " + n + " down (Alt number)", ">", move(1)},
		{"Connectors and skills of " + n, "A", func(m *tuiModel) tea.Cmd { m.openAccess(target); return nil }},
		{"Fire " + n, "f", act("f")},
	}
}
