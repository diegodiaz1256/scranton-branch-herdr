package main

import (
	"testing"
	"time"
)

func TestResolveWindow(t *testing.T) {
	loc, err := time.LoadLocation("Europe/Madrid")
	if err != nil {
		t.Skip(err)
	}
	now := time.Date(2026, 3, 31, 15, 4, 0, 0, loc) // a Tuesday, two days after the clocks changed
	for key, want := range map[string][3]any{
		"today":        {"2026-03-31", "2026-03-31", 1},
		"yesterday":    {"2026-03-30", "2026-03-30", 1},
		"thisWeek":     {"2026-03-30", "2026-03-31", 2},
		"lastWeek":     {"2026-03-23", "2026-03-29", 7},
		"last7Days":    {"2026-03-25", "2026-03-31", 7},
		"30d":          {"2026-03-02", "2026-03-31", 30},
		"lastMonth":    {"2026-02-01", "2026-02-28", 28},
		"thisquarter":  {"2026-01-01", "2026-03-31", 90},
		"lastQuarter":  {"2025-10-01", "2025-12-31", 92},
		"ytd":          {"2026-01-01", "2026-03-31", 90},
		"lastYear":     {"2025-01-01", "2025-12-31", 365},
		"last12Months": {"2025-04-01", "2026-03-31", 365},
		"last2weeks":   {"2026-03-18", "2026-03-31", 14},
	} {
		w, ok := resolveWindow(key, now)
		if !ok || w.Start != want[0] || w.End != want[1] || w.Days != want[2] {
			t.Errorf("%s: %+v, want %v", key, w, want)
		}
	}
	w, _ := resolveWindow("today", now)
	if w.StartUTC != "2026-03-30T22:00:00.000Z" || w.EndExclusiveUTC != "2026-03-31T22:00:00.000Z" || w.TZOffsetMinutes != 120 {
		t.Errorf("utc: %+v", w)
	}
	for _, bad := range []string{"", "nope", "last0days", "lastdays"} {
		if _, ok := resolveWindow(bad, now); ok {
			t.Errorf("%q resolved", bad)
		}
	}
	for _, k := range whenOrder {
		if _, ok := resolveWindow(k, now); !ok {
			t.Errorf("%s is listed but unknown", k)
		}
	}
}
