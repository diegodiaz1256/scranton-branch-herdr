package main

// Two ways to an agent beyond Alt+1..9: "jump" (Alt+J) opens a popup that
// lists every agent, filtered as you type (fuzzy, any number of agents),
// and "next" (Alt+N) goes straight to the agent that needs you most: a
// permission request or a question waiting for you, then a crash loop,
// then mail it wrote to you, then an idle agent with unread mail. Pressed
// again from that agent's pane it goes on to the next one.

import (
	"errors"
	"fmt"
	"slices"
	"sort"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

// quickwinAction runs the jump and next actions; false for any other id.
func quickwinAction(c *herdr.Client, h *hive.Hive, id string, p pluginCtx) (error, bool) {
	switch id {
	case "jump":
		return openPopup(c, "jump", p, map[string]string{"SB_POPUP": "jump"}), true
	case "next":
		list := needyAgents(c, h)
		n, ok := pickNext(list, focusedAgent(c, h, p))
		if !ok {
			toast(c, "Nobody needs you now", "no approval, question, crash, mail for you or idle agent with mail")
			return nil, true
		}
		if err := goToAgentName(c, h, n.name); err != nil {
			return err, true
		}
		more := ""
		if len(list) > 1 {
			more = fmt.Sprintf(" · %d more (Alt+N again)", len(list)-1)
		}
		toast(c, "→ "+office.DisplayName(h, n.name), n.why+more)
		return nil, true
	}
	return nil, false
}

// needy is an agent that waits for the human, and why.
type needy struct {
	name, why string
	rank      int // 0 first
	at        time.Time
}

// Ranks of needyAgents.
const (
	needAsk = iota
	needCrash
	needMail
	needUnread
)

// needyAgents ranks the agents that wait for the human, most urgent first.
func needyAgents(c *herdr.Client, h *hive.Hive) []needy {
	live, _ := office.LiveAgents(c, h)
	return rankNeedy(h, live, office.WaitingAsks(h))
}

func rankNeedy(h *hive.Hive, live map[string]herdr.Agent, asks []office.PermAskReq) []needy {
	best := map[string]needy{}
	add := func(n needy) {
		if old, ok := best[n.name]; !ok || n.rank < old.rank {
			best[n.name] = n
		}
	}
	god := h.Office().Orchestrator
	for _, r := range asks {
		who := r.Agent
		if god != "" && office.InDialog(h, god) {
			who = god // the dialog is open in the orchestrator's session
		}
		add(needy{name: who, why: r.Agent + " asks to use " + hive.Clean(r.Tool, 40), rank: needAsk, at: r.At})
	}
	members := h.Members()
	for _, n := range members {
		if a, ok := live[n]; ok && a.Status == "blocked" {
			add(needy{name: n, why: "waits for your answer in its pane", rank: needAsk})
		}
		if ci, ok := office.Crashed(h, n); ok {
			add(needy{name: n, why: fmt.Sprintf("crashed %d times: Enter in its pane starts it again", ci.Exits), rank: needCrash, at: ci.At})
		}
	}
	for _, m := range h.Pending("human") {
		if hive.NameRe.MatchString(m.From) && slices.Contains(members, m.From) {
			add(needy{name: m.From, why: "wrote to you: " + hive.Clean(m.Subject, 80), rank: needMail})
		}
	}
	for _, n := range members {
		a, ok := live[n]
		if !ok || a.Status != "idle" && a.Status != "done" {
			continue
		}
		if c := h.CountMail(n, h.Pending(n)); c.Open() > 0 {
			add(needy{name: n, why: "idle with mail: " + c.Detail(), rank: needUnread})
		}
	}
	out := make([]needy, 0, len(best))
	for _, n := range best {
		out = append(out, n)
	}
	order := map[string]int{}
	for i, n := range office.Order(h) {
		order[n] = i
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.rank != b.rank {
			return a.rank < b.rank
		}
		if !a.at.Equal(b.at) && !a.at.IsZero() && !b.at.IsZero() {
			return a.at.Before(b.at)
		}
		return order[a.name] < order[b.name]
	})
	return out
}

// pickNext is the first in list, or the one after the focused agent when
// it is in the list (pressed again, it goes round).
func pickNext(list []needy, focused string) (needy, bool) {
	if len(list) == 0 {
		return needy{}, false
	}
	for i, n := range list {
		if n.name == focused && focused != "" {
			return list[(i+1)%len(list)], true
		}
	}
	return list[0], true
}

// goToAgentName focuses name's pane (a stopped agent is started, resumed).
func goToAgentName(c *herdr.Client, h *hive.Hive, name string) error {
	for i, n := range office.Order(h) {
		if n == name {
			return goToAgent(c, h, i+1)
		}
	}
	return errors.New("no agent " + name + " in office " + h.Name())
}

// openJump is the jump popup: every agent, type to filter.
func (m *tuiModel) openJump() {
	if m.h == nil {
		return
	}
	live, _ := office.LiveAgents(m.c, m.h)
	why := map[string]string{}
	for _, n := range rankNeedy(m.h, live, office.WaitingAsks(m.h)) {
		why[n.name] = n.why
	}
	var items []menuItem
	for i, n := range office.Order(m.h) {
		r, err := m.h.Role(n)
		if err != nil {
			continue
		}
		state := "offline"
		if a, ok := live[n]; ok {
			state = displayState(a.Status)
		}
		disp := orDefaultStr(r.Display, n)
		label := fit(hive.Clean(disp, 24), 18) + " " + fit(hive.Clean(r.Role, 40), 22) + " " + fit(state, 9)
		if disp != n {
			label += " " + n // the id is searchable too
		}
		if w := why[n]; w != "" {
			label += "  ⚑ " + w
		}
		name := n
		items = append(items, menuItem{label, itoa(i + 1), func(m *tuiModel) tea.Cmd {
			return m.run(func() statusMsg {
				if err := goToAgentName(m.c, m.h, name); err != nil {
					return failed(err.Error())
				}
				return statusMsg{quit: true}
			})
		}})
	}
	if len(items) == 0 {
		m.modal = newText("Go to an agent", []string{"Nobody works here yet: Alt+A hires an agent."})
		return
	}
	m.modal = newMenu("Go to an agent (type to filter)", items)
}
