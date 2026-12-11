package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
	"golang.org/x/term"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

func registerRunCmds() {
	register("run", "internal: an agent pane's supervisor (sb run --hive DIR <name>); restarts the CLI, resuming it", cmdRun)
	register("restart", "bring an offline agent back, resuming its session (sb restart <name>)", cmdRestart)
}

// Restart budget: past this many exits in the window the supervisor asks
// before starting again.
const (
	maxRestarts   = 3
	restartWindow = 5 * time.Minute
	resumeDelay   = 2 * time.Second
)

func cmdRun(args []string) error {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	root := fs.String("hive", "", "hive root (default: SB_HIVE or the session's)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: sb run --hive DIR <agent>")
	}
	name := fs.Arg(0)
	if !hive.NameRe.MatchString(name) {
		return fmt.Errorf("bad agent name %q", name)
	}
	h := &hive.Hive{Root: *root}
	if h.Root == "" {
		_, hh, err := openHive()
		if err != nil {
			return err
		}
		h = hh
	}
	pidFile := office.PidPath(h, name)
	_ = os.MkdirAll(filepath.Dir(pidFile), 0o755)
	_ = os.WriteFile(pidFile, []byte(strconv.Itoa(os.Getpid())+" "+os.Getenv("HERDR_PANE_ID")+"\n"), 0o644)
	defer os.Remove(pidFile)
	tty := term.IsTerminal(0)
	signal.Ignore(syscall.SIGTTOU, syscall.SIGTTIN)
	// Diagnostics: SIGUSR1 writes every goroutine's stack next to the pid
	// file (a supervisor that seems stuck can be inspected without killing it).
	// SIGUSR2 (office.Recycle: r in Office: manage): end the running CLI,
	// whatever its engine, and start it again at once, resumed.
	var cur atomic.Pointer[exec.Cmd]
	var recycle atomic.Bool
	// SIGINT (office.Halt for an engine without sb's hook): Ctrl-C to the
	// running CLI, as if typed; the supervisor itself keeps running.
	intr := make(chan os.Signal, 1)
	signal.Notify(intr, syscall.SIGINT)
	go func() {
		for range intr {
			if p := cur.Load(); p != nil && p.Process != nil {
				if syscall.Kill(-p.Process.Pid, syscall.SIGINT) != nil {
					_ = p.Process.Signal(syscall.SIGINT)
				}
			}
		}
	}()
	usr2 := make(chan os.Signal, 1)
	signal.Notify(usr2, syscall.SIGUSR2)
	go func() {
		for range usr2 {
			if p := cur.Load(); p != nil && p.Process != nil {
				recycle.Store(true)
				if syscall.Kill(-p.Process.Pid, syscall.SIGTERM) != nil {
					_ = p.Process.Signal(syscall.SIGTERM)
				}
			}
		}
	}()
	usr1 := make(chan os.Signal, 1)
	signal.Notify(usr1, syscall.SIGUSR1)
	go func() {
		for range usr1 {
			buf := make([]byte, 1<<20)
			_ = os.WriteFile(pidFile+".stack", buf[:runtime.Stack(buf, true)], 0o644)
		}
	}()
	c := herdr.New()
	// Started by sb (a hire, a restart, a message) or in an office the human
	// opened in this herdr server: go. Otherwise herdr's session restore
	// brought the pane back: nothing starts until the human says so.
	if !office.TakeGo(c, h, name) && !office.IsActive(c, h) {
		if !waitForHuman(c, h, name, tty) {
			return nil
		}
	}
	var exits []time.Time
	started := false
	for {
		if office.Stopped(h, name) {
			return nil
		}
		spec, err := office.LoadSpec(h, name)
		if err != nil {
			fmt.Printf("\r\nsb: no launch spec for %s (%v). Press a key to close.\r\n", name, err)
			waitKey(tty, 0)
			return err
		}
		argv, note := spec.ArgvNote(started || spec.ResumeFirst, office.ClaudeTranscriptExists)
		if note != "" {
			fmt.Printf("\r\n\x1b[33msb: %s\x1b[0m\r\n", note)
		}
		if r := (started || spec.ResumeFirst) && note == ""; r != spec.Resumed {
			spec.Resumed = r
			_ = office.SaveSpec(h, spec)
		}
		cmd := exec.Command(argv[0], argv[1:]...)
		cmd.Dir = spec.Cwd
		cmd.Env = os.Environ()
		for k, v := range spec.Env {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		if tty {
			// The CLI is the terminal's foreground job, as under a shell:
			// herdr recognises it, and Ctrl-C reaches it, not us.
			cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Foreground: true, Ctty: 0}
		}
		runErr := cmd.Start()
		if runErr == nil {
			cur.Store(cmd)
			runErr = cmd.Wait()
			cur.Store(nil)
		}
		if tty {
			_ = unix.IoctlSetPointerInt(0, unix.TIOCSPGRP, unix.Getpgrp())
		}
		var exitErr *exec.ExitError
		if runErr != nil && !errors.As(runErr, &exitErr) {
			fmt.Printf("\r\nsb: cannot start %s: %v\r\nPress a key to close.\r\n", argv[0], runErr)
			waitKey(tty, 0)
			return runErr
		}
		started = true
		if office.Stopped(h, name) {
			return nil
		}
		if recycle.Swap(false) {
			fmt.Printf("\r\n\x1b[33m%s restarting (resumed)\x1b[0m\r\n", name)
			continue
		}
		now := time.Now()
		exits = recentExits(append(exits, now), now)
		if len(exits) > maxRestarts {
			fmt.Printf("\r\n\x1b[33m%s exited %d times in %s.\x1b[0m Enter: start it again (resumed) · q: really quit (a message to it also starts it)\r\n", name, len(exits), restartWindow)
			if !tty {
				return nil
			}
			for {
				// A message, r in Office: manage or sb restart (a start
				// token) counts as Enter: the human asked for it.
				if office.TakeGo(c, h, name) {
					exits = nil
					break
				}
				k := waitKey(tty, time.Second)
				if k == '\r' || k == '\n' {
					exits = nil
					break
				}
				if k == 'q' || k == 3 || k == 4 {
					return nil
				}
				if office.Stopped(h, name) {
					return nil
				}
			}
			continue
		}
		fmt.Printf("\r\n\x1b[33m%s exited — resuming in %s.\x1b[0m Press q or Ctrl-C to really quit (it goes offline; a message to it starts it again).\r\n", name, resumeDelay)
		if k := waitKey(tty, resumeDelay); k == 'q' || k == 3 {
			return nil
		}
		// It starts again anyway: a start token a racing message wrote is spent.
		_ = office.TakeGo(c, h, name)
	}
}

