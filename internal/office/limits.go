package office

// Provider usage limits and the breaker, seen from the router: an agent
// that hit its plan's limit (or a 429 / overload) does not run what is
// typed at it, and a halted agent must not be driven on. So before any
// automatic text (an inbox nudge, a stall ping) goes to an idle agent, the
// router checks it: its transcript (new API error records) and the last
// lines of its pane (herdr pane.read). A limited agent is skipped until its
// reset time; a short-lived sleeper (`sb limits wake`, one per office,
// flock) runs a router pass after the reset, which re-checks the pane and
// delivers what waited. The human's own chat still goes to a limited agent
// (as in the original app), not to a halted one.

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"scranton-branch-herdr/internal/cost"
	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
)

// PaneTail is the last lines of a pane's visible screen (herdr pane.read).
func PaneTail(c *herdr.Client, pane string, lines int) (string, error) {
	var r struct {
		Read struct {
			Text string `json:"text"`
		} `json:"read"`
	}
	err := c.CallTimeout("pane.read", map[string]any{"pane_id": pane, "source": "visible", "lines": lines, "strip_ansi": true}, &r, 3*time.Second)
	return r.Read.Text, err
}

// paneTail is PaneTail, a variable for tests.
var paneTail = PaneTail

// limitTailLines is how much of the bottom of the screen is checked.
const limitTailLines = 12

// HoldAuto reports whether the office must not type automatic text into
// this idle agent now: it is halted, or limited by its provider. It also
// detects a new limit (transcript, then pane) and lifts a past one whose
// notice left the screen. Run by the router only when it has something to
// deliver, so the pane is not read on every pass.
func HoldAuto(c *herdr.Client, h *hive.Hive, name string, a herdr.Agent, now time.Time) bool {
	if h.AutoPaused(name) {
		return true // the human paused it, or the whole office (pause.go)
	}
	// The human switched accounts: the old account's limits are lifted
	// first, then the pane says whether this one is limited too.
	cost.CheckAccounts(h, now)
	s := cost.Refresh(h, name, now)
	if s.Halted {
		return true
	}
	if s.LimitedAt(now) {
		ScheduleLimitWake(h, HireBin)
		return true
	}
	text, err := paneTail(c, a.PaneID, limitTailLines)
	if err != nil {
		return false // could not check: deliver as usual
	}
	hit := cost.FindLimit(text, now)
	if hit != nil && !hit.Reset.IsZero() && !hit.Reset.After(now) {
		hit = nil // an old notice: its reset time has passed
	}
	if s.DismissedHit(hit, now) {
		hit = nil // the notice the human (or an account switch) cleared
	}
	if hit == nil {
		if s.Limited != nil {
			cost.ClearLimited(h, name, "notice gone after the reset time")
			notifyResumed(c, name)
		}
		return false
	}
	// New, or still on screen after a guessed wait: (re)mark it.
	cost.SetLimited(h, name, hit, "pane", now)
	ScheduleLimitWake(h, HireBin)
	return true
}

func notifyResumed(c *herdr.Client, name string) {
	if c != nil {
		Announce(c, NoticeDone, name+": usage limit over", "Office nudges to it resume.")
	}
}

// Paused: the agent is halted or limited now (for the stall check, which
// must not ping it).
func Paused(h *hive.Hive, name string, now time.Time) bool {
	return h.AutoPaused(name) || cost.LoadState(h, name).Paused(now)
}

// Halted: the breaker halted the agent (the human's chat waits too).
func Halted(h *hive.Hive, name string) bool { return cost.LoadState(h, name).Halted }

// workingGrace: how long after a limit is seen herdr's "working" state is
// not taken as the agent running again.
const workingGrace = 30 * time.Second

