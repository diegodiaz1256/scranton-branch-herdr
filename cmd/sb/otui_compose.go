package main

// The Office TUI's writing side: a chat turn or a mid-turn note for one
// agent, a new conversation (hive mail) to an agent or everyone, the reply
// box, an agent's inbox, and which threads the human has read.

import (
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

// failed is the status of an action that did not work. In a popup it goes
// back to the dialog, with what was typed.
func failed(text string) statusMsg { return statusMsg{text: text, fail: true} }

// openMessage: a chat turn, typed into the agent's own session.
func (m *tuiModel) openMessage(name, text string) {
	cn := hive.Clean(name, 32)
	f := areaField("Message", text, "what you want it to do")
	f.hint = "Typed into its session; it answers there. Line breaks become spaces."
	m.modal = newForm("Message "+cn, []field{f}, func(m *tuiModel, v []string) tea.Cmd {
		if v[0] == "" {
			m.modal.err = "Write a message first."
			return nil
		}
		m.status = "sending to " + cn + "…"
		return m.chat(name, v[0])
	})
	m.modal.ok = "Send"
	m.modal.mentions = true
}

// chat sends a chat turn. From a popup the human goes where the answer
// comes: the agent's pane.
func (m *tuiModel) chat(name, text string) tea.Cmd {
	go2 := m.solo
	return m.run(func() statusMsg {
		res, err := office.Chat(m.c, m.h, name, text, func(string) {})
		if err != nil {
			return failed("message not sent: " + err.Error())
		}
		name = res.Agent
		if go2 && res.Pane != "" {
			_ = m.c.Call("agent.focus", map[string]any{"target": res.Pane}, nil)
		}
		s := name + " is busy: your message is typed in when it is idle"
		if res.Delivered {
			s = "typed into " + name + "'s session; it answers there (Enter focuses it)"
			if go2 {
				s = "sent to " + name + ": " + hive.Clean(text, 80)
			}
		}
		if res.Truncated {
			s += " · cut to 4000 characters"
		}
		if res.Attached != "" {
			s += " · whole text as a file it reads"
		}
		return statusMsg{text: s, reload: true}
	})
}

// openSteer: a note the agent reads at its next tool call.
func (m *tuiModel) openSteer(name string) {
	cn := hive.Clean(name, 32)
	f := areaField("Note", "", "e.g. stop after the first endpoint")
	f.hint = "Read at its next tool call, before its mail. If it is idle, it is its next prompt."
	m.modal = newForm("Steer "+cn+" mid-turn", []field{f}, func(m *tuiModel, v []string) tea.Cmd {
		if v[0] == "" {
			m.modal.err = "Write a note first."
			return nil
		}
		return m.run(func() statusMsg {
			msg, err := office.Steer(m.c, m.h, name, v[0])
			if err != nil {
				return failed("steer: " + err.Error())
			}
			return statusMsg{text: msg, reload: true}
		})
	})
	m.modal.ok = "Send"
}

const everyone = "everyone"

// openCompose: a new conversation (hive mail) to an agent or everyone.
func (m *tuiModel) openCompose(to string) {
	if len(m.d.Rows) == 0 {
		m.status = "nobody to write to yet: o starts the orchestrator, a hires an agent"
		return
	}
	var names []string
	for _, r := range m.d.Rows { // the orchestrator is first
		names = append(names, r.Name)
	}
	if len(names) > 1 {
		names = append(names, everyone)
	}
	kinds := []string{"request", "question", "for information"}
	fields := []field{selectField("To", names, orDefaultStr(to, names[0])), selectField("Kind", kinds, ""),
		textField("Subject", "", "one line"), areaField("Message", "", "everything it needs to know")}
	fields[0].hint = "←→, or type its first letter"
	fields[1].hint = "A request or a question expects an answer, which comes back to this conversation."
	m.modal = newForm("New conversation", fields, func(m *tuiModel, v []string) tea.Cmd {
		subject, body := v[2], v[3]
		if subject == "" && body == "" {
			m.modal.err = "Write a subject or a message first."
			m.modal.focusField(2)
			return nil
		}
		if subject == "" {
			subject = hive.Clean(strings.SplitN(body, "\n", 2)[0], 100)
		}
		act := map[string]string{"request": "request", "question": "query", "for information": "inform"}[v[1]]
		dest := v[0]
		if dest == everyone {
			dest = "broadcast"
		}
		return m.run(func() statusMsg {
			msg := m.h.Send(map[string]any{"to": dest, "act": act, "subject": hive.Clean(subject, 200), "body": body}, "human", nil)
			_, err := office.RouteAndWake(m.c, m.h)
			s := "sent to " + v[0]
			if r := m.rowByName(v[0]); err != nil || (r != nil && !r.Live) {
				s = "left in " + v[0] + "'s inbox: it reads it when it starts"
			}
			return statusMsg{text: s, reload: true, thread: msg.Conversation}
		})
	})
	m.modal.ok = "Send"
	m.modal.mentions = true
	m.modal.focusField(2)
	if to == "" {
		m.modal.focusField(0)
	}
}

// startReply opens the reply box on the selected thread, which is read.
func (m *tuiModel) startReply() tea.Cmd {
	t := m.selThread()
	if t == nil {
		return nil
	}
	if m.replyTo != t.ID {
		m.reply.SetValue("")
	}
	m.convOpen, m.replying, m.replyTo, m.convTop = true, true, t.ID, -1
	m.reply.Focus()
	return m.markRead(m.unreadIn(*t)...)
}

// sendReply sends the reply box to the thread it was opened on (the list
// may have moved since).
func (m *tuiModel) sendReply() tea.Cmd {
	text := strings.TrimSpace(m.reply.Value())
	m.replying = false
	m.reply.Blur()
	if text == "" {
		return nil
	}
	for _, t := range m.d.Threads {
		if t.ID != m.replyTo {
			continue
		}
		m.reply.SetValue("")
		m.convTop = -1
		return m.run(func() statusMsg {
			to, p := humanReply(t, text)
			m.h.Send(p, "human", nil)
			_, _ = office.RouteAndWake(m.c, m.h)
			return statusMsg{text: "replied to " + to, reload: true}
		})
	}
	m.status = "that conversation is gone: nothing was sent"
	return nil
}

func (m *tuiModel) selThread() *thread {
	if i := m.sel[navConvs]; i >= 0 && i < len(m.d.Threads) {
		return &m.d.Threads[i]
	}
	return nil
}

// unreadIn: the human's unread messages of a thread.
func (m *tuiModel) unreadIn(t thread) []string {
	var ids []string
	for _, msg := range t.Msgs {
		if m.d.HumanPend[msg.ID] {
			ids = append(ids, msg.ID)
		}
	}
	return ids
}

// markRead files messages of the human's inbox ("all": every one). The
// counter goes down at once; the next load confirms it.
func (m *tuiModel) markRead(ids ...string) tea.Cmd {
	if len(ids) == 0 || m.h == nil {
		return nil
	}
	if ids[0] == "all" {
		m.d.HumanPend = nil
	}
	for _, id := range ids {
		delete(m.d.HumanPend, id)
	}
	m.d.HumanUnread = len(m.d.HumanPend)
	h := m.h
	return func() tea.Msg { h.MarkDone("human", ids); return nil }
}

// openThread opens the selected conversation in the reader: it is read.
func (m *tuiModel) openThread() tea.Cmd {
	t := m.selThread()
	if t == nil {
		return nil
	}
	m.convOpen, m.convTop = true, -1
	return m.markRead(m.unreadIn(*t)...)
}

// nextUnread opens the newest conversation with something unread.
func (m *tuiModel) nextUnread() tea.Cmd {
	if m.nav != navConvs {
		m.setNav(navConvs)
	}
	for i, t := range m.d.Threads {
		if len(m.unreadIn(t)) > 0 {
			m.sel[navConvs] = i
			return m.openThread()
		}
	}
	m.status = "nothing unread"
	return nil
}

// openInbox: an agent's unread hive mail. The human's is Conversations.
func (m *tuiModel) openInbox(name string) tea.Cmd {
	if name == "" || name == "human" {
		return m.nextUnread()
	}
	cn := hive.Clean(name, 32)
	var msgs []hive.Message
	if m.h != nil {
		msgs = m.h.Pending(name)
	}
	m.modal = newText(fmt.Sprintf("Inbox of %s · %d unread", cn, len(msgs)), nil)
	m.modal.draw = func(m *tuiModel, w int) []string {
		if len(msgs) == 0 {
			return []string{"", stDim.Render("Nothing waiting: " + cn + " has handled all its mail."), ""}
		}
		out := []string{stFaint.Render(clip("Mail "+cn+" has not filed yet, oldest first. It reads it by itself.", w)), ""}
		return append(out, m.mailLines(msgs, w, nil)...)
	}
	m.modal.btns = []modalBtn{{"m", "Message " + cn, false, func(m *tuiModel) tea.Cmd { m.openMessage(name, ""); return nil }}}
	return nil
}

// mailLines draws messages as bubbles: who, when, then the text beside a
// bar in the sender's color. The human's own are indented.
func (m *tuiModel) mailLines(msgs []hive.Message, cw int, unread map[string]bool) []string {
	var lines []string
	for i, msg := range msgs {
		if i > 0 {
			lines = append(lines, "")
		}
		at, _ := time.Parse(time.RFC3339Nano, msg.CreatedAt)
		role, eng := m.roleOf(msg.From)
		col := avatarFg(m.av(msg.From, role, eng).Color)
		from, indent := hive.Clean(msg.From, 32), ""
		if msg.From == "human" {
			from, col, indent = "you", fg(colGold), "    "
		}
		to := hive.Clean(msg.To, 32)
		switch to {
		case "human":
			to = "you"
		case "broadcast":
			to = everyone
		}
		head := indent + m.glyph(msg.From, role, eng) + col.Bold(true).Render(from) + stDim.Render(" → "+to) + "  " +
			fg(colThinking).Render(hive.Clean(msg.Act, 12)) + stFaint.Render(" · "+since(at, m.clock))
		if unread[msg.ID] {
			head += " " + stGold.Render("● new")
		} else if msg.RequiresReply {
			head += stDim.Render(" · expects a reply")
		}
		lines = append(lines, head)
		bar := indent + col.Render("┃ ")
		subject := hive.Clean(msg.Subject, 400)
		if subject != "" && (i == 0 || msg.Subject != msgs[i-1].Subject) {
			for _, l := range wrapText(subject, cw-2-len(indent), 0) {
				lines = append(lines, bar+stBold.Render(l))
			}
		}
		if hive.Clean(msg.Body, 0) == subject {
			continue
		}
		for _, l := range mdMail(msg.Body, cw-2-len(indent)) {
			lines = append(lines, bar+l)
		}
	}
	return lines
}

// since is ago without the ticking seconds: "now", "3m ago", "2h ago".
func since(t, now time.Time) string {
	if t.IsZero() {
		return ""
	}
	switch d := now.Sub(t); {
	case d < time.Minute:
		return "now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd ago", int(d.Hours()/24))
	}
}

