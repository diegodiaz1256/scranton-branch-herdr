// Package schedule is the arithmetic of the office's schedules: an
// interval, a cron-like rule in local time, or one instant. Pure: every
// function takes the clock as an argument. Ported from the original app's
// weeklySchedule.ts and missionRequests.ts; its weekly rule (days + time)
// is a cron rule here.
package schedule

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// CatchUp: how late a missed calendar slot still runs (weeklySchedule.ts
// WEEKLY_CATCHUP_MS). A laptop asleep at 09:00 and opened at 10:30 gets its
// run; one closed on Friday and opened on Monday does not get Friday's.
const CatchUp = 6 * time.Hour

// Rule says when: exactly one of Every, Cron and At is set.
type Rule struct {
	Every string     `json:"every,omitempty"` // "30m", "2h", "1d", "1w"
	Cron  string     `json:"cron,omitempty"`  // minute hour day-of-month month day-of-week, local time
	At    *time.Time `json:"at,omitempty"`    // once
}

var everyRe = regexp.MustCompile(`^\s*(\d{1,6})\s*(m|min|h|d|w)\s*$`)

// ParseEvery reads "30m", "2h", "1d", "1w".
func ParseEvery(s string) (time.Duration, error) {
	m := everyRe.FindStringSubmatch(strings.ToLower(s))
	if m == nil {
		return 0, fmt.Errorf("%q: an interval looks like 30m, 2h, 1d or 1w", s)
	}
	n, _ := strconv.Atoi(m[1])
	unit := map[string]time.Duration{"m": time.Minute, "min": time.Minute, "h": time.Hour, "d": 24 * time.Hour, "w": 7 * 24 * time.Hour}[m[2]]
	d := time.Duration(n) * unit
	if d < time.Minute || d > 366*24*time.Hour {
		return 0, fmt.Errorf("%q: want between 1 minute and 1 year", s)
	}
	return d, nil
}

// cronRule is a parsed rule: bit i set means value i matches.
type cronRule struct {
	min, hour, dom, mon, dow uint64
	domAny, dowAny           bool
}

var (
	dayNames = []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}
	monNames = []string{"", "jan", "feb", "mar", "apr", "may", "jun", "jul", "aug", "sep", "oct", "nov", "dec"}
)

func parseField(s string, lo, hi int, names []string) (uint64, error) {
	var bits uint64
	val := func(x string) (int, error) {
		for i, n := range names {
			if n != "" && x == n {
				return i, nil
			}
		}
		n, err := strconv.Atoi(x)
		if err != nil || n < lo || n > hi {
			return 0, fmt.Errorf("%q: want %d-%d", x, lo, hi)
		}
		return n, nil
	}
	for _, part := range strings.Split(strings.ToLower(s), ",") {
		rng, stepS, hasStep := strings.Cut(part, "/")
		step := 1
		if hasStep {
			n, err := strconv.Atoi(stepS)
			if err != nil || n < 1 {
				return 0, fmt.Errorf("%q: bad step", part)
			}
			step = n
		}
		a, b := lo, hi
		if rng != "*" {
			from, to, isRange := strings.Cut(rng, "-")
			var err error
			if a, err = val(from); err != nil {
				return 0, err
			}
			b = a
			if isRange {
				if b, err = val(to); err != nil {
					return 0, err
				}
			} else if hasStep {
				b = hi
			}
			if b < a {
				return 0, fmt.Errorf("%q: the range runs backwards", part)
			}
		}
		for i := a; i <= b; i += step {
			bits |= 1 << uint(i)
		}
	}
	return bits, nil
}

func parseCron(s string) (*cronRule, error) {
	f := strings.Fields(s)
	if len(f) != 5 {
		return nil, fmt.Errorf("%q: a cron rule has 5 fields (minute hour day month weekday), such as \"0 9 * * mon-fri\"", s)
	}
	var r cronRule
	var err error
	for _, x := range []struct {
		dst    *uint64
		name   string
		i      int
		lo, hi int
		names  []string
	}{{&r.min, "minute", 0, 0, 59, nil}, {&r.hour, "hour", 1, 0, 23, nil}, {&r.dom, "day", 2, 1, 31, nil}, {&r.mon, "month", 3, 1, 12, monNames}, {&r.dow, "weekday", 4, 0, 7, dayNames}} {
		if *x.dst, err = parseField(f[x.i], x.lo, x.hi, x.names); err != nil {
			return nil, fmt.Errorf("cron %s: %w", x.name, err)
		}
	}
	if r.dow&(1<<7) != 0 {
		r.dow |= 1 // 7 is Sunday too
	}
	r.domAny, r.dowAny = strings.HasPrefix(f[2], "*"), strings.HasPrefix(f[4], "*")
	return &r, nil
}

