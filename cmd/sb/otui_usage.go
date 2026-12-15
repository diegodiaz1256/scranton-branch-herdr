package main

// The plans' usage windows in the Cost / Limits view and the header: how
// much of the 5-hour window and of the week each provider has used, and when
// each resets (internal/cost/ratelimits.go: Claude through the agents'
// status line, Codex from its rollouts).

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"

	"scranton-branch-herdr/internal/cost"
	"scranton-branch-herdr/internal/hive"
)

// usageColor: warn at 80% used, blocked at 95%.
func usageColor(pct float64) lipgloss.TerminalColor {
	switch {
	case pct >= 95:
		return colBlocked
	case pct >= 80:
		return colWorking
	}
	return colSuccess
}

func providerName(p string) string {
	switch p {
	case "claude":
		return "Claude"
	case "codex":
		return "Codex"
	}
	return p
}

// winLabel names a window by its length ("5h", "week"), else fallback.
func winLabel(w *cost.Window, fallback string) string {
	switch m := w.Minutes; {
	case m == 300:
		return "5h"
	case m == 7*24*60:
		return "week"
	case m > 0 && m%(24*60) == 0:
		return fmt.Sprintf("%dd", m/(24*60))
	case m > 0 && m%60 == 0:
		return fmt.Sprintf("%dh", m/60)
	case m > 0:
		return fmt.Sprintf("%dm", m)
	}
	return fallback
}

type namedWindow struct {
	label string
	w     *cost.Window
}

func windowsOf(r cost.RateLimits) []namedWindow {
	var out []namedWindow
	for _, n := range []namedWindow{{"5h", r.FiveHour}, {"week", r.Week}, {"opus wk", r.Opus}, {"sonnet wk", r.Sonnet}} {
		if n.w == nil {
			continue
		}
		if n.label == "5h" || n.label == "week" {
			n.label = winLabel(n.w, n.label)
		}
		out = append(out, n)
	}
	return out
}

// seenAgo is "seen just now", "seen 5m ago", "seen 2h ago", "seen 3d ago".
func seenAgo(at, now time.Time) string {
	if at.IsZero() {
		return ""
	}
	d := now.Sub(at)
	switch {
	case d < time.Minute:
		return "seen just now"
	case d < time.Hour:
		return fmt.Sprintf("seen %dm ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("seen %dh ago", int(d.Hours()))
	}
	return fmt.Sprintf("seen %dd ago", int(d.Hours()/24))
}

// resetText is "resets in 2h 05m", or what is known of it.
func resetText(w cost.Window, passed bool, now time.Time) string {
	switch {
	case passed:
		return "reset since; no newer reading"
	case w.ResetsAt.IsZero():
		return ""
	}
	return "resets in " + cost.UntilReset(w.ResetsAt, now)
}

func usageBar(pct float64, w int) string {
	n := min(max(int(pct*float64(w)/100+0.5), 0), w)
	return fg(usageColor(pct)).Render(strings.Repeat("█", n)) + stFaint.Render(strings.Repeat("░", w-n))
}

func (m *tuiModel) usageNow() time.Time {
	if m.clock.IsZero() {
		return time.Now()
	}
	return m.clock
}

// usageBlock is the top of the Cost / Limits view: one row per window
// (compact: one line per provider when the panel is short).
func (m *tuiModel) usageBlock(cw, h int) []string {
	now := m.usageNow()
	out := []string{stGold.Render("Usage windows") + stFaint.Render(" · plan limits, 5-hour and weekly")}
	if len(m.d.Usage) == 0 {
		for _, l := range wrapText("None seen yet. Claude agents report theirs through their status line, Codex agents in their session log. API-key plans have none.", cw, 2) {
			out = append(out, stFaint.Render(l))
		}
		return append(out, "")
	}
	compact := h < 30
	for _, r := range m.d.Usage {
		head := stCream.Bold(true).Render(fit(providerName(r.Provider), 8))
		meta := []string{}
		if r.Model != "" && !compact {
			meta = append(meta, hive.Clean(r.Model, 40))
		}
		if s := seenAgo(r.At, now); s != "" && !r.Stale {
			meta = append(meta, s)
		}
		if r.Stale {
			// The account changed: the old one's numbers are gone.
			out = append(out, "  "+head+stDim.Render("—")+stFaint.Render("  account changed · waiting for new data"))
			continue
		}
		ws := windowsOf(r)
		if compact {
			parts := []string{}
			for _, n := range ws {
				if strings.HasSuffix(n.label, " wk") {
					continue // per-model caps: the full view only
				}
				if n.label == "week" {
					n.label = "wk"
				}
				c, passed := n.w.Current(now)
				p := n.label + " " + usageBar(c.Pct, 6) + " " + fg(usageColor(c.Pct)).Bold(true).Render(fmt.Sprintf("%.0f%%", c.Pct))
				if !passed && !c.ResetsAt.IsZero() {
					p += stDim.Render(" " + cost.UntilReset(c.ResetsAt, now))
				}
				parts = append(parts, p)
			}
			out = append(out, "  "+head+strings.Join(parts, stFaint.Render(" · "))+stFaint.Render("  "+strings.Join(meta, " · ")))
			continue
		}
		out = append(out, "  "+head+stFaint.Render(strings.Join(meta, " · ")))
		barW := clampInt(cw-46, 6, 30)
		for _, n := range ws {
			c, passed := n.w.Current(now)
			out = append(out, "    "+stDim.Render(fit(n.label, 10))+usageBar(c.Pct, barW)+" "+
				fg(usageColor(c.Pct)).Bold(true).Render(fmt.Sprintf("%4.0f%%", c.Pct))+stDim.Render("  "+resetText(c, passed, now)))
		}
	}
	return append(out, "")
}

// usageBadge is the header's "5h 42% · wk 61%" for the first provider with
// windows (Claude first); "" without one.
func (m *tuiModel) usageBadge() string {
	now := m.usageNow()
	for _, r := range m.d.Usage {
		parts, top := []string{}, 0.0
		for _, n := range []namedWindow{{"5h", r.FiveHour}, {"wk", r.Week}} {
			if n.w == nil {
				continue
			}
			c, _ := n.w.Current(now)
			top = max(top, c.Pct)
			parts = append(parts, fmt.Sprintf("%s %.0f%%", n.label, c.Pct))
		}
		if len(parts) == 0 {
			continue
		}
		st := stHeader
		if top >= 80 {
			st = stHeader.Foreground(usageColor(top)).Bold(true)
		}
		return st.Render(strings.Join(parts, " · "))
	}
	return ""
}