// routeTokens is the router's per-agent step: an agent seen working again
// is no longer limited, a sandboxed Codex or Gemini gets its spend counted,
// and the sidebar gets $sb_cost and $sb_limit.
func routeTokens(h *hive.Hive, name string, a herdr.Agent, now time.Time) map[string]any {
	cost.CheckAccounts(h, now) // within a router pass: what waited goes out in it
	cost.Sweep(h, name, now)
	if a.Status == "working" {
		// herdr's state lags the screen: right after the stop (the Stop
		// hook's own router pass) it still says working. Only a later
		// "working" means the agent runs again.
		if s := cost.LoadState(h, name); s.Limited != nil && now.Sub(s.Limited.Since) > workingGrace {
			cost.ClearLimited(h, name, "working again")
		}
	}
	return SidebarTokens(h, name, now)
}

// SidebarTokens are the $sb_cost and $sb_limit sidebar tokens of an agent
// (nil clears a token).
func SidebarTokens(h *hive.Hive, name string, now time.Time) map[string]any {
	s := cost.LoadState(h, name)
	tok := map[string]any{"sb_cost": nil, "sb_limit": nil}
	if s.Day == cost.Day(now) && s.USD > 0 {
		tok["sb_cost"] = fmtUSD(s.USD)
	}
	if l := limitLabel(s, now); l != "" {
		tok["sb_limit"] = l
	} else if h.AutoPaused(name) {
		tok["sb_limit"] = "paused"
	}
	return tok
}

func fmtUSD(v float64) string {
	if v < 10 {
		return fmt.Sprintf("$%.2f", v)
	}
	return fmt.Sprintf("$%.0f", v)
}

func limitLabel(s cost.State, now time.Time) string {
	switch {
	case s.Halted:
		return "halted"
	case s.LimitedAt(now):
		return "limited→" + s.Limited.Until.Local().Format("15:04")
	}
	return ""
}

// CostInfo is one agent's spend and limit state for Office: manage.
type CostInfo struct {
	Today float64 // USD today
	Total float64 // USD every day
	// Cell is the text of the COST column: "$0.42", "$0.42 halted",
	// "$1.10 limited→15:00", or "" when the agent has spent nothing.
	Cell string
	// State is "halted", "limited" or "".
	State  string
	Until  time.Time // limited: until when
	Reason string    // halted: why; limited: the notice
	// Trip: the signal breaker's step in force ("steer: error storm: …"),
	// "" when no signal holds (cost/signals.go); Trips: its last steps.
	Trip  string
	Trips []cost.Trip
}

// ManageCost is the COST column of Office: manage, for every agent of the
// office: one small file read per agent, no database.
func ManageCost(h *hive.Hive, now time.Time) map[string]CostInfo {
	if len(cost.CheckAccounts(h, now)) > 0 {
		kickRoute(h) // the mail held for the old account's limit goes out
	}
	out := map[string]CostInfo{}
	day := cost.Day(now)
	for _, n := range h.Members() {
		s := cost.LoadState(h, n)
		var ci CostInfo
		if s.Day == day {
			ci.Today = s.USD
		}
		ci.Total = s.TotalUSD
		if ci.Today > 0 || ci.Total > 0 {
			ci.Cell = fmtUSD(ci.Today)
		}
		switch {
		case s.Halted:
			ci.State, ci.Reason = "halted", s.Reason
		case s.LimitedAt(now):
			ci.State, ci.Until, ci.Reason = "limited", s.Limited.Until, s.Limited.Text
		}
		if t := s.LastTrip(); t != nil {
			ci.Trip = t.Action + ": " + t.Why
		}
		ci.Trips = s.Trips
		if l := limitLabel(s, now); l != "" {
			ci.Cell = strings.TrimSpace(ci.Cell + " " + l)
		}
		out[n] = ci
	}
	return out
}

// ScheduleLimitWake starts `sb limits wake` (one per office, flock) to run
// a router pass once the earliest limit resets.
func ScheduleLimitWake(h *hive.Hive, bin string) {
	if bin == "" || limitWakeRunning(h) {
		return
	}
	cmd := exec.Command(bin, "limits", "wake")
	cmd.Env = append(os.Environ(), "SB_HIVE="+h.Root)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if cmd.Start() == nil {
		_ = cmd.Process.Release()
	}
}