func (r *cronRule) day(t time.Time) bool {
	if r.mon&(1<<uint(t.Month())) == 0 {
		return false
	}
	dom, dow := r.dom&(1<<uint(t.Day())) != 0, r.dow&(1<<uint(t.Weekday())) != 0
	if !r.domAny && !r.dowAny {
		return dom || dow // cron's rule: either one, when both are given
	}
	return dom && dow
}

// slots lists the day's matching instants in order. They are built from
// calendar fields, never by adding milliseconds: 09:00 stays 09:00 on the
// week the clocks change.
func (r *cronRule) slots(day time.Time) []time.Time {
	if !r.day(day) {
		return nil
	}
	var out []time.Time
	for h := 0; h < 24; h++ {
		if r.hour&(1<<uint(h)) == 0 {
			continue
		}
		for m := 0; m < 60; m++ {
			if r.min&(1<<uint(m)) != 0 {
				out = append(out, time.Date(day.Year(), day.Month(), day.Day(), h, m, 0, 0, day.Location()))
			}
		}
	}
	return out
}

func dayOf(t time.Time, off int) time.Time {
	// Noon: a day offset never lands in a clock change.
	return time.Date(t.Year(), t.Month(), t.Day()+off, 12, 0, 0, 0, t.Location())
}

// next is the first slot strictly after t (zero: none in 5 years).
func (r *cronRule) next(t time.Time) time.Time {
	for off := 0; off <= 5*366; off++ {
		for _, s := range r.slots(dayOf(t, off)) {
			if s.After(t) {
				return s
			}
		}
	}
	return time.Time{}
}

// last is the newest slot at or before t, within d (zero: none).
func (r *cronRule) last(t time.Time, d time.Duration) time.Time {
	for off := 0; off >= -int(d/(24*time.Hour))-1; off-- {
		ss := r.slots(dayOf(t, off))
		for i := len(ss) - 1; i >= 0; i-- {
			if !ss[i].After(t) {
				if t.Sub(ss[i]) > d {
					return time.Time{}
				}
				return ss[i]
			}
		}
	}
	return time.Time{}
}

// Check validates a rule: exactly one way to say when, and one that runs.
func (r Rule) Check(now time.Time) error {
	n := 0
	for _, set := range []bool{r.Every != "", r.Cron != "", r.At != nil} {
		if set {
			n++
		}
	}
	if n != 1 {
		return errors.New("say when, one way: every (2h), weekly (mon,fri 09:00), cron (\"0 9 * * 1-5\") or at (2026-12-24 09:00)")
	}
	switch {
	case r.Every != "":
		_, err := ParseEvery(r.Every)
		return err
	case r.Cron != "":
		c, err := parseCron(r.Cron)
		if err != nil {
			return err
		}
		if c.next(now).IsZero() {
			return fmt.Errorf("cron %q never runs", r.Cron)
		}
	}
	return nil
}

// MinGap is the shortest time between two runs (0 for a one-off), for the
// floor on what an agent may ask.
func (r Rule) MinGap(now time.Time) time.Duration {
	if r.Every != "" {
		d, _ := ParseEvery(r.Every)
		return d
	}
	if r.Cron == "" {
		return 0
	}
	c, err := parseCron(r.Cron)
	if err != nil {
		return 0
	}
	// The gaps of a rule repeat within a day: look at one day of runs.
	var gap time.Duration
	prev := c.next(now)
	for i := 0; i < 1500 && !prev.IsZero(); i++ {
		n := c.next(prev)
		if n.IsZero() {
			break
		}
		if d := n.Sub(prev); gap == 0 || d < gap {
			gap = d
		}
		if n.Sub(now) > 48*time.Hour {
			break
		}
		prev = n
	}
	return gap
}

// Due: must the schedule run at now? floor is when it last ran (or was
// made or resumed): slots up to it are spent. However many slots were
// missed, it is due once; the caller stamps the run with now.
func (r Rule) Due(now, floor time.Time) bool {
	switch {
	case r.Every != "":
		d, err := ParseEvery(r.Every)
		return err == nil && !now.Before(floor.Add(d))
	case r.Cron != "":
		c, err := parseCron(r.Cron)
		if err != nil {
			return false
		}
		s := c.last(now, CatchUp)
		return !s.IsZero() && s.After(floor)
	case r.At != nil:
		return r.At.After(floor) && !now.Before(*r.At) && now.Sub(*r.At) <= CatchUp
	}
	return false
}

