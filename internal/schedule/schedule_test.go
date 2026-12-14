package schedule

import (
	"testing"
	"time"
)

func at(t *testing.T, s string) time.Time {
	t.Helper()
	x, err := time.ParseInLocation("2006-01-02 15:04", s, time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	return x
}

// However many intervals were missed, the schedule is due once: the run is
// stamped with now and the next one is a whole interval later.
func TestIntervalCatchesUpOnce(t *testing.T) {
	r := Rule{Every: "1h"}
	made := at(t, "2026-12-14 09:00")
	if r.Due(made.Add(59*time.Minute), made) {
		t.Fatal("due before its interval")
	}
	now := made.Add(10 * time.Hour) // asleep for ten runs
	if !r.Due(now, made) {
		t.Fatal("not due after its interval")
	}
	if r.Due(now, now) || !r.Next(now, now).Equal(now.Add(time.Hour)) {
		t.Fatalf("due again at once, next %s", r.Next(now, now))
	}
}

// A calendar slot missed less than 6 hours ago runs once, an older one is
// skipped (the original's WEEKLY_CATCHUP_MS).
func TestCronCatchUpWindow(t *testing.T) {
	c, err := Weekly("mon,fri 09:00")
	if err != nil || c != "0 9 * * 1,5" {
		t.Fatal(c, err)
	}
	r := Rule{Cron: c}
	old := at(t, "2026-12-01 00:00")
	mon := at(t, "2026-12-14 09:00") // a Monday
	if r.Due(mon.Add(-time.Minute), old) {
		t.Fatal("due early")
	}
	if !r.Due(mon.Add(90*time.Minute), old) {
		t.Fatal("a slot missed by 90 minutes must run")
	}
	if r.Due(mon.Add(91*time.Minute), mon.Add(90*time.Minute)) {
		t.Fatal("ran twice")
	}
	if r.Due(mon.Add(7*time.Hour), old) {
		t.Fatal("a slot missed by 7 hours must not run")
	}
	if n := r.Next(mon.Add(7*time.Hour), old); !n.Equal(at(t, "2026-12-18 09:00")) {
		t.Fatalf("next %s", n)
	}
	if r.String() != "Mon, Fri at 09:00" {
		t.Fatal(r.String())
	}
}

func TestCronFields(t *testing.T) {
	now := at(t, "2026-12-14 10:07")
	for rule, want := range map[string]string{
		"*/15 * * * *":       "2026-12-14 10:15",
		"0 9 * * mon-fri":    "2026-12-15 09:00",
		"30 8 1 * *":         "2027-01-01 08:30",
		"0 0 29 2 *":         "2028-02-29 00:00",
		"0 12 * * 7":         "2026-12-20 12:00",
		"0 12 25 12 tue":     "2026-12-15 12:00", // both days given: either one
		"5,10 10-11 * jan *": "2027-01-01 10:05",
	} {
		r := Rule{Cron: rule}
		if err := r.Check(now); err != nil {
			t.Errorf("%s: %v", rule, err)
			continue
		}
		if n := r.Next(now, now); !n.Equal(at(t, want)) {
			t.Errorf("%s: next %s, want %s", rule, n, want)
		}
	}
	for _, bad := range []string{"", "* * * *", "60 * * * *", "* 5-2 * * *", "*/0 * * * *", "0 0 31 2 *", "x * * * *"} {
		if (Rule{Cron: bad}).Check(now) == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if g := (Rule{Cron: "* * * * *"}).MinGap(now); g != time.Minute {
		t.Errorf("gap %s", g)
	}
	if g := (Rule{Cron: "0 9 * * 1"}).MinGap(now); g != 7*24*time.Hour {
		t.Errorf("weekly gap %s", g)
	}
}

// 09:00 stays 09:00 across a daylight-saving change.
func TestCronWallClockAcrossDST(t *testing.T) {
	loc, err := time.LoadLocation("Europe/Madrid")
	if err != nil {
		t.Skip("no tz database")
	}
	r := Rule{Cron: "0 9 * * *"}
	before := time.Date(2026, 3, 28, 9, 0, 0, 0, loc) // clocks change on the 29th
	n := r.Next(before, before)
	if n.Hour() != 9 || n.Sub(before) != 23*time.Hour {
		t.Fatalf("next %s after %s", n, n.Sub(before))
	}
}

func TestOnce(t *testing.T) {
	now := at(t, "2026-12-14 10:00")
	a, err := ParseAt("09:30", now)
	if err != nil || !a.Equal(at(t, "2026-12-15 09:30")) {
		t.Fatal(a, err)
	}
	if a, _ = ParseAt("+2h", now); !a.Equal(now.Add(2 * time.Hour)) {
		t.Fatal(a)
	}
	if _, err := ParseAt("2026-12-14 09:00", now); err == nil {
		t.Fatal("the past was accepted")
	}
	r := Rule{At: &a}
	if r.Due(a.Add(-time.Second), now) || !r.Due(a, now) || r.Due(a.Add(time.Minute), a) {
		t.Fatal("a one-off runs once, at its time")
	}
	if late := a.Add(7 * time.Hour); r.Due(late, now) || !r.Missed(late, now) {
		t.Fatal("a one-off missed by 7 hours must not run")
	}
	if (Rule{At: &a, Every: "1h"}).Check(now) == nil {
		t.Fatal("two ways to say when were accepted")
	}
}
