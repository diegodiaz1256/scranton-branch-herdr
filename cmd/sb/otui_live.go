package main

// Seeing the agents work: the Screen tab of an agent's panel (its terminal,
// live, with its colors), the whole panel (z), and the wall (w): every
// agent's screen side by side. The role prompt as sent has a tab too.

import (
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
)

// The agent panel's tabs.
const (
	tabScreen = iota
	tabInfo
	tabPrompt
	nAgentTabs
)

var agentTabs = [nAgentTabs]string{"Screen", "Info", "Prompt"}

// paneScreen is what the pane shows now, line by line, with its colors.
func paneScreen(c *herdr.Client, pane string) []string {
	if c == nil || pane == "" {
		return nil
	}
	var r struct {
		Read struct {
			Text string `json:"text"`
		} `json:"read"`
		Text string `json:"text"`
	}
	if c.CallTimeout("pane.read", map[string]any{"pane_id": pane, "source": "visible", "format": "ansi", "strip_ansi": false}, &r, 2*time.Second) != nil {
		return nil
	}
	return cleanScreen(orDefaultStr(r.Read.Text, r.Text))
}

// cleanScreen keeps a screen's text and its colors (SGR) and drops every
// other control sequence: an agent's output must not drive this terminal.
func cleanScreen(s string) []string {
	var out []string
	style := ""
	for _, l := range strings.Split(strings.ReplaceAll(s, "\r", ""), "\n") {
		var b strings.Builder
		b.WriteString(style)
		for i := 0; i < len(l); {
			if l[i] != 0x1b {
				j := strings.IndexByte(l[i:], 0x1b)
				if j < 0 {
					j = len(l) - i
				}
				b.WriteString(plainText(l[i : i+j]))
				i += j
				continue
			}
			n := seqLen(l[i:])
			if seq := l[i : i+n]; isSGR(seq) {
				b.WriteString(seq)
				if seq == "\x1b[m" || seq == "\x1b[0m" {
					style = ""
				} else if len(style) < 400 {
					style += seq
				}
			}
			i += n
		}
		out = append(out, b.String())
	}
	for len(out) > 0 && strings.TrimSpace(ansiStrip(out[len(out)-1])) == "" {
		out = out[:len(out)-1]
	}
	return out
}

// plainText drops control characters (C0, DEL, C1) and direction marks.
func plainText(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\t':
			return ' '
		case r < 0x20, r >= 0x7f && r < 0xa0, r >= 0x202a && r <= 0x202e, r >= 0x2066 && r <= 0x2069:
			return -1
		}
		return r
	}, s)
}

// seqLen is the length of the escape sequence s starts with.
func seqLen(s string) int {
	if len(s) < 2 {
		return len(s)
	}
	switch s[1] {
	case '[':
		for i := 2; i < len(s); i++ {
			if s[i] >= 0x40 && s[i] <= 0x7e {
				return i + 1
			}
		}
		return len(s)
	case ']', 'P', '_', '^', 'X':
		for i := 2; i < len(s); i++ {
			if s[i] == 0x07 {
				return i + 1
			}
			if s[i] == 0x1b && i+1 < len(s) && s[i+1] == '\\' {
				return i + 2
			}
		}
		return len(s)
	}
	return 2
}

func isSGR(s string) bool {
	return len(s) >= 3 && len(s) < 64 && s[1] == '[' && s[len(s)-1] == 'm' && strings.Trim(s[2:len(s)-1], "0123456789;:") == ""
}

// screenTail is the last n lines of a screen, cut to w cells.
func screenTail(lines []string, w, n int) []string {
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	var out []string
	for _, l := range lines {
		if noColor() {
			out = append(out, fit(ansiStrip(l), w))
			continue
		}
		l = ansi.Truncate(l, w, "")
		out = append(out, l+"\x1b[0m"+strings.Repeat(" ", max(w-vw(l), 0)))
	}
	return out
}

// tabLine draws the panel's tabs at (x, y) and registers their zones.
func (m *tuiModel) tabLine(x, y int) string {
	s := ""
	for i, n := range agentTabs {
		t := " " + n + " "
		if i == m.tab {
			if noColor() {
				t = "[" + n + "]"
			} else {
				t = stNavOn.Render(t)
			}
		} else {
			t = stDim.Render(t)
		}
		m.z.add(x+vw(s), y, vw(t), 1, "atab:"+itoa(i))
		s += t + " "
	}
	return s
}

// promptLines is the agent's role prompt as its engine gets it.
func (m *tuiModel) promptLines(name string, w int) []string {
	if m.h == nil {
		return nil
	}
	r, err := m.h.Role(name)
	if err != nil {
		return []string{stDim.Render("no role yet")}
	}
	out := []string{stFaint.Render("What it is told at every start. e edits its role, goal and instructions; , the house rules.")}
	for _, l := range strings.Split(m.h.SystemPrompt(*r, ""), "\n") {
		st := stDim
		if strings.HasPrefix(l, "INSTRUCTIONS") || strings.HasPrefix(l, "HOUSE RULES") || strings.HasPrefix(l, "Standing goal") {
			st = stGold
		}
		for _, x := range wrapText(hive.Clean(l, 4000), w, 0) {
			out = append(out, st.Render(x))
		}
	}
	return out
}

// viewWall is every agent's screen at once, the selected one framed.
func (m *tuiModel) viewWall(x0, y0, w, h int) []string {
	rows := m.d.Rows
	cols := clampInt(w/46, 1, max(len(rows), 1))
	if len(rows) == 4 && cols == 3 {
		cols = 2
	}
	m.wallCols = cols
	lines := (len(rows) + cols - 1) / cols
	fitN := clampInt(h/8, 1, max(lines, 1)) // rows of cards on screen
	ch := h / fitN
	top := listTop(m.sel[navAgents]/cols, lines, fitN)
	var out []string
	for r := top; r < min(top+fitN, lines); r++ {
		hh := ch
		if r == min(top+fitN, lines)-1 {
			hh = h - len(out)
		}
		var blocks [][]string
		n := min(cols, len(rows)-r*cols) // the last row's cards fill its width
		for c := 0; c < n; c++ {
			cw := w / n
			if c == n-1 {
				cw = w - cw*(n-1)
			}
			i := r*cols + c
			a := rows[i]
			m.z.add(x0+(w/n)*c, y0+len(out), cw, hh, "agent:"+itoa(i))
			head := pill(rowState(a))
			if d := m.d.Now[a.Name].doing(m.clock); d != "" && a.Live {
				head += " " + fg(colWorking).Render("▸ "+hive.Clean(d, 200))
			} else if a.Task != "" {
				head += " " + stDim.Render(hive.Clean(a.Task, 200))
			}
			body := []string{fit(head, cw-2)}
			scr := m.d.Live[a.Name]
			switch {
			case len(scr) > 0:
				body = append(body, screenTail(scr, cw-2, hh-3)...)
			case a.Live:
				body = append(body, stFaint.Render(" reading its screen…"))
			default:
				body = append(body, stFaint.Render(" stopped: r starts it, session resumed"))
			}
			title := itoa(i+1) + " " + hive.Clean(a.Name, 32)
			if a.God {
				title += " ★"
			}
			if a.Unread > 0 {
				title += " ✉" + itoa(a.Unread)
			}
			blocks = append(blocks, panel(title, cw, hh, body, i == m.sel[navAgents], 0))
		}
		out = append(out, hjoin(blocks...)...)
	}
	m.z.add(x0, y0, w, h, "scroll:list")
	return out
}
