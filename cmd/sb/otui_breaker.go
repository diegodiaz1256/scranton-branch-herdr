package main

// The Cost view's breaker trips: the signal breaker's steps
// (internal/cost/signals.go) across the office.

import (
	"sort"
	"time"

	"scranton-branch-herdr/internal/hive"
)

// tripLines: the signal breaker's latest steps across the office (newest
// first), at most n lines with the heading; none when nothing tripped.
func (m *tuiModel) tripLines(cw, n int) []string {
	type row struct {
		at   time.Time
		line string
	}
	var rows []row
	for name, ci := range m.d.Costs {
		for _, t := range ci.Trips {
			rows = append(rows, row{t.At, fit(hive.Clean(name, 32), 14) + fit(t.Action, 7) + hive.Clean(t.Why, 160)})
		}
	}
	if n < 2 || len(rows) == 0 {
		return nil
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].at.After(rows[j].at) })
	out := []string{"", stDim.Render("Breaker trips (sb limits list)")}
	for _, r := range rows[:min(len(rows), n-2)] {
		out = append(out, clip("  "+stFaint.Render(r.at.Local().Format("Jan 2 15:04")+"  ")+r.line, cw))
	}
	return out
}
