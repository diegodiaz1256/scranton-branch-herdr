package main

// Opening an office in the workspace the human is in (open_tabs ask):
// before it does, the tabs already open there are listed, and the human
// picks: open in a workspace of its own (the default), close them, or keep
// them. Closing a tab that runs something kills it: the dialog says so.

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

// strayTabsFn finds the tabs an office would open among (a variable so a
// test can say what is there).
var strayTabsFn = func(m *tuiModel, name string) []office.StrayTab {
	if m.c == nil || m.ctx.WorkspaceID == "" {
		return nil
	}
	s, ws := office.Session(m.c), m.ctx.WorkspaceID
	if n := hive.OfficeForWorkspace(s, ws); n != "" && n != name && hive.IsOpen(s, n, m.c.ServerID()) {
		return nil // another open office lives there: it opens apart anyway
	}
	var extra *hive.Hive
	if hive.OfficeExists(s, name) {
		extra = &hive.Hive{Root: hive.OfficeRoot(s, name)}
	}
	stray, _ := office.StrayTabs(m.c, ws, m.ctx.FocusedPaneID, extra)
	return stray
}

// openChecked opens an office the way the saved open_tabs choice says; with
// "ask" and tabs in the way, it asks first.
func (m *tuiModel) openChecked(closing, name, project string, god bool) tea.Cmd {
	m.modal = nil
	mode := office.OpenTabsPref()
	if mode != office.TabsAsk {
		return m.soloBusy(m.openOfficeCmd(closing, name, project, god, mode))
	}
	stray := strayTabsFn(m, name)
	if len(stray) == 0 {
		return m.soloBusy(m.openOfficeCmd(closing, name, project, god, office.TabsKeep))
	}
	m.modal = newOpenTabs(stray, closing, name, project, god)
	return nil
}

// busyLine says what dies when the tabs close ("" when nothing runs).
func busyLine(stray []office.StrayTab) string {
	var cmds []string
	for _, t := range stray {
		cmds = append(cmds, t.Busy...)
	}
	if len(cmds) == 0 {
		return ""
	}
	shown := cmds
	if len(shown) > 4 {
		shown = append(shown[:4:4], fmt.Sprintf("and %d more", len(cmds)-4))
	}
	return fmt.Sprintf("%d tab(s) run something: %s. Closing them kills it.", office.BusyCount(stray), strings.Join(shown, ", "))
}

func newOpenTabs(stray []office.StrayTab, closing, name, project string, god bool) *modal {
	cn := hive.Clean(name, 32)
	remember := false
	md := &modal{kind: mCustom, title: "Open " + cn, wide: 90, tag: "open-tabs"}
	pick := func(mode string) func(m *tuiModel) tea.Cmd {
		return func(m *tuiModel) tea.Cmd {
			if remember {
				_ = office.SetOpenTabsPref(mode)
			}
			m.modal = nil
			return m.soloBusy(m.openOfficeCmd(closing, name, project, god, mode))
		}
	}
	md.body = func(m *tuiModel, cw, room int) ([]string, []bz) {
		var body []string
		add := func(st func(...string) string, s string) {
			for _, l := range wrapText(s, cw, 0) {
				body = append(body, st(l))
			}
		}
		add(stCream.Render, fmt.Sprintf("%d tab(s) are open in this workspace. %s opens next to them, or apart from them.", len(stray), cn))
		body = append(body, "")
		for i, t := range stray {
			if i == 6 && len(stray) > 7 {
				body = append(body, stDim.Render(fmt.Sprintf("  … and %d more", len(stray)-i)))
				break
			}
			what := "idle shell"
			if len(t.Busy) > 0 {
				what = strings.Join(t.Busy, ", ")
			}
			body = append(body, "  "+stCream.Render(clip(hive.Clean(orDefaultStr(t.Label, t.TabID), 30), 24))+"  "+stDim.Render(clip(hive.Clean(what, 200), max(cw-30, 10))))
		}
		if b := busyLine(stray); b != "" {
			body = append(body, "")
			for _, l := range wrapText(b, cw, 0) {
				body = append(body, fg(colBlocked).Bold(true).Render(l))
			}
		}
		body = append(body, "")
		box := "[ ]"
		if remember {
			box = "[x]"
		}
		btns, zs := flowButtons([]btnSpec{{"⏎", "Open in its own workspace", "ot:own", true},
			{"c", "Close them", "ot:close", false}, {"k", "Keep them", "ot:keep", false},
			{"r", box + " Remember this choice", "ot:remember", false}, {"Esc", "Cancel", "cancel", false}}, cw)
		for i := range zs {
			zs[i].line += len(body)
		}
		return append(body, btns...), zs
	}
	act := func(m *tuiModel, id string) tea.Cmd {
		switch id {
		case "own", "enter":
			return pick(office.TabsOwn)(m)
		case "close", "c":
			return pick(office.TabsClose)(m)
		case "keep", "k":
			return pick(office.TabsKeep)(m)
		case "remember", "r":
			remember = !remember
		case "cancel", "q", "esc":
			m.closeModal()
		}
		return nil
	}
	md.onKey = func(m *tuiModel, k string) tea.Cmd { return act(m, k) }
	md.onHit = func(m *tuiModel, id string, _ bool) tea.Cmd { return act(m, strings.TrimPrefix(id, "ot:")) }
	md.back = backToOffices
	return md
}
