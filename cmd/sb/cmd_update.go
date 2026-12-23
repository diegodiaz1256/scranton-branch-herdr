package main

// sb update: after scripts/build.sh --install, put every sb process of
// this machine on the new binary: the office's free agents (resumed),
// the connector gateways and the dashboards. An agent that would lose
// something (a turn, a background command, your unsent text) is left alone,
// or restarts when it is free.

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"syscall"
	"time"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

func init() {
	register("update", "after installing a new sb: idle agents (resumed), gateways and dashboards switch to it", cmdUpdate)
}

const updateUsage = `usage: sb update [--when-free | --leave] [--now NAME]... [--check]
  the free agents restart (resumed) with the new sb now; one that works, runs
  something in the background or has your unsent text does not
  --when-free   those restart as soon as they are free
  --leave       those are left alone (they update at their next start)
  --now NAME    restart NAME now, whatever it loses
  --check       say who would restart, and what holds the others`

func cmdUpdate(args []string) error {
	var free, leave, check, watch bool
	var now []string
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case a == "--when-free":
			free = true
		case a == "--leave":
			leave = true
		case a == "--check":
			check = true
		case a == "--watch":
			watch = true
		case a == "--now" && i+1 < len(args):
			i++
			now = append(now, args[i])
		default:
			return errors.New(updateUsage)
		}
	}
	c, h, err := openHive()
	if err != nil {
		return err
	}
	if watch { // the sleeper of the ones that wait (office.ScheduleWhenFree)
		office.RunWhenFree(c, h, 20*time.Second, 24*time.Hour)
		return nil
	}
	stale, err := office.StaleAgents(c, h)
	if err != nil {
		return err
	}
	for _, n := range now {
		if !slices.ContainsFunc(stale, func(s office.StaleAgent) bool { return s.Name == n }) {
			return fmt.Errorf("%s does not run an old sb", hive.Clean(n, 32))
		}
	}
	held := 0
	for _, s := range stale {
		if len(s.Blockers) > 0 && !slices.Contains(now, s.Name) {
			held++
		}
	}
	if check {
		fmt.Print(updateCheckText(stale))
		return nil
	}
	if held > 0 && !free && !leave && ttyIn && ttyOut {
		fmt.Print(updateCheckText(stale))
		fmt.Printf("Restart the %d agent(s) that are not free as soon as they are? [Y/n] ", held)
		line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		free = !strings.HasPrefix(strings.ToLower(strings.TrimSpace(line)), "n")
	}
	fmt.Println(applyUpdate(c, h, func(s office.StaleAgent) string {
		switch {
		case len(s.Blockers) == 0 || slices.Contains(now, s.Name):
			return office.UpdateNow
		case free || s.Later && !leave:
			return office.UpdateLater
		}
		return office.UpdateLeave
	}))
	if held > 0 && !free && !leave {
		fmt.Println("sb update --when-free restarts the others as soon as they are free")
	}
	return nil
}

// updateCheckText is a line for each agent on an old sb.
func updateCheckText(stale []office.StaleAgent) string {
	if len(stale) == 0 {
		return "every agent runs this sb\n"
	}
	var b strings.Builder
	for _, s := range stale {
		what := "free: restarts now"
		switch {
		case !s.Live:
			what = "not running: updates at its next start"
		case len(s.Blockers) > 0:
			what = strings.Join(s.Blockers, "; ")
			if s.Later {
				what += " (restarts when free)"
			}
		}
		fmt.Fprintf(&b, "%-14s %s\n", s.Name, what)
	}
	return b.String()
}

// oldProc is a running sb whose binary was replaced on disk.
type oldProc struct {
	pid  int
	args []string
	env  map[string]string
	// envKnown: env was read. On macOS another process's environment is
	// not readable (no /proc), so a dashboard cannot be mapped to its pane.
	envKnown bool
}

func (p oldProc) is(sub string, flag string) bool {
	return len(p.args) > 1 && p.args[1] == sub && (flag == "" || strings.Contains(strings.Join(p.args, " "), flag))
}

func applyUpdate(c *herdr.Client, h *hive.Hive, choose func(office.StaleAgent) string) string {
	var gw, dash, own int
	for _, p := range oldSbProcs() {
		switch {
		case p.is("mcp-gateway", ""):
			// The next connector call starts the new one.
			if syscall.Kill(p.pid, syscall.SIGTERM) == nil {
				gw++
			}
		case p.is("manage", "--dashboard") && !p.envKnown:
			// macOS: its pane and workspace cannot be read from outside. It
			// reloads itself (otui tick: selfexe) within seconds; not closed.
			own++
		case p.is("manage", "--dashboard"):
			ws := p.env["SB_WORKSPACE"]
			if pane := p.env["HERDR_PANE_ID"]; pane != "" && c.PaneClose(pane) == nil {
				time.Sleep(300 * time.Millisecond)
			} else {
				_ = syscall.Kill(p.pid, syscall.SIGTERM)
			}
			if openDashboard(c, pluginCtx{WorkspaceID: ws}) == nil {
				dash++
			}
		}
	}
	rep := office.ApplyUpdate(c, h, choose)
	msg := fmt.Sprintf("%s; %d gateway(s) and %d dashboard(s) on the new sb", rep, gw, dash)
	if own > 0 {
		msg += fmt.Sprintf("; %d dashboard(s) reload themselves (their pane cannot be read on this OS)", own)
	}
	return msg
}
