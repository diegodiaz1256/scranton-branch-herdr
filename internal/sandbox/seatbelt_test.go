package sandbox

import (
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
