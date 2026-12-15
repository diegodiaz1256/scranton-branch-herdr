package main

// Approvals: the workers' permission requests (office.WaitingAsks), shown
// above the hire requests in the Hires view. The oldest one is answered
// with l (allow once), L (always allow: the rules Claude Code suggested,
// for that agent's session) or d (deny, with a note); v shows it whole.
// The answer goes in the same file the orchestrator's human_permission
// dialog writes, so the waiting hook decides the same way.

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

// askKey handles the approval keys in the Hires view.
func (m *tuiModel) askKey(k string) (tea.Cmd, bool) {
	if len(m.d.Asks) == 0 {
		return nil, false
	}
	r := m.d.Asks[0]
	switch k {
	case "l":
		return m.answerAsk(r, true, false, ""), true
	case "L":
		if len(r.Rules) == 0 {
			m.status = "no \"always\" rule for this one: l allows it once"
			return nil, true
		}
		return m.answerAsk(r, true, true, ""), true
	case "d":
		m.modal = newForm("Deny "+hive.Clean(r.Agent, 32)+"'s "+hive.Clean(r.Tool, 40),
			[]field{textField("Note", "", "optional: what to do instead")}, func(m *tuiModel, v []string) tea.Cmd {
				return m.answerAsk(r, false, false, v[0])
			})
		return nil, true
	case "v":
		q := r.Question("")
		if role, err := m.h.Role(r.Agent); err == nil {
			q = r.Question(role.Role)
		}
		m.modal = newText("Approval · "+hive.Clean(r.Agent, 32), strings.Split(q, "\n"))
		return nil, true
	}
	return nil, false
}

func (m *tuiModel) answerAsk(r office.PermAskReq, allow, always bool, note string) tea.Cmd {
	return m.run(func() statusMsg {
		if _, err := office.AnswerAsk(m.h, r.ID, allow, always, note); err != nil {
			return statusMsg{text: r.Agent + ": " + err.Error(), reload: true}
		}
		word := "allowed"
		switch {
		case !allow:
			word = "denied"
		case always:
			word = "always allowed"
		}
		return statusMsg{text: fmt.Sprintf("%s: %s %s", r.Agent, r.Tool, word), reload: true}
	})
}

// askBanner is the Agents view's line about waiting approvals ("" if none).
func (m *tuiModel) askBanner(x0, y0, w int) string {
	n := len(m.d.Asks)
	if n == 0 {
		return ""
	}
	b := stBtnRed.Render(fmt.Sprintf(" ⚑ %d approval(s) waiting ", n))
	if noColor() {
		b = fmt.Sprintf("[⚑ %d approval(s) waiting]", n)
	}
	r1 := button("6", "Review", false)
	m.z.add(x0, y0, vw(b)+3+vw(r1), 1, "nav:5")
	return fit(" "+b+"  "+r1+stDim.Render("  "+m.d.Asks[0].Agent+" · "+m.d.Asks[0].Summary(80)), w)
}

// viewHiresAsks is the Hires view: the approvals on top when any wait.
func (m *tuiModel) viewHiresAsks(x0, y0, w, h int) []string {
	if len(m.d.Asks) == 0 {
		return m.viewHires(x0, y0, w, h)
	}
	cw := w - 4
	shown := min(len(m.d.Asks), 4)
	ah := min(2+shown*2+3, h/2+2)
	var body []string
	for i := 0; i < len(m.d.Asks) && len(body) < ah-2-3; i++ {
		r := m.d.Asks[i]
		mark := "  "
		if i == 0 {
			mark = stGold.Render("▶ ")
		}
		asked := since(r.At, m.clock)
		body = append(body,
			mark+stBold.Render(hive.Clean(r.Agent, 32))+stDim.Render("  asks · "+asked),
			"    "+fg(colWorking).Render(clip(r.Summary(400), cw-4)))
	}
	if more := len(m.d.Asks) - shown; more > 0 {
		body = append(body, stFaint.Render(fmt.Sprintf("  … %d more after these", more)))
	}
	specs := []btnSpec{{"l", "Allow once", "dbtn:l", true}}
	if len(m.d.Asks[0].Rules) > 0 {
		specs = append(specs, btnSpec{"L", "Always allow", "dbtn:L", false})
	}
	specs = append(specs, btnSpec{"d", "Deny", "dbtn:d", false}, btnSpec{"v", "Full request", "dbtn:v", false})
	bl, zs := flowButtons(specs, cw)
	for len(body) < ah-2-len(bl) {
		body = append(body, "")
	}
	body = body[:ah-2-len(bl)]
	m.addZones(x0+2, y0+1+len(body), zs)
	body = append(body, bl...)
	out := panel(fmt.Sprintf("Approvals · %d (the oldest first)", len(m.d.Asks)), w, ah, body, true, 1)
	return append(out, m.viewHires(x0, y0+ah, w, h-ah)...)
}
