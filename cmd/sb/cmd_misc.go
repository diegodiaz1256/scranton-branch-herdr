package main

import (
	"bufio"
	"errors"
	"fmt"
	"net/url"
	"os"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/memory"
	"scranton-branch-herdr/internal/office"
)

func registerMiscCmds() {
	register("connectors", "connectors for agents (MCP servers, REST APIs): list | catalog | add | edit | grant | revoke | test | show | remove | sync | log", cmdConnectors)
	register("status", "the office: agents, herdr state, inbox (text; popup view; --json: agents and approvals for programs)", cmdStatus)
	register("memory", "shared memory: status | search [query] | add <text> | wake-up [agent] | condense | mine | download-model (interactive popup without args)", cmdMemory)
	register("init", "plugin startup: create the hive and refresh every agent's MCP config", cmdInit)
	register("sidebar", "sidebar order, by office: sb sidebar [number|inbox|all|current] (number: the Alt+N order; inbox: most unread mail first; current: only the focused workspace's agents; all: every office's)", cmdSidebar)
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
		if a == "*" || a == "-" || h == nil {
			continue
		}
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
	fmt.Printf("MCP config rewritten for %d agent(s). Servers that run through the gateway (keyed, remote) restart with changed settings on their next call; a connector added or removed, and keyless servers an agent runs itself, reach running agents on their next start.\n", len(h.Members()))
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
	_ = c.Call("agent.view.set", office.LoadSidebar().View(), nil)
	_, h, err := openHive()
	if err != nil {
		return nil // no office open: nothing to route
	}
	_, _ = office.RouteAndWake(c, h)
	return nil
}

func cmdStatus(args []string) error {
	if _, asJSON := hasJSON(args); asJSON {
		c, h, err := openHive()
		if err != nil {
			return err
		}
		return printJSON(officeStatusJSON(c, h))
	}
	if len(args) > 0 && args[0] == "--wait" && !plainUI() {
		return popupTUI("status", "", "")
	}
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
	if l := st.IndexLine(); l != "" {
		if st.Failing() {
			l = "\x1b[1;31m" + l + "\x1b[0m"
		}
		printf("memory: %s\n", l)
	}
	if len(args) > 0 && args[0] == "--wait" {
		fmt.Print("\npress Enter to close")
		bufio.NewReader(os.Stdin).ReadString('\n')
	}
	return nil
}

func cmdMemory(args []string) error { return runMemory(args) }

func cmdSidebar(args []string) error {
	if len(args) == 0 {
		fmt.Println("sidebar order:", office.LoadSidebar(), "(sb sidebar number|inbox|all|current)")
		return nil
	}
	pref, err := office.SetSidebar(args[0])
	if err != nil {
		return err
	}
	if err := herdr.New().Call("agent.view.set", pref.View(), nil); err != nil {
		return fmt.Errorf("saved; herdr did not take it now (%v): it applies at its next start", err)
	}
	if _, h, err := openHive(); err == nil {
		_, _ = office.RouteAndWake(herdr.New(), h) // the order tokens
	}
	fmt.Println("sidebar order:", pref)
	return nil
}
