package main

// The Changes view's branch tree (v): every branch of each repository under
// the one it was cut from, with the agents that have it checked out.

import (
	"fmt"
	"slices"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

func rowIndex(rows []office.BranchStatus, key string) int {
	return slices.IndexFunc(rows, func(s office.BranchStatus) bool { return s.Key() == key })
}

// toggleTree: v, the list or the tree; the same branch stays selected.
func (m *tuiModel) toggleTree() tea.Cmd {
	key := ""
	if s := m.selChange(); s != nil {
		key = s.Key()
	}
	m.ch.tree = !m.ch.tree
	m.sel[navChanges] = max(rowIndex(m.changeRows(), key), 0)
	return m.reload()
}

// treeLine is a branch of the tree: its name, who is on it, the commits it
// adds, and what waits on it.
func (m *tuiModel) treeLine(n office.BranchNode, t office.BranchTree, w int) string {
	bw := 16 // the longest of its repository, within two fifths of the row
	for _, o := range t.Nodes {
		bw = max(bw, strWidth(o.Guide)+strWidth(o.Branch))
	}
	bw = min(bw, clampInt(w*2/5, 16, 56))
	name := hive.Clean(orDefaultStr(n.Branch, "(detached "+n.Head[:min(len(n.Head), 8)]+")"), 120)
	if len(n.Here) > 0 || n.Parent == "" {
		name = stBold.Render(name)
	}
	out := []string{fit(stFaint.Render(n.Guide)+name, bw)}
	for _, a := range n.Here {
		out = append(out, m.agentHere(a))
	}
	if n.Err != "" {
		return clip(strings.Join(append(out, fg(colBlocked).Render(hive.Clean(n.Err, 200))), "  "), w)
	}
	switch {
	case n.Head == "":
		out = append(out, stDim.Render("pushed, not fetched here"))
	case n.Parent == "" && n.Own == 0:
	case n.Own == 0:
		out = append(out, stDim.Render("nothing yet"))
	default:
		out = append(out, fmt.Sprintf("+%d", n.Own))
	}
	out = append(out, m.changeFlags(n.BranchStatus)...)
	if len(n.Here) == 0 && n.PushedBy != "" {
		out = append(out, stDim.Render("pushed by "+hive.Clean(n.PushedBy, 32)))
	}
	if n.Shares != "" {
		out = append(out, stDim.Render(fmt.Sprintf("%d commit(s) also in %s", n.SharesN, hive.Clean(n.Shares, 60))))
	}
	if !n.At.IsZero() {
		out = append(out, stFaint.Render(ago(n.At, time.Now())+" · "+hive.Clean(n.Subject, 120)))
	}
	return clip(strings.Join(out, "  "), w)
}

// agentHere is an agent and its state: "● ann working".
func (m *tuiModel) agentHere(a string) string {
	st := "offline"
	if r := m.rowByName(a); r != nil {
		st = rowState(*r)
	}
	dot := "●"
	if st == "offline" {
		dot = "○"
	}
	return fg(stateColor(st)).Render(dot) + " " + stGold.Render(hive.Clean(a, 24)) + " " + fg(stateColor(st)).Render(st)
}

// treeRest is what the tree leaves out.
func treeRest(t office.BranchTree) string {
	var out []string
	if k := len(t.Merged); k > 0 {
		s := fmt.Sprintf("%d already merged: %s", k, hive.Clean(strings.Join(t.Merged[:min(k, 6)], ", "), 300))
		if k > 6 {
			s += "…"
		}
		out = append(out, s)
	}
	if t.More > 0 {
		out = append(out, fmt.Sprintf("%d older", t.More))
	}
	if t.RemoteOnly > 0 {
		out = append(out, fmt.Sprintf("%d only on the remote", t.RemoteOnly))
	}
	if out == nil {
		return ""
	}
	return "Not shown: " + strings.Join(out, " · ")
}
