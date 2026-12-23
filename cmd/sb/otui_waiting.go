package main

// The approvals popup (Office: approvals, Alt+Y): everything that waits for
// the human in every open office (office.WaitingAll), answered here. Each
// one shows who asks, where, what it wants to do, its reason and how long it
// has waited. It is also a dialog of the dashboard (key !, or a click on the
// header's red badge).

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

// waitView is the popup's state. The selection is an item, not a place in
// the list: an answer never goes to another one that moved up meanwhile.
type waitView struct {
	list   []office.WaitItem
	loaded bool
	sel    string          // WaitItem.Key
	busy   map[string]bool // being answered
	note   string
	bad    bool
	moved  time.Time // the selection went on by itself: keys typed for the last one do not count
}

// waitMsg is a fresh list; waitDoneMsg, an answer that ended.
type waitMsg []office.WaitItem

type waitDoneMsg struct {
	key, text string
	fail      bool
}

// waitingAll reads what waits (a variable so tests can say it).
var waitingAll = func(m *tuiModel) []office.WaitItem {
	if m.c == nil {
		if m.h == nil {
			return nil
		}
		return office.Waiting(m.h)
	}
	return office.WaitingAll(m.c)
}

func (m *tuiModel) loadWaiting() tea.Cmd {
	return func() tea.Msg { return waitMsg(waitingAll(m)) }
}

// openWaiting shows the popup.
func (m *tuiModel) openWaiting() tea.Cmd {
	if m.wv.busy == nil {
		m.wv.busy = map[string]bool{}
	}
	md := &modal{kind: mCustom, title: "Approvals", wide: 110, tag: "waiting"}
	md.body = (*tuiModel).waitBody
	md.onKey = (*tuiModel).waitKey
	md.onHit = func(m *tuiModel, id string, _ bool) tea.Cmd {
		if k, ok := strings.CutPrefix(id, "ws:"); ok {
			if i := atoiSafe(k); i < len(m.wv.list) {
				m.wv.sel = m.wv.list[i].Key()
			}
			return nil
		}
		return m.waitKey(strings.TrimPrefix(id, "wb:"))
	}
	m.modal = md
	return m.loadWaiting()
}

func (m *tuiModel) waitingOpen() bool { return m.modal != nil && m.modal.tag == "waiting" }

// waitUpdate takes the popup's messages.
func (m *tuiModel) waitUpdate(msg tea.Msg) (tea.Cmd, bool) {
	switch msg := msg.(type) {
	case waitMsg:
		i := m.waitSel()
		m.wv.list, m.wv.loaded = msg, true
		if m.waitSel() < 0 && len(msg) > 0 { // the selected one is gone: the one in its place
			if m.wv.sel != "" {
				m.wv.moved = time.Now()
			}
			m.wv.sel = msg[clampInt(i, 0, len(msg)-1)].Key()
		}
		if m.solo && len(msg) == 0 && len(m.wv.busy) == 0 && m.waitingOpen() && m.wv.note != "" && !m.wv.bad {
			m.modal = nil // the last one was answered: the popup closes
		}
		return nil, true
	case waitDoneMsg:
		delete(m.wv.busy, msg.key)
		m.wv.note, m.wv.bad = msg.text, msg.fail
		if !m.solo {
			m.status, m.bad = msg.text, msg.fail
			return tea.Batch(m.loadWaiting(), m.reload()), true
		}
		return m.loadWaiting(), true
	}
	return nil, false
}

// waitSel is the selected item's index, -1 when it is gone.
func (m *tuiModel) waitSel() int {
	return slices.IndexFunc(m.wv.list, func(w office.WaitItem) bool { return w.Key() == m.wv.sel })
}

// allowWord and denyWord name the answers for a kind ("" : no such answer).
func waitWords(w office.WaitItem) (allow, always, deny string) {
	switch w.Kind {
	case office.WaitCrash:
		return "Start it again", "", ""
	case office.WaitHire:
		return "Hire", "", "Reject"
	case office.WaitArchive:
		return "Archive", "", "Reject"
	case office.WaitPropose:
		return "Add", "", "Refuse"
	}
	if w.Always {
		return "Allow once", "Always allow", "Deny"
	}
	return "Allow once", "", "Deny"
}

