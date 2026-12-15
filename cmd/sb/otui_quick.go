package main

// The quick menu (Alt+Shift+.): the focused agent's own actions first,
// then every office action (launcherMenu).

import (
	"fmt"
	"slices"

	tea "github.com/charmbracelet/bubbletea"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

// viewNav: the views the quick menu opens (sb action view-<name>).
var viewNav = map[string]int{"agents": navAgents, "activity": navActivity, "conversations": navConvs, "tasks": navTasks,
	"deliverables": navDelivs, "hires": navHires, "cost": navCost, "memory": navMemory, "connectors": navConns,
	"skills": navSkills, "schedules": navSchedules, "secrets": navSecrets, "setup": navSetup}

// after: the popup closes and the action runs where the human is.
func after(id string) func(m *tuiModel) tea.Cmd {
	return func(m *tuiModel) tea.Cmd { m.after = id; return tea.Quit }
}

func (m *tuiModel) quickMenu(target string) []menuItem {
	if m.h == nil {
		return nil
	}
	var items []menuItem
	if target == "" {
		items = append(items, menuItem{"Hire an agent here", "", func(m *tuiModel) tea.Cmd { m.openHire(); return nil }})
	} else {
		items = append(items, m.agentItems(target)...)
	}
	// Every other agent: go to it, or change it without going there.
	for i, a := range office.Order(m.h) {
		if a == target {
			continue
		}
		n := hive.Clean(office.DisplayName(m.h, a), 24)
		k := ""
		if i < 9 {
			k = fmt.Sprintf("Alt+%d", i+1)
		}
		items = append(items, menuItem{"Go to " + n, k, after(fmt.Sprintf("agent-%d", i+1))})
		a := a
		items = append(items, menuItem{"Edit " + n + " (permissions, sandbox, model…)", "", func(m *tuiModel) tea.Cmd { m.openEdit(a); return nil }})
	}
	for _, v := range []struct{ id, title string }{{"deliverables", "Deliverables: the files agents made"}, {"tasks", "Tasks"},
		{"conversations", "Conversations (mail)"}, {"activity", "Activity"}, {"memory", "Shared memory"}, {"cost", "Cost / Limits and usage windows"},
		{"connectors", "Connectors"}, {"skills", "Skills"}, {"schedules", "Schedules"}, {"secrets", "Secrets & runners (approve runs, grants)"}, {"hires", "Hires to review"}, {"agents", "Agents (list and graph)"}, {"setup", "Setup (API keys, variables, god powers…)"}} {
		items = append(items, menuItem{"Open " + v.title, "", after("view-" + v.id)})
	}
	return items
}

// agentItems: what the quick menu does to the focused agent.
func (m *tuiModel) agentItems(target string) []menuItem {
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
		{"Edit " + n + " (name, role, model, permissions, sandbox…)", "e", func(m *tuiModel) tea.Cmd { m.openEdit(target); return nil }},
		{halt, "h", act("h")},
		{"Restart " + n + " (resumed)", "r", act("r")},
		{n + "'s inbox", "i", func(m *tuiModel) tea.Cmd { return m.openInbox(target) }},
		{"Move " + n + " up (Alt number)", "<", move(-1)},
		{"Move " + n + " down (Alt number)", ">", move(1)},
		{"Connectors and skills of " + n, "A", func(m *tuiModel) tea.Cmd { m.openAccess(target); return nil }},
		{"Fire " + n, "f", act("f")},
	}
}
