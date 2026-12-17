package main

// Office TUI: the Triggers section of the Schedules view (v switches):
// the office's inbound triggers (internal/trigger) with their last result,
// the selected one in full with its history, and buttons to add, switch
// on or off, test and remove. The tokens stay out of the view: the form's
// answer shows a new webhook's URL and secret once (sb trigger show gives
// them again).

import (
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
	"scranton-branch-herdr/internal/trigger"
)

// trigView is the section's state.
type trigView struct {
	on      bool
	sel     int
	list    []trigger.Trigger
	hist    []trigger.Entry
	running bool
	addr    string
	at      time.Time
}

// trigLoad reads the triggers again when the last read is old (small files).
func (m *tuiModel) trigLoad(force bool) {
	if m.h == nil || !force && time.Since(m.trig.at) < 2*time.Second {
		return
	}
	f := trigger.Load(m.h)
	m.trig.list = trigger.Sorted(f)
	m.trig.addr = f.ListenAddr()
	m.trig.running = trigger.Running(m.h)
	m.trig.hist = trigger.History(m.h, "", 60)
	m.trig.at = time.Now()
	m.trig.sel = clampInt(m.trig.sel, 0, max(len(m.trig.list)-1, 0))
}

func (m *tuiModel) selTrigger() *trigger.Trigger {
	if i := m.trig.sel; i >= 0 && i < len(m.trig.list) {
		return &m.trig.list[i]
	}
	return nil
}

// trigRun runs a change, starts the listener when needed and reloads.
func (m *tuiModel) trigRun(fn func() (string, error)) tea.Cmd {
	c, h := m.c, m.h
	return m.run(func() statusMsg {
		txt, err := fn()
		if err != nil {
			return failed("trigger: " + err.Error())
		}
		if c != nil {
			trigger.Ensure(c, h, sbBin())
		}
		m.trig.at = time.Time{}
		return statusMsg{text: txt, reload: true}
	})
}

// trigKey: the section's keys.
func (m *tuiModel) trigKey(k string) (tea.Cmd, bool) {
	m.trigLoad(false)
	switch k {
	case "n", "+":
		m.trigForm()
		return nil, true
	}
	t := m.selTrigger()
	if t == nil {
		return nil, false
	}
	h, c, id := m.h, m.c, t.ID
	switch k {
	case "p", "space", " ":
		on := !t.Enabled
		return m.trigRun(func() (string, error) {
			return id + map[bool]string{true: " on", false: " off"}[on], trigger.Enable(h, id, on)
		}), true
	case "t":
		tr := *t
		m.modal = newConfirm("Test trigger", "Fire "+hive.Clean(id, 40)+" now with a sample payload? It makes a "+tr.Make+" for "+hive.Clean(tr.To, 40)+".", func(m *tuiModel) tea.Cmd {
			return m.trigRun(func() (string, error) {
				res, err := triggerTest(c, h, tr, nil, time.Now())
				return id + " fired: " + res.Text, err
			})
		})
	case "d", "-", "delete":
		m.modal = newConfirm("Remove trigger", "Remove "+hive.Clean(id, 40)+"? Its URL or socket stops working; its history stays.", func(m *tuiModel) tea.Cmd {
			return m.trigRun(func() (string, error) { return id + " removed", trigger.Remove(h, id) })
		})
	case "enter":
		m.modal = newText(hive.Clean(id, 40), m.trigDetail(*t))
	default:
		return nil, false
	}
	return nil, true
}

func (m *tuiModel) trigClick(kind, rest string, i int, double bool) tea.Cmd {
	if kind == "schbtn" {
		if rest == "v" {
			m.trig.on = false
			return nil
		}
		cmd, _ := m.trigKey(rest)
		return cmd
	}
	if again := m.trig.sel == i; !again && !double {
		m.trig.sel = i
		return nil
	}
	m.trig.sel = i
	cmd, _ := m.trigKey("enter")
	return cmd
}

func (m *tuiModel) trigDetail(t trigger.Trigger) []string {
	out := cleanLines(triggerShowText(m.h, t, false), 300)
	out = append(out, "")
	hist := trigger.History(m.h, t.ID, 8)
	if len(hist) == 0 {
		return append(out, "Not fired yet.")
	}
	out = append(out, "Last fires:")
	for _, e := range hist {
		out = append(out, "  "+historyLine(e))
	}
	return out
}

var trigKinds = []string{trigger.KindWebhook, trigger.KindGitHub, trigger.KindGitLab, trigger.KindLinear, trigger.KindSlack}
var trigMakes = []string{trigger.MakeMessage, trigger.MakeTask, trigger.MakeTemp}

