package main

// The Office TUI's Tasks view: the board of tasks.json, and the human's
// changes to it. A change goes through hive.PatchTask / hive.AddTask (they
// take the file as it is on disk now and touch one card), then whoever was
// on the card and the orchestrator are told by hive mail. Cards move with
// the keys, the mouse (drag one onto a column) or a menu.

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

// The board's columns, and the status a card gets when it is moved there.
var (
	kanbanNames  = [4]string{"To do", "Doing", "Blocked", "Done"}
	kanbanStatus = [4]string{"todo", "doing", "blocked", "done"}
	kanbanColors = [4]lipgloss.TerminalColor{colThinking, colWorking, colBlocked, colSuccess}
)

func kanbanCol(status string) int {
	switch status {
	case "doing", "in_progress", "in-progress", "active", "working":
		return 1
	case "blocked":
		return 2
	case "done", "cancelled", "canceled", "complete", "completed":
		return 3
	}
	return 0
}

func (m *tuiModel) kanban() [4][]taskCard {
	var cols [4][]taskCard
	for _, c := range m.d.Tasks {
		if !m.taskShown(c) {
			continue
		}
		i := kanbanCol(c.Status)
		cols[i] = append(cols[i], c)
	}
	return cols
}

func (m *tuiModel) selCard() *taskCard {
	col := m.kanban()[m.taskCol]
	if i := m.taskRow[m.taskCol]; i < len(col) {
		return &col[i]
	}
	return nil
}

// key is what PatchTask finds the card by.
func (c taskCard) key() string { return orDefaultStr(c.ID, c.Title) }

// field is the name this card uses for a field (some files say "owner").
func (c taskCard) field(names ...string) string {
	for _, n := range names {
		if _, ok := c.Raw[n]; ok {
			return n
		}
	}
	return names[0]
}

func (c taskCard) text(k string) string {
	switch v := c.Raw[k].(type) {
	case nil:
		return ""
	case string:
		return v
	default:
		return fmt.Sprint(v)
	}
}

// question is the card's question for the human with no answer yet.
func (c taskCard) question() string {
	l, _ := c.Raw["humanQA"].([]any)
	for _, x := range l {
		if qa, ok := x.(map[string]any); ok && qa["answeredAt"] == nil && qa["dismissedAt"] == nil {
			q, _ := qa["q"].(string)
			if a, _ := qa["a"].(string); q != "" && a == "" {
				return q
			}
		}
	}
	return ""
}

// selectCard puts the selection on a card, wherever it is now.
func (m *tuiModel) selectCard(key string) bool {
	for ci, col := range m.kanban() {
		for i, c := range col {
			if c.key() == key {
				m.taskCol, m.taskRow[ci] = ci, i
				return true
			}
		}
	}
	return false
}

// patchCard writes a change and tells whoever it concerns.
func (m *tuiModel) patchCard(c taskCard, patch map[string]any, done string) tea.Cmd {
	key := c.key()
	m.status = "saving…"
	return m.run(func() statusMsg {
		before, after, err := m.h.PatchTask(key, patch)
		if err != nil {
			return failed("task: " + err.Error())
		}
		m.ld.stale.Store(true)
		return statusMsg{text: done + m.tellTask(before, after), reload: true, card: key}
	})
}

// tellTask sends the notices of a change; who was told, for the status.
func (m *tuiModel) tellTask(before, after map[string]any) string {
	var told []string
	for _, n := range hive.TaskNotices(m.h.Office().Orchestrator, before, after) {
		m.h.Send(map[string]any{"to": n.To, "act": "inform", "requires_reply": false, "subject": n.Subject, "body": n.Body}, "human", nil)
		told = append(told, n.To)
	}
	if len(told) == 0 {
		return ""
	}
	_, _ = office.RouteAndWake(m.c, m.h)
	return " · told " + strings.Join(told, " and ")
}

// moveCard gives the card the status of another column.
func (m *tuiModel) moveCard(c taskCard, status string) tea.Cmd {
	if c.Status == status {
		return nil
	}
	return m.patchCard(c, map[string]any{c.field("status", "state"): status}, hive.Clean(c.key(), 40)+" is "+statusWord(status))
}

func statusWord(s string) string {
	if s == "todo" {
		return "to do"
	}
	return hive.Clean(s, 16)
}

