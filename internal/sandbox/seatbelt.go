package sandbox

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// sbplQuote writes s as an SBPL string: only \ and " need an escape (Go's %q
// would write \u00a0 for some characters, which SBPL does not read).
func sbplQuote(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}

// SeatbeltProfile is the macOS sandbox-exec profile equivalent to
// BwrapArgs: writes only in the writable set (and the temp folders), other
// agents' folders and the office's controls read-only, keys and cloud
// logins unreadable. In SBPL the last matching rule wins, so the order
// mirrors the bwrap mount order.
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
	var writable []string
	for _, w := range clean(p.Writable) {
		if w != "/" {
			writable = append(writable, w)
		}
	}
	for _, w := range writable {
		b.WriteString("(allow file-write* (subpath " + q(w) + "))\n")
	}
	ro := clean(p.ReadOnly)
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
	for _, f := range clean(p.WritableFiles) {
		b.WriteString("(allow file-write* (literal " + q(f) + "))\n")
	}
	for _, c := range clean(p.Controls) {
		b.WriteString("(deny file-write* (subpath " + q(c) + "))\n")
	}
	hd, hf := hiddenHome(p)
	for _, h := range clean(append(hd, p.Hide...)) {
		b.WriteString("(deny file-read* file-write* (subpath " + q(h) + "))\n")
	}
	for _, f := range clean(append(hf, p.HideFiles...)) {
		b.WriteString("(deny file-read* file-write* (literal " + q(f) + "))\n")
	}
	for _, f := range clean(p.ReadFiles) {
		b.WriteString("(allow file-read* (literal " + q(f) + "))\n")
	}
	for _, s := range clean(p.DenySockets) {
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
