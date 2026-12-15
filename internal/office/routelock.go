package office

// Router passes coalesce: herdr fires `sb route` on every agent state
// change, often several at once. One pass holds hive/.route-pass.lock; a pass
// that finds it taken leaves hive/.route.pending and exits, and the
// holder runs once more for all of them before it lets go.

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"scranton-branch-herdr/internal/hive"
)

// Coalesced runs pass under the office's route lock, again while passes
// queued up meanwhile. It returns false when another process holds the
// lock (that one runs the queued pass), true when this one ran.
func Coalesced(h *hive.Hive, pass func()) bool {
	lockPath := filepath.Join(h.Root, ".route-pass.lock") // not .route.lock: hive.Route takes that one inside the pass
	pending := filepath.Join(h.Root, ".route-pass.pending")
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		pass() // no lock to share: run as before
		return true
	}
	defer f.Close()
	// Only "someone holds it" queues the pass. A lock this process cannot
	// take for another reason (a sandbox that refuses flock, a file system
	// without locks) must not drop it: the pass runs as before.
	broken := false
	try := func() bool {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err != nil && !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EAGAIN) {
			broken = true
		}
		return err == nil
	}
	ran := false
	for {
		if !try() {
			if broken || holderStale(f) {
				// The holder's pass hangs (a herdr call that does not
				// come back): this one must not wait behind it.
				pass()
				return true
			}
			// Queue a pass for the holder, then look again: it may have
			// let go between our try and the mark.
			if p, err := os.OpenFile(pending, os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
				p.Close()
			}
			if !try() {
				return ran
			}
		}
		markHolder(f)
		for {
			_ = os.Remove(pending)
			pass()
			ran = true
			if _, err := os.Stat(pending); err != nil {
				break
			}
		}
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		if _, err := os.Stat(pending); err != nil {
			return ran
		}
	}
}

// routeStale: a pass that holds the lock longer than this is taken as hung.
const routeStale = 3 * time.Second

// markHolder writes when the holder's passes began into the lock file.
func markHolder(f *os.File) {
	_ = f.Truncate(0)
	_, _ = f.WriteAt([]byte(strconv.FormatInt(time.Now().UnixMilli(), 10)), 0)
}

// holderStale: the lock's holder began its passes over routeStale ago.
func holderStale(f *os.File) bool {
	b := make([]byte, 32)
	n, _ := f.ReadAt(b, 0)
	ms, err := strconv.ParseInt(strings.TrimSpace(string(b[:n])), 10, 64)
	return err == nil && time.Since(time.UnixMilli(ms)) > routeStale
}
