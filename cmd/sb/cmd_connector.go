package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"

	"scranton-branch-herdr/internal/connect"
	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

func init() {
	register("connector-exec", "(internal) start an agent's connector: connector-exec <id>", cmdConnectorExec)
	register("mcp-gateway", "(internal) the office's MCP gateway: keyed connectors and the REST broker, keys never reach agents", cmdMCPGateway)
	office.GatewayStarter = func(h *hive.Hive, sbBin string) {
		if err := connect.Ensure(h, sbBin); err != nil {
			fmt.Fprintln(os.Stderr, "warning: MCP gateway:", err)
		}
	}
	connect.RunnerNotify = func(h *hive.Hive, title, body string) {
		c := herdr.New()
		office.Announce(c, office.NoticeApproval, title, body)
		office.ScheduleAttend(c, sbBin())
	}
	connect.WakeGateway = func(h *hive.Hive) {
		if h.CanRoute() { // outside a sandbox: start it here
			office.GatewayStarter(h, sbBin())
			return
		}
		_ = herdr.New().Call(wakeGatewayCall, nil, nil) // the supervisor does it
	}
}

// wakeGatewayCall: a sandboxed connector-exec asks its agent's supervisor
// (herdr.ServeProxy) to start the gateway, which must run outside.
const wakeGatewayCall = "sb.gateway"

// cmdConnectorExec is what an agent's MCP config runs for a connector. A
// keyless stdio server is exec'd from the agent's own copy (no secrets in
// it). A keyed one, a remote one with auth headers and the REST broker go
// through the office's gateway: this process only pipes MCP lines to it
// with the agent's token, so no key ever enters the agent's process tree.
func cmdConnectorExec(args []string) error {
	if len(args) != 1 {
		return errors.New("usage: sb connector-exec <id>")
	}
	root, agent := os.Getenv("SB_HIVE"), os.Getenv("SB_AGENT")
	if root == "" || agent == "" {
		return errors.New("connector-exec runs from an agent's MCP config (SB_HIVE and SB_AGENT unset)")
	}
	h, err := hive.Open(root)
	if err != nil {
		return err
	}
	id := args[0]
	if id == office.IntegrationsID {
		return connect.Bridge(h, agent, id, os.Stdin, os.Stdout)
	}
	m, err := office.LoadAgentConnectors(h, agent)
	if err != nil {
		return err
	}
	c, ok := m[id]
	if !ok || !c.Allowed(agent) {
		return fmt.Errorf("connector %q is not available to %s", id, agent)
	}
	if c.Via == "gateway" {
		return connect.Bridge(h, agent, id, os.Stdin, os.Stdout)
	}
	if c.Command == "" {
		return fmt.Errorf("connector %q has no command", id)
	}
	bin, err := exec.LookPath(c.Command)
	if err != nil {
		return err
	}
	cwd, _ := os.Getwd()
	if c.Level(agent) != office.AccessFull {
		connect.ExecReadOnly(h, agent, id, c, cwd, os.Stdin, os.Stdout)
		return nil
	}
	env := append(os.Environ(), office.ConnectorTLSEnv(h)...)
	for k, v := range c.Env {
		env = append(env, k+"="+v)
	}
	return syscall.Exec(bin, append([]string{c.Command}, connect.SubstCwd(c.Args, cwd)...), env)
}

// cmdMCPGateway runs the office's gateway until the hive is gone.
func cmdMCPGateway(args []string) error {
	fs := flag.NewFlagSet("mcp-gateway", flag.ContinueOnError)
	root := fs.String("hive", os.Getenv("SB_HIVE"), "the office's hive folder")
	if err := fs.Parse(args); err != nil {
		return err
	}
	var h *hive.Hive
	var err error
	if *root != "" {
		h, err = hive.Open(*root)
	} else {
		_, h, err = openHive()
	}
	if err != nil {
		return err
	}
	office.InstallCA(h) // remote MCP servers and the REST broker
	lock, err := connect.Lock(h)
	if err != nil {
		return err
	}
	defer lock.Close()
	ln, err := connect.Listen(h)
	if err != nil {
		return err
	}
	defer os.Remove(office.GatewaySocket(h))
	g := &connect.Gateway{H: h, Log: connect.FileLogger(h)}
	go func() {
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, syscall.SIGTERM, syscall.SIGINT)
		t := time.NewTicker(30 * time.Second)
		self := newSelfBin()
		for {
			select {
			case <-sig:
				ln.Close()
				return
			case <-t.C:
				if _, err := os.Stat(h.Root); err != nil {
					ln.Close() // the office is gone
					return
				}
				if self.changed() {
					ln.Close() // sb was updated: the next call starts the new gateway
					return
				}
			}
		}
	}()
	fmt.Fprintf(os.Stderr, "sb mcp-gateway: office %s on %s\n", h.Name(), office.GatewaySocket(h))
	return g.Serve(ln)
}