const nobody = "nobody"

func (m *tuiModel) whoOptions() []string {
	out := []string{nobody}
	for _, r := range m.d.Rows {
		out = append(out, r.Name)
	}
	return out
}

// openTask: the form of a new card (c nil) or of an existing one.
func (m *tuiModel) openTask(c *taskCard) {
	title, desc, who, prio, status, head, ok := "", "", "", "", kanbanStatus[m.taskCol], "New task", "Create"
	if c != nil {
		title, desc, who, prio, status = c.Title, c.text("description"), c.Assignee, c.Priority, c.Status
		head, ok = "Edit "+hive.Clean(c.key(), 40), "Save"
	}
	fields := []field{textField("Title", title, "one line"), selectField("Who", m.whoOptions(), orDefaultStr(who, nobody)),
		selectField("Status", hive.TaskStatuses, status), textField("Priority", prio, "1 is the most urgent (optional)"),
		areaField("Description", desc, "the brief: what done looks like")}
	fields[1].hint = "The orchestrator is told, and dispatches it."
	m.modal = newForm(head, fields, func(m *tuiModel, v []string) tea.Cmd {
		if v[0] == "" {
			m.modal.err = "Give it a title."
			m.modal.focusField(0)
			return nil
		}
		who := v[1]
		if who == nobody {
			who = ""
		}
		if c == nil {
			f := map[string]any{"title": v[0], "status": v[2]}
			if who != "" {
				f["assignee"] = who
			}
			if v[4] != "" {
				f["description"] = v[4]
			}
			if v[3] != "" {
				f["priority"] = number(v[3])
			}
			return m.run(func() statusMsg {
				card, err := m.h.AddTask(f)
				if err != nil {
					return failed("task: " + err.Error())
				}
				m.ld.stale.Store(true)
				id, _ := card["id"].(string)
				return statusMsg{text: "task " + id + " added" + m.tellTask(nil, card), reload: true, card: id}
			})
		}
		patch := map[string]any{}
		set := func(now, was, key string, val any) {
			if now == was {
				return // what the human left alone is not written
			}
			if now == "" {
				val = nil
			}
			patch[key] = val
		}
		set(v[0], strings.TrimSpace(title), c.field("title", "name", "subject"), v[0])
		set(who, c.Assignee, c.field("assignee", "owner", "agent"), who)
		set(v[2], c.Status, c.field("status", "state"), v[2])
		set(v[3], strings.TrimSpace(prio), "priority", number(v[3]))
		set(v[4], strings.TrimSpace(desc), "description", v[4])
		if len(patch) == 0 {
			m.status = "nothing changed"
			return nil
		}
		return m.patchCard(*c, patch, hive.Clean(c.key(), 40)+" saved")
	})
	m.modal.ok = ok
}

// number keeps a numeric priority a number, as the agents write it.
func number(s string) any {
	if n := atoiSafe(s); itoa(n) == s {
		return n
	}
	return s
}

func (m *tuiModel) openAssign(c taskCard) {
	var items []menuItem
	at := 0
	for i, who := range m.whoOptions() {
		if who == c.Assignee {
			at = i
		}
		t, key := who, ""
		if r := m.rowByName(who); r != nil {
			t += " · " + hive.Clean(orDefaultStr(r.Role, "agent"), 60)
			key = rowState(*r)
		}
		items = append(items, menuItem{t, key, func(m *tuiModel) tea.Cmd {
			val := any(who)
			if who == nobody {
				val = nil
			}
			if who == orDefaultStr(c.Assignee, nobody) {
				return nil
			}
			return m.patchCard(c, map[string]any{c.field("assignee", "owner", "agent"): val}, hive.Clean(c.key(), 40)+" is for "+who)
		}})
	}
	m.modal = newMenu("Who does “"+hive.Clean(orDefaultStr(c.Title, c.ID), 40)+"”?", items)
	m.modal.msel = at
}

func (m *tuiModel) openMove(c taskCard) {
	var items []menuItem
	at := 0
	for i, s := range hive.TaskStatuses {
		key := ""
		if s == c.Status {
			key, at = "now", i
		}
		items = append(items, menuItem{statusWord(s), key, func(m *tuiModel) tea.Cmd { return m.moveCard(c, s) }})
	}
	m.modal = newMenu("Move “"+hive.Clean(orDefaultStr(c.Title, c.ID), 40)+"” to", items)
	m.modal.msel = at
}

