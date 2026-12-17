package connect

// Git over SSH through the office. The agent's git runs `sb git-ssh` as its
// ssh (GIT_SSH_COMMAND). The shim, inside the sandbox, sends one request
// (host, port, user, the git command, GIT_PROTOCOL) over a unix socket its
// supervisor serves outside the sandbox, then streams stdin, stdout and
// stderr and gets the exit code back. The supervisor:
//
//   - accepts exactly the git services (upload-pack, upload-archive,
//     receive-pack, lfs authenticate/transfer) for a checked repository path;
//   - checks the agent's rules (host, repository glob, read or write) and,
//     for a push, reads the ref update commands in transit and refuses refs
//     the rule does not allow (protected branches, deletions, others);
//   - then runs the human's real ssh (an argument list, no shell, no
//     forwarding, no tty, BatchMode) with their own keys and ssh-agent.
//
// Keys, ssh-agent and ~/.ssh never enter the sandbox.
//
// Frames on the socket: type (1 byte), length (4 bytes, big endian),
// payload (at most 64 KiB).
//
//	client -> server: 'H' hello (JSON), 'I' stdin bytes, 'E' stdin closed
//	server -> client: 'O' stdout bytes, 'R' stderr bytes, 'X' exit code (4 bytes)

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

// Frame types.
const (
	frHello  = 'H'
	frStdin  = 'I'
	frEOF    = 'E'
	frStdout = 'O'
	frStderr = 'R'
	frExit   = 'X'

	maxFrame = 64 << 10
)

// GitSocketEnv names the socket in the agent's environment.
const GitSocketEnv = "SB_GITSSH_SOCK"

// GitAskWait is how long a git request waits for the human's answer.
var GitAskWait = 90 * time.Second

// Hello is the shim's request.
type Hello struct {
	V        int    `json:"v"`
	Host     string `json:"host"`
	Port     int    `json:"port,omitempty"`
	User     string `json:"user,omitempty"`
	Command  string `json:"command"`
	Protocol string `json:"git_protocol,omitempty"` // GIT_PROTOCOL
}

func writeFrame(w io.Writer, t byte, p []byte) error {
	if len(p) > maxFrame {
		return errors.New("frame too large")
	}
	b := make([]byte, 5+len(p))
	b[0] = t
	binary.BigEndian.PutUint32(b[1:], uint32(len(p)))
	copy(b[5:], p)
	_, err := w.Write(b)
	return err
}

func readFrame(r io.Reader) (byte, []byte, error) {
	var h [5]byte
	if _, err := io.ReadFull(r, h[:]); err != nil {
		return 0, nil, err
	}
	n := binary.BigEndian.Uint32(h[1:])
	if n > maxFrame {
		return 0, nil, fmt.Errorf("frame of %d bytes", n)
	}
	p := make([]byte, n)
	_, err := io.ReadFull(r, p)
	return h[0], p, err
}

// GitSSH serves one agent's git-ssh socket.
type GitSSH struct {
	Agent string
	// Enabled: the switch is on for this agent now.
	Enabled func() bool
	// Policy is the agent's rules now.
	Policy func() office.GitPolicy
	// Once spends a one-time approval.
	Once func(host string, port int, repo, mode string) bool
	// Always spends an "always" write approval (nil: none): the push it
	// lets through gives Remember its refs, which keeps them as a rule.
	// Keep leaves it again (an LFS upload before the push).
	Always   func(host string, port int, repo string) bool
	Keep     func(host string, port int, repo string)
	Remember func(host string, port int, repo string, refs []string) (office.GitRule, []string, error)
	// Ask asks the human and waits: allow, and whether they answered
	// (nil: no questions, the request is refused).
	Ask func(host string, port int, repo, mode string) (allow, answered bool)
	// Log records one event.
	Log func(map[string]any)
	// Peer refuses a connection that is not from the agent (nil: any).
	Peer func(net.Conn) error
	// SSH is the real ssh program ("" : ssh from PATH). Env its environment
	// (nil: this process's).
	SSH string
	Env []string
}

