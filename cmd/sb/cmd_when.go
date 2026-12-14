package main

// sb when: named time windows (today, last30Days, lastQuarter...) as exact
// date ranges. The bundled temporal skills call it; it is the original app's
// resources/skills/temporal/when.mjs, which needed Node.

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

func init() {
	register("when", "named time windows as dates: sb when [--json|--list] [today|last7Days|thisQuarter|last45days...]", cmdWhen)
}

var whenOrder = []string{"today", "yesterday", "thisWeek", "lastWeek", "last7Days", "last30Days", "last90Days",
	"thisMonth", "lastMonth", "thisQuarter", "lastQuarter", "thisYear", "lastYear", "last12Months"}

var whenAliases = map[string]string{"ytd": "thisYear", "qtd": "thisQuarter", "mtd": "thisMonth", "wtd": "thisWeek",
	"7d": "last7Days", "30d": "last30Days", "90d": "last90Days", "12m": "last12Months"}

var lastNRe = regexp.MustCompile(`^last(\d{1,5})(day|week|month)s?$`)

// window is one resolved range: inclusive civil days, and the same span as
// a half-open [startUtc, endExclusiveUtc) of instants.
type window struct {
	Window          string `json:"window"`
	Label           string `json:"label"`
	Start           string `json:"start"`
	End             string `json:"end"`
	Inclusive       bool   `json:"inclusive"`
	StartUTC        string `json:"startUtc"`
	EndExclusiveUTC string `json:"endExclusiveUtc"`
	Days            int    `json:"days"`
	AsOf            string `json:"asOf"`
	Timezone        string `json:"timezone"`
	TZOffsetMinutes int    `json:"tzOffsetMinutes"`
}

// resolveWindow resolves one keyword relative to now, in now's timezone.
func resolveWindow(key string, now time.Time) (window, bool) {
	// time.Date normalises out-of-range fields (day 0 is the last day of the
	// month before), which is what month and quarter arithmetic needs.
	civ := func(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, now.Location()) }
	y, m, d := now.Date()
	today := civ(y, m, d)
	monday := civ(y, m, d-(int(now.Weekday())+6)%7) // ISO weeks start on Monday
	quarter := (m-1)/3*3 + 1
	k := strings.ToLower(strings.TrimSpace(key))
	if a, ok := whenAliases[k]; ok {
		k = strings.ToLower(a)
	}
	label, start, end := "", today, today
	switch k {
	case "today":
		label = "Today"
	case "yesterday":
		label, start, end = "Yesterday", civ(y, m, d-1), civ(y, m, d-1)
	case "thisweek":
		label, start = "This week (to date)", monday
	case "lastweek":
		label, start, end = "Last week", monday.AddDate(0, 0, -7), monday.AddDate(0, 0, -1)
	case "thismonth":
		label, start = "This month (to date)", civ(y, m, 1)
	case "lastmonth":
		label, start, end = "Last month", civ(y, m-1, 1), civ(y, m, 0)
	case "thisquarter":
		label, start = "This quarter (to date)", civ(y, quarter, 1)
	case "lastquarter":
		label, start, end = "Last quarter", civ(y, quarter-3, 1), civ(y, quarter, 0)
	case "thisyear":
		label, start = "This year (to date)", civ(y, 1, 1)
	case "lastyear":
		label, start, end = "Last year", civ(y-1, 1, 1), civ(y-1, 12, 31)
	default:
		g := lastNRe.FindStringSubmatch(k)
		if g == nil {
			return window{}, false
		}
		n, _ := strconv.Atoi(g[1])
		if n < 1 {
			return window{}, false
		}
		label = fmt.Sprintf("Last %d %ss", n, g[2])
		switch g[2] {
		case "day":
			start = civ(y, m, d-(n-1))
		case "week":
			start = civ(y, m, d-(n*7-1))
		case "month":
			start = civ(y, m-time.Month(n), d+1)
		}
	}
	ey, em, ed := end.Date()
	after := civ(ey, em, ed+1)
	const iso = "2006-01-02T15:04:05.000Z"
	tz := now.Location().String()
	zone, off := now.Zone()
	if tz == "Local" {
		tz = zone
	}
	return window{Window: key, Label: label, Start: start.Format("2006-01-02"), End: end.Format("2006-01-02"), Inclusive: true,
		StartUTC: start.UTC().Format(iso), EndExclusiveUTC: after.UTC().Format(iso),
		Days: int((after.Sub(start) + 12*time.Hour) / (24 * time.Hour)), // a day may have 23 or 25 hours
		AsOf: now.UTC().Format(iso), Timezone: tz, TZOffsetMinutes: off / 60}, true
}

func cmdWhen(args []string) error {
	var keys, unknown []string
	asJSON := false
	for _, a := range args {
		switch {
		case a == "--list":
			fmt.Printf("Supported windows:\n  %s\nGeneric: lastNdays, lastNweeks, lastNmonths (e.g. last45days, last2weeks, last6months)\nAliases: ytd, qtd, mtd, wtd, 7d, 30d, 90d, 12m\n", strings.Join(whenOrder, ", "))
			return nil
		case a == "--json":
			asJSON = true
		case !strings.HasPrefix(a, "--"):
			keys = append(keys, a)
		}
	}
	if len(keys) == 0 {
		keys = whenOrder
	}
	now := time.Now()
	var res []window
	for _, k := range keys {
		w, ok := resolveWindow(k, now)
		if !ok {
			unknown = append(unknown, k)
			continue
		}
		res = append(res, w)
		if !asJSON {
			fmt.Printf("%s: %s → %s  (inclusive, days: %d, %s)\n", w.Label, w.Start, w.End, w.Days, w.Timezone)
		}
	}
	if len(res) > 0 {
		var v any = res
		if len(res) == 1 {
			v = res[0]
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(v); err != nil {
			return err
		}
	}
	if len(unknown) > 0 {
		return errors.New("unknown window(s): " + strings.Join(unknown, ", ") + " (sb when --list shows them)")
	}
	return nil
}
