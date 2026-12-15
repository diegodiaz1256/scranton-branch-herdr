// Package sandbox builds the OS sandbox an agent runs in. Ported from
// Scranton Branch's shared/bwrapSandbox.ts, shared/cloudCredentials.ts and
// the Claude Code sandbox settings built in main/hive.ts.
//
//   - Linux / WSL: bubblewrap. The whole filesystem read-only except the
//     agent's writable set, a private /tmp, the user's keys and cloud logins
//     hidden, WSL interop sockets hidden, other agents' folders read-only,
//     the office's control files read-only even inside a writable folder.
//   - macOS: sandbox-exec with an equivalent profile.
//   - Claude Code: its own native sandbox (which itself uses bubblewrap on
//     Linux and Seatbelt on macOS), configured through settings.json.
//
// Where no sandbox can run, the caller fails closed.
package sandbox

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// Profile is what one agent may touch (Linux paths, as the agent sees them).
type Profile struct {
	Writable      []string // folders it may write
	WritableFiles []string // single files it may write outside them
	ReadOnly      []string // folders inside a writable one that stay read-only (other agents)
	Controls      []string // office control files/folders: read-only everywhere
	Hide          []string // folders hidden (tmpfs over each)
	HideFiles     []string // files hidden (/dev/null over each)
	ReadFiles     []string // files inside a hidden folder it may still read (its own secrets)
	Home          string
	Expose        []string // cloud credential set ids this agent may read
	Network       string   // "host" (default) | "none"
	DenySockets   []string // unix sockets it may not connect to (macOS: a file rule does not stop a connect; Linux: hide them in HideFiles)
}

// KeyHomeDirs: the human's own keys and agent sockets, hidden from every agent.
var KeyHomeDirs = []string{".ssh", ".gnupg", ".1password"}

// SecretHomeDirs: credential folders under $HOME no agent ever reads.
var SecretHomeDirs = append(append([]string{}, KeyHomeDirs...), ".password-store")

// CredentialSet is one cloud CLI's login (cloudCredentials.ts).
type CredentialSet struct {
	ID    string
	Dirs  []string
	Files []string
}

// CloudCredentials: hidden unless exposed to the agent.
var CloudCredentials = []CredentialSet{
	{"gh", []string{".config/gh"}, nil},
	{"aws", []string{".aws"}, nil},
	{"azure", []string{".azure"}, nil},
	{"gcloud", []string{".config/gcloud"}, nil},
	{"kube", []string{".kube"}, nil},
	{"docker", []string{".docker"}, nil},
	{"npm", nil, []string{".npmrc"}},
	{"pypi", nil, []string{".pypirc"}},
	{"netrc", nil, []string{".netrc"}},
	{"git", nil, []string{".git-credentials", ".config/git/credentials"}},
}

// WSLInteropDir: through these sockets a command in the distro starts
// Windows programs outside any Linux sandbox. Hidden, WSL_INTEROP unset.
const WSLInteropDir = "/run/WSL"

func hiddenHome(p Profile) (dirs, files []string) {
	home := strings.TrimRight(p.Home, "/")
	exposed := map[string]bool{}
	for _, e := range p.Expose {
		exposed[e] = true
	}
	for _, d := range SecretHomeDirs {
		dirs = append(dirs, home+"/"+d)
	}
	for _, s := range CloudCredentials {
		if exposed[s.ID] {
			continue
		}
		for _, d := range s.Dirs {
			dirs = append(dirs, home+"/"+d)
		}
		for _, f := range s.Files {
			files = append(files, home+"/"+f)
		}
	}
	return
}

// MountPoints are the paths a profile mounts over (for the existence check).
func MountPoints(p Profile) []string {
	d, f := hiddenHome(p)
	var out []string
	for _, h := range append(append(append(append([]string{}, d...), f...), WSLInteropDir), append(p.Hide, p.HideFiles...)...) {
		if m := mountPoint(h); m != "" {
			out = append(out, m)
		}
	}
	return append(out, p.WritableFiles...)
}