// kickRoute runs a router pass in its own process (`sb route` for this
// office), for a caller outside one.
func kickRoute(h *hive.Hive) {
	if HireBin == "" {
		return
	}
	cmd := exec.Command(HireBin, "route")
	cmd.Env = append(os.Environ(), "SB_HIVE="+h.Root)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if cmd.Start() == nil {
		_ = cmd.Process.Release()
	}
}

// ClearLimits is `sb limits clear`, the dashboard's and the limits-clear
// action's "I switched account / the limit is over": it lifts the limits
// of names (their notices still on screen do not count again) and, for
// each of providers, forgets its usage windows until new ones are seen.
// Then a router pass delivers what waited. Returns how many were lifted.
func ClearLimits(c *herdr.Client, h *hive.Hive, names, providers []string, now time.Time) int {
	n := 0
	for _, a := range names {
		if cost.ClearLimit(h, a, "manual", true, now) {
			n++
		}
	}
	for _, p := range providers {
		cost.ForgetWindows(h, p, now)
		h.Log(map[string]any{"kind": "windows-cleared", "provider": p})
	}
	if c != nil {
		_, _ = RouteAndWake(c, h)
	}
	return n
}

// LimitedBy are the agents of a provider ("" every agent) that have a
// limit, as of now or past.
func LimitedBy(h *hive.Hive, provider string) []string {
	var out []string
	for _, n := range h.Members() {
		if provider != "" && cost.ProviderOf(h, n) != provider {
			continue
		}
		if cost.LoadState(h, n).Limited != nil {
			out = append(out, n)
		}
	}
	return out
}

// accountPoll: how often `sb limits wake` looks for an account switch
// while it waits for a reset. A variable for tests.
var accountPoll = 30 * time.Second

// nextReset is the earliest future reset among limited agents (zero: none).
func nextReset(h *hive.Hive, now time.Time) time.Time {
	var ts []time.Time
	for _, n := range h.Members() {
		if s := cost.LoadState(h, n); s.LimitedAt(now) && !s.Halted {
			ts = append(ts, s.Limited.Until)
		}
	}
	if len(ts) == 0 {
		return time.Time{}
	}
	sort.Slice(ts, func(i, j int) bool { return ts[i].Before(ts[j]) })
	return ts[0]
}

func limitLockPath(h *hive.Hive) string { return filepath.Join(h.Root, ".limits.lock") }

// limitWakeRunning: does a `sb limits wake` hold the office's lock?
func limitWakeRunning(h *hive.Hive) bool {
	f, err := os.OpenFile(limitLockPath(h), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return false
	}
	defer f.Close()
	if syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		return true
	}
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	return false
}

// RecheckLimits looks again at every live agent whose limit has run out:
// a notice gone from its pane lifts the limit (a toast says nudges resume),
// one still there pauses it again.
func RecheckLimits(c *herdr.Client, h *hive.Hive, now time.Time) {
	live, err := LiveAgents(c, h)
	if err != nil {
		return
	}
	for n, a := range live {
		if s := cost.LoadState(h, n); s.Limited != nil && !s.LimitedAt(now) && !s.Halted {
			HoldAuto(c, h, n, a, now)
		}
	}
}

// RunLimitWake is `sb limits wake`: hold the office's lock, sleep until the
// next reset, re-check the limited agents and run a router pass (which
// delivers what waited), repeat while agents are limited. At most maxLife.
func RunLimitWake(c *herdr.Client, h *hive.Hive, maxLife time.Duration) {
	f, err := os.OpenFile(limitLockPath(h), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	if syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		return // another one waits
	}
	end := time.Now().Add(maxLife)
	for {
		next := nextReset(h, time.Now())
		if next.IsZero() || next.After(end) {
			return
		}
		// Wake for the reset, or earlier to see whether the human
		// switched accounts (which lifts the old account's limits).
		time.Sleep(min(time.Until(next)+5*time.Second, accountPoll))
		if len(cost.CheckAccounts(h, time.Now())) > 0 {
			_, _ = RouteAndWake(c, h)
			continue
		}
		if time.Now().After(next) {
			RecheckLimits(c, h, time.Now())
			_, _ = RouteAndWake(c, h)
		}
	}
}
