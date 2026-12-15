// Package procinfo reads what sb needs to know about other processes, on
// Linux from /proc and elsewhere (macOS) from ps(1): there is no /proc on
// macOS. The ps output parsers are plain functions, tested on every OS.
package procinfo

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Proc is one process. Start and Args are filled by All on macOS only
// (Linux callers use /proc directly where they need more). Args from ps
// are the command line split at spaces: an argument holding a space is
// cut in two, which is good enough to find a subcommand.
type Proc struct {
	PID, PPID, PGID int
	Start           time.Time
	Args            []string
}

// All lists the processes of the machine.
func All() ([]Proc, error) {
	if runtime.GOOS == "linux" {
		return allLinux()
	}
	out, err := psOutput("-A", "-ww", "-o", "pid=,ppid=,pgid=,lstart=,command=")
	if err != nil {
		return nil, err
	}
	return ParsePs(out, time.Local), nil
}

// Cmdline is the command line of pid.
func Cmdline(pid int) ([]string, error) {
	if runtime.GOOS == "linux" {
		b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cmdline")
		if err != nil {
			return nil, err
		}
		return strings.Split(strings.TrimRight(string(b), "\x00"), "\x00"), nil
	}
	out, err := psOutput("-ww", "-p", strconv.Itoa(pid), "-o", "command=")
	if err != nil {
		return nil, err
	}
	f := strings.Fields(string(out))
	if len(f) == 0 {
		return nil, errors.New("no such process")
	}
	return f, nil
}

// Started is when pid started (macOS: from ps; Linux: not read, an error).
func Started(pid int) (time.Time, error) {
	if runtime.GOOS == "linux" {
		return time.Time{}, errors.New("not read on Linux")
	}
	out, err := psOutput("-p", strconv.Itoa(pid), "-o", "lstart=")
	if err != nil {
		return time.Time{}, err
	}
	return ParseLstart(strings.TrimSpace(string(out)), time.Local)
}

// RanReplaced: pid runs an old build of the executable at exe. Linux: the
// running file was deleted or renamed over. Elsewhere: the process started
// before the file at exe was last written (a replaced file is a new one).
func RanReplaced(pid int, exe string) bool {
	if runtime.GOOS == "linux" {
		l, err := os.Readlink(filepath.Join("/proc", strconv.Itoa(pid), "exe"))
		return err == nil && strings.HasSuffix(l, " (deleted)")
	}
	st, err := os.Stat(exe)
	if err != nil {
		return false
	}
	start, err := Started(pid)
	return err == nil && start.Before(st.ModTime())
}

func psOutput(args ...string) ([]byte, error) {
	cmd := exec.Command("ps", args...)
	cmd.Env = append(os.Environ(), "LC_ALL=C", "LANG=C") // lstart in English
	return cmd.Output()
}

// LstartLayout is ps -o lstart on macOS and Linux: "Mon Dec 15 10:11:12 2026".
const LstartLayout = "Mon Jan _2 15:04:05 2006"

// ParseLstart parses a ps lstart value.
func ParseLstart(s string, loc *time.Location) (time.Time, error) {
	return time.ParseInLocation(LstartLayout, strings.Join(strings.Fields(s), " "), loc)
}

// ParsePs parses `ps -A -ww -o pid=,ppid=,pgid=,lstart=,command=`: three
// numbers, five words of start time, then the command line. A line that
// does not parse is skipped.
func ParsePs(out []byte, loc *time.Location) []Proc {
	var ps []Proc
	for _, line := range bytes.Split(out, []byte("\n")) {
		f := strings.Fields(string(line))
		if len(f) < 9 {
			continue
		}
		pid, e1 := strconv.Atoi(f[0])
		ppid, e2 := strconv.Atoi(f[1])
		pgid, e3 := strconv.Atoi(f[2])
		start, e4 := ParseLstart(strings.Join(f[3:8], " "), loc)
		if e1 != nil || e2 != nil || e3 != nil || e4 != nil {
			continue
		}
		ps = append(ps, Proc{PID: pid, PPID: ppid, PGID: pgid, Start: start, Args: f[8:]})
	}
	return ps
}

func allLinux() ([]Proc, error) {
	stats, err := filepath.Glob("/proc/[0-9]*/stat")
	if err != nil {
		return nil, err
	}
	var ps []Proc
	for _, p := range stats {
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		// pid (comm) state ppid pgrp …: comm may hold spaces and parentheses.
		f := strings.Fields(string(b[bytes.LastIndexByte(b, ')')+1:]))
		pid, _ := strconv.Atoi(filepath.Base(filepath.Dir(p)))
		if len(f) > 2 {
			ppid, _ := strconv.Atoi(f[1])
			pgid, _ := strconv.Atoi(f[2])
			ps = append(ps, Proc{PID: pid, PPID: ppid, PGID: pgid})
		}
	}
	return ps, nil
}

// Leader is the child of pid that leads its own process group, or 0.
func Leader(ps []Proc, pid int) int {
	for _, p := range ps {
		if p.PPID == pid && p.PGID == p.PID {
			return p.PID
		}
	}
	return 0
}
