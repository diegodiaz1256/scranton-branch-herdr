package main

// sb away: what happened while the human was away (office/away.go). The
// dashboard writes the visits: a key or a click in it, at most one a minute.

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

func registerAwayCmds() {
	register("away", "what happened while you were away: finished, blocked, decisions, pushes, cost: away [--since 3h|2d|09:00] [--json]", func(args []string) error {
		_, h, err := openHive()
		if err != nil {
			return err
		}
		return cmdAway(os.Stdout, h, args, time.Now())
	})
}

func cmdAway(w io.Writer, h *hive.Hive, args []string, now time.Time) error {
	fs := flag.NewFlagSet("away", flag.ContinueOnError)
	since := fs.String("since", "", "from when: 3h, 2d, 09:00 (default: your last visit)")
	asJSON := fs.Bool("json", false, "for scripts")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return errors.New("usage: sb away [--since 3h|2d|09:00] [--json]")
	}
	if os.Getenv("SB_AGENT") != "" {
		return errors.New("this one is for the human")
	}
	var r office.AwayReport
	if *since != "" {
		at, err := parseSince(*since, now)
		if err != nil {
			return err
		}
		r = office.Away(h, at, now, nil)
	} else {
		r = awayReport(h, now)
	}
	if *asJSON {
		return json.NewEncoder(w).Encode(r)
	}
	for _, l := range awayLines(r) {
		fmt.Fprintln(w, l.text)
	}
	return nil
}

// parseSince: a duration back (with days), or the last time the clock said
// so.
func parseSince(s string, now time.Time) (time.Time, error) {
	if d, err := time.ParseDuration(s); err == nil && d > 0 {
		return now.Add(-d), nil
	}
	if n, err := strconv.Atoi(strings.TrimSuffix(s, "d")); err == nil && n > 0 && n <= 3650 && strings.HasSuffix(s, "d") {
		return now.AddDate(0, 0, -n), nil
	}
	if c, err := time.Parse("15:04", s); err == nil {
		at := time.Date(now.Year(), now.Month(), now.Day(), c.Hour(), c.Minute(), 0, 0, now.Location())
		if at.After(now) {
			at = at.AddDate(0, 0, -1)
		}
		return at, nil
	}
	return time.Time{}, fmt.Errorf("%q is not a time: 3h, 2d or 09:00", hive.Clean(s, 40))
}

// awayReport is the last absence: the one going on when there was no visit
// for an hour, else the one before this visit. Without any, the last day.
func awayReport(h *hive.Hive, now time.Time) office.AwayReport {
	v := office.LoadVisit(h)
	orNone := func(m map[string]float64) map[string]float64 {
		if m == nil {
			return map[string]float64{} // nothing had been spent then
		}
		return m
	}
	switch {
	case !v.Last.IsZero() && now.Sub(v.Last) >= office.AwayAfter:
		return office.Away(h, v.Last, now, orNone(v.Cost))
	case !v.Since.IsZero():
		return office.Away(h, v.Since, now, orNone(v.SinceCost))
	}
	return office.Away(h, now.AddDate(0, 0, -1), now, nil)
}

type awayLine struct {
	text string
	head bool
}

func awayLines(r office.AwayReport) []awayLine {
	since := r.Since.Local()
	out := []awayLine{{hive.Clean(r.Office, 40) + " since " + since.Format("Mon 2 Jan 15:04") + " (" + shortDur(r.Until.Sub(r.Since)) + ")", true}}
	if r.Partial {
		out = append(out, awayLine{"The log kept does not reach back that far: earlier events are missing.", false})
	}
	empty := len(out)
	section := func(title string, n int) {
		out = append(out, awayLine{}, awayLine{fmt.Sprintf("%s (%d)", title, n), true})
	}
	when := func(t time.Time) string {
		if r.Until.Sub(r.Since) > 20*time.Hour {
			return t.Local().Format("Mon 15:04")
		}
		return t.Local().Format("15:04")
	}
	const most = 30
	items := func(title string, l []office.AwayItem) {
		if len(l) == 0 {
			return
		}
		section(title, len(l))
		if len(l) > most {
			out = append(out, awayLine{fmt.Sprintf("  … %d earlier", len(l)-most), false})
			l = l[len(l)-most:]
		}
		for _, i := range l {
			out = append(out, awayLine{"  " + when(i.At) + "  " + i.Agent + ": " + i.Text, false})
		}
	}
	if len(r.Decisions) > 0 {
		section("Decisions that wait for you", len(r.Decisions))
		for _, d := range r.Decisions {
			out = append(out, awayLine{"  " + hive.Clean(d.Agent, 32) + ": " + hive.Clean(d.What, 160) + "  (" + shortDur(r.Until.Sub(d.At)) + ")", false})
		}
	}
	items("Blocked", r.Blocked)
	items("Finished", r.Finished)
	items("Pushes and merges", r.Pushes)
	items("Team", r.Team)
	if r.Mail > 0 {
		out = append(out, awayLine{}, awayLine{"Unread mail for you: " + strconv.Itoa(r.Mail), true})
		for _, s := range r.Subjects {
			out = append(out, awayLine{"  " + s, false})
		}
	}
	if r.CostKnown && r.CostUSD >= 0.005 {
		out = append(out, awayLine{}, awayLine{fmt.Sprintf("Cost: $%.2f", r.CostUSD), true})
		by := slices.Collect(maps.Keys(r.CostBy))
		slices.SortFunc(by, func(a, b string) int {
			if r.CostBy[a] != r.CostBy[b] {
				if r.CostBy[a] > r.CostBy[b] {
					return -1
				}
				return 1
			}
			return strings.Compare(a, b)
		})
		for _, n := range by {
			out = append(out, awayLine{fmt.Sprintf("  %-16s $%.2f", n, r.CostBy[n]), false})
		}
	}
	if len(out) == empty {
		out = append(out, awayLine{}, awayLine{"Nothing happened.", false})
	}
	return out
}

type awayMsg struct{ r office.AwayReport }

// visitMsg: the human is back after an absence, and what it was in short.
type visitMsg struct{ short string }

// visited marks a visit when there was a key or a click and the last mark is
// a minute old. It runs on the tick, and reads apart.
func (m *tuiModel) visited() tea.Cmd {
	if m.h == nil || !m.dash || !m.touched || time.Since(m.visitAt) < time.Minute {
		return nil
	}
	m.visitAt, m.touched = time.Now(), false
	h := m.h
	return func() tea.Msg {
		now := time.Now()
		_, back, err := office.Visited(h, now)
		if err != nil || !back {
			return visitMsg{}
		}
		s := awayReport(h, now).Short()
		if s == "" {
			return visitMsg{}
		}
		return visitMsg{"while you were away: " + s + "   (W: all of it)"}
	}
}

func (m *tuiModel) openAway() tea.Cmd {
	if m.h == nil {
		return nil
	}
	m.modal = newText("While you were away", []string{"reading the log…"})
	m.modal.tag = "away"
	h := m.h
	return func() tea.Msg { return awayMsg{awayReport(h, time.Now())} }
}

func (m *tuiModel) awayRead(msg awayMsg) {
	if m.modal == nil || m.modal.tag != "away" {
		return // closed meanwhile
	}
	var text []string
	for _, l := range awayLines(msg.r) {
		text = append(text, l.text)
	}
	if len(msg.r.Decisions) > 0 {
		text = append(text, "", "Answer them: ! in the dashboard, Alt+Y anywhere.")
	}
	m.modal.text = text
}
