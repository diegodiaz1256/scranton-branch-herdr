package office

// Why an agent is not moving, in a few words: "idle" alone does not say
// whether it is done, waits for its tests, for another agent or for the
// human. What it says itself (hive_start waiting_for) comes first.

import (
	"regexp"
	"slices"
	"strings"
	"time"

	"scranton-branch-herdr/internal/cost"
	"scranton-branch-herdr/internal/hive"
)

var testCmdRe = regexp.MustCompile(`(?i)\b(go test|(npm|pnpm|yarn|bun)( run)? test\S*|npx (jest|vitest|playwright)|pytest|jest|vitest|playwright test|cargo (nextest|test)|make (\S+ )*(test|check)\S*|mvn .*\b(test|verify)|gradlew? .*\btest|rspec|phpunit|tox|ctest|dotnet test|mix test|unittest)\b`)

// JobLabel names a command in a few words: "tests" for a test run.
func JobLabel(cmd string) string {
	cmd = hive.Clean(strings.Join(strings.Fields(cmd), " "), 200)
	if testCmdRe.MatchString(cmd) {
		return "tests"
	}
	if r := []rune(cmd); len(r) > 40 {
		cmd = string(r[:39]) + "…"
	}
	return cmd
}

// StateReason is why name is in its state ("" when it works, is offline, or
// has nothing to wait for). status is herdr's.
func StateReason(h *hive.Hive, name, status string, now time.Time) string {
	if status == "" || status == "offline" {
		return ""
	}
	if _, crashed := Crashed(h, name); crashed {
		return "its CLI keeps exiting: Enter in its pane"
	}
	if slices.ContainsFunc(WaitingAsks(h), func(r PermAskReq) bool { return r.Agent == name }) {
		return "waiting for you: a permission"
	}
	idle := status == "idle" || status == "done"
	if status != "working" && status != "starting" && HumanHalted(h, name) {
		return "you halted it"
	}
	if s := cost.LoadState(h, name); s.Halted {
		return "the cost breaker halted it"
	} else if s.LimitedAt(now) && status != "working" {
		return "usage limit until " + untilText(s.Limited.Until, now)
	}
	if h.AutoPaused(name) {
		return "paused"
	}
	if status == "blocked" {
		return "waiting for you: a question in its pane"
	}
	if !idle {
		return ""
	}
	if w := h.CountMail(name, h.Pending(name)).WaitingFor; w != "" {
		return "waiting for " + strings.TrimPrefix(strings.TrimPrefix(w, "waiting for "), "for ")
	}
	if t := h.LastTurn(name); t.Background > 0 && now.Sub(t.Ended) < hive.HoldMax {
		if t.What != "" {
			return "waiting for " + JobLabel(t.What)
		}
		return "waiting for a background job"
	}
	if slices.ContainsFunc(PendingHires(h), func(p PendingHire) bool { return p.From == name }) {
		return "waiting for you: a hire request"
	}
	var on []string
	for _, r := range h.ReadFloor().Open {
		if r.From != name || r.Owner == name {
			continue
		}
		who := hive.Clean(r.Owner, 32)
		if who == "human" {
			who = "you"
		}
		if !slices.Contains(on, who) {
			on = append(on, who)
		}
	}
	if slices.Contains(on, "you") {
		return "waiting for you"
	}
	if len(on) > 3 {
		on = append(on[:3], "others")
	}
	if len(on) > 0 {
		return "waiting for " + strings.Join(on, ", ")
	}
	if DraftWaiting(h, name) {
		return "your unsent text is on its line"
	}
	return ""
}

// untilText is a time of today, or with its day.
func untilText(t, now time.Time) string {
	t, now = t.Local(), now.Local()
	if t.YearDay() == now.YearDay() && t.Year() == now.Year() {
		return t.Format("15:04")
	}
	return t.Format("Mon 15:04")
}