func (m *tuiModel) confirmCancel(c taskCard) {
	if c.Status == "cancelled" {
		m.status = "already cancelled: t puts it back on the board"
		return
	}
	who := ""
	if c.Assignee != "" {
		who = " " + hive.Clean(c.Assignee, 32) + " is told to stop."
	}
	m.modal = newConfirm("Cancel task", "Cancel “"+hive.Clean(orDefaultStr(c.Title, c.ID), 200)+"”?"+who+" The card stays in Done as history.", func(m *tuiModel) tea.Cmd {
		return m.moveCard(c, "cancelled")
	})
	m.modal.ok = "Cancel it"
}

// openCard: everything on a card, and what can be done with it.
func (m *tuiModel) openCard(c taskCard) {
	m.modal = newText("Task "+hive.Clean(orDefaultStr(c.ID, c.Title), 60), nil)
	m.modal.draw = func(m *tuiModel, w int) []string {
		var out []string
		for _, l := range wrapText(hive.Clean(orDefaultStr(c.Title, c.ID), 400), w, 0) {
			out = append(out, stCream.Bold(true).Render(l))
		}
		col := kanbanColors[kanbanCol(c.Status)]
		who := stDim.Render(nobody)
		if c.Assignee != "" {
			role, eng := m.roleOf(c.Assignee)
			who = m.glyph(c.Assignee, role, eng) + avatarFg(m.av(c.Assignee, role, eng).Color).Render(hive.Clean(c.Assignee, 32))
		}
		out = append(out, "", kv("Status", fg(col).Bold(true).Render(statusWord(c.Status)), 13), kv("Who", who, 13))
		if c.Priority != "" {
			out = append(out, kv("Priority", hive.Clean(c.Priority, 20), 13))
		}
		if q := c.question(); q != "" {
			out = append(out, "", stGold.Render("It waits for your answer"))
			for _, l := range wrapText(hive.Clean(q, 1000), w-2, 0) {
				out = append(out, stGold.Render("┃ ")+l)
			}
		}
		part := func(name, text string) {
			if strings.TrimSpace(text) != "" {
				out = append(out, "", stGold.Render(name))
				out = append(out, mdMail(text, w)...)
			}
		}
		part("Description", c.text("description"))
		part("Result", c.text("result"))
		shown := map[string]bool{"id": true, "title": true, "name": true, "subject": true, "status": true, "state": true, "assignee": true, "owner": true, "agent": true,
			"priority": true, "description": true, "result": true}
		var more []string
		for _, k := range sortedKeys(c.Raw) {
			if k == "humanQA" {
				l, _ := c.Raw[k].([]any)
				for _, x := range l {
					if qa, ok := x.(map[string]any); ok && qa["a"] != nil {
						part("You answered", fmt.Sprintf("%v\n\n> %v", qa["q"], qa["a"]))
					}
				}
				continue
			}
			v := strings.Trim(hive.Clean(fmt.Sprint(c.Raw[k]), 400), "[]")
			if shown[k] || v == "" || v == "<nil>" {
				continue
			}
			for i, l := range wrapText(v, max(w-13, 10), 0) {
				lab := ""
				if i == 0 {
					lab = hive.Clean(k, 12)
				}
				more = append(more, kv(lab, l, 13))
			}
		}
		if len(more) > 0 {
			out = append(append(out, ""), more...)
		}
		return out
	}
	do := func(k string) func(m *tuiModel) tea.Cmd {
		return func(m *tuiModel) tea.Cmd { return m.cardAction(k, c) }
	}
	m.modal.btns = []modalBtn{{"e", "Edit", true, do("e")}, {"w", "Assign", false, do("w")}, {"t", "Move to", false, do("t")}, {"d", "Cancel task", false, do("d")}}
	if c.question() != "" {
		m.modal.btns = append([]modalBtn{{"r", "Answer", true, do("r")}}, m.modal.btns...)
	}
}

func sortedKeys(m map[string]any) []string {
	s := map[string]string{}
	for k := range m {
		s[k] = ""
	}
	return sortedMapKeys(s)
}

