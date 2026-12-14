package main

// Office TUI: the Skills view (internal/skills). The list of office and
// bundled skills, who gets each, buttons to add, enable for agents and
// remove, and a preview of the selected SKILL.md. Every action has a key
// and a click zone. No network here: browsing marketplaces is
// `sb skills market` (an explicit command).

import (
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/skills"
)

type skillsView struct {
	list    []skills.Info
	err     string
	preview map[string][]string // by scope/dir
	at      time.Time           // read the list again after a while (an action, sb skills)
}

// loadSkills reads the list (file reads only).
func (m *tuiModel) loadSkills() {
	if m.h == nil {
		return
	}
	l, err := skills.List(m.h)
	m.sk.list, m.sk.err = l, ""
	if err != nil {
		m.sk.err = err.Error()
	}
	m.sk.preview = map[string][]string{}
	m.sk.at = time.Now()
	m.clampSel()
}

func (m *tuiModel) selSkill() *skills.Info {
	i := m.sel[navSkills]
	if i >= 0 && i < len(m.sk.list) {
		return &m.sk.list[i]
	}
	return nil
}

func (m *tuiModel) skillPreview(s skills.Info) []string {
	if p, ok := m.sk.preview[s.Scope+"/"+s.Dir]; ok {
		return p
	}
	p := cleanLines(skills.SkillMD(m.h, s), 400)
	if m.sk.preview == nil {
		m.sk.preview = map[string][]string{}
	}
	m.sk.preview[s.Scope+"/"+s.Dir] = p
	return p
}

// skillsDone: an action ended; read the list again.
func (m *tuiModel) skillsRun(fn func() string) tea.Cmd {
	return m.run(func() statusMsg {
		txt := fn()
		return statusMsg{text: txt, reload: true, fail: strings.HasPrefix(txt, "skill: ")}
	})
}

// syncSkillsNow refreshes every agent's skills folder (they load it at
// their next start).
func syncSkillsNow(h *hive.Hive) {
	for _, n := range h.Members() {
		_, _ = skills.Sync(h, n)
	}
}

func (m *tuiModel) openSkillAdd() {
	fields := []field{
		textField("Source", "", "folder, .zip/.tar.gz, git URL, or https GitHub folder"),
		textField("Path in source", "", "optional: skills/<name>"),
		textField("Agents", "*", "comma separated, * = everyone"),
	}
	m.modal = newForm("Add a skill to the office", fields, func(m *tuiModel, v []string) tea.Cmd {
		if strings.TrimSpace(v[0]) == "" {
			m.modal.err = "give a source"
			return nil
		}
		src, sub, ag := strings.TrimSpace(v[0]), strings.TrimSpace(v[1]), splitAgents(v[2])
		if _, err := skills.CleanAgents(ag); err != nil {
			m.modal.err = err.Error()
			return nil
		}
		m.status = "installing " + hive.Clean(src, 60) + "…"
		h := m.h
		return m.skillsRun(func() string {
			r, err := skills.Add(h, src, skills.AddOpts{Path: sub, Agents: ag})
			if err != nil {
				return "skill: " + err.Error()
			}
			syncSkillsNow(h)
			msg := fmt.Sprintf("installed %s for %s; agents get it on their next start", r.Entry.Name, whoText(r.Entry.Agents))
			if len(r.Skipped) > 0 {
				msg += fmt.Sprintf(" (%d link(s) skipped)", len(r.Skipped))
			}
			return msg
		})
	})
}

func (m *tuiModel) openSkillAgents(s skills.Info) {
	if s.Scope != "office" {
		m.status = s.Name + " ships with sb: every agent has it"
		return
	}
	m.modal = newForm("Who gets "+hive.Clean(s.Name, 40), []field{
		textField("Agents", strings.Join(s.Agents, ","), "comma separated, * = everyone, empty = nobody"),
	}, func(m *tuiModel, v []string) tea.Cmd {
		ag := splitAgents(v[0])
		if _, err := skills.CleanAgents(ag); err != nil {
			m.modal.err = err.Error()
			return nil
		}
		h, name := m.h, s.Dir
		return m.skillsRun(func() string {
			e, err := skills.SetAgents(h, name, ag)
			if err != nil {
				return "skill: " + err.Error()
			}
			syncSkillsNow(h)
			return fmt.Sprintf("%s now reaches %s (from their next start)", e.Name, whoText(e.Agents))
		})
	})
}

