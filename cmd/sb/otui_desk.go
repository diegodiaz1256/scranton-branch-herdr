package main

// The "office" entry of the phone app (sb phone desk): one column with what
// waits for the human first, then a line per agent. Made for a thumb and
// for the app's text box: an entry opens with a tap, or with its number and
// Enter; a message is answered by writing. Nothing needs a shortcut.

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"scranton-branch-herdr/internal/cost"
	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
	"scranton-branch-herdr/internal/phone"
)

// deskItem is one thing that waits for the human.
type deskItem struct{ kind, id, mark, title, sub string } // kind: hire | mail | cap

type deskModel struct {
	c       *herdr.Client
	h       *hive.Hive
	ld      *loader
	d       tuiData
	items   []deskItem
	open    *deskItem // what is on screen (nil: the list)
	in      textinput.Model
	w, ht   int
	top     int
	note    string
	busy    bool
	sent    string
	loaded  bool
	z       map[int]string // what a line does when tapped
	lastErr bool
}

type deskTick struct{}
type deskDone struct {
	note string
	bad  bool
}

func newDesk(c *herdr.Client, h *hive.Hive) *deskModel {
	in := textinput.New()
	in.Prompt = "› "
	in.CharLimit = 8000
	in.Focus()
	return &deskModel{c: c, h: h, ld: newLoader(c, h), in: in}
}

func runDesk(c *herdr.Client, h *hive.Hive) error {
	lock := phone.Lock(h, phone.Desk)
	if lock == nil {
		return nil
	}
	defer lock.Close()
	setupColors()
	_, err := tea.NewProgram(newDesk(c, h), tea.WithAltScreen(), tea.WithMouseCellMotion()).Run()
	fmt.Print(phone.Clear)
	return err
}

func (m *deskModel) load() tea.Cmd { return m.ld.loadCmd(0, "") }
func deskNext() tea.Cmd {
	return tea.Tick(3*time.Second, func(time.Time) tea.Msg { return deskTick{} })
}

func (m *deskModel) Init() tea.Cmd { return tea.Batch(m.load(), deskNext()) }

// setData takes a snapshot: the list, and the state in the app's inbox.
func (m *deskModel) setData(d tuiData) {
	m.d, m.loaded = d, true
	m.items = nil
	for _, p := range d.Hires {
		what := "Hire " + p.Name
		if p.Archive {
			what = "Let " + p.Name + " go"
		} else if p.Temp != nil {
			what = "Hire " + p.Name + " for one job"
		}
		m.items = append(m.items, deskItem{"hire", p.Name, "✚", what, p.From + " asks: " + p.Role})
	}
	for _, t := range d.Threads {
		if n := unreadOf(d, t); len(n) > 0 {
			from, _ := replyTarget(t)
			m.items = append(m.items, deskItem{"mail", t.ID, "✉", from, t.Subject})
		}
	}
	for _, r := range d.Rows {
		if r.CostState != "" {
			m.items = append(m.items, deskItem{"cap", r.Name, "$", r.Name + " stopped spending", d.Costs[r.Name].Reason})
		}
	}
	if e := m.status().Encode(); e != m.sent {
		_, _ = deskOut.WriteString(e)
		m.sent = e
	}
}

var deskOut = os.Stdout // a test's

func unreadOf(d tuiData, t thread) []string {
	var ids []string
	for _, x := range t.Msgs {
		if d.HumanPend[x.ID] {
			ids = append(ids, x.ID)
		}
	}
	return ids
}

// status: the office needs the human while something waits.
func (m *deskModel) status() phone.Status {
	s := phone.Status{State: phone.Idle, Title: "Office " + m.h.Name(), Msg: "Nothing waits for you"}
	if n := len(m.items); n > 0 {
		it := m.items[0]
		s.State, s.Kind, s.Msg = phone.Blocked, "question", it.title+": "+it.sub
		if n > 1 {
			s.Msg = fmt.Sprintf("%d wait. %s", n, s.Msg)
		}
	}
	return s
}

func (m *deskModel) do(fn func() (string, error)) tea.Cmd {
	m.busy, m.note, m.lastErr = true, "working on it…", false
	return func() tea.Msg {
		s, err := fn()
		if err != nil {
			return deskDone{err.Error(), true}
		}
		return deskDone{s, false}
	}
}

