package office

// Usage-window alerts: a toast the first time a plan's 5-hour or weekly
// window (internal/cost/ratelimits.go) crosses one of the office's levels
// (Office.UsageAlerts, default 80 and 95 percent). Once per level per
// window: a window that reset (its reset time moved on) starts over. The
// router pass looks at most once a minute.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"scranton-branch-herdr/internal/cost"
	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
)

// usageAlertEvery: how often a router pass reads the windows.
var usageAlertEvery = time.Minute

// usageSeen is one window's last alert.
type usageSeen struct {
	Reset time.Time `json:"reset"` // the window it was for
	Level int       `json:"level"` // the highest level shown
}

type usageAlertState struct {
	Checked time.Time            `json:"checked"`
	Seen    map[string]usageSeen `json:"seen"`
}

func usageAlertPath(h *hive.Hive) string { return filepath.Join(h.Root, ".cost", "usage-alerts.json") }

// usageWindows names a provider's windows.
func usageWindows(r cost.RateLimits) []struct {
	key, label string
	w          *cost.Window
} {
	return []struct {
		key, label string
		w          *cost.Window
	}{{"5h", "5-hour", r.FiveHour}, {"week", "weekly", r.Week}, {"opus", "weekly Opus", r.Opus}, {"sonnet", "weekly Sonnet", r.Sonnet}}
}

// usageAlerts are the toasts due now, and the state after them. A window
// counts as new when its reset time moved by more than a quarter of its
// length (Codex's reset is computed and wobbles by seconds).
func usageAlerts(st usageAlertState, rls []cost.RateLimits, levels []int, now time.Time) ([][2]string, usageAlertState) {
	if st.Seen == nil {
		st.Seen = map[string]usageSeen{}
	}
	var out [][2]string
	for _, r := range rls {
		for _, win := range usageWindows(r) {
			if win.w == nil {
				continue
			}
			w, _ := win.w.Current(now)
			key := r.Provider + "/" + win.key
			seen := st.Seen[key]
			slack := time.Duration(max(w.Minutes, 60)) * time.Minute / 4
			if d := w.ResetsAt.Sub(seen.Reset); w.ResetsAt.IsZero() != seen.Reset.IsZero() || d > slack || d < -slack {
				seen = usageSeen{Reset: w.ResetsAt}
			}
			top := 0
			for _, l := range levels {
				if w.Pct >= float64(l) {
					top = l
				}
			}
			if top > seen.Level {
				body := "resets in " + cost.UntilReset(w.ResetsAt, now)
				if w.ResetsAt.IsZero() {
					body = "reset time unknown"
				}
				if r.Agent != "" {
					body += " · seen by " + hive.Clean(r.Agent, 32)
				}
				out = append(out, [2]string{fmt.Sprintf("%s %s window at %.0f%%", providerName(r.Provider), win.label, w.Pct), body})
				seen.Level = top
			}
			st.Seen[key] = seen
		}
	}
	return out, st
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

// UsageAlerts shows the toasts due (at most once a minute per office).
func UsageAlerts(c *herdr.Client, h *hive.Hive, now time.Time) {
	levels := h.Office().UsageAlertLevels()
	if len(levels) == 0 {
		return
	}
	var st usageAlertState
	if b, err := os.ReadFile(usageAlertPath(h)); err == nil {
		_ = json.Unmarshal(b, &st)
	}
	if now.Sub(st.Checked) < usageAlertEvery && !st.Checked.After(now) {
		return
	}
	toasts, st := usageAlerts(st, cost.AllRateLimits(h, h.Members()), levels, now)
	st.Checked = now
	_ = os.MkdirAll(filepath.Dir(usageAlertPath(h)), 0o755)
	if hive.WriteJSONAtomic(usageAlertPath(h), st) != nil {
		return // no state to dedupe with: no toast either
	}
	for _, t := range toasts {
		h.Log(map[string]any{"kind": "usage-alert", "title": t[0]})
		if c != nil {
			_ = c.Call("notification.show", map[string]any{"title": t[0], "body": t[1], "sound": "request"}, nil)
		}
	}
}
