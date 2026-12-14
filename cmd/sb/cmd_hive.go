package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/hook"
	"scranton-branch-herdr/internal/office"
	"scranton-branch-herdr/internal/phone"
)

func registerHiveCmds() {
	register("route", "one router pass: outboxes to inboxes, wake idle agents (herdr [[events]] hook)", cmdRoute)
	register("stall", "internal: the stall watcher the router starts when the floor goes quiet with work open", func([]string) error {
		c, h, err := openHive()
		if err != nil {
			return err
		}
		office.RunStallSleeper(c, h, 30*time.Minute)
		return nil
	})
	register("send", "send a hive message (from the human by default)", cmdSend)
	register("inbox", "list an agent's unread mail", cmdInbox)
	register("watch", "route on every agent state change (only without the plugin's event hook)", cmdWatch)
}

func registerHookCmds() {
	register("hook", "lifecycle hook for an agent CLI: sb hook claude|codex|gemini (payload on stdin)", cmdHook)
}

func cmdRoute(args []string) error {
	c, h, err := openHive()
	if errors.Is(err, hive.ErrNoOffice) {
		return nil // no office open: nothing runs, nothing to route
	}
	if err != nil {
		return err
	}
	rep, err := office.RouteAndWake(c, h)
	_, _ = phone.Sync(c, h, sbBin())
	if len(args) > 0 && args[0] == "--json" {
		_ = json.NewEncoder(os.Stdout).Encode(rep)
	}
	return err
}

func cmdSend(args []string) error {
	fs := flag.NewFlagSet("send", flag.ContinueOnError)
	from := fs.String("from", "human", "sender (an agent name, or human)")
	act := fs.String("act", "request", "request|inform|propose|query|agree|refuse|done")
	subject := fs.String("subject", "", "one-line summary")
	if len(args) < 1 || strings.HasPrefix(args[0], "-") {
		return errors.New("usage: sb send <to> [--act request] [--subject S] [--from human] <body...>")
	}
	to := args[0]
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	body := strings.Join(fs.Args(), " ")
	if *subject == "" {
		*subject = firstLine(body, 80)
	}
	c, h, err := openHive()
	if err != nil {
		return err
	}
	if err := checkSendParties(h, *from, to); err != nil {
		return err
	}
	if *from == "human" {
		// The human chats: typed into the agent's session, answered there.
		// A script stays where it is: no focus change.
		res, err := office.Chat(c, h, to, body, func(n string) { fmt.Printf("%s is offline: starting it (resumed)\n", n) })
		if err != nil {
			return err
		}
		if res.Truncated {
			fmt.Fprintln(os.Stderr, "sb send: the message was cut to 4000 characters (newlines become spaces)")
		}
		state := "typed in"
		if !res.Delivered {
			state = "queued until it is idle"
		}
		fmt.Printf("to %s: %s\n", res.Agent, state)
		return nil
	}
	m := h.Send(map[string]any{"to": to, "act": *act, "subject": *subject, "body": body}, *from, nil)
	rep, _ := office.RouteAndWake(c, h)
	fmt.Printf("sent %s to %s; woken: %v\n", m.ID, to, rep.Woken)
	return nil
}

// checkSendParties: the sender is the human or a member; the recipient
// is a member, god or human (the orchestrator), or broadcast (agents
// only), so a typo is an error, not mail bounced to god.
func checkSendParties(h *hive.Hive, from, to string) error {
	member := func(n string) bool { _, err := h.Role(n); return hive.NameRe.MatchString(n) && err == nil }
	if from != "human" && !member(from) {
		return fmt.Errorf("--from %q: not a member of office %s (an agent name, or human)", from, h.Name())
	}
	switch {
	case to == "god" || to == "human":
		return nil
	case to == "broadcast" && from != "human":
		return nil
	case !member(to):
		return fmt.Errorf("no agent %q in office %s (sb status lists them)", to, h.Name())
	}
	return nil
}

// firstLine is the first line of s, cut to n characters (never inside one).
func firstLine(s string, n int) string {
	s = strings.TrimSpace(strings.SplitN(s, "\n", 2)[0])
	if r := []rune(s); len(r) > n {
		s = string(r[:n])
	}
	return s
}

func cmdInbox(args []string) error {
	name := os.Getenv("SB_AGENT")
	if len(args) > 0 {
		name = args[0]
	}
	if name == "" {
		return errors.New("usage: sb inbox <agent>")
	}
	_, h, err := openHive()
	if err != nil {
		return err
	}
	for _, m := range h.Pending(name) {
		fmt.Printf("%s  %-8s from %-12s %s\n", hive.Clean(m.ID, 64), hive.Clean(m.Act, 12), hive.Clean(m.From, 32), hive.Clean(m.Subject, 200))
	}
	return nil
}

// cmdWatch is the fallback when sb runs without the plugin (no [[events]]
// hook): it follows herdr's agent status events and routes on each one.
// herdr's status subscription needs a pane id, so it resubscribes when
// panes come and go.
func cmdWatch(args []string) error {
	c, h, err := openHive()
	if err != nil {
		return err
	}
	fmt.Fprintln(os.Stderr, "sb watch: routing on agent state changes; Ctrl-C to stop")
	for {
		_, _ = office.RouteAndWake(c, h)
		panes, err := c.Panes("")
		if err != nil {
			time.Sleep(2 * time.Second)
			continue
		}
		subs := []map[string]any{{"type": "pane.created"}, {"type": "pane.closed"}}
		for _, p := range panes {
			subs = append(subs, map[string]any{"type": "pane.agent_status_changed", "pane_id": p.PaneID})
		}
		_ = c.Subscribe(subs, func(e herdr.Event) bool {
			_, _ = office.RouteAndWake(c, h)
			// A new or closed pane changes the subscription set.
			return e.Type != "pane_created" && e.Type != "pane_closed"
		})
		time.Sleep(200 * time.Millisecond)
	}
}

func cmdHook(args []string) error {
	provider := "claude"
	if len(args) > 0 {
		provider = args[0]
	}
	hook.Router = func(h *hive.Hive) {
		if h.CanRoute() {
			_, _ = office.RouteAndWake(herdr.New(), h)
		}
	}
	hook.Asker = func(h *hive.Hive, agent string, p map[string]any) map[string]any {
		stop := make(chan os.Signal, 1)
		signal.Notify(stop, syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
		defer signal.Stop(stop)
		return office.AskPermission(herdr.New(), h, agent, p, stop)
	}
	return hook.Run(provider, hook.FromOS(), os.Stdin, os.Stdout)
}
