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
	"skills": navSkills, "schedules": navSchedules, "secrets": navSecrets, "setup": navSetup, "changes": navChanges}

// after: the popup closes and the action runs where the human is.
func after(id string) func(m *tuiModel) tea.Cmd {
	return func(m *tuiModel) tea.Cmd { m.after = id; return tea.Quit }
}

// quickViews: the titles of the views in the quick menu's Views section,
// in its order. A view of viewNav that is not here comes after them.
var quickViews = []struct{ id, title string }{{"deliverables", "Deliverables: the files agents made"}, {"tasks", "Tasks"},
	{"conversations", "Conversations (mail)"}, {"activity", "Activity"}, {"memory", "Shared memory"}, {"cost", "Cost / Limits and usage windows"},
	{"connectors", "Connectors"}, {"skills", "Skills"}, {"schedules", "Schedules"}, {"secrets", "Secrets & runners (approve runs, grants)"}, {"hires", "Hires to review"}, {"agents", "Agents (list and graph)"}, {"setup", "Setup (API keys, variables, god powers…)"}}

// quickMenu is the quick menu's items as the human sees them: the
// built-in ones (quickCatalog) with quick.json and the usage applied.
func (m *tuiModel) quickMenu(target string) []menuItem {
	var out []menuItem
	for _, it := range m.quickItems(target) {
		out = append(out, menuItem{it.title, it.key, it.run})
	}
	return out
}

// agentItems: what the quick menu does to the focused agent (otui_qagent.go).
func (m *tuiModel) agentItems(target string) []qItem { return m.quickAgent(target) }

// quickOtherAgents: go to every other agent, or change it without going there.
func (m *tuiModel) quickOtherAgents(target string) []qItem {
	var items []qItem
	for i, a := range office.Order(m.h) {
		if a == target {
			continue
		}
		n := hive.Clean(office.DisplayName(m.h, a), 24)
		k := ""
		if i < 9 {
			k = fmt.Sprintf("Alt+%d", i+1)
		}
		a := a
		items = append(items,
			qItem{"go." + a, secAgents, "Go to " + n, k, after(fmt.Sprintf("agent-%d", i+1))},
			qItem{"msg." + a, secAgents, "Message " + n, "", func(m *tuiModel) tea.Cmd { m.openMessage(a, m.ctx.SelectedText); return nil }},
			qItem{"edit." + a, secAgents, "Edit " + n + " (permissions, sandbox, model…)", "", func(m *tuiModel) tea.Cmd { m.openEdit(a); return nil }})
	}
	return items
}

// quickViewItems: every dashboard view, in the manage popup.
func quickViewItems() []qItem {
	var items []qItem
	seen := map[string]bool{}
	for _, v := range quickViews {
		if _, ok := viewNav[v.id]; ok {
			seen[v.id] = true
			items = append(items, qItem{"view." + v.id, secViews, "Open " + v.title, "", after("view-" + v.id)})
		}
	}
	for _, id := range quickViewIDs() {
		if !seen[id] && id != "wall" {
			items = append(items, qItem{"view." + id, secViews, "Open " + id, "", after("view-" + id)})
		}
	}
	return items
}

// quickMove: the agent one place up or down in the Alt order.
func quickMove(target string, d int) func(m *tuiModel) tea.Cmd {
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
