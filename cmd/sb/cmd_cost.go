package main

// sb cost and sb limits: the spend ledger, the breaker and provider usage
// limits (internal/cost, internal/office/limits.go). Registered from init,
// so no other command file changes.

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"scranton-branch-herdr/internal/cost"
	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

func init() {
	register("cost", "spend per agent, from the Claude, Codex and Gemini session files: sb cost [--today] [--office] [--json]", cmdCost)
	register("limits", "breaker and usage limits: list | reset <agent>|--all | clear [agent|--provider P|--all] | set <key> <value> | wake", cmdLimits)
	cost.Notify = func(title, body string) { office.Announce(herdr.New(), office.NoticeLimit, title, body) }
}

func cmdCost(args []string) error {
	fs := flag.NewFlagSet("cost", flag.ContinueOnError)
	today := fs.Bool("today", false, "today only (local day)")
	offices := fs.Bool("office", false, "one line per office of this herdr session")
	asJSON := fs.Bool("json", false, "JSON output")
	if err := fs.Parse(args); err != nil {
		return err
	}
	day := ""
	if *today {
		day = cost.Day(time.Now())
	}
	if *offices {
		return costOffices(day, *asJSON)
	}
	_, h, err := openHive()
	if err != nil {
		return err
	}
	st, err := cost.OpenStore(h.Root)
	if err != nil {
		return err
	}
	defer st.Close()
	rows, err := st.ByAgent(day)
	if err != nil {
		return err
	}
	if *asJSON {
		if rows == nil {
			rows = []cost.Row{}
		}
		return json.NewEncoder(os.Stdout).Encode(rows)
	}
	scope := "all time"
	if day != "" {
		scope = "today (" + day + ")"
	}
	fmt.Printf("Office %s · %s\n", hive.Clean(h.Name(), 32), scope)
	fmt.Printf("%-14s %10s %12s %12s %14s %12s  %s\n", "AGENT", "USD", "INPUT", "OUTPUT", "CACHE READ", "CACHE WRITE", "MODELS")
	var total float64
	var tu cost.Usage
	var unpriced []string
	for _, r := range rows {
		fmt.Printf("%-14s %10s %12d %12d %14d %12d  %s\n", hive.Clean(r.Agent, 14), fmt.Sprintf("$%.4f", r.USD),
			r.Usage.Input, r.Usage.Output, r.Usage.CacheRead, r.Usage.CacheWrite, hive.Clean(strings.Join(r.Models, ","), 60))
		total += r.USD
		tu.Add(r.Usage)
		for _, m := range r.Unpriced {
			if !slices.Contains(unpriced, m) {
				unpriced = append(unpriced, m)
			}
		}
	}
	fmt.Printf("%-14s %10s %12d %12d %14d %12d\n", "total", fmt.Sprintf("$%.4f", total), tu.Input, tu.Output, tu.CacheRead, tu.CacheWrite)
	if len(unpriced) > 0 {
		fmt.Printf("\nno known price, counted as $0: %s (add rules to %s)\n", hive.Clean(strings.Join(unpriced, ", "), 200), filepath.Join(h.Root, "pricing.json"))
	}
	if c := h.Office().Caps; c.CostCapUSD > 0 || c.OfficeCapUSD > 0 || c.TokenCap > 0 {
		fmt.Printf("\ncaps per day: agent $%.2f · office $%.2f · agent tokens %d (0 = off)\n", c.CostCapUSD, c.OfficeCapUSD, c.TokenCap)
	}
	return nil
}

func costOffices(day string, asJSON bool) error {
	c := herdr.New()
	type line struct {
		Office string  `json:"office"`
		USD    float64 `json:"usd"`
	}
	var out []line
	for _, o := range hive.ListOffices(office.Session(c)) {
		if _, err := os.Stat(cost.DBPath(o.Root)); err != nil {
			out = append(out, line{Office: o.Name})
			continue
		}
		st, err := cost.OpenStore(o.Root)
		if err != nil {
			return err
		}
		out = append(out, line{Office: o.Name, USD: st.Office(day)})
		st.Close()
	}
	if asJSON {
		return json.NewEncoder(os.Stdout).Encode(out)
	}
	fmt.Printf("%-24s %12s\n", "OFFICE", "USD")
	for _, l := range out {
		fmt.Printf("%-24s %12s\n", hive.Clean(l.Office, 24), fmt.Sprintf("$%.4f", l.USD))
	}
	return nil
}