// NewGitSSH wires a gateway to the office.
func NewGitSSH(h *hive.Hive, agent string, defaults []office.GitRule) *GitSSH {
	return &GitSSH{
		Agent:   agent,
		Enabled: func() bool { return office.GitSSHEnabled(h, agent) },
		Policy:  func() office.GitPolicy { return office.GitEffective(h, agent, defaults) },
		Once: func(host string, port int, repo, mode string) bool {
			return office.GitOnceSpend(h, agent, host, port, repo, mode)
		},
		Always: func(host string, port int, repo string) bool {
			return office.GitAlwaysSpend(h, agent, host, port, repo)
		},
		Keep: func(host string, port int, repo string) { _ = office.GitAlwaysGrant(h, agent, host, port, repo) },
		Remember: func(host string, port int, repo string, refs []string) (office.GitRule, []string, error) {
			return office.GitRuleFromPush(h, agent, host, port, repo, refs)
		},
		Ask: func(host string, port int, repo, mode string) (bool, bool) {
			a, err := office.FileGitAsk(h, agent, host, port, repo, mode)
			if err != nil {
				return false, false
			}
			h.Log(map[string]any{"kind": "git-asked", "agent": agent, "target": office.GitTarget(host, port, repo), "mode": mode, "id": a.ID})
			notifyHuman(h, "sb: "+agent+" wants git ("+mode+") on "+office.GitTarget(host, port, repo), "Approve or decline in the dashboard's Secrets view (V), or sb runner approve "+a.ID)
			ans, ok := office.WaitRunnerAnswer(h, a.ID, GitAskWait)
			if !ok {
				return false, false
			}
			return ans.Allow, true
		},
		Log: func(rec map[string]any) { h.Log(rec) },
	}
}

// Serve accepts until ln closes.
func (g *GitSSH) Serve(ln net.Listener) error {
	for {
		c, err := ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		go g.ServeConn(c)
	}
}

func (g *GitSSH) log(rec map[string]any) {
	if g.Log != nil {
		rec["agent"] = g.Agent
		g.Log(rec)
	}
}

// frameWriter serializes frames of several goroutines onto one conn.
type frameWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (f *frameWriter) frame(t byte, p []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return writeFrame(f.w, t, p)
}

type frameStream struct {
	fw *frameWriter
	t  byte
}

func (s frameStream) Write(p []byte) (int, error) {
	for off := 0; off < len(p); off += maxFrame {
		end := min(off+maxFrame, len(p))
		if err := s.fw.frame(s.t, p[off:end]); err != nil {
			return off, err
		}
	}
	return len(p), nil
}

// frameReader presents the client's 'I' frames as a byte stream ('E': EOF).
type frameReader struct {
	r   io.Reader
	buf []byte
}

func (f *frameReader) Read(p []byte) (int, error) {
	for len(f.buf) == 0 {
		t, b, err := readFrame(f.r)
		if err != nil {
			return 0, err
		}
		switch t {
		case frStdin:
			f.buf = b
		case frEOF:
			return 0, io.EOF
		default:
			return 0, fmt.Errorf("unexpected frame %q", t)
		}
	}
	n := copy(p, f.buf)
	f.buf = f.buf[n:]
	return n, nil
}

func (g *GitSSH) refuse(fw *frameWriter, rec map[string]any, why, hint string) {
	rec["allowed"], rec["why"] = false, why
	g.log(rec)
	msg := "sb git-ssh: refused: " + why + "\n"
	if hint != "" {
		msg += hint + "\n"
	}
	_ = fw.frame(frStderr, []byte(msg))
	_ = fw.frame(frExit, []byte{0, 0, 0, 255})
}

