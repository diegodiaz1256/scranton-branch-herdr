package main

// Git over SSH through the office (office/gitssh.go, connect/gitssh.go):
// the agent's git runs `sb git-ssh`, which talks to the gateway its
// supervisor serves (gitSSHServer). `sb access git …` switches it and
// edits the agent's rules.

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"scranton-branch-herdr/internal/connect"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

func init() {
	register("git-ssh", "git's ssh inside an agent's sandbox (set up by sb: GIT_SSH_COMMAND); not for humans", cmdGitSSH)
}

// cmdGitSSH is the ssh git runs: it never prints anything of its own on
// stdout (that is git's protocol stream).
func cmdGitSSH(args []string) error {
	os.Exit(connect.RunGitSSH(args, os.Getenv(connect.GitSocketEnv), os.Stdin, os.Stdout, os.Stderr, connect.GitProtocolEnv()))
	return nil
}

// gitSSHServer is an agent's git gateway, served by its supervisor while git
// over SSH is on for it.
type gitSSHServer struct {
	h    *hive.Hive
	name string
	cli  func() int // the running CLI's pid (peer check)
	mu   sync.Mutex
	ln   net.Listener
	defs []office.GitRule // its project's remotes, read at each start
}

// ensure starts the gateway when on (once) and says its socket; "" when off
// or it could not start (logged). The default rules (the repository's
// remotes) are read at each start, before the agent can touch its config.
func (s *gitSSHServer) ensure(on bool, cwd string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !on {
		return ""
	}
	s.defs = nil // its rules are the office's only: see office.GitSeedRemotes
	if s.ln != nil {
		return s.ln.Addr().String()
	}
	sock := office.GitSocket(s.h, s.name)
	_ = os.MkdirAll(filepath.Dir(sock), 0o700)
	_ = os.Remove(sock)
	ln, err := net.Listen("unix", sock)
	if err != nil {
		s.h.Log(map[string]any{"kind": "git-ssh-failed", "agent": s.name, "error": err.Error()})
		return ""
	}
	_ = os.Chmod(sock, 0o600)
	g := connect.NewGitSSH(s.h, s.name, nil)
	g.Policy = func() office.GitPolicy {
		s.mu.Lock()
		defer s.mu.Unlock()
		return office.GitEffective(s.h, s.name, s.defs)
	}
	g.Peer = connect.PeerUnder(s.cli)
	go g.Serve(ln)
	s.ln = ln
	s.h.Log(map[string]any{"kind": "git-ssh-gateway", "agent": s.name, "socket": sock})
	return sock
}

func (s *gitSSHServer) stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ln != nil {
		s.ln.Close()
		_ = os.Remove(office.GitSocket(s.h, s.name))
		_ = os.RemoveAll(office.GitSSHShimDir(s.h, s.name))
		s.ln = nil
	}
}

const gitUsage = "sb access git on|off <agent> | allow <agent> <host>:<repo-glob> [read|write] [--port N] [--refs GLOB[,GLOB]] [--allow-default-branch] [--allow-delete] | deny <agent> <host>:<repo-glob> | rules <agent>"

func cmdAccessGit(h *hive.Hive, args []string) error {
	if len(args) == 0 {
		fmt.Print(gitText(h))
		return nil
	}
	sub, args := args[0], args[1:]
	if len(args) == 0 {
		return errors.New("usage: " + gitUsage)
	}
	agent := args[0]
	e, err := office.CurrentEdit(h, agent)
	if err != nil {
		return err
	}
	switch sub {
	case "on", "off":
		if len(args) != 1 {
			return errors.New("usage: sb access git on|off <agent>")
		}
		e.GitSSH = sub == "on"
		if _, _, err := office.SaveEdit(h, agent, e); err != nil {
			return err
		}
		if sub == "off" {
			fmt.Printf("%s: git over SSH off; the gateway refuses everything from now on\n", agent)
			return nil
		}
		if seeded, err := office.GitSeedRemotes(h, agent); err != nil {
			return err
		} else if len(seeded) > 0 {
			fmt.Printf("%s: its project's remotes are readable now (rules kept by the office; a remote it adds later opens nothing)\n", agent)
		}
		fmt.Printf("%s: git over SSH on; it takes effect on its next start (sb restart %s)\n", agent, agent)
		fmt.Print(gitRulesText(h, agent))
		fmt.Printf("Writing needs a rule: sb access git allow %s <host>:<repo> write --refs 'sb/%s/*'\n", agent, agent)
		return nil
	case "allow":
		if len(args) < 2 {
			return errors.New("usage: sb access git allow <agent> <host>:<repo-glob> [read|write] [--port N] [--refs GLOB[,GLOB]] [--allow-default-branch] [--allow-delete]")
		}
		host, repo, err := office.ParseGitSpec(args[1])
		if err != nil {
			return err
		}
		r := office.GitRule{Host: host, Repo: repo, Mode: office.GitRead}
		rest := args[2:]
		for i := 0; i < len(rest); i++ {
			switch a := rest[i]; a {
			case "read", "write":
				r.Mode = a
			case "--allow-default-branch":
				r.AllowDefaultBranch = true
			case "--allow-delete":
				r.AllowDelete = true
			case "--refs", "--port":
				if i+1 >= len(rest) {
					return fmt.Errorf("%s needs a value", a)
				}
				i++
				if a == "--port" {
					if r.Port, err = strconv.Atoi(rest[i]); err != nil {
						return fmt.Errorf("--port %q", rest[i])
					}
				} else {
					for _, g := range strings.Split(rest[i], ",") {
						if g = strings.TrimSpace(g); g != "" {
							r.Refs = append(r.Refs, g)
						}
					}
				}
			default:
				return fmt.Errorf("unknown: %s (usage: %s)", a, gitUsage)
			}
		}
		r, err = office.AddGitRule(h, agent, r)
		if err != nil {
			return err
		}
		fmt.Printf("%s: allowed %s\n", agent, r.String())
		if r.Mode == office.GitWrite && len(r.Refs) == 0 {
			fmt.Println("no --refs: any branch or tag may be pushed except main and master (--allow-default-branch lifts that)")
		}
		return nil
	case "deny":
		if len(args) != 2 {
			return errors.New("usage: sb access git deny <agent> <host>:<repo-glob>   (the rule as sb access git rules shows it)")
		}
		n, err := office.RemoveGitRules(h, agent, args[1])
		if err != nil {
			return err
		}
		fmt.Printf("%s: removed %d rule(s)\n", agent, n)
		return nil
	case "rules":
		fmt.Print(gitRulesText(h, agent))
		return nil
	}
	return fmt.Errorf("unknown: sb access git %s (usage: %s)", sub, gitUsage)
}

// gitRulesText lists an agent's rules: the project's remotes it can read
// by default, then its own.
func gitRulesText(h *hive.Hive, agent string) string {
	var b strings.Builder
	rules := office.GitRules(h, agent)
	if len(rules) == 0 {
		b.WriteString("  no rules: every git request is refused or asked in Secrets\n")
	}
	for _, r := range rules {
		fmt.Fprintf(&b, "  %s\n", r.String())
	}
	return b.String()
}

// gitText is `sb access git`.
func gitText(h *hive.Hive) string {
	var b strings.Builder
	b.WriteString("Git over SSH through the office: per agent, rules by host and repository (read or write, pushes by ref)\n")
	for _, n := range office.Order(h) {
		e, err := office.CurrentEdit(h, n)
		if err != nil || !e.GitSSH {
			continue
		}
		fmt.Fprintf(&b, "%s:\n%s", n, gitRulesText(h, n))
	}
	return b.String()
}