// capKeys are the office.json keys `sb limits set` edits.
var capKeys = []string{"cost_cap_usd", "office_cap_usd", "token_cap", "cap_warn_pct", "runaway_repeat", "runaway_tool_calls", "limit_wait_secs",
	"error_storm", "error_window_secs", "token_velocity_per_min", "no_progress_mins", "breaker_ladder", "ladder_step_secs"}

func cmdLimits(args []string) error {
	sub := "list"
	if len(args) > 0 {
		sub = args[0]
	}
	c, h, err := openHive()
	if err != nil {
		return err
	}
	now := time.Now()
	switch sub {
	case "list", "ls":
		caps := h.Office().Caps
		if h.OfficeBroken() {
			fmt.Printf("warning: %s is not valid JSON: the last good settings apply until you fix it\n", filepath.Join(h.Root, "office.json"))
		}
		fmt.Printf("caps (office.json; 0 = off): cost_cap_usd=%g office_cap_usd=%g token_cap=%d cap_warn_pct=%d runaway_repeat=%d runaway_tool_calls=%d limit_wait_secs=%d\n\n",
			caps.CostCapUSD, caps.OfficeCapUSD, caps.TokenCap, caps.CapWarnPct, caps.RunawayRepeat, caps.RunawayToolCalls, caps.LimitWaitSecs)
		sc := cost.Signals(caps)
		fmt.Printf("signals: error_storm=%d in %s, token_velocity_per_min=%d (0 = off), no_progress_mins=%d (0 = off), breaker_ladder=%s, ladder_step_secs=%d\n\n",
			sc.ErrorStorm, sc.ErrorWindow, sc.Velocity, int(sc.NoProgress.Minutes()), map[int]string{2: "steer", 3: "halt", 4: "stop"}[sc.Top], int(sc.Step.Seconds()))
		info := office.ManageCost(h, now)
		names := make([]string, 0, len(info))
		for n := range info {
			names = append(names, n)
		}
		sort.Strings(names)
		fmt.Printf("%-14s %10s %10s  %s\n", "AGENT", "TODAY", "TOTAL", "STATE")
		for _, n := range names {
			ci := info[n]
			state := "ok"
			switch ci.State {
			case "halted":
				state = "halted: " + hive.Clean(ci.Reason, 100)
			case "limited":
				state = "limited until " + ci.Until.Local().Format("Jan 2 15:04") + ": " + hive.Clean(ci.Reason, 80)
			}
			if ci.Trip != "" {
				state += " · breaker " + hive.Clean(ci.Trip, 120)
			}
			fmt.Printf("%-14s %10s %10s  %s\n", n, fmt.Sprintf("$%.2f", ci.Today), fmt.Sprintf("$%.2f", ci.Total), state)
		}
		var trips []string
		for _, n := range names {
			for _, t := range info[n].Trips {
				trips = append(trips, t.At.Local().Format("Jan 2 15:04")+"  "+fmt.Sprintf("%-14s %-6s %s", n, t.Action, hive.Clean(t.Why, 120)))
			}
		}
		if len(trips) > 0 {
			sort.Strings(trips)
			fmt.Println("\nbreaker trips (last 20 per agent):")
			for _, l := range trips[max(0, len(trips)-30):] {
				fmt.Println("  " + l)
			}
		}
		return nil
	case "reset":
		if len(args) < 2 {
			return errors.New("usage: sb limits reset <agent>|--all")
		}
		names := args[1:]
		if args[1] == "--all" {
			names = h.Members()
		}
		for _, n := range names {
			if _, err := h.Role(n); err != nil {
				return fmt.Errorf("%s: not an agent of this office", n)
			}
			cost.Reset(h, n, now)
			fmt.Printf("%s: breaker reset, limit cleared, fresh allowance for today\n", n)
		}
		_, _ = office.RouteAndWake(c, h)
		return nil
	case "set":
		if len(args) != 3 {
			return fmt.Errorf("usage: sb limits set <key> <value>; keys: %s", strings.Join(capKeys, ", "))
		}
		return setCap(h, args[1], args[2])
	case "clear":
		msg, err := clearLimits(c, h, args[1:], now)
		if err != nil {
			return err
		}
		fmt.Println(msg)
		return nil
	case "wake":
		office.RunLimitWake(c, h, 12*time.Hour)
		return nil
	}
	return fmt.Errorf("unknown: sb limits %s (list | reset <agent>|--all | clear [agent|--provider P|--all] | set <key> <value>)", sub)
}

