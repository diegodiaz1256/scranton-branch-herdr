package main

// sb update: after scripts/build.sh --install, put every sb process of
// this machine on the new binary: the office's idle agents (resumed),
// the connector gateways and the dashboards. A busy agent is left alone
// and updates at its next start.

import (
	"fmt"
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

func cmdUpdate(args []string) error {
	c, h, err := openHive()
	if err != nil {
		return err
	}
	fmt.Println(applyUpdate(c, h))
	return nil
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

func applyUpdate(c *herdr.Client, h *hive.Hive) string {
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
	rep := office.ApplyUpdate(c, h)
	msg := fmt.Sprintf("%s; %d gateway(s) and %d dashboard(s) on the new sb", rep, gw, dash)
	if own > 0 {
		msg += fmt.Sprintf("; %d dashboard(s) reload themselves (their pane cannot be read on this OS)", own)
	}
	return msg
}