// ServeConn handles one git command.
func (g *GitSSH) ServeConn(c net.Conn) {
	defer c.Close()
	fw := &frameWriter{w: c}
	rec := map[string]any{"kind": "git-ssh"}
	if g.Peer != nil {
		if err := g.Peer(c); err != nil {
			rec["why"] = "peer: " + err.Error()
			g.log(rec)
			return
		}
	}
	_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
	t, p, err := readFrame(c)
	_ = c.SetReadDeadline(time.Time{})
	var hi Hello
	if err != nil || t != frHello || len(p) > 8<<10 || json.Unmarshal(p, &hi) != nil || hi.V != 1 {
		g.refuse(fw, rec, "unreadable request", "")
		return
	}
	host, err := ValidEndpoint(hi.Host, hi.Port, hi.User)
	if err != nil {
		g.refuse(fw, rec, err.Error(), "")
		return
	}
	rec["host"] = host
	gc, err := ParseGitCommand(hi.Command)
	if err != nil {
		g.refuse(fw, rec, err.Error(), "")
		return
	}
	rec["repo"], rec["service"], rec["mode"] = gc.Repo, gc.Service, gc.Mode
	if hi.Protocol != "" && !protoRe.MatchString(hi.Protocol) {
		g.refuse(fw, rec, "unreadable GIT_PROTOCOL", "")
		return
	}
	if !g.Enabled() {
		g.refuse(fw, rec, "git over SSH is off for this agent (switched off by the human; its rules are kept)", "Human: sb access git on "+g.Agent)
		return
	}
	port := hi.Port
	if port == 0 {
		port = 22
	}
	rule, ok, why, learn := g.authorize(host, port, gc)
	if learn && gc.Service != svcReceivePack && g.Keep != nil {
		g.Keep(host, port, gc.Repo) // for the push that follows
		learn = false
	}
	if !ok {
		hint := "Human: sb access git allow " + g.Agent + " " + host + ":" + gc.Repo + " " + gc.Mode
		if port != 22 {
			hint += fmt.Sprintf(" --port %d", port)
		}
		g.refuse(fw, rec, why, hint)
		return
	}
	rec["allowed"] = true
	g.log(rec)
	code := g.run(c, fw, hi, host, port, gc, rule, learn)
	_ = fw.frame(frExit, []byte{byte(code >> 24), byte(code >> 16), byte(code >> 8), byte(code)})
}

// authorize checks the rules, a one-time approval, then asks the human.
// learn: an "always" write approval let it through; the push keeps its
// refs as a rule (Remember).
func (g *GitSSH) authorize(host string, port int, gc GitCommand) (rule office.GitRule, ok bool, why string, learn bool) {
	rule, ok, why = g.Policy().Match(host, port, gc.Repo, gc.Mode)
	if ok {
		return rule, true, "", false
	}
	// A one-time approval: write, the office's protections (no main or
	// master, no deletes), any other ref.
	once := office.GitRule{Host: host, Port: port, Repo: gc.Repo, Mode: gc.Mode}
	spend := func() (bool, bool) {
		if gc.Mode == office.GitWrite && g.Always != nil && g.Always(host, port, gc.Repo) {
			return true, true
		}
		return g.Once != nil && g.Once(host, port, gc.Repo, gc.Mode), false
	}
	if ok, learn := spend(); ok {
		return once, true, "", learn
	}
	if g.Ask == nil {
		return rule, false, why, false
	}
	allow, answered := g.Ask(host, port, gc.Repo, gc.Mode)
	switch {
	case !answered:
		return rule, false, why + " (the human has not answered yet: run the git command again after they approve)", false
	case !allow:
		return rule, false, "the human declined", false
	}
	// An "always" left a rule (or, for a write, an approval that makes
	// one); a "once" a one-time approval.
	if r, ok, _ := g.Policy().Match(host, port, gc.Repo, gc.Mode); ok {
		return r, true, "", false
	}
	if ok, learn := spend(); ok {
		return once, true, "", learn
	}
	return rule, false, why, false
}

func (g *GitSSH) sshArgs(hi Hello, host string, gc GitCommand) []string {
	a := []string{"-T",
		"-o", "BatchMode=yes",
		"-o", "ForwardAgent=no",
		"-o", "ForwardX11=no",
		"-o", "ClearAllForwardings=yes",
		"-o", "PermitLocalCommand=no",
		"-o", "RequestTTY=no"}
	if hi.Protocol != "" {
		a = append(a, "-o", "SendEnv=GIT_PROTOCOL")
	}
	if hi.Port != 0 {
		a = append(a, "-p", fmt.Sprint(hi.Port))
	}
	if hi.User != "" {
		a = append(a, "-l", hi.User)
	}
	return append(a, "--", host, gc.Remote())
}

