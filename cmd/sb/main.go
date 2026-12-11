// sb is the scranton-branch-herdr plugin binary: one static Go program that
// adds an orchestrator, a hive (mail between agents), a tool guard, an OS
// sandbox and shared memory on top of herdr.
package main

import (
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	"golang.org/x/term"
)

var version = "0.1.0-dev"

type command struct {
	help string
	run  func(args []string) error
}

var commands = map[string]command{}

func register(name, help string, run func([]string) error) {
	commands[name] = command{help: help, run: run}
}

func usage(w io.Writer) {
	fmt.Fprintf(w, "sb %s: Scranton Branch for herdr\n\nUsage: sb <command> [args]\n\nCommands:\n", version)
	names := make([]string, 0, len(commands))
	for n := range commands {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		fmt.Fprintf(w, "  %-14s %s\n", n, commands[n].help)
	}
}

func main() {
	ttyIn, ttyOut = term.IsTerminal(0), term.IsTerminal(1)
	register("version", "print the version", func([]string) error { fmt.Println("sb", version); return nil })
	registerAll()
	if len(os.Args) < 2 {
		usage(os.Stderr)
		os.Exit(2)
	}
	if a := os.Args[1]; a == "-h" || a == "--help" || a == "help" {
		usage(os.Stdout) // asked for: not an error
		return
	}
	c, ok := commands[os.Args[1]]
	if !ok {
		fmt.Fprintf(os.Stderr, "sb: unknown command %q\n", os.Args[1])
		usage(os.Stderr)
		os.Exit(2)
	}
	if err := c.run(os.Args[2:]); err != nil {
		msg := err.Error()
		if !strings.HasPrefix(msg, "sb") {
			msg = "sb " + os.Args[1] + ": " + msg
		}
		fmt.Fprintln(os.Stderr, msg)
		os.Exit(1)
	}
}
