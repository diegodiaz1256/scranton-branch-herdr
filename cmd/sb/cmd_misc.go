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
	register("memory", "shared memory: search [query] | add <text> (interactive popup without args)", cmdMemory)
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
	if m, err := memory.Open(memory.Path(h.Root)); err == nil {
		fmt.Printf("\nshared memory: %d item(s)\n", m.Count())
		m.Close()
	}
	if len(args) > 0 && args[0] == "--wait" {
		fmt.Print("\npress Enter to close")
		bufio.NewReader(os.Stdin).ReadString('\n')
	}
	return nil
}

func cmdMemory(args []string) error {
	_, h, err := openHive()
	if err != nil {
		return err
	}
	m, err := memory.Open(memory.Path(h.Root))
	if err != nil {
		return err
	}
	defer m.Close()
	show := func(q string) {
		items, err := m.Search(q, 20)
		if err != nil {
			fmt.Println("error:", err)
			return
		}
		if len(items) == 0 {
			fmt.Println("  (nothing)")
		}
		for _, it := range items {
			txt := it.Text
			if it.Snippet != "" {
				txt = it.Snippet
			}
			// Agents write memory: clean it before it reaches the human's terminal.
			printf("  \x1b[33m#%d\x1b[0m %s %s: %s\n", it.ID, hive.Clean(day(it.Created), 10), hive.Clean(it.Agent, 32), hive.Clean(txt, 300))
		}
	}
	if len(args) > 0 {
		switch args[0] {
		case "search":
			show(strings.Join(args[1:], " "))
			return nil
		case "add":
			id, err := m.Remember("human", strings.Join(args[1:], " "), "")
			if err == nil {
				fmt.Printf("remembered #%d\n", id)
			}
			return err
		}
		return errors.New("usage: sb memory [search <query> | add <text>]")
	}
	// Interactive popup: type a query; an empty line or Esc closes it.
	printf("\x1b[1mShared memory\x1b[0m (%d items). Type words to search, \"+ text\" to add; empty line or Esc closes.\n", m.Count())
	show("")
	r := bufio.NewReader(os.Stdin)
	for {
		printf("\n\x1b[1msearch>\x1b[0m ")
		line, ok := readLine(r)
		if !ok {
			return nil
		}
		if strings.HasPrefix(line, "+") {
			text := strings.TrimSpace(line[1:])
			if text == "" {
				fmt.Println("  nothing to remember: \"+ text\"")
				continue
			}
			if id, err := m.Remember("human", text, ""); err != nil {
				fmt.Println("  not remembered:", err)
			} else {
				fmt.Printf("  remembered #%d\n", id)
			}
			continue
		}
		show(line)
	}
}