func (m *tuiModel) waitKey(k string) tea.Cmd {
	i := m.waitSel()
	switch k {
	case "q":
		m.closeModal()
		return nil
	case "up", "k", "shift+tab":
		if len(m.wv.list) > 0 {
			m.wv.sel = m.wv.list[max(i-1, 0)].Key()
		}
		return nil
	case "down", "j", "tab":
		if len(m.wv.list) > 0 {
			m.wv.sel = m.wv.list[min(i+1, len(m.wv.list)-1)].Key()
		}
		return nil
	}
	if i < 0 {
		return nil
	}
	w := m.wv.list[i]
	if m.wv.busy[w.Key()] || time.Since(m.wv.moved) < 500*time.Millisecond {
		return nil
	}
	allow, always, deny := waitWords(w)
	switch k {
	case "l", "y":
		return m.waitAnswer(w, true, false, "", strings.ToLower(allow))
	case "L", "a":
		if always == "" {
			m.wv.note, m.wv.bad = "no \"always\" for this one: l allows it", true
			return nil
		}
		return m.waitAnswer(w, true, true, "", "always allowed")
	case "d", "n":
		if deny == "" {
			return nil
		}
		if w.Kind != office.WaitPermission && w.Kind != office.WaitHire {
			return m.waitAnswer(w, false, false, "", "denied")
		}
		m.modal = newForm(deny+": "+clip(hive.Clean(w.What, 200), 60),
			[]field{textField("Note", "", "optional: what "+w.Agent+" should do instead")}, func(m *tuiModel, v []string) tea.Cmd {
				return tea.Batch(m.openWaiting(), m.waitAnswer(w, false, false, v[0], "denied"))
			})
		m.modal.back = func(m *tuiModel) { m.openWaiting() }
	case "v":
		m.modal = newText(w.Agent+" · "+w.Office, waitText(w))
		m.modal.back = func(m *tuiModel) { m.openWaiting() }
	case "g", "enter":
		c, solo := m.c, m.solo || !m.dash
		if c == nil {
			return nil
		}
		return m.jobs.track(func() tea.Msg {
			if err := goToAgentName(c, w.H, w.Agent); err != nil {
				return waitDoneMsg{key: w.Key(), text: err.Error(), fail: true}
			}
			return statusMsg{text: "at " + w.Agent, quit: solo}
		})
	}
	return nil
}

func (m *tuiModel) waitAnswer(w office.WaitItem, allow, always bool, note, word string) tea.Cmd {
	m.wv.busy[w.Key()] = true
	m.wv.note, m.wv.bad = "", false
	c := m.c
	return m.jobs.track(func() tea.Msg {
		err := w.Answer(c, allow, always, note, "approvals popup", sbBin())
		if errors.Is(err, office.ErrAskOver) {
			return waitDoneMsg{key: w.Key(), text: w.Agent + ": answered already, or it stopped waiting"}
		}
		if err != nil {
			return waitDoneMsg{key: w.Key(), text: w.Agent + ": " + err.Error(), fail: true}
		}
		return waitDoneMsg{key: w.Key(), text: w.Agent + " · " + clip(hive.Clean(w.What, 80), 60) + ": " + word}
	})
}

// waitText is the whole request.
func waitText(w office.WaitItem) []string {
	switch {
	case w.Ask != nil:
		role := ""
		if r, err := w.H.Role(w.Agent); err == nil {
			role = r.Role
		}
		return strings.Split(w.Ask.Question(role), "\n")
	case w.Run != nil:
		l := append(askText(*w.Run), askDiff(w.H, *w.Run)...)
		if code := runnerCode(w.Run.Cwd, w.Run.Runner.Command); len(code) > 0 {
			l = append(append(l, "", "The code it runs:"), code...)
		}
		return l
	case w.Hire != nil:
		return append([]string{w.What, ""}, requestText(*w.Hire)...)
	}
	return []string{w.What}
}

