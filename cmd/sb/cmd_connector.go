package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"syscall"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

func init() {
	register("connector-exec", "(internal) start an agent's connector with its secret env: connector-exec <id>", cmdConnectorExec)
}

// cmdConnectorExec is what an agent's MCP config runs for a local
// connector: it reads that agent's own 0600 connector copy (outside the
// hive, hidden from agents' shells) and execs the server with its env, so
// no token is ever written into the hive.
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
	m, err := office.LoadAgentConnectors(h, agent)
	if err != nil {
		return err
	}
	c, ok := m[args[0]]
	if !ok || !c.Allowed(agent) || c.Command == "" {
		return fmt.Errorf("connector %q is not available to %s", args[0], agent)
	}
	bin, err := exec.LookPath(c.Command)
	if err != nil {
		return err
	}
	env := os.Environ()
	for k, v := range c.Env {
		env = append(env, k+"="+v)
	}
	return syscall.Exec(bin, append([]string{c.Command}, c.Args...), env)
}