func (m *deskModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w, m.ht = msg.Width, msg.Height
		m.in.Width = max(m.w-4, 4)
	case deskTick:
		if !phoneWanted(m.c, m.h) {
			return m, tea.Quit
		}
		return m, tea.Batch(m.load(), deskNext())
	case dataMsg:
		m.setData(msg.d)
	case deskDone:
		m.busy, m.note, m.lastErr = false, msg.note, msg.bad
		return m, m.load()
	case tea.MouseMsg:
		switch {
		case msg.Button == tea.MouseButtonWheelUp:
			m.top = max(m.top-3, 0)
		case msg.Button == tea.MouseButtonWheelDown:
			m.top += 3
		case msg.Action == tea.MouseActionPress && msg.Button == tea.MouseButtonLeft:
			if k := m.z[msg.Y]; k != "" {
				return m, m.act(k)
			}
		}
	case tea.KeyMsg:
		switch msg.String() {
		case "enter":
			if m.busy {
				return m, nil
			}
			v := strings.TrimSpace(m.in.Value())
			m.in.SetValue("")
			return m, m.typed(v)
		case "esc":
			m.back()
		case "up", "pgup":
			m.top = max(m.top-3, 0)
		case "down", "pgdown":
			m.top += 3
		case "ctrl+c": // the app's stop key ends no office
		default:
			var cmd tea.Cmd
			m.in, cmd = m.in.Update(msg)
			return m, cmd
		}
	}
	return m, nil
}

func (m *deskModel) back() { m.open, m.top = nil, 0 }

// typed is a line from the text box.
func (m *deskModel) typed(v string) tea.Cmd {
	if m.open == nil {
		n := atoiSafe(v)
		if v == "" || n < 1 || n > len(m.items) || itoa(n) != v {
			if v != "" {
				m.note, m.lastErr = "Nothing sent: write to an agent in its own entry.", true
			}
			return nil
		}
		return m.act("open:" + itoa(n-1))
	}
	if v == "" {
		m.back()
		return nil
	}
	if m.open.kind == "mail" {
		return m.reply(v)
	}
	k, rest, _ := strings.Cut(v, " ")
	switch {
	case k == "1" && rest == "":
		return m.act("yes")
	case k == "2" && m.open.kind == "hire":
		return m.reject(rest)
	}
	m.note, m.lastErr = "Type the number of a button.", true
	return nil
}

func (m *deskModel) act(k string) tea.Cmd {
	k, rest, _ := strings.Cut(k, ":")
	if m.busy && k != "back" {
		return nil
	}
	switch k {
	case "back":
		m.back()
	case "open":
		i := atoiSafe(rest)
		if i >= len(m.items) {
			return nil
		}
		it := m.items[i]
		m.open, m.top, m.note = &it, 0, ""
		if it.kind == "mail" {
			m.top = 1 << 20 // its end: the newest message
			for _, t := range m.d.Threads {
				if t.ID == it.id {
					ids, h := unreadOf(m.d, t), m.h
					return func() tea.Msg { h.MarkDone("human", ids); return nil }
				}
			}
		}
	case "yes":
		if m.open == nil {
			return nil
		}
		c, h, id, kind := m.c, m.h, m.open.id, m.open.kind
		m.back()
		return m.do(func() (string, error) {
			if kind == "cap" {
				cost.Reset(h, id, time.Now())
				_, _ = office.RouteAndWake(c, h)
				return id + " goes on, with a fresh allowance for today", nil
			}
			res, err := office.ApproveHire(c, h, id, sbBin())
			if err != nil {
				return "", fmt.Errorf("%s: %w", id, err)
			}
			_, _ = office.RouteAndWake(c, h)
			_, _ = phone.Sync(c, h, sbBin())
			if res.Status == "archived" {
				return id + " is gone", nil
			}
			return id + " is hired", nil
		})
	case "no":
		return m.reject("")
	}
	return nil
}

func (m *deskModel) reject(why string) tea.Cmd {
	if m.open == nil || m.open.kind != "hire" {
		return nil
	}
	c, h, id := m.c, m.h, m.open.id
	m.back()
	return m.do(func() (string, error) {
		if err := office.RejectHire(h, id, why); err != nil {
			return "", err
		}
		_, _ = office.RouteAndWake(c, h)
		return id + " rejected", nil
	})
}