// waitForHuman is a restored pane's idle screen: one line, then wait for
// Enter (start, resumed), q / Ctrl-C (close the pane), or sb starting it
// (a message, Office: open, r in Office: manage). false: do not start.
func waitForHuman(c *herdr.Client, h *hive.Hive, name string, tty bool) bool {
	fmt.Printf("\x1b[H\x1b[2J%s · office %s — press Enter to resume, q to close\r\n", name, h.Name())
	for {
		if office.Stopped(h, name) {
			return false
		}
		if office.TakeGo(c, h, name) || office.IsActive(c, h) {
			return true
		}
		if !tty {
			time.Sleep(time.Second)
			continue
		}
		switch waitKey(tty, time.Second) {
		case '\r', '\n':
			if live := office.LiveOffice(c); live != "" && live != h.Name() {
				fmt.Printf("office %s is running: close it first (Office: close), then press Enter here\r\n", live)
				continue
			}
			office.Activate(c, h)
			return true
		case 'q', 3, 4:
			return false
		}
	}
}

// recentExits keeps the exits inside the restart window.
func recentExits(exits []time.Time, now time.Time) []time.Time {
	var out []time.Time
	for _, t := range exits {
		if now.Sub(t) <= restartWindow {
			out = append(out, t)
		}
	}
	return out
}

// waitKey reads one key in raw mode; 0 on timeout (timeout 0: wait forever)
// or without a terminal.
func waitKey(tty bool, timeout time.Duration) byte {
	if !tty {
		if timeout > 0 {
			time.Sleep(timeout)
		}
		return 0
	}
	old, err := term.MakeRaw(0)
	if err != nil {
		return 0
	}
	defer term.Restore(0, old)
	ms := -1
	if timeout > 0 {
		ms = int(timeout / time.Millisecond)
	}
	fds := []unix.PollFd{{Fd: 0, Events: unix.POLLIN}}
	n, err := unix.Poll(fds, ms)
	if err != nil || n == 0 {
		return 0
	}
	var b [1]byte
	if k, _ := os.Stdin.Read(b[:]); k == 1 {
		return b[0]
	}
	return 0
}

func cmdRestart(args []string) error {
	if len(args) != 1 {
		return errors.New("usage: sb restart <agent>")
	}
	c, h, err := openHive()
	if err != nil {
		return err
	}
	res, err := office.Restart(c, h, args[0], 60*time.Second)
	if err != nil {
		return err
	}
	fmt.Printf("%s: pane %s, %s, sandbox %s", res.Name, res.Pane, displayState(res.Status), res.Sandbox)
	if res.Note != "" {
		fmt.Printf(" (%s)", res.Note)
	}
	fmt.Println()
	return nil
}
