package main

// Office TUI: the Schedules view (internal/office/sched.go). The list with
// when each one runs next, buttons to add, edit, pause, run and remove, the
// selected one in full, and the temps at work. Also the office-wide pause
// and the Tasks view's cancel and replace. Every action has a key and a
// click zone.

import (
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

func (m *tuiModel) selSchedule() *office.Schedule {
	if i := m.sel[navSchedules]; i >= 0 && i < len(m.d.Schedules) {
		return &m.d.Schedules[i]
	}
	return nil
}

// schedRun runs a change, keeps the office's clock going and reloads.
func (m *tuiModel) schedRun(fn func() (string, error)) tea.Cmd {
	c, h := m.c, m.h
	return m.run(func() statusMsg {
		txt, err := fn()
		if err != nil {
			return failed("schedule: " + err.Error())
		}
		if c != nil {
			office.EnsureClock(c, h, sbBin())
		}
		return statusMsg{text: txt, reload: true}
	})
}

var schedWhen = []string{"every", "weekly", "cron", "once"}

// schedForm is the add and edit form. s nil: a new one.
func (m *tuiModel) schedForm(s *office.Schedule) {
	if m.h == nil {
		m.status = "no office is open: O opens one"
		return
	}
	title, how, when, to, body, label, msg := "New schedule", "every", "", m.god(), "", "", false
	if s != nil {
		title, to, body, label, msg = "Edit "+hive.Clean(s.ID, 40), s.To, s.Body, s.Label, s.Act == "inform"
		switch {
		case s.Every != "":
			how, when = "every", s.Every
		case s.Cron != "":
			how, when = "cron", s.Cron
		case s.At != nil:
			how, when = "once", s.At.Local().Format("2006-01-02 15:04")
		}
	}
	targets := []string{}
	for _, r := range m.d.Rows {
		if !m.isTemp(r.Name) {
			targets = append(targets, r.Name)
		}
	}
	targets = append(targets, "temp")
	for _, r := range m.d.Rows {
		if !r.God && !m.isTemp(r.Name) {
			targets = append(targets, "temp:"+r.Name)
		}
	}
	fields := []field{selectField("When", schedWhen, how), textField("Time", when, "every: 2h · weekly: mon,fri 09:00 · cron: 0 9 * * 1-5 · once: 18:00, +2h")}
	if s == nil || !s.BuiltIn() {
		fields = append(fields, areaField("What", body, "the whole task, self-contained"), selectField("To", targets, to),
			toggleField("Message only", msg, "no answer expected"), textField("Label", label, "optional"))
	}
	var id string
	if s != nil {
		id = s.ID
	}
	h := m.h
	m.modal = newForm(title, fields, func(m *tuiModel, v []string) tea.Cmd {
		now := time.Now()
		w := map[string]string{v[0]: v[1]}
		rule, timed, err := office.ParseRule(w["every"], w["weekly"], w["cron"], w["once"], now)
		if err == nil && !timed {
			err = fmt.Errorf("say when")
		}
		if err == nil && len(v) > 2 && strings.TrimSpace(v[2]) == "" {
			err = fmt.Errorf("say what to ask for")
		}
		if err != nil {
			m.modal.err = err.Error()
			return nil
		}
		set := func(s *office.Schedule) {
			s.Rule = rule
			if len(v) > 2 {
				s.Body, s.To, s.Label, s.Act = v[2], v[3], v[5], "request"
				if v[4] == "y" {
					s.Act = "inform"
				}
			}
		}
		return m.schedRun(func() (string, error) {
			var s office.Schedule
			var err error
			if id == "" {
				s.Enabled = true
				set(&s)
				s, err = office.AddSchedule(h, s, "human", now)
			} else {
				s, err = office.UpdateSchedule(h, id, "human", now, set)
			}
			if err != nil {
				return "", err
			}
			return s.ID + ": " + s.Rule.String() + " to " + s.To + ", " + scheduleState(s, now), nil
		})
	})
}

func (m *tuiModel) god() string {
	for _, r := range m.d.Rows {
		if r.God {
			return r.Name
		}
	}
	return "god"
}

func (m *tuiModel) isTemp(name string) bool {
	for _, t := range m.d.Temps {
		if t.Name == name {
			return true
		}
	}
	return false
}

// schedKey: the Schedules view's keys.
func (m *tuiModel) schedKey(k string) (tea.Cmd, bool) {
	if k == "v" { // the Triggers section and back
		m.trig.on = !m.trig.on
		m.trigLoad(true)
		return nil, true
	}
	if m.trig.on {
		return m.trigKey(k)
	}
	if k == "n" || k == "+" {
		m.schedForm(nil)
		return nil, true
	}
	s := m.selSchedule()
	if s == nil {
		return nil, false
	}
	h, c, id := m.h, m.c, s.ID
	switch k {
	case "e":
		m.schedForm(s)
	case "p", "space", " ":
		on := !s.Enabled
		return m.schedRun(func() (string, error) {
			s, err := office.EnableSchedule(h, id, on, "human", time.Now())
			return id + ": " + scheduleState(s, time.Now()), err
		}), true
	case "r":
		m.modal = newConfirm("Run now", "Run \""+hive.Clean(s.Label, 60)+"\" now? It goes to "+hive.Clean(s.To, 40)+".", func(m *tuiModel) tea.Cmd {
			return m.schedRun(func() (string, error) {
				note, err := office.RunNow(c, h, id, sbBin(), time.Now())
				if err == nil {
					_, _ = office.RouteAndWake(c, h)
				}
				return id + ": " + note, err
			})
		})
	case "d", "-", "delete":
		if s.BuiltIn() {
			m.status = s.Label + " is built in: p switches it off"
			return nil, true
		}
		m.modal = newConfirm("Remove schedule", "Remove \""+hive.Clean(s.Label, 60)+"\"? It does not run again.", func(m *tuiModel) tea.Cmd {
			return m.schedRun(func() (string, error) { return id + " removed", office.RemoveSchedule(h, id, "human") })
		})
	case "enter":
		m.modal = newText(hive.Clean(s.Label, 60), m.schedDetail(*s))
	default:
		return nil, false
	}
	return nil, true
}

// schedClick: a click on a row or a button of the view.
func (m *tuiModel) schedClick(kind, rest string, i int, double bool) tea.Cmd {
	if m.trig.on {
		return m.trigClick(kind, rest, i, double)
	}
	if kind == "schbtn" {
		cmd, _ := m.schedKey(rest)
		return cmd
	}
	if again := m.sel[navSchedules] == i; !again && !double {
		m.sel[navSchedules] = i
		return nil
	}
	m.sel[navSchedules] = i
	cmd, _ := m.schedKey("enter")
	return cmd
}

func (m *tuiModel) schedDetail(s office.Schedule) []string {
	now := time.Now()
	kind := "a task (it wants an answer)"
	if s.Act == "inform" {
		kind = "a message"
	}
	out := []string{"When   " + s.Rule.String() + " · " + scheduleState(s, now), "To     " + hive.Clean(s.To, 60) + " · " + kind, "By     " + hive.Clean(s.By, 32)}
	if !s.LastRun.IsZero() {
		out = append(out, "Last   "+s.LastRun.Local().Format("2006-01-02 15:04")+" · "+hive.Clean(s.LastNote, 200))
	}
	return append(append(out, ""), cleanLines(s.Body, 200)...)
}

func (m *tuiModel) viewSchedules(x0, y0, w, h int) []string {
	if m.trig.on {
		return m.viewTriggers(x0, y0, w, h)
	}
	cw := w - 4
	now := time.Now()
	toggle := "Pause"
	if s := m.selSchedule(); s != nil && !s.Enabled {
		toggle = "Resume"
	}
	office1 := "Pause office"
	if m.d.Paused {
		office1 = "Resume office"
	}
	btns, zs := flowButtons([]btnSpec{{"n", "New", "schbtn:n", true}, {"e", "Edit", "schbtn:e", false}, {"p", toggle, "schbtn:p", false},
		{"r", "Run now", "schbtn:r", false}, {"d", "Remove", "schbtn:d", false}, {"P", office1, "g:P", false}, {"v", "Triggers", "schbtn:v", false}}, cw)
	head := stDim.Render(clip("Runs while the office is open. A missed run happens once, late; it never piles up.", cw))
	if m.d.Paused {
		head = fg(colBlocked).Render(clip("The office is paused: nothing runs until you resume it (P).", cw))
	}
	body := []string{head, ""}
	list := m.d.Schedules
	sel := m.sel[navSchedules]
	room := max((h-2-len(body)-len(btns)-1)/2, 3)
	top := listTop(sel, len(list), room)
	for i := top; i < min(top+room, len(list)); i++ {
		s := list[i]
		mark, when := fg(colSuccess).Render("● "), stGold.Render(fit(office.WhenText(s.Next(now), now), 11))
		if !s.Enabled {
			mark, when = stFaint.Render("○ "), stFaint.Render(fit(scheduleState(s, now), 11))
		}
		line := "  " + mark + when + stDim.Render(fit(s.Rule.String(), 22)) + " " + fit(hive.Clean(s.To, 40), 14) + " " + hive.Clean(s.Label, 80)
		if i == sel {
			line = selLine(line, cw)
		}
		m.z.add(x0+1, y0+1+len(body), w-2, 1, "sched:"+itoa(i))
		body = append(body, line)
	}
	m.z.add(x0, y0+3, w, room, "scroll:list")
	rest := []string{stFaint.Render(strings.Repeat("─", cw))}
	if s := m.selSchedule(); s != nil {
		rest = append(rest, m.schedDetail(*s)...)
	}
	var temps []string
	if len(m.d.Temps) > 0 {
		temps = append(temps, stFaint.Render(strings.Repeat("─", cw)), stDim.Render(fmt.Sprintf("Temps at work · %d of %d (sb temp)", len(m.d.Temps), m.d.TempMax)))
		for _, t := range m.d.Temps[:min(len(m.d.Temps), 4)] {
			temps = append(temps, "  "+stGold.Render(fit(t.Name, 26))+stDim.Render(fit("for "+t.Boss, 16))+hive.Clean(t.Title, 80))
		}
	}
	end := h - 2 - len(btns) - 1
	if len(body)+len(temps)+3 > end {
		temps = nil
	}
	for _, l := range rest {
		if len(body) < end-len(temps) {
			body = append(body, clip(l, cw))
		}
	}
	for len(body) < end-len(temps) {
		body = append(body, "")
	}
	body = append(append(body, temps...), "")
	m.addZones(x0+2, y0+1+len(body), zs)
	body = append(body, btns...)
	return panel(fmt.Sprintf("Schedules · %d", len(list)), w, h, body, true, 1)
}

// toggleOfficePause: P, from any view.
func (m *tuiModel) toggleOfficePause() tea.Cmd {
	c, h, on := m.c, m.h, !m.d.Paused
	if h == nil {
		return nil
	}
	return m.run(func() statusMsg {
		msg, err := setOfficePause(h, on)
		if err != nil {
			return failed("pause: " + err.Error())
		}
		if c != nil {
			_, _ = office.RouteAndWake(c, h)
		}
		return statusMsg{text: msg, reload: true}
	})
}

// toggleAgentPause: an agent's menu.
func (m *tuiModel) toggleAgentPause(r manageRow) tea.Cmd {
	c, h := m.c, m.h
	return m.run(func() statusMsg {
		msg, err := setAgentPause(h, r.Name, !r.Paused)
		if err != nil {
			return failed("pause: " + err.Error())
		}
		if c != nil {
			_, _ = office.RouteAndWake(c, h)
		}
		return statusMsg{text: msg, reload: true}
	})
}

// replaceCard: R in the Tasks view. The card is closed and new instructions
// take its place (hive.SupersedeTask).
func (m *tuiModel) replaceCard(card taskCard) tea.Cmd {
	id := card.ID
	if id == "" || kanbanCol(card.Status) == 3 {
		m.status = "only a card with an id that is not done or cancelled can be replaced"
		return nil
	}
	c, h := m.c, m.h
	m.modal = newForm("Replace "+hive.Clean(id, 40), []field{areaField("Do instead", "", "the new instructions, complete; whoever has the card gets them")}, func(m *tuiModel, v []string) tea.Cmd {
		if strings.TrimSpace(v[0]) == "" {
			m.modal.err = "Say what replaces it."
			return nil
		}
		return m.run(func() statusMsg {
			res, err := h.SupersedeTask(id, v[0], "human")
			if err != nil {
				return failed("task: " + err.Error())
			}
			if c != nil {
				_, _ = office.RouteAndWake(c, h)
			}
			m.ld.stale.Store(true)
			return statusMsg{text: office.TaskChangeText(res), reload: true, card: res.NewID}
		})
	})
	m.modal.ok = "Replace"
	return nil
}

// requestText is a temp or archive request in full: the human reads the
// whole job before saying yes.
func requestText(p office.PendingHire) []string {
	out := []string{"From    " + hive.Clean(p.From, 32), "Asks    " + hive.Clean(p.Role, 400)}
	if t := p.AccessText(); t != "" {
		out = append(out, "Access  "+t)
	}
	if p.Temp == nil {
		return out
	}
	out = append(out, "Folder  "+hive.Clean(orDefaultStr(p.Cwd, "(office project)"), 300), "Engine  "+hive.Clean(strings.TrimSuffix(orDefaultStr(p.Kind, "claude")+"/"+p.Model, "/"), 60))
	if p.Temp.TokenCap > 0 {
		out = append(out, fmt.Sprintf("Cap     %d tokens", p.Temp.TokenCap))
	}
	return append(append(out, "", "The job:"), cleanLines(p.Temp.Objective, 400)...)
}

// accessNote is the access a hire request asks for, on its review row.
func accessNote(r office.HireRequest) string {
	if t := r.AccessText(); t != "" {
		return stFaint.Render("  ·  ") + stGold.Render("asks "+t)
	}
	return ""
}