// openAnswer: the human answers the question on a card. The orchestrator
// records it there: the card's history is its to write.
func (m *tuiModel) openAnswer(c taskCard) {
	q := c.question()
	f := areaField("Your answer", "", "")
	f.hint = hive.Clean(q, 300)
	m.modal = newForm("Answer "+hive.Clean(c.key(), 40), []field{f}, func(m *tuiModel, v []string) tea.Cmd {
		if v[0] == "" {
			m.modal.err = "Write an answer first."
			return nil
		}
		return m.run(func() statusMsg {
			god := m.h.Office().Orchestrator
			m.h.Send(map[string]any{"to": god, "act": "inform", "requires_reply": false, "subject": "Answer on task " + hive.Clean(c.key(), 60),
				"body": "The human answers the question on task " + c.key() + ".\n\nQuestion: " + q + "\n\nAnswer: " + v[0] +
					"\n\nRecord it on the card (humanQA: a, answeredAt) and go on with the work."}, "human", nil)
			_, _ = office.RouteAndWake(m.c, m.h)
			return statusMsg{text: "answer sent to " + god + ", who records it on the card", reload: true}
		})
	})
	m.modal.ok = "Send"
}

func (m *tuiModel) cardAction(k string, c taskCard) tea.Cmd {
	switch k {
	case "enter":
		m.openCard(c)
	case "e":
		m.openTask(&c)
	case "w":
		m.openAssign(c)
	case "t":
		m.openMove(c)
	case "d", "delete":
		m.confirmCancel(c)
	case "r":
		if c.question() != "" {
			m.openAnswer(c)
		}
	case ">", ".", "<", ",":
		to := kanbanCol(c.Status) + 1
		if k == "<" || k == "," {
			to -= 2
		}
		if to < 0 || to > 3 {
			return nil
		}
		return m.moveCard(c, kanbanStatus[to])
	}
	return nil
}

func (m *tuiModel) tasksKey(k string) (tea.Cmd, bool) {
	if m.taskFilterKey(k) {
		return nil, true
	}
	switch k {
	case "left", "h":
		m.taskCol = max(m.taskCol-1, 0)
		return nil, true
	case "right", "l":
		m.taskCol = min(m.taskCol+1, 3)
		return nil, true
	case "n", "+":
		m.openTask(nil)
		return nil, true
	case "enter", "e", "w", "t", "d", "delete", "r", ">", ".", "<", ",":
		if c := m.selCard(); c != nil {
			return m.cardAction(k, *c), true
		}
		return nil, true
	}
	return nil, false
}

// dropCard: the mouse let a card go: over another column it moves there,
// over its own a second click opens it.
func (m *tuiModel) dropCard(x, y int) tea.Cmd {
	key := m.drag
	m.drag = ""
	id, ok := strings.CutPrefix(m.z.at(x, y, "scroll:col:"), "scroll:col:")
	if !ok || key == "" {
		return nil
	}
	to := atoiSafe(id)
	for _, c := range m.d.Tasks {
		if c.key() != key {
			continue
		}
		if kanbanCol(c.Status) != to {
			return m.moveCard(c, kanbanStatus[to])
		}
		if m.dragOpen {
			m.openCard(c)
		}
		return nil
	}
	return nil
}

// cardLines draws a card: its title (titleLines at most), then who, the
// priority and what is special about it.
func (m *tuiModel) cardLines(c taskCard, ci, inner int, sel bool, titleLines int) []string {
	meta := "@" + hive.Clean(orDefaultStr(c.Assignee, nobody), 32)
	if c.Priority != "" {
		meta += " · P" + strings.TrimPrefix(hive.Clean(c.Priority, 8), "P")
	}
	tag := ""
	switch {
	case c.question() != "":
		tag = "? asks you"
	case c.Status != kanbanStatus[ci]:
		tag = statusWord(c.Status)
	}
	if tag != "" {
		meta = tag + " · " + meta
	}
	title, metaSt := stBold, stDim
	if c.Status == "cancelled" {
		title = stFaint.Strikethrough(true)
	}
	if strings.HasPrefix(tag, "?") {
		metaSt = stGold
	}
	bar := fg(kanbanColors[ci]).Render("▌ ")
	var out []string
	for _, l := range wrapText(hive.Clean(orDefaultStr(c.Title, c.ID), 300), inner-2, titleLines) {
		out = append(out, bar+title.Render(l))
	}
	out = append(out, bar+metaSt.Render(clip(meta, inner-2)))
	if sel {
		for j := range out {
			p := ansiStrip(out[j])
			if noColor() {
				p = "▶" + strings.TrimPrefix(p, "▌")
			}
			out[j] = stSel.Render(fit(p, inner))
		}
	}
	return out
}

