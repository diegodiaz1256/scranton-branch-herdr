package main

// The Office TUI's look: the Scranton Branch design tokens (DESIGN.md,
// tokens.ts) as Lip Gloss colors. Each color carries its 256- and
// 16-color fallback; NO_COLOR (or a dumb terminal) drops color entirely
// and the view still reads by its markers (▶, pills in brackets).

import (
	"os"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

// tc is one token: truecolor, 256-color index, 16-color index.
func tc(hex, c256, c16 string) lipgloss.TerminalColor {
	return lipgloss.CompleteColor{TrueColor: hex, ANSI256: c256, ANSI: c16}
}

var (
	colMaroon    = tc("#6E1423", "52", "1")
	colMaroonHi  = tc("#8E2A3B", "88", "1")
	colGold      = tc("#F4D35E", "221", "11")
	colCream     = tc("#FFF8E7", "230", "15")
	colInk300    = tc("#A899B5", "139", "7")
	colInk500    = tc("#6B5878", "60", "8")
	colFaint     = tc("#8F7F9E", "103", "8") // labels and hints: Ink500 is too dark to read
	colInk700    = tc("#3D2E4A", "237", "8")
	colInk900    = tc("#1A1320", "234", "0")
	colIdle      = tc("#A199AB", "247", "7")
	colThinking  = tc("#4F9FAF", "73", "6")
	colWorking   = tc("#DCAB3C", "178", "3")
	colBlocked   = tc("#D96A62", "167", "9")
	colSuccess   = tc("#5CA97A", "72", "2")
	colLilac     = tc("#9482D3", "140", "5")
	colPeach     = tc("#D99168", "173", "3")
	colSelBg     = tc("#3A1A26", "236", "8")
	colField     = tc("#2B2035", "235", "0")
	colFieldOn   = tc("#4A3A55", "239", "8")
	colPanelEdge = tc("#4A3A55", "239", "8")
)

// noColor: NO_COLOR is set (https://no-color.org) or the terminal is dumb.
func noColor() bool {
	return os.Getenv("NO_COLOR") != "" || os.Getenv("TERM") == "dumb"
}

// setupColors picks the color profile once, before the program starts.
func setupColors() {
	// Never query the terminal (OSC 11 / cursor position): inside a herdr
	// pane the replies arrive as keys, an Esc among them, and closed the
	// dashboard a second after it opened. The profile comes from the env.
	lipgloss.SetHasDarkBackground(true)
	if noColor() {
		lipgloss.SetColorProfile(termenv.Ascii)
	} else {
		lipgloss.SetColorProfile(termenv.EnvColorProfile())
	}
}

func fg(c lipgloss.TerminalColor) lipgloss.Style { return lipgloss.NewStyle().Foreground(c) }

var (
	stBold    = lipgloss.NewStyle().Bold(true)
	stDim     = fg(colInk300)
	stFaint   = fg(colFaint)
	stGold    = fg(colGold).Bold(true)
	stCream   = fg(colCream)
	stHeader  = lipgloss.NewStyle().Background(colMaroon).Foreground(colCream)
	stHeadKey = lipgloss.NewStyle().Background(colMaroon).Foreground(colGold).Bold(true)
	stSel     = lipgloss.NewStyle().Background(colSelBg).Foreground(colCream).Bold(true)
	stNavOn   = lipgloss.NewStyle().Background(colMaroon).Foreground(colGold).Bold(true)
	stNav     = fg(colCream)
	stBadge   = lipgloss.NewStyle().Background(colGold).Foreground(colInk900).Bold(true)
	stBtn     = lipgloss.NewStyle().Background(colInk700).Foreground(colCream)
	stBtnKey  = lipgloss.NewStyle().Background(colInk700).Foreground(colGold).Bold(true)
	stBtnRed  = lipgloss.NewStyle().Background(colMaroon).Foreground(colCream)
	stModal   = lipgloss.NewStyle().Foreground(colGold)
)

// stateColor is the pill color of an agent state.
func stateColor(state string) lipgloss.TerminalColor {
	switch state {
	case "working", "starting":
		return colWorking
	case "thinking":
		return colThinking
	case "idle", "done":
		return colSuccess
	case "blocked":
		return colBlocked
	case "HALTED", "breaker", "paused", "crashed", "approval":
		return colBlocked
	case "limited":
		return colLilac
	}
	return colInk500
}

// pill is a state badge: " working " on its color (in brackets without
// color, so it still reads).
func pill(state string) string {
	if noColor() {
		return "[" + state + "]"
	}
	st := lipgloss.NewStyle().Background(stateColor(state)).Foreground(colInk900).Bold(true)
	if state == "offline" {
		st = lipgloss.NewStyle().Foreground(colInk300)
	}
	return st.Render(" " + state + " ")
}

// avatarFg is an agent's avatar color (a 256-color index).
func avatarFg(idx int) lipgloss.Style {
	return lipgloss.NewStyle().Foreground(lipgloss.ANSIColor(idx))
}

// vw is the display width of a string that may hold styling.
func vw(s string) int { return ansi.StringWidth(s) }

// fit cuts (with "…") or pads a styled string to exactly w cells.
func fit(s string, w int) string {
	if w <= 0 {
		return ""
	}
	if vw(s) > w {
		s = ansi.Truncate(s, w, "…")
	}
	if n := w - vw(s); n > 0 {
		s += strings.Repeat(" ", n)
	}
	return s
}

// clip cuts a styled string to at most w cells (no padding).
func clip(s string, w int) string {
	if w <= 0 {
		return ""
	}
	if vw(s) > w {
		return ansi.Truncate(s, w, "…")
	}
	return s
}

// lipStyleFor: a list line's text, bold and bright while it is new.
func lipStyleFor(isNew bool) lipgloss.Style {
	if isNew {
		return stCream.Bold(true)
	}
	return lipgloss.NewStyle()
}