func (m *tuiModel) confirmSkillRemove(s skills.Info) {
	if s.Scope != "office" {
		m.status = s.Name + " ships with sb and cannot be removed"
		return
	}
	m.modal = newConfirm("Remove skill", "Remove "+hive.Clean(s.Name, 40)+" from the office? Agents lose it at their next start (a copy you edited stays).", func(m *tuiModel) tea.Cmd {
		h, name := m.h, s.Dir
		return m.skillsRun(func() string {
			e, err := skills.Remove(h, name)
			if err != nil {
				return "skill: " + err.Error()
			}
			syncSkillsNow(h)
			return "removed " + e.Name
		})
	})
}

// skillsKey: the Skills view's keys.
func (m *tuiModel) skillsKey(k string) (tea.Cmd, bool) {
	s := m.selSkill()
	switch k {
	case "n", "+", "a":
		m.openSkillAdd()
		return nil, true
	case "e":
		if s != nil {
			m.openSkillAgents(*s)
		}
		return nil, true
	case "d", "-", "delete":
		if s != nil {
			m.confirmSkillRemove(*s)
		}
		return nil, true
	case "enter", "p":
		if s != nil {
			text := strings.Join(m.skillPreview(*s), "\n")
			m.modal = newText(hive.Clean(s.Name, 40)+" · SKILL.md", nil)
			m.modal.draw = func(_ *tuiModel, w int) []string { return mdLines(text, w) }
		}
		return nil, true
	case "R":
		m.loadSkills()
		m.status = "skills reloaded"
		return nil, true
	}
	return nil, false
}

// skillsClick: a click on a row or a button of the view.
func (m *tuiModel) skillsClick(kind, rest string, i int, double bool) tea.Cmd {
	switch kind {
	case "skill":
		if m.sel[navSkills] == i || double {
			m.sel[navSkills] = i
			cmd, _ := m.skillsKey("enter")
			return cmd
		}
		m.sel[navSkills] = i
	case "skbtn":
		cmd, _ := m.skillsKey(rest)
		return cmd
	}
	return nil
}

func (m *tuiModel) viewSkills(x0, y0, w, h int) []string {
	if time.Since(m.sk.at) > 2*time.Second {
		m.loadSkills()
	}
	cw := w - 4
	btns, zs := flowButtons([]btnSpec{{"n", "Add", "skbtn:n", true}, {"e", "Agents", "skbtn:e", false},
		{"d", "Remove", "skbtn:d", false}, {"⏎", "Read", "skbtn:enter", false}}, cw)
	body := []string{}
	for _, l := range wrapText("Know-how the agents load at their next start. More of them: sb skills market, in a shell.", cw, 2) {
		body = append(body, stDim.Render(l))
	}
	body = append(body, "")
	if m.sk.err != "" {
		body = append(body, fg(colBlocked).Render(hive.Clean(m.sk.err, 300)))
	}
	list := m.sk.list
	sel := m.sel[navSkills]
	listRoom := max((h-2-len(body)-len(btns)-1)/2, 3)
	top := listTop(sel, len(list), listRoom)
	for i := top; i < min(top+listRoom, len(list)); i++ {
		s := list[i]
		scope := stFaint.Render(fit(s.Scope, 9))
		if s.Scope == "office" {
			scope = stGold.Render(fit(s.Scope, 9))
		}
		line := "  " + stGold.Render(fit(hive.Clean(s.Name, 40), 22)) + scope + stDim.Render(fit(hive.Clean(whoText(s.Agents), 60), 14)) + hive.Clean(s.Description, 300)
		if i == sel {
			line = selLine(line, cw)
		}
		m.z.add(x0+1, y0+1+len(body), w-2, 1, "skill:"+itoa(i))
		body = append(body, line)
	}
	if len(list) == 0 && m.sk.err == "" {
		body = append(body, stDim.Render("No skills."))
	}
	body = append(body, stFaint.Render(strings.Repeat("─", cw)))
	room := h - 2 - len(body) - len(btns) - 1
	if s := m.selSkill(); s != nil && room > 0 {
		head := stDim.Render("SKILL.md · " + s.Scope)
		if s.Source != "" {
			head += stFaint.Render(" · " + hive.Clean(s.Source, 120))
		}
		body = append(body, clip(head, cw))
		p := mdLines(strings.Join(m.skillPreview(*s), "\n"), cw)
		for j := 0; j < len(p) && j < room-1; j++ {
			body = append(body, clip(p[j], cw))
		}
	}
	for len(body) < h-2-len(btns)-1 {
		body = append(body, "")
	}
	body = append(body, "")
	m.addZones(x0+2, y0+1+len(body), zs)
	body = append(body, btns...)
	m.z.add(x0, y0+3, w, listRoom, "scroll:list")
	return panel(fmt.Sprintf("Skills · %d", len(list)), w, h, body, true, 1)
}
