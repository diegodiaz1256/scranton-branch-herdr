package office

// The office clock: `sb schedule wake`, one detached process per open
// office that runs its schedules on time and watches its temps. There is no
// daemon: it starts from the router (and from the commands that add a
// schedule) only while the office is open and has something to wait for,
// holds an flock so two never run, and ends by itself when the office
// closes, is paused, or has nothing left to wait for. If it dies, the next
// agent status change (sb route) runs what is due and starts another.

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
)

const (
	clockTick  = 5 * time.Second // also how soon it notices that the office closed
	clockTemps = time.Minute     // how often it looks at the temps
)

func clockLockPath(h *hive.Hive) string { return filepath.Join(h.Root, ".schedule.lock") }

func lockClock(h *hive.Hive) *os.File {
	f, err := os.OpenFile(clockLockPath(h), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0o644)
	if err != nil {
		return nil
	}
	if syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		f.Close()
		return nil
	}
	return f
}

// ClockRunning: does a `sb schedule wake` hold the office's lock?
func ClockRunning(h *hive.Hive) bool {
	f := lockClock(h)
	if f == nil {
		return true
	}
	f.Close()
	return false
}

// clockNeeded: is there anything to wait for, and may anything run?
func clockNeeded(c *herdr.Client, h *hive.Hive) bool {
	if h.OfficePaused() || !IsActive(c, h) {
		return false
	}
	return len(Temps(h)) > 0 || slices.ContainsFunc(Schedules(h), func(s Schedule) bool { return s.Enabled })
}

// EnsureClock starts the office's clock when it needs one and has none.
func EnsureClock(c *herdr.Client, h *hive.Hive, bin string) {
	if bin == "" || !clockNeeded(c, h) || ClockRunning(h) {
		return
	}
	cmd := exec.Command(bin, "schedule", "wake")
	cmd.Dir = "/"
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	for _, e := range os.Environ() {
		// Never as the agent whose hook started it: the clock archives temps.
		if !strings.HasPrefix(e, "SB_AGENT") && !strings.HasPrefix(e, "SB_HIVE=") && !strings.HasPrefix(e, "SB_BIN=") {
			cmd.Env = append(cmd.Env, e)
		}
	}
	cmd.Env = append(cmd.Env, "SB_HIVE="+h.Root, "SB_BIN="+bin)
	if cmd.Start() == nil {
		_ = cmd.Process.Release()
	}
}

// Clock is the time source of RunClock, real or a test's.
type Clock struct {
	Now   func() time.Time
	Sleep func(time.Duration)
}

// RealClock is the wall clock.
func RealClock() Clock { return Clock{Now: time.Now, Sleep: time.Sleep} }

// RunClock is `sb schedule wake`. It ticks in short sleeps and compares wall
// clock times, so a laptop that slept runs what it owes once, on waking.
func RunClock(c *herdr.Client, h *hive.Hive, clk Clock, pass func()) {
	f := lockClock(h)
	if f == nil {
		return // another one keeps the time
	}
	defer f.Close()
	var lastPass time.Time
	for clockNeeded(c, h) {
		now := clk.Now()
		due := slices.ContainsFunc(Schedules(h), func(s Schedule) bool { return s.due(now) || s.missed(now) })
		if since := now.Sub(lastPass); due && since >= 2*clockTick || len(Temps(h)) > 0 && since >= clockTemps {
			lastPass = now
			pass()
		}
		reexec(f)
		clk.Sleep(clockTick)
	}
}

// Reexec: a long-lived sb process (the trigger listener) continues as the
// new sb when one was installed over it; lock is its flock, kept across.
func Reexec(lock *os.File) { reexec(lock) }

// reexec: a new sb was installed over this one. Continue as the new one.
func reexec(lock *os.File) {
	exe, err := os.Readlink("/proc/self/exe")
	if err != nil {
		return
	}
	p, gone := strings.CutSuffix(exe, " (deleted)")
	if !gone {
		return
	}
	if st, err := os.Stat(p); err != nil || !st.Mode().IsRegular() || st.Mode()&0o111 == 0 {
		return
	}
	// The lock's descriptor closes on exec, and the new program takes it.
	_ = syscall.Exec(p, os.Args, os.Environ())
}