// clearLimits is `sb limits clear [agent|--provider P|--all]` (no
// argument: --all), "I switched account / the limit is over": the provider
// limits are lifted (the breaker is not), and with --provider or --all the
// usage windows are forgotten until new ones are seen. Then a router pass
// delivers the mail that waited.
func clearLimits(c *herdr.Client, h *hive.Hive, args []string, now time.Time) (string, error) {
	var names, provs []string
	switch {
	case len(args) == 0 || (len(args) == 1 && args[0] == "--all"):
		names, provs = office.LimitedBy(h, ""), []string{"claude", "codex", "gemini"}
	case len(args) == 2 && args[0] == "--provider":
		p := strings.ToLower(args[1])
		if !slices.Contains([]string{"claude", "codex", "gemini"}, p) {
			return "", fmt.Errorf("--provider: claude, codex or gemini, not %q", args[1])
		}
		names, provs = office.LimitedBy(h, p), []string{p}
	case len(args) == 1 && !strings.HasPrefix(args[0], "-"):
		if _, err := h.Role(args[0]); err != nil {
			return "", fmt.Errorf("%s: not an agent of this office", args[0])
		}
		names = []string{args[0]}
	default:
		return "", errors.New("usage: sb limits clear [agent|--provider claude|codex|gemini|--all]")
	}
	n := office.ClearLimits(c, h, names, provs, now)
	msg := fmt.Sprintf("%d usage limit(s) cleared", n)
	if len(provs) > 0 {
		msg += "; usage windows of " + strings.Join(provs, ", ") + " forgotten until new ones are seen"
	}
	return msg, nil
}

func setCap(h *hive.Hive, key, val string) error {
	if key == "breaker_ladder" {
		switch val {
		case "steer", "halt", "stop":
		default:
			return fmt.Errorf("breaker_ladder: steer (warn, then a note), halt (then halt) or stop (then close its pane)")
		}
		err := h.UpdateOffice(func(o *hive.Office) { o.BreakerLadder = val })
		if err == nil {
			fmt.Printf("%s = %s\n", key, val)
		}
		return err
	}
	f, err := strconv.ParseFloat(val, 64)
	if err != nil {
		return fmt.Errorf("%s: %q is not a number", key, val)
	}
	i := int(f)
	var bad error
	err = h.UpdateOffice(func(o *hive.Office) {
		switch key {
		case "cost_cap_usd":
			o.CostCapUSD = f
		case "office_cap_usd":
			o.OfficeCapUSD = f
		case "token_cap":
			o.TokenCap = int64(f)
		case "cap_warn_pct":
			o.CapWarnPct = i
		case "runaway_repeat":
			o.RunawayRepeat = i
		case "runaway_tool_calls":
			o.RunawayToolCalls = i
		case "limit_wait_secs":
			o.LimitWaitSecs = i
		case "error_storm":
			o.ErrorStorm = i
		case "error_window_secs":
			o.ErrorWindowSecs = i
		case "token_velocity_per_min":
			o.TokenVelocity = int64(f)
		case "no_progress_mins":
			o.NoProgressMins = i
		case "ladder_step_secs":
			o.LadderStepSecs = i
		default:
			bad = fmt.Errorf("unknown key %q; keys: %s", key, strings.Join(capKeys, ", "))
		}
	})
	if bad != nil {
		return bad
	}
	if err == nil {
		fmt.Printf("%s = %s\n", key, val)
	}
	return err
}
