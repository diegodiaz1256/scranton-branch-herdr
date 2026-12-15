package main

// sb statusline: a Claude agent's status line (settings.json statusLine,
// written by internal/office). Claude Code runs it with a JSON payload on
// stdin whose rate_limits are the plan's 5-hour and weekly windows; they are
// saved office-wide for the Cost / Limits view, and one short line is
// printed back. It never fails: a status line that errors only blanks.

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"scranton-branch-herdr/internal/cost"
	"scranton-branch-herdr/internal/hive"
)

func init() {
	register("statusline", "a Claude agent's status line: saves its plan usage windows (payload on stdin)", cmdStatusLine)
}

func cmdStatusLine(args []string) error {
	fmt.Println(statusLine(os.Stdin, os.Getenv("SB_HIVE"), os.Getenv("SB_AGENT"), time.Now()))
	return nil
}

// statusLine reads the payload, saves its windows in the office at root
// (when there is one) and returns the line to show.
func statusLine(r io.Reader, root, agent string, now time.Time) string {
	var p struct {
		Model struct {
			ID      string `json:"id"`
			Display string `json:"display_name"`
		} `json:"model"`
		RateLimits any `json:"rate_limits"`
	}
	b, _ := io.ReadAll(io.LimitReader(r, 1<<20))
	_ = json.Unmarshal(b, &p)
	model := hive.Clean(orDefaultStr(p.Model.Display, p.Model.ID), 40)
	rl := cost.ParseClaudeRateLimits(p.RateLimits, now)
	if rl != nil {
		rl.Agent, rl.Model = agent, model
		if st, err := os.Stat(root); root != "" && err == nil && st.IsDir() {
			_ = cost.SaveRateLimits(&hive.Hive{Root: root}, rl)
		}
	}
	return statusText(model, rl, now)
}

// statusText is "model · 5h 42% · week 61%".
func statusText(model string, rl *cost.RateLimits, now time.Time) string {
	parts := []string{}
	if model != "" {
		parts = append(parts, model)
	}
	if rl != nil {
		for _, w := range []struct {
			label string
			w     *cost.Window
		}{{"5h", rl.FiveHour}, {"week", rl.Week}} {
			if w.w == nil {
				continue
			}
			c, _ := w.w.Current(now)
			parts = append(parts, fmt.Sprintf("%s %.0f%%", w.label, c.Pct))
		}
	}
	if len(parts) == 0 {
		return "sb"
	}
	return strings.Join(parts, " · ")
}
