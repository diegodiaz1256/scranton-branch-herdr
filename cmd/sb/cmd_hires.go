package main

import (
	"errors"
	"flag"
	"fmt"
	"strings"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

func registerHireCmds() {
	register("hires", "hire requests waiting for you: list [--json] | show <name> | approve <name> | reject <name> [reason] | edit <name> [--role R] [--kind K] [--cwd DIR] | auto [on|off]", cmdHires)
}

func cmdHires(args []string) error {
	args, asJSON := hasJSON(args)
	sub := "list"
	if len(args) > 0 {
		sub, args = args[0], args[1:]
	}
	c, h, err := openHive()
	if err != nil {
		return err
	}
	switch sub {
	case "list":
		if asJSON {
			return printJSON(hiresJSON(h))
		}
		ps := office.PendingHires(h)
		if len(ps) == 0 {
			fmt.Println("no hire requests waiting")
		}
		for _, p := range ps {
			fmt.Printf("%-14s %-24s %-14s from %-10s %s\n", hive.Clean(p.Name, 32), hive.Clean(p.Role, 60), hive.Clean(orDefaultStr(p.Kind, "claude"), 32), hive.Clean(p.From, 32), hive.Clean(orDefaultStr(p.Cwd, "(office project)"), 200))
			if t := p.AccessText(); t != "" {
				fmt.Printf("%-14s asks: %s\n", "", t)
			}
		}
		fmt.Printf("auto-approve for the orchestrator: %v\n", office.AutoApproveHires(h))
		return nil
	case "show":
		for _, p := range office.PendingHires(h) {
			if len(args) == 1 && p.Name == args[0] {
				fmt.Println(strings.Join(requestText(p), "\n"))
				return nil
			}
		}
		return errors.New("usage: sb hires show <name of a waiting request>")
	case "approve":
		if len(args) != 1 {
			return errors.New("usage: sb hires approve <name>")
		}
		res, err := office.ApproveHire(c, h, args[0], sbBin())
		if err != nil {
			return err
		}
		_, _ = office.RouteAndWake(c, h)
		if res.Status == "archived" {
			fmt.Println(res.Name, res.Note)
			return nil
		}
		fmt.Printf("%s hired: pane %s, %s, sandbox %s\n", res.Name, res.Pane, displayState(res.Status), res.Sandbox)
		return nil
	case "reject":
		if len(args) < 1 {
			return errors.New("usage: sb hires reject <name> [reason]")
		}
		if err := office.RejectHire(h, args[0], strings.Join(args[1:], " ")); err != nil {
			return err
		}
		_, _ = office.RouteAndWake(c, h)
		fmt.Printf("%s rejected\n", args[0])
		return nil
	case "edit":
		if len(args) < 1 {
			return errors.New("usage: sb hires edit <name> [--role R] [--kind K] [--cwd DIR] [--worktree on|off]")
		}
		fs := flag.NewFlagSet("hires edit", flag.ContinueOnError)
		role := fs.String("role", "", "new role")
		kind := fs.String("kind", "", "new engine (herdr agent kind)")
		cwd := fs.String("cwd", "", "new folder")
		wt := fs.String("worktree", "", "on/off: its own git worktree")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		p, err := office.EditHire(h, args[0], *role, *kind, *cwd)
		if err == nil && *wt != "" {
			p, err = office.SetHireWorktree(h, args[0], *wt == "on" || *wt == "true" || *wt == "y")
		}
		if err != nil {
			return err
		}
		fmt.Printf("%s: role %q, engine %s, folder %s\n", p.Name, p.Role, orDefaultStr(p.Kind, "claude"), orDefaultStr(p.Cwd, "(office project)"))
		return nil
	case "auto":
		if len(args) == 0 {
			fmt.Println(office.AutoApproveHires(h))
			return nil
		}
		on := args[0] == "on" || args[0] == "true"
		if !on && args[0] != "off" && args[0] != "false" {
			return errors.New("usage: sb hires auto on|off")
		}
		return h.UpdateOffice(func(o *hive.Office) { o.AutoApproveHires = on })
	}
	return fmt.Errorf("unknown: sb hires %s", sub)
}
