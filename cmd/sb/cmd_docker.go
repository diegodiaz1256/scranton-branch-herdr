package main

// Docker through the office (office/dockeraccess.go, connect/docker.go):
// the supervisor serves an agent its filtering Docker socket, and
// `sb access docker …` shows and changes the mode, the office's policy,
// the approvals, and removes what an agent made.

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"

	"scranton-branch-herdr/internal/connect"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

// dockerProxyServer is an agent's Docker proxy, served by its supervisor
// while Docker through the office is on for it.
type dockerProxyServer struct {
	h    *hive.Hive
	name string
	cli  func() int // the running CLI's pid (peer check)
	mu   sync.Mutex
	ln   net.Listener
}

// ensure starts the proxy when the mode is on (once) and says its socket;
// "" when off or it could not start (logged). The mode is read again on
// every call: switched off, the proxy refuses everything at once.
func (s *dockerProxyServer) ensure(mode string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if mode == office.DockerOff {
		return ""
	}
	if s.ln != nil {
		return s.ln.Addr().String()
	}
	sock := office.DockerSocket(s.h, s.name)
	_ = os.MkdirAll(filepath.Dir(sock), 0o700)
	_ = os.Remove(sock)
	ln, err := net.Listen("unix", sock)
	if err != nil {
		s.h.Log(map[string]any{"kind": "docker-proxy-failed", "agent": s.name, "error": err.Error()})
		return ""
	}
	_ = os.Chmod(sock, 0o600)
	p := connect.NewDockerProxy(s.h, s.name, office.UserDockerHost)
	p.Peer = connect.PeerUnder(s.cli)
	go p.Serve(ln)
	s.ln = ln
	s.h.Log(map[string]any{"kind": "docker-proxy", "agent": s.name, "socket": sock, "mode": mode})
	return sock
}

func (s *dockerProxyServer) stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ln != nil {
		s.ln.Close()
		_ = os.Remove(office.DockerSocket(s.h, s.name))
		s.ln = nil
	}
}

// dockerEnv is what the agent's CLI gets with the proxy: its socket as
// DOCKER_HOST, the classic builder (BuildKit needs a session the proxy
// does not pass) and a docker config folder of its own.
func dockerEnv(h *hive.Hive, name, sock string) []string {
	cfg := filepath.Join(h.AgentDir(name), ".docker")
	_ = os.MkdirAll(cfg, 0o700)
	return []string{"DOCKER_HOST=unix://" + sock, "DOCKER_BUILDKIT=0", "DOCKER_CONFIG=" + cfg, "DOCKER_CONTEXT=", "DOCKER_TLS_VERIFY=", "DOCKER_CERT_PATH="}
}

const dockerUsage = "sb access docker off|read|manage <agent> | approval none|first|every | images GLOB,GLOB|any | gpu on|off | limits [--memory 2g] [--cpus 2] [--pids 512] | revoke <agent> [image|build] | prune <agent>"

