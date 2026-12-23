package main

// The Office TUI's mouse: a left click acts on the zone under it (the
// last frame's), a double click opens or focuses, a right click on an
// agent opens its menu, the wheel scrolls what is under it. A click
// outside a dialog closes it.

import (
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"scranton-branch-herdr/internal/hive"
)

func (m *tuiModel) mouse(msg tea.MouseMsg) tea.Cmd {
	ev := tea.MouseEvent(msg)
	if m.busy {
		return nil
	}
	if ev.Action == tea.MouseActionRelease && m.gDrag != "" && m.modal == nil {
		return m.dropTask(ev.X, ev.Y)
	}
	if ev.Action == tea.MouseActionMotion && m.gDrag != "" && m.modal == nil {
		if r := m.rowAtZone(ev.X, ev.Y); r != nil {
			m.status = "let go to give " + hive.Clean(m.gDrag, 40) + " to " + hive.Clean(orDefaultStr(r.Display, r.Name), 32)
		} else {
			m.status = "drag it onto an agent"
		}
		return nil
	}
	if ev.Action == tea.MouseActionRelease && m.drag != "" && m.modal == nil {
		return m.dropCard(ev.X, ev.Y)
	}
	if ev.Action == tea.MouseActionMotion && m.drag != "" && m.modal == nil {
		if id, ok := strings.CutPrefix(m.z.at(ev.X, ev.Y, "scroll:col:"), "scroll:col:"); ok {
			m.status = "let go to put " + hive.Clean(m.drag, 40) + " in " + kanbanNames[clampInt(atoiSafe(id), 0, 3)]
		}
		return nil
	}
	if ev.Action != tea.MouseActionPress {
		return nil
	}
	m.drag, m.gDrag = "", ""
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
				if !m.solo && !m.modal.typed() {
					m.closeModal() // a click outside closes it, unless it would lose text
				}
				return nil
			}
		}
		double := id != "" && id == m.lastClick && time.Since(m.lastClickT) < 450*time.Millisecond
		m.lastClick, m.lastClickT = id, time.Now()
		if double {
			m.lastClick = ""
		}
		if m.modal != nil {
			return m.modalClick(id, double)
		}
		return m.click(id, double)
	case tea.MouseButtonRight:
		if m.modal != nil {
			if !m.solo && !m.modal.typed() {
				m.closeModal()
			}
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
			switch md := m.modal; md.kind {
			case mMenu:
				md.msel = clampInt(md.msel+d, 0, max(len(md.shown())-1, 0))
			case mCustom:
				return md.onKey(m, map[int]string{-1: "up", 1: "down"}[d])
			case mForm:
				if f := &md.fields[md.focus]; f.kind == fArea {
					for i := 0; i < 2; i++ {
						if d < 0 {
							f.area.CursorUp()
						} else {
							f.area.CursorDown()
						}
					}
				}
			default:
				md.top = max(md.top+3*d, 0)
			}
		}
		return nil
	}
	id := m.z.at(x, y, "scroll:")
	switch {
	case id == "scroll:reader":
		m.scrollConv(3 * d)
	case id == "scroll:preview":
		m.prevTop = clampInt(clampInt(m.prevTop, 0, m.prevMax)+3*d, 0, m.prevMax)
	case id == "scroll:graph":
		m.gOY = max(m.gOY+3*d, 0) // the view clamps it
	case strings.HasPrefix(id, "scroll:col:"):
		m.taskCol = atoiSafe(strings.TrimPrefix(id, "scroll:col:"))
		m.moveSel(d)
	case id != "":
		conv, prev := m.convOpen, m.prevOpen
		m.convOpen, m.prevOpen = false, false // the wheel is over the list, not the reader
		m.moveSel(d)
		m.convOpen, m.prevOpen = conv && m.w >= 100, prev
	}
	return nil
}