func clean(xs []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, x := range xs {
		if !strings.HasPrefix(x, "/") || strings.ContainsRune(x, 0) {
			continue
		}
		x = strings.TrimRight(x, "/")
		if x == "" {
			x = "/"
		}
		if !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	return out
}

// BwrapArgs is the bwrap argv (without the program and the command) for a
// profile. exists says whether a path exists where the agent runs; only
// existing mount points are used (a missing writable folder is skipped by
// bwrap itself through --bind-try). Nothing is ever created on the host.
func BwrapArgs(p Profile, exists func(string) bool) []string {
	args := []string{
		"--die-with-parent",
		// Its own process ids: no reading another process's environment
		// (a runner's secrets, the gateway) through /proc.
		"--unshare-pid",
		"--ro-bind", "/", "/",
		"--dev", "/dev",
		"--proc", "/proc",
		"--tmpfs", "/tmp",
		"--unsetenv", "WSL_INTEROP",
	}
	if p.Network == "none" {
		args = append(args, "--unshare-net")
	}
	var writable []string
	for _, w := range clean(p.Writable) {
		if w != "/" && w != "/tmp" {
			writable = append(writable, w)
		}
	}
	for _, w := range writable {
		args = append(args, "--bind-try", w, w)
	}
	ro := clean(p.ReadOnly)
	for _, r := range ro {
		args = append(args, "--ro-bind-try", r, r)
	}
	for _, w := range writable {
		for _, r := range ro {
			if strings.HasPrefix(w, r+"/") {
				args = append(args, "--bind-try", w, w)
				break
			}
		}
	}
	for _, f := range clean(p.WritableFiles) {
		if exists(f) {
			args = append(args, "--bind", f, f)
		}
	}
	for _, c := range clean(p.Controls) {
		args = append(args, "--ro-bind-try", c, c)
	}
	hd, hf := hiddenHome(p)
	for _, h := range clean(append(append(hd, WSLInteropDir), p.Hide...)) {
		if m := mountPoint(h); m != "" && exists(m) {
			args = append(args, "--tmpfs", m)
		}
	}
	for _, f := range clean(append(hf, p.HideFiles...)) {
		if m := mountPoint(f); m != "" && exists(m) {
			args = append(args, "--ro-bind", "/dev/null", m)
		}
	}
	for _, f := range clean(p.ReadFiles) {
		if exists(f) {
			args = append(args, "--ro-bind", f, f)
		}
	}
	return args
}

// Exists is the real existence check.
func Exists(p string) bool { _, err := os.Lstat(p); return err == nil }

// Kind is which OS sandbox this machine offers to a wrapped CLI.
type Kind string

const (
	Bwrap    Kind = "bwrap"
	Seatbelt Kind = "seatbelt"
	None     Kind = "none"
)

// Available reports the OS sandbox on this machine ("none" when missing).
// A lookup that fails is "none": the caller then fails closed.
func Available() (Kind, string) {
	switch runtime.GOOS {
	case "linux":
		if p, err := exec.LookPath("bwrap"); err == nil {
			return Bwrap, p
		}
	case "darwin":
		if p, err := exec.LookPath("sandbox-exec"); err == nil {
			return Seatbelt, p
		}
	}
	return None, ""
}

// InstallHint says how to get a sandbox where none was found.
func InstallHint() string {
	if runtime.GOOS == "darwin" {
		return "sandbox-exec ships with macOS; it was not found on PATH (/usr/bin/sandbox-exec)."
	}
	return "Install bubblewrap (no sudo is done for you):\n" +
		"  Ubuntu/Debian/WSL: sudo apt update && sudo apt install -y bubblewrap socat\n" +
		"  Fedora: sudo dnf install bubblewrap socat   Arch: sudo pacman -S bubblewrap socat"
}

var (
	probeOnce sync.Once
	probeErr  error
)

// Probe runs a trivial sandbox once (Linux: `bwrap --ro-bind / / true`;
// macOS: `sandbox-exec -p profile /usr/bin/true`):
// bwrap can be installed and still unusable (user namespaces blocked by
// AppArmor, a container without them; on a Mac, sb inside a sandbox). nil elsewhere.
func Probe() error {
	switch runtime.GOOS {
	case "linux":
	case "darwin":
		return probeSeatbelt()
	default:
		return nil
	}
	probeOnce.Do(func() {
		p, err := exec.LookPath("bwrap")
		if err != nil {
			probeErr = err
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		out, err := exec.CommandContext(ctx, p, "--ro-bind", "/", "/", "--dev", "/dev", "--proc", "/proc", "true").CombinedOutput()
		if err != nil {
			probeErr = fmt.Errorf("bubblewrap cannot create a sandbox here (%v: %s). On Ubuntu 24.04+ AppArmor blocks unprivileged user namespaces: see https://github.com/containers/bubblewrap/issues/505", err, strings.TrimSpace(string(out)))
		}
	})
	return probeErr
}

// mountPoint is where to mount over p to hide it: p itself, or for a
// symlink (on WSL ~/.aws is often one into /mnt/c) the path it leads to,
// since bwrap cannot mount over a symlink; hiding the target hides the link
// too. A broken link hides nothing: "". (A path not here is left to the
// existence check.)
//
// The whole path is resolved, not only its last part: /var/run/docker.sock
// is no link itself, but /var/run is one (to /run, on Ubuntu and WSL), and
// bwrap cannot make a mount point through a linked folder.
func mountPoint(p string) string {
	if _, err := os.Lstat(p); err != nil {
		return p
	}
	t, err := filepath.EvalSymlinks(p)
	if err != nil {
		return ""
	}
	return t
}