func cmdAccessDocker(h *hive.Hive, args []string) error {
	if len(args) == 0 {
		fmt.Print(dockerText(h))
		return nil
	}
	a := office.LoadAccess(h)
	save := func() error {
		if err := office.SaveAccess(h, a); err != nil {
			return err
		}
		fmt.Print(dockerText(h))
		return nil
	}
	switch v := args[0]; v {
	case "off", "read", "manage":
		if len(args) != 2 {
			return errors.New("usage: sb access docker off|read|manage <agent>")
		}
		e, err := office.CurrentEdit(h, args[1])
		if err != nil {
			return err
		}
		e.Docker = map[string]string{"off": office.DockerOff, "read": office.DockerRead, "manage": office.DockerManage}[v]
		if _, _, err := office.SaveEdit(h, args[1], e); err != nil {
			return err
		}
		if v == "off" {
			fmt.Printf("%s: Docker off; its proxy refuses everything from now on\n", args[1])
		} else {
			fmt.Printf("%s: Docker %s; it takes effect on its next start (sb restart %s)\n", args[1], v, args[1])
		}
		return nil
	case "approval":
		if len(args) != 2 {
			return errors.New("usage: sb access docker approval none|first|every")
		}
		a.Docker.Approval = args[1]
		return save()
	case "images":
		if len(args) != 2 {
			return errors.New("usage: sb access docker images 'python:*,docker.io/library/*' | any")
		}
		a.Docker.Images = nil
		if args[1] != "any" {
			for _, g := range strings.Split(args[1], ",") {
				if g = strings.TrimSpace(g); g != "" {
					a.Docker.Images = append(a.Docker.Images, g)
				}
			}
		}
		return save()
	case "gpu":
		if len(args) != 2 || (args[1] != "on" && args[1] != "off") {
			return errors.New("usage: sb access docker gpu on|off")
		}
		a.Docker.GPU = args[1] == "on"
		return save()
	case "limits":
		for i := 1; i < len(args); i += 2 {
			if i+1 >= len(args) {
				return fmt.Errorf("%s needs a value", args[i])
			}
			val := args[i+1]
			switch args[i] {
			case "--memory":
				a.Docker.Memory = val
			case "--cpus":
				f, err := strconv.ParseFloat(val, 64)
				if err != nil {
					return fmt.Errorf("--cpus %q: a number", val)
				}
				a.Docker.CPUs = f
			case "--pids":
				n, err := strconv.ParseInt(val, 10, 64)
				if err != nil {
					return fmt.Errorf("--pids %q: a number", val)
				}
				a.Docker.Pids = n
			default:
				return fmt.Errorf("unknown flag %s", args[i])
			}
		}
		return save()
	case "revoke":
		if len(args) < 2 || len(args) > 3 {
			return errors.New("usage: sb access docker revoke <agent> [image|build]")
		}
		obj := ""
		if len(args) == 3 {
			obj = args[2]
			if obj != office.DockerBuildObject {
				obj = connect.NormalizeImage(obj)
			}
		}
		n, err := office.RevokeDocker(h, args[1], obj)
		if err != nil {
			return err
		}
		fmt.Printf("revoked %d Docker approval(s)\n", n)
		return nil
	case "prune":
		if len(args) != 2 || !hive.NameRe.MatchString(args[1]) {
			return errors.New("usage: sb access docker prune <agent>")
		}
		return dockerPrune(h, args[1], os.Stdout)
	}
	return errors.New("usage: " + dockerUsage)
}

// dockerPrune removes what agent made through the office, and says so.
func dockerPrune(h *hive.Hive, agent string, out interface{ Write([]byte) (int, error) }) error {
	done, err := connect.DockerPrune(connect.DockerDialerFrom(office.UserDockerHost), h.Name(), agent)
	h.Log(map[string]any{"kind": "docker-prune", "agent": agent, "removed": done, "error": errText(err)})
	fmt.Fprintf(out, "%s's Docker objects removed: %s\n", agent, pruneText(done))
	return err
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func pruneText(done map[string]int) string {
	var parts []string
	for _, k := range []string{"containers", "networks", "volumes", "images"} {
		parts = append(parts, fmt.Sprintf("%d %s", done[k], k))
	}
	return strings.Join(parts, ", ")
}

// dockerText is `sb access docker`.
func dockerText(h *hive.Hive) string {
	var b strings.Builder
	d := office.LoadAccess(h).Docker
	host := office.UserDockerHost()
	fmt.Fprintf(&b, "Docker through the office: daemon %s (never seen by an agent)\n", orDefaultStr(host, "none found"))
	fmt.Fprintf(&b, "  approval %s · images %s · GPUs %s\n", d.ApprovalMode(), orDefaultStr(strings.Join(d.Images, ", "), "any"), map[bool]string{true: "allowed", false: "refused"}[d.GPU])
	fmt.Fprintf(&b, "  default limits per container: memory %s, cpus %g, pids %d\n", orDefaultStr(d.Memory, office.DefaultDockerMemory), float64(d.NanoCPUs())/1e9, d.PidsLimit())
	gs := office.DockerGrants(h)
	sort.Slice(gs, func(i, j int) bool { return gs[i].Agent+gs[i].Object < gs[j].Agent+gs[j].Object })
	for _, g := range gs {
		fmt.Fprintf(&b, "  approved: %-16s %-40s %s\n", g.Agent, g.Object, map[bool]string{true: "always", false: "once (unused)"}[g.Always])
	}
	return b.String()
}

// dockerModeText: an agent's mode, for `sb access`.
func dockerModeText(m string) string {
	if m == office.DockerOff {
		return "off"
	}
	return m
}
