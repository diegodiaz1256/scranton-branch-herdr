package main

// Office access (office/officeaccess.go): git over SSH through the office
// (cmd_gitssh.go), raw SSH through the office, the office web tools and
// Docker through the office (cmd_docker.go).
// `sb access` shows and changes the office's settings
// and each agent's switches; the supervisor serves SSH (sshRelayServer).

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"scranton-branch-herdr/internal/connect"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

func init() {
	register("access", "git over SSH, raw SSH, web tools and Docker through the office: sb access [show] | git on|off|allow|deny|rules … | ssh-hosts H1,H2 | search brave|tavily|searxng|none [--secret NAME] [--url URL] | ssh on|off <agent> (raw SSH: any command, any of your keys) | web on|off|default <agent> | grants | revoke <agent> [host] | docker …: "+dockerUsage, cmdAccess)
}

// sshRelayServer is an agent's ssh-agent relay, served by its supervisor
// while SSH through the office is on for it.
type sshRelayServer struct {
	h    *hive.Hive
	name string
	cli  func() int // the running CLI's pid (peer check)
	mu   sync.Mutex
	ln   net.Listener
}

// ensure starts the relay when on (once) and says its socket; "" when off
// or it could not start (logged).
func (s *sshRelayServer) ensure(on bool) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !on {
		return ""
	}
	if s.ln != nil {
		return s.ln.Addr().String()
	}
	sock := office.SSHAgentSocket(s.h, s.name)
	_ = os.MkdirAll(filepath.Dir(sock), 0o700)
	_ = os.Remove(sock)
	ln, err := net.Listen("unix", sock)
	if err != nil {
		s.h.Log(map[string]any{"kind": "ssh-relay-failed", "agent": s.name, "error": err.Error()})
		return ""
	}
	_ = os.Chmod(sock, 0o600)
	r := connect.NewSSHRelay(s.h, s.name, office.UserSSHAgent())
	r.Peer = connect.PeerUnder(s.cli)
	go r.Serve(ln)
	s.ln = ln
	s.h.Log(map[string]any{"kind": "ssh-relay", "agent": s.name, "socket": sock})
	return sock
}

func (s *sshRelayServer) stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ln != nil {
		s.ln.Close()
		_ = os.Remove(office.SSHAgentSocket(s.h, s.name))
		s.ln = nil
	}
}

func cmdAccess(args []string) error {
	_, h, err := openHive()
	if err != nil {
		return err
	}
	sub := "show"
	if len(args) > 0 {
		sub, args = args[0], args[1:]
	}
	a := office.LoadAccess(h)
	switch sub {
	case "show":
		fmt.Print(accessText(h))
		return nil
	case "ssh-hosts":
		if len(args) != 1 {
			return errors.New("usage: sb access ssh-hosts github.com,gitlab.example.org")
		}
		a.SSHHosts = []string{}
		for _, x := range strings.Split(args[0], ",") {
			if x = strings.TrimSpace(x); x != "" {
				a.SSHHosts = append(a.SSHHosts, x)
			}
		}
		if err := office.SaveAccess(h, a); err != nil {
			return err
		}
		fmt.Printf("SSH through the office signs for: %s\n", strings.Join(office.LoadAccess(h).Hosts(), ", "))
		return nil
	case "search":
		if len(args) == 0 {
			return errors.New("usage: sb access search brave|tavily|searxng|none [--secret NAME] [--url URL]")
		}
		a.Search = office.SearchConfig{Backend: args[0]}
		if a.Search.Backend == "none" {
			a.Search.Backend = ""
		}
		for i := 1; i < len(args); i += 2 {
			if i+1 >= len(args) {
				return fmt.Errorf("%s needs a value", args[i])
			}
			switch args[i] {
			case "--secret":
				a.Search.Secret = args[i+1]
			case "--url":
				a.Search.URL = args[i+1]
			default:
				return fmt.Errorf("unknown flag %s", args[i])
			}
		}
		if err := office.SaveAccess(h, a); err != nil {
			return err
		}
		fmt.Println("web_search: " + connect.SearchStatus(h))
		return nil
	case "ssh", "web":
		if len(args) != 2 {
			return fmt.Errorf("usage: sb access %s on|off <agent>", sub)
		}
		e, err := office.CurrentEdit(h, args[1])
		if err != nil {
			return err
		}
		v := args[0]
		if sub == "ssh" {
			if v != "on" && v != "off" {
				return errors.New("sb access ssh on|off <agent>")
			}
			e.SSH = v == "on"
		} else {
			if v == "default" {
				v = office.WebDefault
			}
			e.Web = v
		}
		if _, _, err := office.SaveEdit(h, args[1], e); err != nil {
			return err
		}
		fmt.Printf("%s: saved; it takes effect on its next start (sb restart %s)\n", args[1], args[1])
		return nil
	case "grants":
		gs := office.SSHGrants(h)
		if len(gs) == 0 {
			fmt.Println("no SSH approvals")
		}
		for _, g := range gs {
			fmt.Printf("%-16s %-24s %s\n", g.Agent, g.Host, map[bool]string{true: "always", false: "once (unused)"}[g.Always])
		}
		ds := office.DockerGrants(h)
		if len(ds) == 0 {
			fmt.Println("no Docker approvals")
		}
		for _, g := range ds {
			fmt.Printf("%-16s docker %-40s %s\n", g.Agent, g.Object, map[bool]string{true: "always", false: "once (unused)"}[g.Always])
		}
		return nil
	case "docker":
		return cmdAccessDocker(h, args)
	case "git":
		return cmdAccessGit(h, args)
	case "revoke":
		if len(args) < 1 || len(args) > 2 {
			return errors.New("usage: sb access revoke <agent> [host]")
		}
		host := ""
		if len(args) == 2 {
			host = args[1]
		}
		n, err := office.RevokeSSH(h, args[0], host)
		if err != nil {
			return err
		}
		fmt.Printf("revoked %d SSH approval(s)\n", n)
		return nil
	}
	return fmt.Errorf("unknown: sb access %s", sub)
}

// accessText is `sb access`.
func accessText(h *hive.Hive) string {
	var b strings.Builder
	a := office.LoadAccess(h)
	b.WriteString(gitText(h))
	fmt.Fprintf(&b, "Raw SSH (any command, any of your keys; off by default, prefer git over SSH): signs for %s (per agent; approvals in the Secrets view)\n", strings.Join(a.Hosts(), ", "))
	if office.UserSSHAgent() == "" {
		b.WriteString("  no ssh-agent here (SSH_AUTH_SOCK is not set): nothing can be signed\n")
	}
	fmt.Fprintf(&b, "web_search: %s\n", connect.SearchStatus(h))
	b.WriteString(dockerText(h))
	b.WriteString("Agents:\n")
	for _, n := range office.Order(h) {
		e, err := office.CurrentEdit(h, n)
		if err != nil {
			continue
		}
		fmt.Fprintf(&b, "  %-16s %-9s git-ssh %-3s raw-ssh %-3s docker %-6s web %s\n", n, e.Kind, map[bool]string{true: "on", false: "off"}[e.GitSSH], map[bool]string{true: "on", false: "off"}[e.SSH], dockerModeText(e.Docker), webText(e.Kind, e.Web))
	}
	return b.String()
}

func webText(kind, v string) string {
	on := map[bool]string{true: "on", false: "off"}[office.WebToolsOn(kind, v)]
	if v == office.WebDefault {
		return on + " (engine default)"
	}
	return on
}
