package sandbox

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// SBPL strings: only \ and " are escaped; other characters pass as they are.
func TestSeatbeltQuoting(t *testing.T) {
	for in, want := range map[string]string{
		`/Users/u/plain`:      `"/Users/u/plain"`,
		`/Users/u/a "b"`:      `"/Users/u/a \"b\""`,
		`/Users/u/back\slash`: `"/Users/u/back\\slash"`,
		"/Users/u/café x":     "\"/Users/u/café x\"",
	} {
		if got := sbplQuote(in); got != want {
			t.Errorf("%s: %s want %s", in, got, want)
		}
	}
	s := SeatbeltProfile(Profile{Writable: []string{"/Users/u/My Project", "/Users/u/q\"x"}})
	if !strings.Contains(s, `(allow file-write* (subpath "/Users/u/My Project"))`) || !strings.Contains(s, `(subpath "/Users/u/q\"x")`) {
		t.Fatal(s)
	}
}

// The profile starts as the sandbox-exec grammar needs it, and balanced.
func TestSeatbeltShape(t *testing.T) {
	s := SeatbeltProfile(Profile{Network: "none", Writable: []string{"/w"}, Hide: []string{"/Users/u/.ssh"}, HideFiles: []string{"/Users/u/.netrc"},
		DenySockets: []string{"/var/run/docker.sock"}, Home: "/Users/u"})
	if !strings.HasPrefix(s, "(version 1)\n(allow default)\n") || !strings.Contains(s, "(deny network*)") {
		t.Fatal(s)
	}
	depth := 0
	for _, r := range s {
		switch r {
		case '(':
			depth++
		case ')':
			depth--
		}
		if depth < 0 {
			t.Fatal("unbalanced:\n" + s)
		}
	}
	if depth != 0 {
		t.Fatal("unbalanced:\n" + s)
	}
	if !strings.Contains(s, `(deny file-read* file-write* (literal "/Users/u/.netrc"))`) {
		t.Fatal(s)
	}
}

// On a Mac with sandbox-exec: the real compiler accepts the profile, writes
// outside the writable folder fail, inside succeed, a hidden file cannot be
// read. Skipped everywhere else (and where sb already runs inside a sandbox).
func TestSeatbeltRealSandboxExec(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("sandbox-exec is macOS only")
	}
	if err := Probe(); err != nil {
		t.Skip("sandbox-exec unusable here: ", err)
	}
	// Outside /private/tmp and /var/folders (always writable in the profile).
	home, _ := os.UserHomeDir()
	base, err := os.MkdirTemp(home, ".sb-seatbelt-test-")
	if err != nil {
		t.Skip(err)
	}
	defer os.RemoveAll(base)
	base, _ = filepath.EvalSymlinks(base)
	ok, no, secret := filepath.Join(base, "ok"), filepath.Join(base, "no"), filepath.Join(base, "secret.txt")
	for _, d := range []string{ok, no} {
		_ = os.MkdirAll(d, 0o755)
	}
	_ = os.WriteFile(secret, []byte("s3cret"), 0o644)
	prof := SeatbeltProfile(Profile{Writable: []string{ok}, HideFiles: []string{secret}, Home: home})
	run := func(script string) error {
		return exec.Command("sandbox-exec", "-p", prof, "/bin/sh", "-c", script).Run()
	}
	if err := run("echo x > '" + filepath.Join(ok, "f") + "'"); err != nil {
		t.Fatal("write inside the writable folder: ", err)
	}
	if err := run("echo x > '" + filepath.Join(no, "f") + "'"); err == nil {
		t.Fatal("write outside the writable folders went through")
	}
	if err := run("cat '" + secret + "' >/dev/null"); err == nil {
		t.Fatal("a hidden file was read")
	}
}

// The kernel matches real paths: a rule for a linked path names both, also
// for a file that is not there yet.
func TestSeatbeltRealPaths(t *testing.T) {
	base, _ := filepath.EvalSymlinks(t.TempDir())
	target, home := filepath.Join(base, "dotfiles", "aws"), filepath.Join(base, "home")
	_ = os.MkdirAll(target, 0o755)
	_ = os.MkdirAll(home, 0o755)
	if err := os.Symlink(target, filepath.Join(home, ".aws")); err != nil {
		t.Fatal(err)
	}
	s := SeatbeltProfile(Profile{Home: home, HideFiles: []string{filepath.Join(home, ".aws", "later")}})
	for _, want := range []string{
		`(deny file-read* file-write* (subpath "` + home + `/.aws"))`,
		`(deny file-read* file-write* (subpath "` + target + `"))`,
		`(deny file-read* file-write* (literal "` + target + `/later"))`,
	} {
		if !strings.Contains(s, want) {
			t.Fatalf("no %s in\n%s", want, s)
		}
	}
}

// Hiding a socket's file does not stop a connect: the hidden folders and
// files are denied as sockets too.
func TestSeatbeltDeniesHiddenSockets(t *testing.T) {
	s := SeatbeltProfile(Profile{Home: "/Users/u", Hide: []string{"/Users/u/.config/herdr"}, HideFiles: []string{"/Users/u/x.sock"}})
	for _, want := range []string{
		`(deny network-outbound (remote unix-socket (subpath "/Users/u/.config/herdr")))`,
		`(deny network-outbound (remote unix-socket (path-literal "/Users/u/x.sock")))`,
		`(deny process-exec (literal "/usr/bin/open"))`,
		`(deny process-exec (literal "/usr/bin/security"))`,
	} {
		if !strings.Contains(s, want) {
			t.Fatalf("no %s in\n%s", want, s)
		}
	}
	if strings.Contains(SeatbeltProfile(Profile{Expose: []string{"gh"}}), "/usr/bin/security") {
		t.Fatal("gh exposed, yet no Keychain for it")
	}
}

// On a Mac: a connect to a hidden socket is refused (herdr's runs commands
// outside every sandbox), another one works, and open does not run.
func TestSeatbeltRealSockets(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("sandbox-exec is macOS only")
	}
	if err := Probe(); err != nil {
		t.Skip("sandbox-exec unusable here: ", err)
	}
	base, err := os.MkdirTemp("/tmp", "sbsock") // short: a socket path has 104 bytes
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(base)
	hidden := filepath.Join(base, "herdr")
	_ = os.Mkdir(hidden, 0o755)
	dial := func(sock, prof string) error {
		l, err := net.Listen("unix", sock)
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		go func() {
			for {
				c, err := l.Accept()
				if err != nil {
					return
				}
				c.Close()
			}
		}()
		return exec.Command("sandbox-exec", "-p", prof, "/usr/bin/nc", "-w", "2", "-U", sock).Run()
	}
	prof := SeatbeltProfile(Profile{Hide: []string{hidden}, HideFiles: []string{filepath.Join(base, "one.sock")}})
	if err := dial(filepath.Join(base, "ok.sock"), prof); err != nil {
		t.Fatal("an allowed socket: ", err)
	}
	for _, s := range []string{filepath.Join(hidden, "h.sock"), filepath.Join(base, "one.sock")} {
		if dial(s, prof) == nil {
			t.Fatal("connected to the hidden socket ", s)
		}
	}
	if out, err := exec.Command("sandbox-exec", "-p", prof, "/usr/bin/open", "-h").CombinedOutput(); err == nil || strings.Contains(string(out), "Usage") {
		t.Fatalf("open runs in the sandbox: %v %s", err, out)
	}
}
