package main

// Closing time from the command line, the plugin action and the jobs of
// the Office view (internal/office/closing.go): every live agent saves its
// work and ACKs, then the office closes (or, for stop-all, its agents
// stop).

import (
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

// closeMode is what --graceful, --now and --timeout said.
type closeMode struct {
	graceful, now bool
	timeout       time.Duration
}

// parseClose reads the flags (they may come after the office's name).
func parseClose(name string, args []string) (closeMode, []string, error) {
	var m closeMode
	var rest []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--graceful" || a == "-graceful":
			m.graceful = true
		case a == "--now" || a == "-now":
			m.now = true
		case a == "--timeout" || a == "-timeout" || strings.HasPrefix(a, "--timeout="):
			v, ok := strings.CutPrefix(a, "--timeout=")
			if !ok {
				if i+1 >= len(args) {
					return m, nil, fmt.Errorf("%s: --timeout needs a duration (5m, 90s)", name)
				}
				i++
				v = args[i]
			}
			d, err := time.ParseDuration(v)
			if err != nil || d <= 0 {
				return m, nil, fmt.Errorf("%s: --timeout %q is not a duration (5m, 90s)", name, v)
			}
			m.timeout = d
		case strings.HasPrefix(a, "-"):
			return m, nil, fmt.Errorf("%s: unknown flag %s (--graceful, --now, --timeout D)", name, a)
		default:
			rest = append(rest, a)
		}
	}
	if m.graceful && m.now {
		return m, nil, errors.New("--graceful or --now, not both")
	}
	return m, rest, nil
}

// gracefulFor: run closing time first? --now never, --graceful or a
// timeout always, else the office's default (graceful_close).
func (m closeMode) gracefulFor(h *hive.Hive) bool {
	return !m.now && (m.graceful || m.timeout > 0 || office.GracefulByDefault(h))
}

// gracefulClose runs closing time and prints its progress.
func gracefulClose(c *herdr.Client, h *hive.Hive, timeout time.Duration, stopOnly bool) error {
	if timeout <= 0 {
		timeout = office.ClosingTimeout(h)
	}
	fmt.Printf("closing time for office %s: asking every agent to save its work and ACK (waiting up to %s; sb office close --cancel stops it)\n", h.Name(), timeout)
	msg, err := office.GracefulClose(c, h, timeout, stopOnly, office.RealClock(), func(r *office.ClosingRun) {
		fmt.Println("  " + r.Progress())
	})
	if err != nil {
		return err
	}
	fmt.Println(msg)
	return nil
}

// cmdOfficeGraceful: sb office graceful [on|off] [--timeout SECS].
func cmdOfficeGraceful(h *hive.Hive, args []string) error {
	if len(args) == 0 {
		o := h.Office()
		fmt.Printf("graceful close: %v (closing time waits %s)\n", o.GracefulClose, office.ClosingTimeout(h))
		return nil
	}
	on := args[0] == "on"
	if args[0] != "on" && args[0] != "off" {
		return errors.New("usage: sb office graceful [on|off] [--timeout SECS]")
	}
	secs := -1
	if len(args) == 3 && args[1] == "--timeout" {
		if _, err := fmt.Sscan(args[2], &secs); err != nil || secs < 0 {
			return errors.New("--timeout takes seconds")
		}
	}
	err := h.UpdateOffice(func(o *hive.Office) {
		o.GracefulClose = on
		if secs >= 0 {
			o.ClosingTimeoutSecs = secs
		}
	})
	if err == nil {
		fmt.Printf("graceful close %s: close and stop-all run closing time first (waiting %s); --now skips it\n", args[0], office.ClosingTimeout(h))
	}
	return err
}

// closingJob is a job's closing time, with a toast for every ACK (nobody
// reads the job's own output when it was started by a plugin action).
func closingJob(c *herdr.Client, h *hive.Hive, stopOnly bool) (string, error) {
	toast(c, "Closing time · office "+h.Name(), "Every agent is asked to save its work and ACK; the office closes after (up to "+office.ClosingTimeout(h).String()+").")
	return office.GracefulClose(c, h, 0, stopOnly, office.RealClock(), func(r *office.ClosingRun) {
		if len(r.Acked)+len(r.Gone) > 0 {
			toast(c, "Closing time · office "+h.Name(), r.Progress())
		}
	})
}

// startClosingJob starts closing time in a process of its own and returns
// at once (the plugin action, the quick menu).
func startClosingJob(c *herdr.Client, h *hive.Hive) error {
	if office.LoadClosing(h) != nil {
		return errors.New("closing time is already under way: sb office close --cancel stops it")
	}
	b, err := json.Marshal(job{Do: "closing-time", Root: h.Root})
	if err != nil {
		return err
	}
	cmd := exec.Command(sbBin(), "job")
	cmd.Stdin = strings.NewReader(string(b))
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Stdout, cmd.Stderr = nil, nil
	if err := cmd.Start(); err != nil {
		return err
	}
	_ = cmd.Process.Release()
	return nil
}

// cancelClosing: sb office close --cancel.
func cancelClosing(c *herdr.Client, h *hive.Hive) error {
	if err := office.CancelClosing(c, h); err != nil {
		return err
	}
	fmt.Println("closing time cancelled: the agents were told to go on")
	return nil
}
