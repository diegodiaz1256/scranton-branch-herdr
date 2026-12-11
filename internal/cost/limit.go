package cost

// Provider usage limits. Claude Code stops when a plan limit is hit and
// prints "You've hit your session limit · resets 3pm (Europe/Madrid)",
// "5-hour limit reached ∙ resets 2pm", "Usage limit reached · continuing
// automatically at 4pm", "Automatic continue cancelled · /rate-limit-options
// to re-arm" (Scranton Branch src/shared/ptySubmit.ts showsUsageLimit, docs/
// message-queue.md). Its transcript records the stop as an API error
// message, older builds as "Claude AI usage limit reached|<epoch>". A 429
// (rate_limit_error) or an overload (529, overloaded_error) is a short wait.
// While an agent is limited, what is typed at it just sits on the prompt,
// so the office stops nudging it until the reset time.

import (
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Limit kinds.
const (
	KindUsage      = "usage"      // plan limit: session, weekly, 5-hour...
	KindRate       = "rate"       // 429
	KindOverloaded = "overloaded" // 529
)

// Hit is a usage-limit stop found in some text.
type Hit struct {
	Kind  string
	Reset time.Time // zero: no reset time in the text
	Text  string    // the matching line, cleaned
}

var (
	// The original app's showsUsageLimit, plus the "N-hour/weekly limit
	// reached" and old "Claude AI usage limit reached" forms.
	usageRe = regexp.MustCompile(`(?i)hit your (?:session |weekly |usage |daily |opus |sonnet )?limit|usage limit reached|rate-limit-options to re-arm|continuing automatically at|(?:\d+-hour|session|weekly|daily|opus|sonnet) limit reached`)
	rateRe  = regexp.MustCompile(`(?i)api error:?\s*429|rate_limit_error|too many requests|resource_exhausted|quota exceeded`)
	overRe  = regexp.MustCompile(`(?i)overloaded_error|api error:?\s*529|api error.*overloaded`)

	epochRe = regexp.MustCompile(`usage limit reached\|(\d{10,13})`)
	// "resets 3pm", "resets at 3:30pm (Europe/Madrid)", "resets Dec 15, 9am",
	// "continuing automatically at 4pm".
	clockRe = regexp.MustCompile(`(?i)(?:resets?|reset at|automatically at)\s+(?:at\s+)?(?:([A-Z][a-z]{2})\s+(\d{1,2})(?:,|\s+at)?\s+)?(\d{1,2})(?::(\d{2}))?\s*(am|pm)?(?:\s*\(([A-Za-z_]+/[A-Za-z_/+-]+|UTC)\))?`)
	// "try again in 30 seconds", Codex's "try again in 4 days 3 hours 2
	// minutes", "retry-after: 20".
	afterRe = regexp.MustCompile(`(?i)(?:try again in|retry after|retry-after:?)\s*((?:\d+\s*(?:days?|d|hours?|hrs?|h|minutes?|mins?|m|seconds?|secs?|s)\b[\s,and]*)+|\d+\b)`)
	partRe  = regexp.MustCompile(`(?i)(\d+)\s*(days?|d|hours?|hrs?|h|minutes?|mins?|m|seconds?|secs?|s)?\b`)
)

// FindLimit looks for a usage-limit stop in text (a pane's last lines or a
// transcript's API error). now and loc place a clock time ("resets 3pm")
// at its next occurrence.
func FindLimit(text string, now time.Time) *Hit {
	if text == "" {
		return nil
	}
	lines := strings.Split(text, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		l := lines[i]
		var kind string
		switch {
		case usageRe.MatchString(l):
			kind = KindUsage
		case overRe.MatchString(l):
			kind = KindOverloaded
		case rateRe.MatchString(l):
			kind = KindRate
		default:
			continue
		}
		h := &Hit{Kind: kind, Text: strings.Join(strings.Fields(l), " ")}
		// The reset time may sit on the same line or the next ones.
		ctx := strings.Join(lines[i:min(len(lines), i+3)], " ")
		h.Reset = ParseReset(ctx, now)
		return h
	}
	return nil
}

// ParseReset reads a reset time out of a limit notice; zero when none.
func ParseReset(s string, now time.Time) time.Time {
	if m := epochRe.FindStringSubmatch(s); m != nil {
		n, _ := strconv.ParseInt(m[1], 10, 64)
		if n > 1e12 {
			return time.UnixMilli(n)
		}
		return time.Unix(n, 0)
	}
	if m := afterRe.FindStringSubmatch(s); m != nil {
		var d time.Duration
		for _, p := range partRe.FindAllStringSubmatch(m[1], -1) {
			n, _ := strconv.Atoi(p[1])
			unit := time.Second
			switch u := strings.ToLower(p[2]); {
			case strings.HasPrefix(u, "d"):
				unit = 24 * time.Hour
			case strings.HasPrefix(u, "h"):
				unit = time.Hour
			case strings.HasPrefix(u, "m"):
				unit = time.Minute
			}
			d += time.Duration(n) * unit
		}
		return now.Add(d)
	}
	m := clockRe.FindStringSubmatch(s)
	if m == nil {
		return time.Time{}
	}
	hour, _ := strconv.Atoi(m[3])
	minute, _ := strconv.Atoi(m[4])
	switch strings.ToLower(m[5]) {
	case "pm":
		if hour < 12 {
			hour += 12
		}
	case "am":
		if hour == 12 {
			hour = 0
		}
	case "":
		if m[4] == "" {
			return time.Time{} // a bare number is not a time
		}
	}
	if hour > 23 || minute > 59 {
		return time.Time{}
	}
	loc := now.Location()
	if m[6] != "" {
		if l, err := time.LoadLocation(m[6]); err == nil {
			loc = l
		}
	}
	n := now.In(loc)
	t := time.Date(n.Year(), n.Month(), n.Day(), hour, minute, 0, 0, loc)
	if m[1] != "" {
		if mon, err := time.Parse("Jan", m[1]); err == nil {
			day, _ := strconv.Atoi(m[2])
			t = time.Date(n.Year(), mon.Month(), day, hour, minute, 0, 0, loc)
			if t.Before(n.Add(-24 * time.Hour)) {
				t = t.AddDate(1, 0, 0)
			}
			return t
		}
	}
	if !t.After(n) {
		t = t.Add(24 * time.Hour)
	}
	return t
}
