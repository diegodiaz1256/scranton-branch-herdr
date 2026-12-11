package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"strings"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/memory"
	"scranton-branch-herdr/internal/office"
)

func registerMiscCmds() {
	register("connectors", "external MCP servers for agents: list | add | remove | sync", cmdConnectors)
	register("status", "the office: agents, herdr state, inbox (text; popup view)", cmdStatus)
	register("memory", "shared memory: status | search [query] | add <text> | mine | download-model (interactive popup without args)", cmdMemory)
	register("init", "plugin startup: create the hive and refresh every agent's MCP config", cmdInit)
}

func cmdConnectors(args []string) error {
	_, h, err := openHive()
	if err != nil {
		return err
	}
	sub := "list"
	if len(args) > 0 {
		sub, args = args[0], args[1:]
	}
	m, err := office.LoadConnectors(h)
	if err != nil {
		return err
	}
	switch sub {
	case "list":
		if len(m) == 0 {
			fmt.Println("No connectors. Add one: sb connectors add github --agent jim -- npx -y @modelcontextprotocol/server-github")
			return nil
		}
		for _, id := range office.ConnectorIDs(m) {
			c := m[id]
			who := "everyone"
			if len(c.Agents) > 0 {
				who = strings.Join(c.Agents, ",")
			}
			target := c.URL
			if target == "" {
				target = strings.Join(append([]string{c.Command}, c.Args...), " ")
			}
			var envk []string
			for k := range c.Env {
				envk = append(envk, k)
			}
			fmt.Printf("%-14s %-10s %s  env=[%s]\n", id, who, target, strings.Join(envk, ","))
		}
		return nil
	case "add":
		if len(args) == 0 {
			return errors.New("usage: sb connectors add <id> [--agent a]... [--env K=V]... [--url URL] [-- command args...]")
		}
		id := args[0]
		fs := flag.NewFlagSet("connectors add", flag.ContinueOnError)
		var agents, envs listFlag
		fs.Var(&agents, "agent", "agent allowed to use it (repeatable; default everyone)")
		fs.Var(&envs, "env", "K=V for the server (repeatable)")
		url := fs.String("url", "", "remote MCP server URL (http)")
		rest, cmd := splitDashDash(args[1:])
		if err := fs.Parse(rest); err != nil {
			return err
		}
		c := office.Connector{URL: *url, Agents: agents}
		if len(cmd) > 0 {
			c.Command, c.Args = cmd[0], cmd[1:]
		}
		if c.URL == "" && c.Command == "" {
			return errors.New("a connector needs --url or a command after --")
		}
		if err := checkConnector(h, id, c); err != nil {
			return err
		}
		for _, kv := range envs {
			k, v, ok := strings.Cut(kv, "=")
			if !ok {
				return fmt.Errorf("--env %q: want K=V", kv)
			}
			if c.Env == nil {
				c.Env = map[string]string{}
			}
			c.Env[k] = v
		}
		m[id] = c
		if err := office.SaveConnectors(h, m); err != nil {
			return err
		}
		return syncConnectors(h)
	case "remove":
		if len(args) == 0 {
			return errors.New("usage: sb connectors remove <id>")
		}
		if _, ok := m[args[0]]; !ok {
			return fmt.Errorf("no connector %q (sb connectors list)", args[0])
		}
		delete(m, args[0])
		if err := office.SaveConnectors(h, m); err != nil {
			return err
		}
		return syncConnectors(h)
	case "sync":
		return syncConnectors(h)
	}
	return fmt.Errorf("unknown: sb connectors %s", sub)
}

// checkConnector: the id is a plain name that is not sb's own server, a
// URL is http(s), and an --agent nobody is called is warned about (it may
// be hired later, so it is kept).
func checkConnector(h *hive.Hive, id string, c office.Connector) error {
	if !hive.NameRe.MatchString(id) {
		return fmt.Errorf("connector id %q: use a lowercase letter, then up to 31 of a-z 0-9 _ -", id)
	}
	if id == "sb" {
		return errors.New(`connector id "sb" is sb's own MCP server: pick another`)
	}
	if c.URL != "" {
		u, err := url.Parse(c.URL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fmt.Errorf("--url %q: want an http:// or https:// URL", c.URL)
		}
	}
	for _, a := range c.Agents {
		if _, err := h.Role(a); err != nil {
			fmt.Fprintf(os.Stderr, "warning: no agent %q in office %s yet; the connector applies once one is hired\n", a, h.Name())
		}
	}
	return nil
}

// day is the date part of a timestamp, whatever its length.
func day(ts string) string {
	if len(ts) >= 10 {
		return ts[:10]
	}
	return ts
}

// syncConnectors rewrites each agent's mcp.json; a running CLI loads the
// change on its next start (the human restarts it, or god re-hires).
func syncConnectors(h *hive.Hive) error {
	if err := writeMCPConfigs(h); err != nil {
		return err
	}
	fmt.Printf("MCP config rewritten for %d agent(s); running agents pick it up on their next start.\n", len(h.Members()))
	return nil
}

// writeMCPConfigs rewrites every member's MCP config (its connectors).
func writeMCPConfigs(h *hive.Hive) error {
	for _, n := range h.Members() {
		env := map[string]string{"SB_AGENT": n, "SB_HIVE": h.Root, "SB_AGENT_DIR": h.AgentDir(n), "SB_BIN": sbBin()}
		if err := office.WriteMCPConfig(h, n, sbBin(), env); err != nil {
			return err
		}
	}
	return nil
}

func cmdInit(args []string) error {
	c := herdr.New()
	// Restore the sidebar view after a server restart (startup hook). Silent:
	// no pane opens and no agent starts; an office runs only once opened.
	_ = c.Call("agent.view.set", map[string]any{"source": "plugin:scranton-branch", "label": "Office",
		"sort": []any{map[string]any{"field": map[string]any{"token": "sb_inbox"}, "order": "desc"}}}, nil)
	_, h, err := openHive()
	if err != nil {
		return nil // no office open: nothing to route
	}
	_, _ = office.RouteAndWake(c, h)
	return nil
}

func cmdStatus(args []string) error {
	c, h, err := openHive()
	if err != nil {
		return err
	}
	printf("\x1b[1mScranton Branch · %s\x1b[0m   office %s   hive %s\n\n", herdr.SessionName(c.Socket), h.Name(), h.Root)
	fmt.Print(rosterText(c, h))
	if n := len(h.Pending("human")); n > 0 {
		fmt.Printf("\nyour inbox: %d unread (\"Office: show the focused agent's inbox\" on a non-agent pane, or sb inbox human)\n", n)
	}
	st := memory.GetStatus(h.Root)
	fmt.Printf("\nshared memory: %d item(s), %s\n", st.Items, st.Label)
	if len(args) > 0 && args[0] == "--wait" {
		fmt.Print("\npress Enter to close")
		bufio.NewReader(os.Stdin).ReadString('\n')
	}
	return nil
}

func cmdMemory(args []string) error { return runMemory(args) }
