package connect

// Parsing for git over SSH through the office (gitssh.go): what git hands
// its ssh (the argument list, the remote command) and what a supervisor
// accepts of it. Everything fails closed: anything unexpected is refused.

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

// Git services an agent may ask for, and what each needs.
const (
	svcUploadPack    = "git-upload-pack"
	svcUploadArchive = "git-upload-archive"
	svcReceivePack   = "git-receive-pack"
	svcLFSAuth       = "git-lfs-authenticate"
	svcLFSTransfer   = "git-lfs-transfer"
)

// GitCommand is a remote command git sent, understood.
type GitCommand struct {
	Service string // svcUploadPack …
	Path    string // the repository path as sent (unquoted, validated)
	Repo    string // normalized: no leading /, no .git
	Op      string // lfs: download | upload
	Mode    string // office.GitRead | office.GitWrite
}

// Remote is the command line sent to the server: the service and the
// repository, quoted, rebuilt from the parsed parts (never the raw text).
func (c GitCommand) Remote() string {
	s := c.Service + " '" + c.Path + "'"
	if c.Op != "" {
		s += " " + c.Op
	}
	return s
}

var bareWordRe = regexp.MustCompile(`^[A-Za-z0-9._/~@+-]+$`)

// splitGitWords reads the remote command: words separated by single
// spaces, each a bare word or one '…' without quotes or backslashes inside
// (git quotes a path with a quote or ! in it differently: refused).
func splitGitWords(s string) ([]string, error) {
	var out []string
	for i := 0; i < len(s); {
		switch {
		case s[i] == '\'':
			j := strings.IndexByte(s[i+1:], '\'')
			if j < 0 {
				return nil, errors.New("unterminated quote")
			}
			w := s[i+1 : i+1+j]
			if strings.ContainsAny(w, "\\") {
				return nil, errors.New("backslash in a quoted word")
			}
			out = append(out, w)
			i += j + 2
		default:
			j := strings.IndexByte(s[i:], ' ')
			if j < 0 {
				j = len(s) - i
			}
			w := s[i : i+j]
			if !bareWordRe.MatchString(w) {
				return nil, fmt.Errorf("unexpected character in %q", hive.Clean(w, 40))
			}
			out = append(out, w)
			i += j
		}
		if i < len(s) {
			if s[i] != ' ' || i+1 == len(s) {
				return nil, errors.New("bad spacing")
			}
			i++
		}
	}
	return out, nil
}

// ParseGitCommand accepts exactly: git-upload-pack|git-upload-archive|
// git-receive-pack '<repo>' and git-lfs-authenticate|git-lfs-transfer
// '<repo>' download|upload.
func ParseGitCommand(cmd string) (GitCommand, error) {
	var c GitCommand
	if len(cmd) == 0 || len(cmd) > 400 || strings.ContainsAny(cmd, "\n\r\x00\t") {
		return c, errors.New("not a git service command")
	}
	w, err := splitGitWords(cmd)
	if err != nil {
		return c, fmt.Errorf("not a git service command: %v", err)
	}
	c.Service = w[0]
	want := 2
	switch c.Service {
	case svcUploadPack, svcUploadArchive:
		c.Mode = office.GitRead
	case svcReceivePack:
		c.Mode = office.GitWrite
	case svcLFSAuth, svcLFSTransfer:
		want = 3
	default:
		return c, fmt.Errorf("%q is not an allowed git service (git-upload-pack, git-upload-archive, git-receive-pack, git-lfs-authenticate, git-lfs-transfer)", hive.Clean(w[0], 40))
	}
	if len(w) != want {
		return c, fmt.Errorf("%s: wrong number of arguments", c.Service)
	}
	if want == 3 {
		switch w[2] {
		case "download":
			c.Mode = office.GitRead
		case "upload":
			c.Mode = office.GitWrite
		default:
			return c, fmt.Errorf("%s: operation %q is not download or upload", c.Service, hive.Clean(w[2], 20))
		}
		c.Op = w[2]
	}
	c.Path = w[1]
	if strings.HasPrefix(strings.TrimLeft(c.Path, "/"), "-") || strings.HasPrefix(c.Path, "-") {
		return c, errors.New("a repository path that looks like an option")
	}
	if c.Repo, err = office.NormalizeGitRepo(c.Path, false); err != nil {
		return c, err
	}
	// What is sent is the checked path (no quote, no space): a leading ~/ or
	// / is the server's business.
	return c, nil
}

// SSHInvocation is what git asked its ssh for.
type SSHInvocation struct {
	Host, User string
	Port       int
	Command    string
	GitProto   bool // -o SendEnv=GIT_PROTOCOL: pass GIT_PROTOCOL on
	Probe      bool // -G: git asking which ssh this is
}