// Next is when the schedule runs next: now when it is due, zero when it
// never runs again.
func (r Rule) Next(now, floor time.Time) time.Time {
	if r.Due(now, floor) {
		return now
	}
	switch {
	case r.Every != "":
		if d, err := ParseEvery(r.Every); err == nil {
			return floor.Add(d)
		}
	case r.Cron != "":
		if c, err := parseCron(r.Cron); err == nil {
			return c.next(now)
		}
	case r.At != nil:
		if r.At.After(now) && r.At.After(floor) {
			return *r.At
		}
	}
	return time.Time{}
}

// Missed: a one-off whose time passed too long ago to run.
func (r Rule) Missed(now, floor time.Time) bool {
	return r.At != nil && r.At.After(floor) && now.Sub(*r.At) > CatchUp
}

// Weekly turns "mon,fri 09:00" ("weekdays 9:30", "daily 18:00") into a
// cron rule.
func Weekly(s string) (string, error) {
	bad := fmt.Errorf("%q: want days and a time, such as \"mon,fri 09:00\", \"weekdays 09:00\" or \"daily 18:00\"", s)
	f := strings.Fields(strings.ToLower(strings.ReplaceAll(s, "@", " ")))
	if len(f) < 2 {
		return "", bad
	}
	hm, err := time.Parse("15:04", f[len(f)-1])
	if err != nil {
		return "", bad
	}
	days := strings.Join(f[:len(f)-1], ",")
	switch days {
	case "daily", "everyday", "every,day":
		days = "*"
	case "weekdays":
		days = "1-5"
	case "weekends":
		days = "0,6"
	default:
		var nums []string
		for _, d := range strings.Split(days, ",") {
			if d == "" {
				continue
			}
			n := -1
			for i, name := range dayNames {
				if len(d) >= 3 && strings.HasPrefix(d, name) {
					n = i
				}
			}
			if n < 0 {
				return "", bad
			}
			nums = append(nums, strconv.Itoa(n))
		}
		days = strings.Join(nums, ",")
	}
	return fmt.Sprintf("%d %d * * %s", hm.Minute(), hm.Hour(), days), nil
}

// ParseAt reads an instant in local time: "2026-12-24 09:00", "09:00" (the
// next one), "+2h" (from now) or RFC 3339. It must be in the future.
func ParseAt(s string, now time.Time) (time.Time, error) {
	s = strings.TrimSpace(s)
	var t time.Time
	if strings.HasPrefix(s, "+") {
		d, err := ParseEvery(s[1:])
		if err != nil {
			return t, err
		}
		return now.Add(d).Truncate(time.Second), nil
	}
	if hm, err := time.Parse("15:04", s); err == nil {
		t = time.Date(now.Year(), now.Month(), now.Day(), hm.Hour(), hm.Minute(), 0, 0, now.Location())
		if !t.After(now) {
			t = time.Date(now.Year(), now.Month(), now.Day()+1, hm.Hour(), hm.Minute(), 0, 0, now.Location())
		}
		return t, nil
	}
	ok := false
	for _, l := range []string{time.RFC3339, "2006-01-02T15:04", "2006-01-02 15:04", "2006-01-02T15:04:05", "2006-01-02 15:04:05"} {
		if x, err := time.ParseInLocation(l, s, now.Location()); err == nil {
			t, ok = x, true
			break
		}
	}
	if !ok {
		return t, fmt.Errorf("%q: want 2026-12-24 09:00, 09:00 or +2h", s)
	}
	if !t.After(now) {
		return t, fmt.Errorf("%s is in the past", t.Format("2006-01-02 15:04"))
	}
	return t, nil
}

// String describes the rule for people.
func (r Rule) String() string {
	switch {
	case r.Every != "":
		return "every " + r.Every
	case r.At != nil:
		return "once, " + r.At.Local().Format("2006-01-02 15:04")
	}
	f := strings.Fields(r.Cron)
	if len(f) == 5 && f[2] == "*" && f[3] == "*" {
		m, e1 := strconv.Atoi(f[0])
		h, e2 := strconv.Atoi(f[1])
		if e1 == nil && e2 == nil {
			at := fmt.Sprintf(" at %02d:%02d", h, m)
			switch f[4] {
			case "*":
				return "daily" + at
			case "1-5", "mon-fri", "1,2,3,4,5":
				return "weekdays" + at
			case "0,6", "6,0":
				return "weekends" + at
			}
			var ds []string
			for _, d := range strings.Split(f[4], ",") {
				n, err := strconv.Atoi(d)
				if err != nil || n < 0 || n > 7 {
					return "cron " + r.Cron
				}
				name := dayNames[n%7]
				ds = append(ds, strings.ToUpper(name[:1])+name[1:])
			}
			return strings.Join(ds, ", ") + at
		}
	}
	return "cron " + r.Cron
}
