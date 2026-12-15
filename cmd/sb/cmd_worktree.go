package main

// sb worktree: the agents' worktrees: their setup and teardown (rerun),
// the office's settings for them, their ports.

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strconv"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

const worktreeUsage = `usage: sb worktree config [--setup CMD] [--teardown CMD] [--env-template FILE] [--ports N]
       sb worktree setup <agent>      run its setup again (in its sandbox; log in its folder)
       sb worktree teardown <agent>   run its teardown now
       sb worktree env <agent>        what its worktree adds to its environment (ports)
       sb worktree checkpoints <agent>   its turn checkpoints (refs/sb/<agent>/turn-N)
       sb worktree rollback <agent> N    put its files back as they were at the end of turn N`

func cmdWorktree(args []string) error {
	if os.Getenv("SB_AGENT") != "" {
		return errors.New("the human runs this (agents get their setup and ports from the office)")
	}
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		fmt.Println(worktreeUsage)
		return nil
	}
	_, h, err := openHive()
	if err != nil {
		return err
	}
	agent := func() (string, error) {
		if len(args) != 2 {
			return "", errors.New(worktreeUsage)
		}
		if _, err := h.Role(args[1]); err != nil {
			return "", fmt.Errorf("no agent %s in this office", hive.Clean(args[1], 40))
		}
		return args[1], nil
	}
	switch args[0] {
	case "config":
		changed := false
		for i := 1; i < len(args); i++ {
			if i+1 >= len(args) {
				return errors.New(worktreeUsage)
			}
			flag, v := args[i], args[i+1]
			i++
			var set func(*office.WorktreeSettings)
			switch flag {
			case "--setup":
				set = func(s *office.WorktreeSettings) { s.Setup = v }
			case "--teardown":
				set = func(s *office.WorktreeSettings) { s.Teardown = v }
			case "--env-template":
				set = func(s *office.WorktreeSettings) { s.EnvTemplate = v }
			case "--ports":
				n, err := strconv.Atoi(v)
				if err != nil {
					return errors.New("--ports is a number (0: 10 per agent, negative: none)")
				}
				set = func(s *office.WorktreeSettings) { s.Ports = n }
			default:
				return errors.New(worktreeUsage)
			}
			if err := office.SetOfficeWorktreeSettings(h, set); err != nil {
				return err
			}
			changed = true
		}
		s := office.WorktreeSettings{}
		if o := h.Office().Worktree; o != nil {
			s = *o
		}
		if changed {
			fmt.Println("saved; a new worktree uses it, sb worktree setup <agent> reruns it")
		}
		fmt.Printf("setup:        %s\nteardown:     %s\nenv template: %s\nports:        %d per agent (0: 10, negative: none)\n(a repository's .sb/worktree.json is used for what is empty here)\n",
			orNone(s.Setup), orNone(s.Teardown), orNone(s.EnvTemplate), s.Ports)
		return nil
	case "setup", "teardown":
		n, err := agent()
		if err != nil {
			return err
		}
		msg, err := office.RunWorktreeHook(h, n, args[0], true)
		if err != nil {
			return err
		}
		fmt.Println(orNone(msg))
		return nil
	case "checkpoints", "rollback":
		return worktreeCheckpoints(h, args)
	case "env":
		n, err := agent()
		if err != nil {
			return err
		}
		env := office.WorktreeEnv(h, n)
		for _, k := range slices.Sorted(maps.Keys(env)) {
			fmt.Println(k + "=" + env[k])
		}
		return nil
	}
	return errors.New(worktreeUsage)
}

func orNone(s string) string {
	if s == "" {
		return "(none)"
	}
	return s
}

// worktreeCheckpoints: sb worktree checkpoints|rollback.
func worktreeCheckpoints(h *hive.Hive, args []string) error {
	if len(args) < 2 {
		return errors.New(worktreeUsage)
	}
	name := args[1]
	if _, err := h.Role(name); err != nil {
		return fmt.Errorf("no agent %s in this office", hive.Clean(name, 40))
	}
	if args[0] == "checkpoints" {
		cs := office.Checkpoints(h, name)
		if len(cs) == 0 {
			fmt.Println("No checkpoints: one is taken at the end of each turn of an agent in a worktree.")
		}
		for _, c := range cs {
			fmt.Printf("turn %-4d %s  %s\n", c.Turn, c.At.Local().Format("2006-01-02 15:04:05"), c.SHA[:min(len(c.SHA), 10)])
		}
		return nil
	}
	if len(args) != 3 {
		return errors.New(worktreeUsage)
	}
	n, err := strconv.Atoi(args[2])
	if err != nil {
		return errors.New("the turn is a number (sb worktree checkpoints " + name + ")")
	}
	kept, err := office.Rollback(h, name, n)
	if err != nil {
		return err
	}
	fmt.Printf("%s's files are back at turn %d; the state before is turn %d (sb worktree rollback %s %d undoes it)\n", name, n, kept, name, kept)
	return nil
}
