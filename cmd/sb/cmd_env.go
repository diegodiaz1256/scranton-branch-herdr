package main

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"strings"

	"scranton-branch-herdr/internal/office"
)

func init() {
	register("apikey", "model providers' keys for OpenCode, Crush, pi, Qwen: apikey [list] | set <provider> (reads the key from stdin) | clear <provider>", cmdAPIKey)
	register("env", "the agents' variables (not secret): env [list] | set NAME=VALUE [--agents a,b] | unset NAME", cmdEnv)
}

func cmdAPIKey(args []string) error {
	if len(args) == 0 || args[0] == "list" {
		keys := office.LoadKeys()
		for _, b := range office.Backends {
			st := "not set"
			if keys[b.ID] != "" {
				st = "set"
			}
			fmt.Printf("%-11s %-17s %-20s %s\n", b.ID, b.Label, b.EnvVar, st)
		}
		return nil
	}
	if len(args) != 2 || (args[0] != "set" && args[0] != "clear") {
		return errors.New("usage: sb apikey [list] | set <provider> | clear <provider>")
	}
	if args[0] == "clear" {
		return office.SetKey(args[1], "")
	}
	if office.BackendByID(args[1]) == nil {
		return fmt.Errorf("unknown provider %q (sb apikey lists them)", args[1])
	}
	fmt.Fprint(os.Stderr, "key (or env:NAME, op://…), then Enter: ")
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && line == "" {
		return err
	}
	if strings.TrimSpace(line) == "" {
		return errors.New("no key given")
	}
	if err := office.SetKey(args[1], line); err != nil {
		return err
	}
	fmt.Println("saved: agents get it at their next start")
	return nil
}

func cmdEnv(args []string) error {
	_, h, err := openHive()
	if err != nil {
		return err
	}
	if len(args) == 0 || args[0] == "list" {
		for _, v := range office.LoadEnv(h) {
			who := "every agent"
			if len(v.Agents) > 0 {
				who = strings.Join(v.Agents, ", ")
			}
			fmt.Printf("%s=%s  (%s)\n", v.Name, v.Value, who)
		}
		return nil
	}
	switch {
	case args[0] == "unset" && len(args) == 2:
		return office.SetEnv(h, args[1], "", nil)
	case args[0] == "set" && (len(args) == 2 || len(args) == 4 && args[2] == "--agents"):
		k, v, ok := strings.Cut(args[1], "=")
		if !ok || v == "" {
			return errors.New("usage: sb env set NAME=VALUE [--agents a,b]")
		}
		var agents []string
		if len(args) == 4 {
			agents = strings.Split(args[3], ",")
		}
		if err := office.SetEnv(h, k, v, agents); err != nil {
			return err
		}
		fmt.Println("saved: agents get it at their next start")
		return nil
	}
	return errors.New("usage: sb env [list] | set NAME=VALUE [--agents a,b] | unset NAME")
}

func init() {
	register("order", "the agents' order, which Alt+1…9 follow: order [name name …] (the ones named first, the rest after)", cmdOrder)
}

func cmdOrder(args []string) error {
	c, h, err := openHive()
	if err != nil {
		return err
	}
	order := office.Order(h)
	if len(args) > 0 {
		if order, err = office.SetOrder(h, args); err != nil {
			return err
		}
		_, _ = office.RouteAndWake(c, h)
	}
	for i, n := range order {
		key := "     "
		if i < 9 {
			key = fmt.Sprintf("Alt+%d", i+1)
		}
		shown := office.DisplayName(h, n)
		if shown != n {
			shown += " (" + n + ")"
		}
		fmt.Println(key, shown)
	}
	return nil
}