// waitBody draws it.
func (m *tuiModel) waitBody(cw, room int) ([]string, []bz) {
	l := m.wv.list
	var foot []string
	var fz []bz
	sel := m.waitSel()
	if sel >= 0 {
		allow, always, deny := waitWords(l[sel])
		specs := []btnSpec{{"l", allow, "wb:l", true}}
		if always != "" {
			specs = append(specs, btnSpec{"a", always, "wb:a", false})
		}
		if deny != "" {
			specs = append(specs, btnSpec{"d", deny, "wb:d", false})
		}
		specs = append(specs, btnSpec{"v", "Full request", "wb:v", false}, btnSpec{"g", "Go to it", "wb:g", false}, btnSpec{"q", "Close", "wb:q", false})
		foot, fz = flowButtons(specs, cw)
	} else {
		foot, fz = flowButtons([]btnSpec{{"q", "Close", "wb:q", true}}, cw)
	}
	head := stFaint.Render("nothing waits for you")
	if !m.wv.loaded {
		head = stFaint.Render("reading…")
	}
	if s := office.WaitLine(l, m.clock); s != "" {
		head = fg(colBlocked).Bold(true).Render("⚑ " + s)
	}
	if m.wv.note != "" {
		st := stDim
		if m.wv.bad {
			st = fg(colBlocked)
		}
		head += "  " + st.Render(hive.Clean(m.wv.note, 200))
	}
	body := []string{fit(head, cw), ""}
	var zs []bz
	space := room - len(body) - len(foot) - 1
	// Each item is a block; the window of blocks keeps the selected one in.
	blocks := make([][]string, len(l))
	for i, w := range l {
		blocks[i] = m.waitBlock(w, i == sel, cw)
	}
	from := max(sel, 0)
	used := 0
	if sel >= 0 {
		used = len(blocks[sel])
	}
	for from > 0 && used+len(blocks[from-1]) <= space {
		from--
		used += len(blocks[from])
	}
	for i := from; i < len(l); i++ {
		b := blocks[i]
		if left := space - (len(body) - 2); len(b) > left {
			if i != sel || left <= 0 {
				break
			}
			b = b[:left]
		}
		for j := range b {
			zs = append(zs, bz{len(body) + j, 0, cw, "ws:" + itoa(i)})
		}
		body = append(body, b...)
	}
	for len(body) < 2+space {
		body = append(body, "")
	}
	body = append(body[:2+max(space, 0)], "")
	for _, z := range fz {
		z.line += len(body)
		zs = append(zs, z)
	}
	return append(body, foot...), zs
}

// waitBlock is one item: who, where and since when; what; why.
func (m *tuiModel) waitBlock(w office.WaitItem, sel bool, cw int) []string {
	mark := "  "
	if sel {
		mark = stGold.Render("▶ ")
	}
	age := office.WaitTime(w.At, m.clock)
	if m.wv.busy[w.Key()] {
		age = "answering…"
	}
	out := []string{fit(mark+stBold.Render(hive.Clean(w.Agent, 32))+stDim.Render(" · "+hive.Clean(w.Office, 32)+" · "+w.Kind+" · ")+fg(colBlocked).Render(age), cw)}
	what := []string{clip(w.What, cw-4)}
	if sel {
		if what = wrapText(w.What, cw-4, 0); len(what) > 4 {
			what = append(what[:3], "… v shows it whole")
		}
	}
	for _, s := range what {
		out = append(out, fit("    "+fg(colWorking).Render(s), cw))
	}
	if w.Why != "" {
		out = append(out, fit("    "+stFaint.Render(clip("why: "+w.Why, cw-4)), cw))
	}
	return out
}

// waitBadge is the header's: every office's approvals, "" when none wait.
func (m *tuiModel) waitBadge() string {
	s := office.WaitLine(m.d.Waiting, m.clock)
	if s == "" {
		return ""
	}
	if noColor() {
		return fmt.Sprintf(" [⚑ %s] ", s)
	}
	return stBtnRed.Bold(true).Render(" ⚑ "+s+" ") + stHeader.Render(" ")
}
