package connect

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"sync"
	"time"
)

// RunGitSSH is `sb git-ssh`, the ssh git runs in the sandbox: it parses
// git's ssh arguments, sends the request to the supervisor's socket and
// relays the streams. It returns the exit code git sees.
// Called as the PATH shim (first argument AsSSHFlag), the sandbox's own
// transport options are dropped (ParseSSHArgsAsSSH).
func RunGitSSH(args []string, sock string, stdin io.Reader, stdout, stderr io.Writer, gitProtocol string) int {
	parse := ParseSSHArgs
	if len(args) > 0 && args[0] == AsSSHFlag {
		args, parse = args[1:], ParseSSHArgsAsSSH
	}
	in, err := parse(args)
	if err != nil {
		fmt.Fprintln(stderr, "sb git-ssh: "+err.Error())
		return 255
	}
	if in.Probe {
		return 0 // git's ssh-variant probe (-G): nothing to print, ssh-like
	}
	if sock == "" {
		fmt.Fprintln(stderr, "sb git-ssh: no office git gateway in this shell ("+GitSocketEnv+" is not set): git over SSH is off for this agent, or was switched on after it started. The human: sb access git on <agent>, then sb restart <agent>")
		return 255
	}
	c, err := net.DialTimeout("unix", sock, 5*time.Second)
	if err != nil {
		fmt.Fprintln(stderr, "sb git-ssh: the office's git gateway is not reachable: "+err.Error())
		return 255
	}
	defer c.Close()
	h := Hello{V: 1, Host: in.Host, Port: in.Port, User: in.User, Command: in.Command}
	if in.GitProto {
		h.Protocol = gitProtocol
	}
	b, _ := json.Marshal(h)
	var wmu sync.Mutex
	send := func(t byte, p []byte) error {
		wmu.Lock()
		defer wmu.Unlock()
		return writeFrame(c, t, p)
	}
	if err := send(frHello, b); err != nil {
		fmt.Fprintln(stderr, "sb git-ssh: "+err.Error())
		return 255
	}
	go func() {
		buf := make([]byte, maxFrame)
		for {
			n, err := stdin.Read(buf)
			if n > 0 {
				if send(frStdin, buf[:n]) != nil {
					return
				}
			}
			if err != nil {
				_ = send(frEOF, nil)
				return
			}
		}
	}()
	for {
		t, p, err := readFrame(c)
		if err != nil {
			fmt.Fprintln(stderr, "sb git-ssh: connection to the office lost")
			return 255
		}
		switch t {
		case frStdout:
			if _, err := stdout.Write(p); err != nil {
				return 255
			}
		case frStderr:
			_, _ = stderr.Write(p)
		case frExit:
			if len(p) != 4 {
				return 255
			}
			return int(int32(binary.BigEndian.Uint32(p))) & 0xff
		}
	}
}

// AsSSHFlag marks a call through the `ssh` shim in the agent's PATH.
const AsSSHFlag = "--as-ssh"

// GitProtocolEnv is the GIT_PROTOCOL git set for this call.
func GitProtocolEnv() string { return os.Getenv("GIT_PROTOCOL") }
