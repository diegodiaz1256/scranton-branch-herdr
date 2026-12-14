package main

import (
	"errors"
	"flag"
	"fmt"
	"strconv"
	"strings"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

func init() {
	register("pause", "pause the whole office (no nudges, schedules or temps; your chat still goes through) or one agent: pause [agent]", func(a []string) error { return cmdPause(a, true) })
	register("resume", "resume the office, or one agent: resume [agent]", func(a []string) error { return cmdPause(a, false) })
	register("gate", "refuse one tool to an agent: gate <agent> [<tool> [off]]", cmdGate)
	register("temp", "agents for one job: list | hire \"<job>\" | archive <name> | max <n> | quota <agent> <n> | idle <min> | cap <tokens>", cmdTemp)
	register("task", "task cards and requests: list | cancel <id> [reason] | supersede <id> \"<new instructions>\" | reopen <id>", cmdTask)
}

// setOfficePause pauses or resumes the office and says what that means.
func setOfficePause(h *hive.Hive, on bool) (string, error) {
	changed, err := h.SetOfficePaused(on)
	if err != nil {
		return "", err
	}
	if changed {
		h.Log(map[string]any{"kind": map[bool]string{true: "office-pause", false: "office-resume"}[on], "by": "human"})
	}
	if on {
		return "office " + h.Name() + " is paused: running turns end, nothing starts by itself; what you type still goes through", nil
	}
	msg := "office " + h.Name() + " is running"
	var held []string
	for _, n := range h.Members() {
		if h.AgentPaused(n) || office.HumanHalted(h, n) || office.Halted(h, n) {
			held = append(held, n)
		}
	}
	if len(held) > 0 {
		msg += " (still held on their own: " + strings.Join(held, ", ") + ")"
	}
	return msg, nil
}

func setAgentPause(h *hive.Hive, n string, on bool) (string, error) {
	if _, err := h.Role(n); err != nil {
		return "", fmt.Errorf("%s is not a hive agent", n)
	}
	if _, err := h.SetAgentPaused(n, on); err != nil {
		return "", err
	}
	h.Log(map[string]any{"kind": map[bool]string{true: "pause", false: "resume"}[on], "agent": n, "by": "human"})
	if on {
		return n + " is paused: no tool runs and no mail wakes it until sb resume " + n, nil
	}
	return n + " is resumed", nil
}

func cmdPause(args []string, on bool) error {
	if len(args) > 1 {
		return errors.New("usage: sb pause|resume [agent]")
	}
	c, h, err := openHive()
	if err != nil {
		return err
	}
	var msg string
	if len(args) == 0 {
		msg, err = setOfficePause(h, on)
	} else {
		msg, err = setAgentPause(h, args[0], on)
	}
	if err != nil {
		return err
	}
	_, _ = office.RouteAndWake(c, h) // a resume delivers what waited
	fmt.Println(msg)
	return nil
}

func cmdGate(args []string) error {
	if len(args) < 1 || len(args) > 3 {
		return errors.New("usage: sb gate <agent> [<tool> [off]]")
	}
	_, h, err := openHive()
	if err != nil {
		return err
	}
	if _, err := h.Role(args[0]); err != nil {
		return fmt.Errorf("%s is not a hive agent", args[0])
	}
	if len(args) > 1 {
		if err := h.GateTool(args[0], args[1], len(args) == 2 || args[2] != "off"); err != nil {
			return err
		}
		h.Log(map[string]any{"kind": "gate", "agent": args[0], "tools": h.Gates(args[0]), "by": "human"})
	}
	fmt.Printf("%s: gated tools: %s\n", args[0], orDefaultStr(strings.Join(h.Gates(args[0]), ", "), "none"))
	return nil
}

func cmdTemp(args []string) error {
	sub := "list"
	if len(args) > 0 {
		sub, args = args[0], args[1:]
	}
	c, h, err := openHive()
	if err != nil {
		return err
	}
	number := func(i int) (int, error) {
		if len(args) != i+1 {
			return 0, errors.New("usage: sb temp max <n> | quota <agent> <n> | idle <minutes> | cap <tokens>")
		}
		n, err := strconv.Atoi(args[i])
		if err != nil || n < 0 {
			return 0, fmt.Errorf("%q is not a number", args[i])
		}
		return n, nil
	}
	switch sub {
	case "list", "ls":
		off := h.Office()
		ts := office.Temps(h)
		for _, t := range ts {
			fmt.Printf("%-28s for %-12s since %s  %s\n", t.Name, t.Boss, t.SpawnedAt.Local().Format("15:04"), hive.Clean(t.Title, 60))
		}
		fmt.Printf("%d of %d temps at once", len(ts), off.TempsAtOnce())
		for a, n := range off.TempQuota {
			if n > 0 {
				fmt.Printf(" · %s may have %d", a, off.QuotaOf(a))
			}
		}
		fmt.Println()
		return nil
	case "hire":
		fs := flag.NewFlagSet("temp hire", flag.ContinueOnError)
		var job office.TempJob
		fs.StringVar(&job.Name, "name", "", "title of the job")
		fs.StringVar(&job.Kind, "kind", "", "engine (default claude)")
		fs.StringVar(&job.Model, "model", "", "model")
		fs.StringVar(&job.Cwd, "cwd", "", "folder (default: the office's project)")
		fs.StringVar(&job.CloneOf, "like", "", "a one-job copy of this agent")
		fs.Int64Var(&job.TokenCap, "cap", 0, "token cap")
		noWt := fs.Bool("no-worktree", false, "work in the folder itself, not in its own git worktree")
		words, err := parseMixed(fs, args)
		if err != nil {
			return err
		}
		if job.Cwd != "" {
			job.Cwd = expandPath(job.Cwd, "")
		}
		job.Objective = strings.Join(words, " ")
		if *noWt {
			f := false
			job.Isolate = &f
		}
		res, err := office.StartTemp(c, h, "", job, "human", "", sbBin())
		if err != nil {
			return err
		}
		_, _ = office.RouteAndWake(c, h)
		fmt.Printf("%s started: pane %s, sandbox %s; its done comes to your inbox (sb inbox human)\n", res.Name, res.Pane, res.Sandbox)
		return nil
	case "archive":
		if len(args) != 1 || office.LoadTemp(h, args[0]) == nil {
			return errors.New("usage: sb temp archive <name of a temp> (sb temp list)")
		}
		dst, err := office.Fire(c, h, args[0])
		if err != nil {
			return err
		}
		fmt.Println(args[0], "archived in", dst)
		return nil
	case "max":
		n, err := number(0)
		if err != nil || n < 1 || n > hive.MaxTempsAtOnce {
			return orErr(err, fmt.Errorf("between 1 and %d temps at once", hive.MaxTempsAtOnce))
		}
		return h.UpdateOffice(func(o *hive.Office) { o.MaxTemps = n })
	case "idle":
		n, err := number(0)
		if err != nil {
			return err
		}
		return h.UpdateOffice(func(o *hive.Office) { o.TempIdleMinutes = n })
	case "cap":
		n, err := number(0)
		if err != nil {
			return err
		}
		return h.UpdateOffice(func(o *hive.Office) { o.TempTokenCap = int64(n) })
	case "quota":
		n, err := number(1)
		if err != nil || n > hive.MaxTempQuota {
			return orErr(err, fmt.Errorf("between 0 and %d temps for one agent", hive.MaxTempQuota))
		}
		if _, err := h.Role(args[0]); err != nil {
			return fmt.Errorf("%s is not a hive agent", args[0])
		}
		if err := h.UpdateOffice(func(o *hive.Office) {
			if o.TempQuota == nil {
				o.TempQuota = map[string]int{}
			}
			if o.TempQuota[args[0]] = n; n == 0 {
				delete(o.TempQuota, args[0])
			}
		}); err != nil {
			return err
		}
		fmt.Printf("%s may have %d temp(s) at once, each one reviewed by you; it gets the temp_request tool when it next starts (sb restart %s)\n", args[0], n, args[0])
		return nil
	}
	return errors.New("usage: sb temp list | hire \"<job>\" [--like AGENT] [--cwd DIR] [--kind K] [--model M] [--cap TOKENS] [--no-worktree] | archive <name> | max <n> | quota <agent> <n> | idle <min> | cap <tokens>")
}

func orErr(err, other error) error {
	if err != nil {
		return err
	}
	return other
}

func cmdTask(args []string) error {
	sub := "list"
	if len(args) > 0 {
		sub, args = args[0], args[1:]
	}
	c, h, err := openHive()
	if err != nil {
		return err
	}
	var res hive.TaskResult
	switch {
	case sub == "list" || sub == "ls":
		ts, err := h.Tasks()
		if err != nil {
			return err
		}
		for _, t := range ts {
			tail := ""
			if t.SupersededBy != "" {
				tail = "  → " + t.SupersededBy
			}
			fmt.Printf("%-12s %-10s %-12s %s%s\n", hive.Clean(t.ID, 40), hive.Clean(t.Status, 12), hive.Clean(orDefaultStr(t.Assignee, "-"), 32), hive.Clean(t.Title, 100), tail)
		}
		for _, r := range h.ReadFloor().Open {
			fmt.Printf("%-12s %-10s %-12s %s  (from %s)\n", r.ID, "request", hive.Clean(r.Owner, 32), hive.Clean(r.Subject, 100), hive.Clean(r.From, 32))
		}
		return nil
	case sub == "cancel" && len(args) > 0:
		res, err = h.CancelTask(args[0], strings.Join(args[1:], " "), "human")
	case sub == "supersede" && len(args) > 1:
		res, err = h.SupersedeTask(args[0], strings.Join(args[1:], " "), "human")
	case sub == "reopen" && len(args) == 1:
		if err := h.ReopenTask(args[0]); err != nil {
			return err
		}
		_, _ = office.RouteAndWake(c, h)
		fmt.Println(args[0], "is todo again; the orchestrator was told")
		return nil
	default:
		return errors.New("usage: sb task list | cancel <id> [reason] | supersede <id> \"<new instructions>\" | reopen <id>")
	}
	if err != nil {
		return err
	}
	_, _ = office.RouteAndWake(c, h)
	fmt.Println(office.TaskChangeText(res))
	return nil
}