// ---- Conversations ----

// convTitle is a thread's status in words.
func threadPill(s string) string {
	c, word := colInk300, "note"
	switch s {
	case "open":
		c, word = colWorking, "waiting"
	case "answered":
		c, word = colSuccess, "answered"
	}
	if noColor() {
		return "[" + word + "]"
	}
	return fg(c).Bold(true).Render(word)
}

func threadWho(t thread) string {
	s := hive.Clean(t.who(), 80)
	if len(t.Msgs) > 0 {
		f, to := t.Msgs[0].From, t.Msgs[0].To
		if f == "human" {
			f = "you"
		}
		switch to {
		case "human":
			to = "you"
		case "broadcast":
			to = everyone
		}
		s = hive.Clean(f, 32) + " → " + hive.Clean(to, 32)
	}
	return s
}

func (m *tuiModel) viewConvs(x0, y0, w, h int) []string {
	wide := w >= 90
	lw := w
	if wide {
		lw = clampInt(w*38/100, 40, 64)
	}
	if !wide && m.convOpen {
		return m.threadPanel(x0, y0, w, h, true)
	}
	cw := lw - 4
	specs := []btnSpec{{"n", "New", "vk:n", true}}
	if m.d.HumanUnread > 0 {
		specs = append(specs, btnSpec{"u", "Next unread", "vk:u", false}, btnSpec{"M", "Mark all read", "vk:M", false})
	}
	btns, zs := flowButtons(specs, cw)
	var body []string
	room := max((h-2-len(btns)-1)/2, 1)
	sel := m.sel[navConvs]
	top := listTop(sel, len(m.d.Threads), room)
	if len(m.d.Threads) == 0 {
		body = append(body, "", stDim.Render("No conversations yet."), "")
		for _, l := range wrapText("Agents write to each other here, and to you when they need a decision. Start one yourself with n.", cw, 0) {
			body = append(body, stDim.Render(l))
		}
	}
	for i := top; i < min(top+room, len(m.d.Threads)); i++ {
		t := m.d.Threads[i]
		mark, subj := "  ", hive.Clean(orDefaultStr(t.Subject, "(no subject)"), 200)
		n := len(m.unreadIn(t))
		st := lipStyleFor(n > 0)
		if n > 0 {
			mark = stGold.Render("● ")
		}
		meta := threadWho(t) + fmt.Sprintf(" · %s · %d msg", since(t.Last, m.clock), len(t.Msgs))
		l1 := mark + st.Render(clip(subj, cw-2))
		l2 := "  " + fit(threadPill(t.Status), 10) + stDim.Render(clip(meta, cw-12))
		if i == sel {
			if n > 0 {
				subj = "● " + subj
			}
			l1, l2 = selLine("  "+subj, cw), stSel.Render(fit(ansiStrip(l2), cw))
		}
		m.z.add(x0+1, y0+1+len(body), lw-2, 2, "thread:"+itoa(i))
		body = append(body, l1, l2)
	}
	for len(body) < h-2-len(btns) {
		body = append(body, "")
	}
	m.z.add(x0, y0, lw, h, "scroll:list")
	m.addZones(x0+2, y0+1+len(body), zs)
	body = append(body, btns...)
	title := fmt.Sprintf("Conversations · %d", len(m.d.Threads))
	if m.d.HumanUnread > 0 {
		title += fmt.Sprintf(" · %d unread", m.d.HumanUnread)
	}
	list := panel(title, lw, h, body, !m.convOpen || !wide, 1)
	if !wide {
		return list
	}
	return hjoin(list, m.threadPanel(x0+lw, y0, w-lw, h, m.convOpen))
}

