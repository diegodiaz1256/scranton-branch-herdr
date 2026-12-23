package main

// sb move: an agent's pane to another workspace, and sb office gather, which
// brings every one back to the office's. herdr moves the running pane: the
// CLI, its session and what it runs go on.

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"sort"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

func registerMoveCmds() {
	register("move", "move a running agent to another workspace, no restart: move <name> <workspace id or label | here | office | new>", cmdMove)
}

func cmdMove(args []string) error {
	if len(args) != 2 {
		return errors.New("usage: sb move <name> <workspace id or label | here | office | new>")
	}
	if os.Getenv("SB_AGENT") != "" {
		return errors.New("only you move the agents' panes")
	}
	c, h, err := openHive()
	if err != nil {
		return err
	}
	msg, err := moveAgent(c, h, args[0], args[1])
	if err == nil {
		fmt.Println(msg)
	}
	return err
}

// moveAgent resolves where and moves the pane.
func moveAgent(c *herdr.Client, h *hive.Hive, name, where string) (string, error) {
	if !slices.Contains(h.Members(), name) {
		return "", fmt.Errorf("no agent %q in this office", hive.Clean(name, 32))
	}
	labels, err := c.WorkspaceLabels()
	if err != nil {
		return "", err
	}
	ws := ""
	switch where {
	case "here":
		if ws = os.Getenv("HERDR_WORKSPACE_ID"); ws == "" {
			return "", errors.New("here: run this inside a herdr pane")
		}
	case "office":
		if ws = h.Office().Workspace; !hasKey(labels, ws) {
			return "", errors.New("the office has no workspace now")
		}
	case "new":
		if a, err := office.LiveAgents(c, h); err != nil {
			return "", err
		} else if _, ok := a[name]; !ok {
			return "", fmt.Errorf("%s does not run", name) // before a workspace is made for it
		}
		r, err := h.Role(name)
		if err != nil {
			return "", err
		}
		if ws, err = c.WorkspaceCreate(r.Cwd, office.DisplayName(h, name)); err != nil {
			return "", err
		}
	default:
		if hasKey(labels, where) {
			ws = where
			break
		}
		var hits []string
		for id, l := range labels {
			if strings.EqualFold(l, where) {
				hits = append(hits, id)
			}
		}
		sort.Strings(hits)
		if len(hits) != 1 {
			return "", fmt.Errorf("%d workspaces are called %q: give its id (%s)", len(hits), hive.Clean(where, 60), workspaceList(labels))
		}
		ws = hits[0]
	}
	if err := office.MovePane(c, h, name, ws); err != nil {
		return "", err
	}
	_, _ = office.RouteAndWake(c, h) // the sidebar's tokens of its new pane
	return name + " is in " + orDefaultStr(hive.Clean(labels[ws], 60), "a new workspace") + ", still running", nil
}

func hasKey(m map[string]string, k string) bool { _, ok := m[k]; return ok }

func workspaceList(labels map[string]string) string {
	var l []string
	for id, n := range labels {
		l = append(l, id+" "+hive.Clean(n, 40))
	}
	sort.Strings(l)
	return strings.Join(l, ", ")
}

func gatherOffice(c *herdr.Client, h *hive.Hive) (string, error) {
	moved, failed, err := office.Gather(c, h)
	if err != nil {
		return "", err
	}
	if len(moved) > 0 {
		_, _ = office.RouteAndWake(c, h)
	}
	if len(failed) > 0 {
		return "", fmt.Errorf("%d moved, not moved: %s", len(moved), errLines(failed))
	}
	if len(moved) == 0 {
		return "every running agent is in the office's workspace", nil
	}
	return strings.Join(moved, ", ") + " back in the office's workspace, still running", nil
}

func (m *tuiModel) gather() tea.Cmd {
	c, h := m.c, m.h
	if c == nil || h == nil {
		return nil
	}
	return m.run(func() statusMsg {
		msg, err := gatherOffice(c, h)
		if err != nil {
			return failed("gather: " + err.Error())
		}
		return statusMsg{text: msg, reload: true}
	})
}

// openMoveAgent asks for the workspace.
func (m *tuiModel) openMoveAgent(name string) tea.Cmd {
	c, h := m.c, m.h
	if c == nil || h == nil {
		return nil
	}
	labels, err := c.WorkspaceLabels()
	if err != nil {
		m.status, m.bad = "herdr: "+err.Error(), true
		return nil
	}
	to := func(where string) func(m *tuiModel) tea.Cmd {
		return func(m *tuiModel) tea.Cmd {
			return m.run(func() statusMsg {
				msg, err := moveAgent(c, h, name, where)
				if err != nil {
					return failed("move: " + err.Error())
				}
				return statusMsg{text: msg, reload: true}
			})
		}
	}
	own := h.Office().Workspace
	var items []menuItem
	if hasKey(labels, own) {
		items = append(items, menuItem{"The office's workspace: " + hive.Clean(labels[own], 60), "", to(own)})
	}
	var ids []string
	for id := range labels {
		if id != own {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	for _, id := range ids {
		items = append(items, menuItem{hive.Clean(labels[id], 60) + "  (" + id + ")", "", to(id)})
	}
	items = append(items, menuItem{"A new workspace of its own", "", to("new")})
	m.modal = newMenu("Move "+hive.Clean(name, 32)+" (it keeps running)", items)
	return nil
}