// run executes the real ssh for an allowed request and streams it.
func (g *GitSSH) run(c net.Conn, fw *frameWriter, hi Hello, host string, port int, gc GitCommand, rule office.GitRule, learn bool) int {
	bin := g.SSH
	if bin == "" {
		bin = "ssh"
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, g.sshArgs(hi, host, gc)...)
	env := g.Env
	if env == nil {
		env = os.Environ()
	}
	cmd.Env = withoutEnv(env, "GIT_PROTOCOL")
	if hi.Protocol != "" {
		cmd.Env = append(cmd.Env, "GIT_PROTOCOL="+hi.Protocol)
	}
	in, err := cmd.StdinPipe()
	if err != nil {
		_ = fw.frame(frStderr, []byte("sb git-ssh: "+err.Error()+"\n"))
		return 255
	}
	out, _ := cmd.StdoutPipe()
	errp, _ := cmd.StderrPipe()
	if err := cmd.Start(); err != nil {
		_ = fw.frame(frStderr, []byte("sb git-ssh: cannot run ssh: "+err.Error()+"\n"))
		g.log(map[string]any{"kind": "git-ssh-failed", "error": err.Error()})
		return 255
	}
	var wg sync.WaitGroup
	denied := make(chan string, 1)
	stdout := frameStream{fw, frStdout}
	adv := make(chan Advert, 1)
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = io.Copy(frameStream{fw, frStderr}, errp)
	}()
	go func() {
		defer wg.Done()
		if gc.Service == svcReceivePack {
			a, err := readAdvert(out, stdout)
			adv <- a
			if err != nil {
				return
			}
		} else {
			adv <- nil
		}
		_, _ = io.Copy(stdout, out)
	}()
	// Client to ssh. The pushes are read first and checked.
	go func() {
		fr := &frameReader{r: c}
		defer in.Close()
		if gc.Service == svcReceivePack {
			cmds, raw, err := parsePushCommands(fr)
			if err != nil {
				denied <- err.Error()
				cancel()
				return
			}
			var a Advert
			select {
			case a = <-adv:
			case <-time.After(60 * time.Second):
				denied <- "the server did not advertise its refs"
				cancel()
				return
			}
			refs := make([]string, len(cmds))
			for i, c := range cmds {
				refs[i] = c.Ref
				if c.Delete() {
					refs[i] += " (delete)"
				}
			}
			ok, why := CheckPush(rule, g.Agent, cmds, a)
			g.log(map[string]any{"kind": "git-push", "host": host, "repo": gc.Repo, "refs": refs, "allowed": ok, "why": why})
			if learn && g.Remember != nil {
				// The "always": a rule for the refs this push updates (also
				// when the push itself is refused: main, a delete).
				var full []string
				for _, c := range cmds {
					if !c.Delete() {
						full = append(full, c.Ref)
					}
				}
				r, skipped, err := g.Remember(host, port, gc.Repo, full)
				note := ""
				switch {
				case err != nil:
					note = "the rule for this approval could not be kept: " + err.Error()
				case r.Host == "":
					note = "no rule kept for this approval: it pushed only to " + strings.Join(skipped, ", ") + ", which stays protected"
				default:
					note = "rule kept: " + r.String()
					if len(skipped) > 0 {
						note += " (" + strings.Join(skipped, ", ") + " stays protected)"
					}
				}
				g.log(map[string]any{"kind": "git-rule-learned", "host": host, "repo": gc.Repo, "note": note})
				_ = fw.frame(frStderr, []byte("sb git-ssh: "+note+"\n"))
			}
			if !ok {
				denied <- why
				cancel()
				return
			}
			if _, err := in.Write(raw); err != nil {
				return
			}
		}
		if _, err := io.Copy(in, fr); err != nil && !errors.Is(err, io.EOF) {
			cancel() // the client went away
		}
	}()
	wg.Wait()
	err = cmd.Wait()
	select {
	case why := <-denied:
		_ = fw.frame(frStderr, []byte("sb git-ssh: push refused: "+why+"\n"))
		return 255
	default:
	}
	if err == nil {
		return 0
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) && ee.ExitCode() >= 0 {
		return ee.ExitCode()
	}
	return 255
}

var protoRe = regexp.MustCompile(`^[A-Za-z0-9=:_.-]{1,64}$`)

func withoutEnv(env []string, name string) []string {
	var out []string
	for _, kv := range env {
		if !strings.HasPrefix(kv, name+"=") {
			out = append(out, kv)
		}
	}
	return out
}