// scrollConv scrolls the reader by d lines.
func (m *tuiModel) scrollConv(d int) {
	if m.convTop < 0 {
		m.convTop = m.convMax
	}
	if m.convTop = max(m.convTop+d, 0); m.convTop >= m.convMax {
		m.convTop = -1
	}
}

func (m *tuiModel) threadPanel(x0, y0, w, h int, active bool) []string {
	cw := w - 4
	t := m.selThread()
	if t == nil {
		return panel("", w, h, nil, false, 1)
	}
	lines := m.mailLines(t.Msgs, cw, m.d.HumanPend)
	var foot []string
	var zs []bz
	if m.replying {
		to, _ := replyTarget(*t)
		foot = append(foot, stGold.Render(clip("Reply to "+hive.Clean(orDefaultStr(to, "god"), 32), cw)))
		foot = append(foot, areaView(&m.reply, cw, 2, clampInt(h/3, 2, 8))...)
		bl, z := flowButtons([]btnSpec{{"⏎", "Send", "rbtn:send", true}, {"Esc", "Cancel", "rbtn:esc", false}}, cw)
		for i := range z {
			z[i].line += len(foot)
		}
		zs = z
		bl[0] += stFaint.Render("  Ctrl+J new line")
		foot = append(foot, bl...)
	} else {
		specs := []btnSpec{{"r", "Reply", "rbtn:r", true}}
		if active {
			specs = append(specs, btnSpec{"←", "Back", "rbtn:back", false})
		} else {
			specs = append(specs, btnSpec{"⏎", "Open", "rbtn:open", false})
		}
		foot, zs = flowButtons(specs, cw)
	}
	room := max(h-2-len(foot)-1, 1)
	m.convMax = max(len(lines)-room, 0)
	top := m.convTop
	if top < 0 || top > m.convMax {
		top = m.convMax
	}
	var body []string
	for i := top; i < min(top+room, len(lines)); i++ {
		body = append(body, lines[i])
	}
	for len(body) < room {
		body = append(body, "")
	}
	rule := ""
	if m.convMax > 0 {
		rule = fmt.Sprintf("── %d–%d of %d · ↑↓ scroll ", top+1, min(top+room, len(lines)), len(lines))
	}
	body = append(body, stFaint.Render(rule+strings.Repeat("─", max(cw-vw(rule), 0))))
	fy := y0 + 1 + len(body)
	m.z.add(x0, y0, w, h-len(foot)-1, "scroll:reader")
	m.z.add(x0, y0+1, w, room, "reader")
	if m.replying {
		m.z.add(x0+1, fy, w-2, len(foot), "reply")
	}
	m.addZones(x0+2, fy, zs)
	body = append(body, foot...)
	return panel(hive.Clean(orDefaultStr(t.Subject, t.ID), 120), w, h, body, active, 1)
}