func (m *deskModel) reply(text string) tea.Cmd {
	for _, t := range m.d.Threads {
		if t.ID == m.open.id {
			c, h := m.c, m.h
			m.back()
			return m.do(func() (string, error) {
				to, p := humanReply(t, text)
				h.Send(p, "human", nil)
				_, _ = office.RouteAndWake(c, h)
				return "sent to " + to, nil
			})
		}
	}
	m.in.SetValue(text) // nothing is lost
	m.note, m.lastErr = "That conversation is gone.", true
	return nil
}

func (m *deskModel) View() string {
	w, h := m.w, m.ht
	if w < 10 || h < 6 {
		return ""
	}
	m.z = map[int]string{}
	var body []string
	acts := map[int]string{}
	add := func(act string, ls ...string) {
		for _, l := range ls {
			if act != "" {
				acts[len(body)] = act
			}
			body = append(body, l)
		}
	}
	head := "Office " + m.h.Name()
	foot, tap := "", ""
	btn := func(n, label string) string { return stNavOn.Render("  " + n + "  " + label + "  ") }
	if m.open == nil {
		switch {
		case !m.loaded:
			add("", "", stDim.Render("Loading…"))
		case len(m.items) == 0:
			add("", "", fg(colSuccess).Render("✓")+" Nothing waits for you.")
		default:
			add("", "", stGold.Render("Waits for you"))
		}
		for i, it := range m.items {
			a := "open:" + itoa(i)
			add(a, "", fg(colBlocked).Bold(true).Render(itoa(i+1)+" "+it.mark)+" "+stCream.Bold(true).Render(clip(hive.Clean(it.title, 200), w-5)))
			for _, l := range wrapText(hive.Clean(it.sub, 300), w-4, 2) {
				add(a, "    "+stDim.Render(l))
			}
		}
		add("", "", stGold.Render("Team"))
		for _, r := range m.d.Rows {
			add("", "", stCream.Render(clip(hive.Clean(r.Name, 32), w/2))+"  "+pill(rowState(r)))
			if d := m.d.Now[r.Name].doing(m.d.At); d != "" && r.Live {
				add("", "  "+stDim.Render(clip(hive.Clean(d, 200), w-3)))
			}
		}
		if m.d.Paused {
			add("", "", stDim.Render("The office is paused."))
		}
		foot = "Tap one, or write its number"
		if len(m.items) == 0 {
			foot = fmt.Sprintf("$%.2f today", m.d.todayUSD())
		}
	} else {
		head = "← " + hive.Clean(m.open.title, 60)
		tap = "back"
		switch m.open.kind {
		case "hire":
			for _, p := range m.d.Hires {
				if p.Name != m.open.id {
					continue
				}
				for _, l := range requestText(p) {
					for _, x := range wrapText(l, w-2, 0) {
						add("", x)
					}
				}
				yes, no := "Approve", "Reject"
				if p.Archive {
					yes, no = "Let go", "Keep"
				}
				add("yes", "", btn("1", yes))
				add("no", "", btn("2", no))
			}
			foot = "Tap one, or write 1, or 2 and why"
		case "cap":
			for _, l := range wrapText(hive.Clean(orDefaultStr(m.open.sub, "It reached its cap."), 600), w-2, 0) {
				add("", l)
			}
			add("yes", "", btn("1", "Let it go on"))
			foot = "It gets a fresh allowance for today"
		case "mail":
			for _, t := range m.d.Threads {
				if t.ID != m.open.id {
					continue
				}
				for _, x := range t.Msgs {
					add("", "", stGold.Render(hive.Clean(x.From, 32)))
					for _, l := range mdLines(hive.Clean(x.Body, 20000), w-1) {
						add("", l)
					}
				}
			}
			foot = "Write your answer"
		}
	}
	room := h - 4
	m.top = clampInt(m.top, 0, max(len(body)-room, 0))
	out := []string{selLine(" "+head, w)}
	if tap != "" {
		m.z[0] = tap
	}
	for i := m.top; i < m.top+room; i++ {
		l := ""
		if i < len(body) {
			l = body[i]
			if a := acts[i]; a != "" {
				m.z[len(out)] = a
			}
		}
		out = append(out, fit(l, w))
	}
	st := stCream
	if m.lastErr {
		st = fg(colBlocked).Bold(true)
	}
	out = append(out, fit(st.Render(clip(hive.Clean(m.note, 300), w)), w), fit(stFaint.Render(clip(foot, w)), w), fit(m.in.View(), w))
	return strings.Join(out, "\n")
}
