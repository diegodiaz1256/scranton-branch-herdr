package sandbox

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// sbplQuote writes s as an SBPL string: only \ and " need an escape (Go's %q
// would write \u00a0 for some characters, which SBPL does not read).
func sbplQuote(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}

// RealPath resolves the links of the part of p that exists: the kernel
// matches a profile against the real path (/private/var/..., never /var/...),
// also for a file that is not there yet.
func RealPath(p string) string {
	rest := ""
	for d := filepath.Clean(p); ; d = filepath.Dir(d) {
		if r, err := filepath.EvalSymlinks(d); err == nil {
			return filepath.Join(r, rest)
		}
		if d == filepath.Dir(d) {
			return p
		}
		rest = filepath.Join(filepath.Base(d), rest)
	}
}

// bothPaths are the clean paths as given, each followed by its real path
// when a link leads elsewhere (bwrap follows the links by itself).
func bothPaths(xs []string) []string {
	var out []string
	for _, x := range clean(xs) {
		out = append(out, x, RealPath(x))
	}
	return clean(out)
}

// launchers start a program through launchd or another app, so outside the
// sandbox of whoever asks.
var launchers = []string{"/usr/bin/open", "/usr/bin/osascript", "/bin/launchctl"}

// SeatbeltProfile is the macOS sandbox-exec profile equivalent to
// BwrapArgs: writes only in the writable set (and the temp folders), other
// agents' folders and the office's controls read-only, keys and cloud
// logins unreadable. In SBPL the last matching rule wins, so the order
// mirrors the bwrap mount order. Paths are given twice when a link leads to
// them: as written and as the kernel sees them.
func SeatbeltProfile(p Profile) string {
	q := sbplQuote
	var b strings.Builder
	b.WriteString("(version 1)\n(allow default)\n")
	if p.Network == "none" {
		b.WriteString("(deny network*)\n")
	}
	b.WriteString("(deny file-write*)\n")
	b.WriteString("(allow file-write* (literal \"/dev/null\") (literal \"/dev/zero\") (regex #\"^/dev/tty\") (regex #\"^/dev/fd/\")\n" +
		"  (subpath \"/private/tmp\") (subpath \"/private/var/folders\"))\n")
	// The ways out of an "allow default" sandbox: Apple events and
	// LaunchServices make another, unsandboxed process do the work.
	b.WriteString("(deny appleevent-send)\n(deny lsopen)\n")
	deny := launchers
	if !slices.Contains(p.Expose, "gh") && !slices.Contains(p.Expose, "git") {
		// Prints Keychain passwords, gh's login among them: hidden like the
		// login files, unless the human exposed those.
		deny = append(slices.Clone(deny), "/usr/bin/security")
	}
	for _, l := range deny {
		b.WriteString("(deny process-exec (literal " + q(l) + "))\n")
	}
	var writable []string
	for _, w := range bothPaths(p.Writable) {
		if w != "/" {
			writable = append(writable, w)
		}
	}
	for _, w := range writable {
		b.WriteString("(allow file-write* (subpath " + q(w) + "))\n")
	}
	ro := bothPaths(p.ReadOnly)
	for _, r := range ro {
		b.WriteString("(deny file-write* (subpath " + q(r) + "))\n")
	}
	for _, w := range writable {
		for _, r := range ro {
			if strings.HasPrefix(w, r+"/") {
				b.WriteString("(allow file-write* (subpath " + q(w) + "))\n")
				break
			}
		}
	}
	for _, f := range bothPaths(p.WritableFiles) {
		b.WriteString("(allow file-write* (literal " + q(f) + "))\n")
	}
	for _, c := range bothPaths(p.Controls) {
		b.WriteString("(deny file-write* (subpath " + q(c) + "))\n")
	}
	hd, hf := hiddenHome(p)
	for _, h := range bothPaths(append(hd, p.Hide...)) {
		b.WriteString("(deny file-read* file-write* (subpath " + q(h) + "))\n")
		// A file rule does not stop a connect: herdr's sockets live in here.
		b.WriteString("(deny network-outbound (remote unix-socket (subpath " + q(h) + ")))\n")
	}
	for _, f := range bothPaths(append(hf, p.HideFiles...)) {
		b.WriteString("(deny file-read* file-write* (literal " + q(f) + "))\n")
	}
	for _, f := range bothPaths(p.ReadFiles) {
		b.WriteString("(allow file-read* (literal " + q(f) + "))\n")
	}
	for _, s := range bothPaths(append(append([]string{}, p.DenySockets...), p.HideFiles...)) {
		b.WriteString("(deny network-outbound (remote unix-socket (path-literal " + q(s) + ")))\n")
	}
	return b.String()
}

var (
	seatbeltOnce sync.Once
	seatbeltErr  error
)

// probeSeatbelt runs a trivial program under sandbox-exec once: it exists
// on every Mac but fails when sb itself already runs inside a sandbox (a
// process cannot sandbox itself twice) or the profile compiler is refused.
func probeSeatbelt() error {
	seatbeltOnce.Do(func() {
		p, err := exec.LookPath("sandbox-exec")
		if err != nil {
			seatbeltErr = err
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		out, err := exec.CommandContext(ctx, p, "-p", SeatbeltProfile(Profile{}), "/usr/bin/true").CombinedOutput()
		if err != nil {
			seatbeltErr = fmt.Errorf("sandbox-exec cannot sandbox a command here (%v: %s). Inside another sandbox (an agent's, a CI container) it cannot nest", err, strings.TrimSpace(string(out)))
		}
	})
	return seatbeltErr
}