func (m *tuiModel) viewTasks(x0, y0, w, h int) []string {
	cols := m.kanban()
	if len(m.d.Tasks) == 0 {
		body := []string{"", stCream.Bold(true).Render("No tasks yet."), ""}
		for _, l := range wrapText("The orchestrator writes the board as it splits a goal into steps. Add a card yourself and it is told to dispatch it.", w-4, 0) {
			body = append(body, stDim.Render(l))
		}
		bl, zs := flowButtons([]btnSpec{{"n", "New task", "vk:n", true}}, w-4)
		body = append(body, "")
		m.addZones(x0+2, y0+1+len(body), zs)
		return panel("Tasks", w, h, append(body, bl...), true, 1)
	}
	var search []string
	if m.vf.taskFocus || m.taskFiltered() {
		search = []string{m.taskSearchLine(x0, y0, w)}
		y0++
		h--
	}
	c := m.selCard()
	specs := []btnSpec{{"n", "New", "vk:n", true}}
	if c != nil {
		specs = append(specs, btnSpec{"⏎", "Open", "vk:enter", false}, btnSpec{"e", "Edit", "vk:e", false}, btnSpec{"w", "Assign", "vk:w", false},
			btnSpec{"<", "Back", "vk:<", false}, btnSpec{">", "Forward", "vk:>", false}, btnSpec{"d", "Cancel", "vk:d", false})
		if c.question() != "" {
			specs = append(specs, btnSpec{"r", "Answer", "vk:r", true})
		}
	}
	btns, zs := flowButtons(specs, w-2)
	bh := h - len(btns)
	m.addZones(x0+1, y0+bh, zs)
	for i := range btns {
		btns[i] = fit(" "+btns[i], w)
	}
	column := func(ci, x, y, cwid, ch, per int, title string) []string {
		inner := cwid - 4
		cards := cols[ci]
		room := max((ch-2+1)/(per+1), 1)
		top := listTop(m.taskRow[ci], len(cards), room)
		var body []string
		for i := top; i < min(top+room, len(cards)); i++ {
			ls := m.cardLines(cards[i], ci, inner, ci == m.taskCol && i == m.taskRow[ci], per-1)
			m.z.add(x+1, y+1+len(body), cwid-2, len(ls), "card:"+itoa(ci)+":"+itoa(i))
			body = append(append(body, ls...), "")
		}
		if len(cards) == 0 {
			body = append(body, stFaint.Render("(empty)"))
		}
		return panel(title, cwid, ch, body, ci == m.taskCol, 1)
	}
	if w < 88 {
		// Narrow: the columns are tabs, one is open.
		line, x := "", 0
		m.z.add(x0, y0+1, w, bh-1, "scroll:col:"+itoa(m.taskCol))
		for ci := range kanbanNames {
			t := fmt.Sprintf(" %s %d ", kanbanNames[ci], len(cols[ci]))
			st := stNav
			if ci == m.taskCol {
				st = stNavOn
				if noColor() {
					t = "[" + strings.TrimSpace(t) + "]"
				}
			}
			m.z.add(x0+x, y0, vw(t), 1, "tcol:"+itoa(ci))
			m.z.add(x0+x, y0, vw(t), 1, "scroll:col:"+itoa(ci))
			line += st.Render(t) + " "
			x += vw(t) + 1
		}
		out := append([]string{fit(line, w)}, column(m.taskCol, x0, y0+1, w, bh-1, 2, kanbanNames[m.taskCol])...)
		return append(append(search, out...), btns...)
	}
	var blocks [][]string
	x := x0
	for ci := range kanbanNames {
		cwid := w / 4
		if ci == 3 {
			cwid = w - 3*(w/4)
		}
		m.z.add(x, y0, cwid, bh, "scroll:col:"+itoa(ci))
		blocks = append(blocks, column(ci, x, y0, cwid, bh, 3, fmt.Sprintf("%s · %d", kanbanNames[ci], len(cols[ci]))))
		x += cwid
	}
	return append(append(search, hjoin(blocks...)...), btns...)
}
