package main

// sb update: after scripts/build.sh --install, put every sb process of
// this machine on the new binary: the office's idle agents (resumed),
// the connector gateways and the dashboards. A busy agent is left alone
// and updates at its next start.

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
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
}

// oldSbProcs: this user's sb processes still running a replaced binary.
func oldSbProcs() []oldProc {
	self := newSelfBin()
	if self.path == "" {
		return nil
	}
	want := self.path + " (deleted)"
	ents, _ := os.ReadDir("/proc")
	var out []oldProc
	for _, e := range ents {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid == os.Getpid() {
			continue
		}
		dir := filepath.Join("/proc", e.Name())
		if exe, err := os.Readlink(filepath.Join(dir, "exe")); err != nil || exe != want {
			continue
		}
		p := oldProc{pid: pid, env: map[string]string{}}
		if b, err := os.ReadFile(filepath.Join(dir, "cmdline")); err == nil {
			p.args = strings.Split(strings.TrimRight(string(b), "\x00"), "\x00")
		}
		if b, err := os.ReadFile(filepath.Join(dir, "environ")); err == nil {
			for _, kv := range bytes.Split(b, []byte{0}) {
				if k, v, ok := strings.Cut(string(kv), "="); ok && (k == "HERDR_PANE_ID" || k == "SB_WORKSPACE" || k == "SB_DASHBOARD") {
					p.env[k] = v
				}
			}
		}
		out = append(out, p)
	}
	return out
}

func (p oldProc) is(sub string, flag string) bool {
	return len(p.args) > 1 && p.args[1] == sub && (flag == "" || strings.Contains(strings.Join(p.args, " "), flag))
}

func applyUpdate(c *herdr.Client, h *hive.Hive) string {
	var gw, dash int
	for _, p := range oldSbProcs() {
		switch {
		case p.is("mcp-gateway", ""):
			// The next connector call starts the new one.
			if syscall.Kill(p.pid, syscall.SIGTERM) == nil {
				gw++
			}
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
	return fmt.Sprintf("%s; %d gateway(s) and %d dashboard(s) on the new sb", rep, gw, dash)
}