var userRe = regexp.MustCompile(`^[A-Za-z0-9._][A-Za-z0-9._-]{0,63}$`)

// ValidEndpoint checks host, port and user as sent to a supervisor.
func ValidEndpoint(host string, port int, user string) (string, error) {
	h, err := office.NormalizeSSHHost(host)
	if err != nil {
		return "", err
	}
	if port < 0 || port > 65535 {
		return "", fmt.Errorf("port %d", port)
	}
	if user != "" && !userRe.MatchString(user) {
		return "", fmt.Errorf("user %q", hive.Clean(user, 40))
	}
	return h, nil
}

// ParseSSHArgs reads the argument list of git's ssh call:
// [-4|-6|-T|-x|-a|-q|-v|-C] [-p port] [-l user] [-o SendEnv=GIT_PROTOCOL]
// [-o BatchMode=yes] [-o ConnectTimeout=n] [--] [user@]host command.
// -G (git's variant probe) is noted. Every other option is refused.
func ParseSSHArgs(args []string) (SSHInvocation, error) { return parseSSHArgs(args, false) }

// sandboxTransportOpts are the -o options Claude Code's native sandbox puts
// in its own GIT_SSH_COMMAND (ssh -o ControlMaster=no -o ControlPath=none
// -o ProxyCommand='socat … PROXY:…'): its route out through its network
// proxy. Through the office they mean nothing: the supervisor's ssh makes
// the connection with the human's config, and no option is ever passed on.
var sandboxTransportOpts = map[string]bool{"controlmaster": true, "controlpath": true, "controlpersist": true, "proxycommand": true}

// ParseSSHArgsAsSSH is ParseSSHArgs for the `ssh` shim first in the agent's
// PATH (GitSSHShim): it is reached through whatever GIT_SSH_COMMAND the CLI
// set, so the sandbox's transport options are dropped, not refused.
func ParseSSHArgsAsSSH(args []string) (SSHInvocation, error) { return parseSSHArgs(args, true) }

func parseSSHArgs(args []string, asSSH bool) (SSHInvocation, error) {
	var in SSHInvocation
	var pos []string
	val := func(i *int, a string) (string, error) {
		if len(a) > 2 {
			return a[2:], nil
		}
		*i++
		if *i >= len(args) {
			return "", fmt.Errorf("option %s needs a value", a)
		}
		return args[*i], nil
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			pos = append(pos, args[i+1:]...)
			break
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			pos = append(pos, a)
			if len(pos) == 2 { // the command is the last thing; more is an error below
				pos = append(pos, args[i+1:]...)
				break
			}
			continue
		}
		switch a[1] {
		case 'G':
			in.Probe = true
		case 'p':
			v, err := val(&i, a)
			if err != nil {
				return in, err
			}
			p, err := strconv.Atoi(v)
			if err != nil || p < 1 || p > 65535 {
				return in, fmt.Errorf("port %q", hive.Clean(v, 20))
			}
			in.Port = p
		case 'l':
			v, err := val(&i, a)
			if err != nil {
				return in, err
			}
			in.User = v
		case 'o':
			v, err := val(&i, a)
			if err != nil {
				return in, err
			}
			k, x, _ := strings.Cut(strings.ReplaceAll(v, " ", "="), "=")
			switch strings.ToLower(k) {
			case "sendenv":
				if x != "GIT_PROTOCOL" {
					return in, fmt.Errorf("ssh option SendEnv=%s is not allowed (only GIT_PROTOCOL)", hive.Clean(x, 30))
				}
				in.GitProto = true
			case "batchmode", "connecttimeout":
			default:
				if asSSH && sandboxTransportOpts[strings.ToLower(k)] {
					continue
				}
				return in, fmt.Errorf("ssh option -o %s is not allowed through the office", hive.Clean(v, 40))
			}
		default:
			// A run of flags without values: -46, -T …
			for _, c := range a[1:] {
				if !strings.ContainsRune("46TxaqvC", c) {
					return in, fmt.Errorf("ssh option %s is not allowed through the office", hive.Clean(a, 20))
				}
			}
		}
	}
	if in.Probe {
		return in, nil
	}
	if len(pos) != 2 {
		return in, errors.New("expected: [options] [user@]host 'git-… path'")
	}
	host := pos[0]
	if i := strings.LastIndex(host, "@"); i >= 0 {
		if in.User != "" && in.User != host[:i] {
			return in, errors.New("two different users")
		}
		in.User, host = host[:i], host[i+1:]
	}
	in.Host, in.Command = host, pos[1]
	if _, err := ValidEndpoint(in.Host, in.Port, in.User); err != nil {
		return in, err
	}
	return in, nil
}
