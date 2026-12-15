package office

// Router passes coalesce: herdr fires `sb route` on every agent state
// change, often several at once. One pass holds hive/.route.lock; a pass
// that finds it taken leaves hive/.route.pending and exits, and the
// holder runs once more for all of them before it lets go.

import (
	"os"
	"path/filepath"
	"syscall"

	"scranton-branch-herdr/internal/hive"
)

// Coalesced runs pass under the office's route lock, again while passes
// queued up meanwhile. It returns false when another process holds the
// lock (that one runs the queued pass), true when this one ran.
func Coalesced(h *hive.Hive, pass func()) bool {
	lockPath := filepath.Join(h.Root, ".route.lock")
	pending := filepath.Join(h.Root, ".route.pending")
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		pass() // no lock to share: run as before
		return true
	}
	defer f.Close()
	try := func() bool { return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) == nil }
	ran := false
	for {
		if !try() {
			// Queue a pass for the holder, then look again: it may have
			// let go between our try and the mark.
			if p, err := os.OpenFile(pending, os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
				p.Close()
			}
			if !try() {
				return ran
			}
		}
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