// trigForm adds a trigger.
func (m *tuiModel) trigForm() {
	if m.h == nil {
		m.status = "no office is open: O opens one"
		return
	}
	targets := []string{}
	for _, r := range m.d.Rows {
		if !m.isTemp(r.Name) {
			targets = append(targets, r.Name)
		}
	}
	targets = append(targets, "temp")
	fields := []field{
		selectField("Kind", trigKinds, trigger.KindWebhook),
		selectField("To", targets, m.god()),
		selectField("Makes", trigMakes, trigger.MakeMessage),
		textField("Repo", "", "github: owner/name; gitlab: group/name"),
		textField("Label", "", "github, gitlab, linear: the issue label that fires it"),
		textField("Team", "", "linear: a team key (optional)"),
		textField("Host", "", "gitlab: the instance (default gitlab.com)"),
		textField("Key secret", "", "github, gitlab: a vault secret with a token (default: the CLI's own login)"),
		areaField("Template", "", "optional: text with {{field.path}} from the payload ({{_json}}: all of it)"),
	}
	h, c := m.h, m.c
	m.modal = newForm("New trigger", fields, func(m *tuiModel, v []string) tea.Cmd {
		t := trigger.Trigger{Kind: v[0], To: v[1], Make: v[2], Repo: strings.TrimSpace(v[3]), Label: strings.TrimSpace(v[4]), Team: strings.TrimSpace(v[5]), Host: strings.TrimSpace(v[6]), KeySecret: strings.TrimSpace(v[7]), Template: v[8]}
		if t.Kind == trigger.KindSlack && t.Make == trigger.MakeTask {
			t.Make = trigger.MakeMessage
		}
		t, err := trigger.Add(h, t, time.Now())
		if err != nil {
			m.modal.err = err.Error()
			return nil
		}
		if c != nil {
			trigger.Ensure(c, h, sbBin())
		}
		m.trig.at = time.Time{}
		m.trigLoad(true)
		for i, x := range m.trig.list {
			if x.ID == t.ID {
				m.trig.sel = i
			}
		}
		m.modal = newText("Trigger "+t.ID+" added", cleanLines(triggerAddedText(h, t), 400))
		return nil
	})
}

func (m *tuiModel) viewTriggers(x0, y0, w, h int) []string {
	m.trigLoad(false)
	cw := w - 4
	now := time.Now()
	toggle := "Off"
	if t := m.selTrigger(); t != nil && !t.Enabled {
		toggle = "On"
	}
	btns, zs := flowButtons([]btnSpec{{"n", "New", "schbtn:n", true}, {"p", toggle, "schbtn:p", false}, {"t", "Test", "schbtn:t", false},
		{"d", "Remove", "schbtn:d", false}, {"v", "Schedules", "schbtn:v", false}}, cw)
	state := "listener off (no trigger on)"
	switch {
	case m.trig.running:
		state = "listener running · webhooks on http://" + m.trig.addr
	case len(m.trig.list) > 0:
		state = "listener starts with the next router pass while the office is open"
	}
	body := []string{stDim.Render(clip("Webhooks, Slack, GitHub and Linear issues that become messages, cards or temps. "+state, cw)), ""}
	if len(m.trig.list) == 0 {
		body = append(body, stFaint.Render("  No triggers yet: n adds one (or sb trigger add)."))
	}
	sel := m.trig.sel
	room := max((h-2-len(body)-len(btns)-1)/2, 3)
	top := listTop(sel, len(m.trig.list), room)
	for i := top; i < min(top+room, len(m.trig.list)); i++ {
		t := m.trig.list[i]
		mark := fg(colSuccess).Render("● ")
		if !t.Enabled {
			mark = stFaint.Render("○ ")
		}
		last := "never"
		if !t.LastFire.IsZero() {
			last = office.WhenText(t.LastFire, now) + " · " + hive.Clean(t.LastResult, 60)
		}
		line := "  " + mark + stGold.Render(fit(hive.Clean(t.ID, 40), 18)) + stDim.Render(fit(t.Kind, 9)) + fit(hive.Clean(t.To, 40), 12) + stDim.Render(fit(t.Make, 9)) + fit(fmt.Sprintf("%d", t.Fires), 5) + stFaint.Render(last)
		if i == sel {
			line = selLine(line, cw)
		}
		m.z.add(x0+1, y0+1+len(body), w-2, 1, "sched:"+itoa(i))
		body = append(body, line)
	}
	rest := []string{stFaint.Render(strings.Repeat("─", cw))}
	if t := m.selTrigger(); t != nil {
		rest = append(rest, cleanLines(triggerShowText(m.h, *t, false), 300)...)
	}
	if len(m.trig.hist) > 0 {
		rest = append(rest, "", stDim.Render("History (sb trigger history)"))
		for _, e := range m.trig.hist[:min(len(m.trig.hist), 8)] {
			l := historyLine(e)
			if !e.OK {
				l = fg(colBlocked).Render(l)
			}
			rest = append(rest, "  "+l)
		}
	}
	end := h - 2 - len(btns) - 1
	for _, l := range rest {
		if len(body) < end {
			body = append(body, clip(l, cw))
		}
	}
	for len(body) < end {
		body = append(body, "")
	}
	body = append(body, "")
	m.addZones(x0+2, y0+1+len(body), zs)
	body = append(body, btns...)
	return panel(fmt.Sprintf("Triggers · %d", len(m.trig.list)), w, h, body, true, 1)
}