// click acts on a zone id.
func (m *tuiModel) click(id string, double bool) tea.Cmd {
	if m.typing() && id != "reply" && id != "mem:input" && !strings.HasPrefix(id, "rbtn:") {
		m.replying, m.memFocus = false, false
		m.reply.Blur()
		m.memIn.Blur()
		m.blurFilters()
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
			if m.d.HumanUnread == 0 {
				return m.setNav(navConvs)
			}
			return m.nextUnread()
		case "waiting":
			return m.openWaiting()
		case "memory":
			return m.setNav(navMemory)
		case "approveall":
			return m.approveAll()
		}
	case "g":
		if m.h == nil && m.d.Session == "" {
			return m.noOfficeKey(rest)
		}
		return m.globalKey(rest)
	case "vk": // a view's button: the same as its key
		cmd, _ := m.viewKey(rest)
		return cmd
	case "note": // a message for the human: its conversation
		m.setNav(navConvs)
		for ti, t := range m.d.Threads {
			for _, msg := range t.Msgs {
				if msg.ID == rest {
					m.sel[navConvs] = ti
					return m.openThread()
				}
			}
		}
	case "agent":
		m.sel[navAgents] = i
		m.clampSel()
		if double {
			if r := m.selRow(); r != nil {
				return m.agentAction("enter", *r)
			}
		}
	case "atab":
		m.tab, m.promptTop = clampInt(i, 0, nAgentTabs-1), 0
	case "setup":
		if again := m.sel[navSetup] == i; again || double {
			cmd, _ := m.setupKey("enter")
			return cmd
		}
		m.sel[navSetup] = i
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
		m.sel[navConvs] = i
		m.clampSel()
		return m.openThread()
	case "reader":
		if !m.convOpen {
			return m.openThread()
		}
	case "reply":
		if m.replyTo != "" {
			m.replying = true
			m.reply.Focus()
		}
	case "rbtn":
		switch rest {
		case "r":
			return m.startReply()
		case "send":
			return m.sendReply()
		case "esc":
			m.replying = false
			m.reply.Blur()
		case "open":
			return m.openThread()
		default:
			m.convOpen = false
		}
	case "gtask":
		m.gDrag = rest
		if double {
			m.gDrag = ""
			for _, c := range m.d.Tasks {
				if c.key() == rest {
					m.openCard(c)
				}
			}
		}
	case "tcol":
		m.taskCol = clampInt(i, 0, 3)
	case "card":
		col, row, _ := strings.Cut(rest, ":")
		c, r := clampInt(atoiSafe(col), 0, 3), atoiSafe(row)
		was := m.selCard()
		m.taskCol, m.taskRow[c] = c, r
		m.clampSel()
		if now := m.selCard(); now != nil {
			m.drag, m.dragOpen = now.key(), double || (was != nil && was.key() == now.key())
		}
	case "deliv":
		if m.sel[navDelivs] != i {
			m.prevTop = 0
		}
		again := m.sel[navDelivs] == i
		m.sel[navDelivs], m.prevOpen = i, false
		if r := m.delivRow(); r != nil && r.head {
			if again && !double {
				m.foldTopic(r.topic, !r.folded)
			}
			return nil
		}
		if double {
			cmd, _ := m.viewKey("enter")
			return cmd
		}
	case "fin", "hist":
		return m.filterClick(kind, i, double)
	case "toc":
		if d := m.delivSelected(); d != nil {
			if hs := docHeads(d.Path, m.delivText(*d).text); i < len(hs) {
				m.goHead(hs[i])
			}
		}
	case "preview":
		m.prevOpen = true
	case "plink":
		if i >= 0 && i < len(m.dv.links) {
			return m.followLink(m.dv.links[i])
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
	case "memc": // a concept on the map: picked, then its notes
		if m.sel[navMemory] == i || double {
			m.sel[navMemory] = i
			cmd, _ := m.memViewKey("enter")
			return cmd
		}
		m.sel[navMemory] = i
	case "memitem":
		if m.sel[navMemory] == i {
			cmd, _ := m.viewKey("enter")
			return cmd
		}
		m.sel[navMemory] = i
	case "conn", "ccat", "cbtn", "ctab":
		return m.connClick(kind, rest, double)
	case "sched", "schbtn":
		return m.schedClick(kind, rest, i, double)
	case "vtab", "vrow", "vbtn", "vfin":
		return m.secretsClick(kind, rest, i, double)
	case "chg", "chgf", "chgrow":
		return m.changesClick(kind, i, double)
	case "skill", "skbtn":
		return m.skillsClick(kind, rest, i, double)
	}
	m.clampSel()
	return nil
}
