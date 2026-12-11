package main

// The Office TUI's mouse: a left click acts on the zone under it (the
// last frame's), a double click opens or focuses, a right click on an
// agent opens its menu, the wheel scrolls what is under it. A click
// outside a dialog closes it.

import (
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"scranton-branch-herdr/internal/office"
)

func (m *tuiModel) mouse(msg tea.MouseMsg) tea.Cmd {
	ev := tea.MouseEvent(msg)
	if ev.Action != tea.MouseActionPress {
		return nil
	}
	switch ev.Button {
	case tea.MouseButtonWheelUp, tea.MouseButtonWheelDown:
		d := 1
		if ev.Button == tea.MouseButtonWheelUp {
			d = -1
		}
		return m.wheel(ev.X, ev.Y, d)
	case tea.MouseButtonLeft:
		id := m.z.at(ev.X, ev.Y, "")
		if m.modal != nil {
			if m.z.at(ev.X, ev.Y, "m:") == "" {
				m.modal = nil // a click outside closes it
				return nil
			}
			return m.modalClick(id)
		}
		double := id != "" && id == m.lastClick && time.Since(m.lastClickT) < 450*time.Millisecond
		m.lastClick, m.lastClickT = id, time.Now()
		if double {
			m.lastClick = ""
		}
		return m.click(id, double)
	case tea.MouseButtonRight:
		if m.modal != nil {
			m.modal = nil
			return nil
		}
		id := m.z.at(ev.X, ev.Y, "")
		if rest, ok := strings.CutPrefix(id, "agent:"); ok {
			i := atoiSafe(rest)
			if i < len(m.d.Rows) {
				m.sel[navAgents] = i
				m.modal = newMenu("Agent "+m.d.Rows[i].Name, m.agentMenu(m.d.Rows[i]))
			}
		}
	}
	return nil
}

func (m *tuiModel) wheel(x, y, d int) tea.Cmd {
	if m.modal != nil {
		if m.z.at(x, y, "scroll:modal") != "" {
			m.modal.top = max(m.modal.top+3*d, 0)
		}
		return nil
	}
	id := m.z.at(x, y, "scroll:")
	switch {
	case id == "scroll:reader":
		if m.convTop < 0 {
			m.convTop = 1 << 20 // the bottom; clamped on draw
			if sel := m.sel[navConvs]; sel < len(m.d.Threads) {
				m.convTop = max(len(m.threadLines(m.d.Threads[sel], max(m.w/2, 20)))-5, 0)
			}
		}
		m.convTop = max(m.convTop+3*d, 0)
	case strings.HasPrefix(id, "scroll:col:"):
		m.taskCol = atoiSafe(strings.TrimPrefix(id, "scroll:col:"))
		m.moveSel(d)
	case id != "":
		m.moveSel(d)
	}
	return nil
}

// click acts on a zone id.
func (m *tuiModel) click(id string, double bool) tea.Cmd {
	if m.typing() && id != "reply" && id != "mem:input" {
		m.replying, m.memFocus = false, false
		m.reply.Blur()
		m.memIn.Blur()
	}
	kind, rest, _ := strings.Cut(id, ":")
	i := atoiSafe(rest)
	switch kind {
	case "nav":
		return m.setNav(i)
	case "hdr":
		switch rest {
		case "palette":
			m.modal = newMenu("Actions", m.paletteItems())
		case "help":
			m.modal = newText("Keys", helpText())
		case "inbox":
			return m.setNav(navConvs)
		case "approveall":
			return m.approveAll()
		}
	case "g":
		return m.globalKey(rest)
	case "agent":
		m.sel[navAgents] = i
		m.clampSel()
		if double {
			if r := m.selRow(); r != nil {
				return m.agentAction("enter", *r)
			}
		}
	case "btn":
		if r := m.selRow(); r != nil {
			return m.agentAction(rest, *r)
		}
	case "feed":
		m.sel[navActivity] = i
		if double {
			cmd, _ := m.viewKey("enter")
			return cmd
		}
	case "thread":
		if m.sel[navConvs] != i {
			m.convTop = -1
		}
		m.sel[navConvs] = i
		m.convOpen = true
	case "reply":
		m.replying = true
		m.reply.Focus()
	case "rbtn":
		if rest == "r" {
			cmd, _ := m.viewKey("r")
			return cmd
		}
		m.convOpen = false
	case "card":
		col, row, _ := strings.Cut(rest, ":")
		c, r := atoiSafe(col), atoiSafe(row)
		if c == m.taskCol && r == m.taskRow[c] {
			cmd, _ := m.viewKey("enter")
			return cmd
		}
		m.taskCol, m.taskRow[c] = c, r
	case "deliv":
		m.sel[navDelivs] = i
		m.ensurePreview()
		if double {
			cmd, _ := m.viewKey("enter")
			return cmd
		}
	case "dbtn":
		cmd, _ := m.viewKey(rest)
		return cmd
	case "hire":
		m.sel[navHires] = i
	case "hbtn":
		k, n, _ := strings.Cut(rest, ":")
		m.sel[navHires] = atoiSafe(n)
		if p := m.selHire(); p != nil {
			return m.hireAction(k, *p)
		}
	case "cost":
		m.sel[navCost] = i
		if double {
			cmd, _ := m.viewKey("enter")
			return cmd
		}
	case "mem":
		m.memFocus = true
		m.memIn.Focus()
	case "memitem":
		if m.sel[navMemory] == i {
			cmd, _ := m.viewKey("enter")
			return cmd
		}
		m.sel[navMemory] = i
	case "conn":
		m.sel[navConns] = i
	case "skill", "skbtn":
		return m.skillsClick(kind, rest, i, double)
	case "cbtn":
		if rest == "n" {
			m.openConnector()
		} else if ids := office.ConnectorIDs(m.d.Conns); m.sel[navConns] < len(ids) {
			m.removeConnector(ids[m.sel[navConns]])
		}
	}
	m.clampSel()
	return nil
}
