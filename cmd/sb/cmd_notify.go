package main

// sb waiting (what waits for the human, in every open office) and sb notify
// (how sb tells them): internal/office waiting.go, notice.go, attend.go.

import (
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

const notifyUsage = `usage: sb notify                      what is set
  remind 2,5,15 | off              tell me again after these minutes, then every 15 (the last one)
  desktop on | off                 also a desktop notification (Windows on WSL, notify-send, macOS)
  dnd on | off | 45m | 18:00       do not disturb: nothing pops up; the indicator stays
  set KIND LEVEL                   approval, crash, limit, mail, done · insist, notify, quiet, off
  test                             show one of each`

func registerNotifyCmds() {
	register("waiting", "what waits for you in every open office: sb waiting [--json | --line]", cmdWaiting)
	register("notify", "how sb tells you: sb notify [remind | desktop | dnd | set | test]", func(args []string) error { return cmdNotify(os.Stdout, args, time.Now()) })
	register("attend", "internal: the reminders, while something waits for you", func([]string) error {
		office.Attend(herdr.New(), 24*time.Hour)
		return nil
	})
}

type waitingJSON struct {
	V     int               `json:"v"`
	Line  string            `json:"line"` // "" when nothing waits
	Items []office.WaitItem `json:"items"`
}

func cmdWaiting(args []string) error {
	args, asJSON := hasJSON(args)
	l, now := office.WaitingAll(herdr.New()), time.Now()
	line := office.WaitLine(l, now)
	switch {
	case asJSON:
		if l == nil {
			l = []office.WaitItem{}
		}
		return printJSON(waitingJSON{V: jsonVersion, Line: line, Items: l})
	case len(args) == 1 && args[0] == "--line": // herdr's tab bar (sb keys install)
		if line != "" {
			fmt.Println("🔴 " + line)
		}
		return nil
	case len(args) > 0:
		return errors.New("usage: sb waiting [--json | --line]")
	}
	if line == "" {
		fmt.Println("nothing waits for you")
		return nil
	}
	fmt.Println(line)
	for _, w := range l {
		fmt.Printf("%-10s %-14s %-12s %-10s %s\n", office.WaitTime(w.At, now), hive.Clean(w.Agent, 32), hive.Clean(w.Office, 32), w.Kind, hive.Clean(w.What, 200))
		if w.Why != "" {
			fmt.Printf("%-10s why: %s\n", "", w.Why)
		}
	}
	return nil
}

func cmdNotify(out io.Writer, args []string, now time.Time) error {
	p := office.LoadNotify()
	usage := errors.New(notifyUsage)
	switch {
	case len(args) == 0 || args[0] == "status":
	case args[0] == "test" && len(args) == 1:
		toast, desktop := office.TestNotice(herdr.New())
		fmt.Fprintf(out, "herdr toast: %s\ndesktop: %s\n", toast, desktop)
		return nil
	case args[0] == "remind" && len(args) == 2:
		r, err := office.ParseRemind(args[1])
		if err != nil {
			return err
		}
		p.Remind = &r
	case args[0] == "desktop" && len(args) == 2 && (args[1] == "on" || args[1] == "off"):
		p.Desktop = args[1] == "on"
	case args[0] == "dnd" && len(args) == 2:
		p.DND, p.DNDUntil = false, time.Time{}
		switch args[1] {
		case "on":
			p.DND = true
		case "off":
		default:
			until, err := dndUntil(args[1], now)
			if err != nil {
				return err
			}
			p.DNDUntil = until
		}
	case args[0] == "set" && len(args) == 3 && slices.Contains(office.NoticeKinds, args[1]) && slices.Contains(office.NoticeLevels, args[2]):
		if p.Levels == nil {
			p.Levels = map[string]string{}
		}
		p.Levels[args[1]] = args[2]
	default:
		return usage
	}
	if len(args) > 0 && args[0] != "status" {
		if err := office.SaveNotify(p); err != nil {
			return err
		}
	}
	steps := "never"
	if r := p.Reminders(); len(r) > 0 {
		var s []string
		for _, m := range r {
			s = append(s, strconv.Itoa(m))
		}
		steps = "after " + strings.Join(s, ", ") + " min, then every " + s[len(s)-1]
	}
	fmt.Fprintf(out, "remind:  %s\ndesktop: %s\n", steps, map[bool]string{true: "on", false: "off"}[p.Desktop])
	switch {
	case p.DND:
		fmt.Fprintln(out, "dnd:     on")
	case now.Before(p.DNDUntil):
		fmt.Fprintln(out, "dnd:     until "+p.DNDUntil.Local().Format("Jan 2 15:04"))
	default:
		fmt.Fprintln(out, "dnd:     off")
	}
	for _, k := range office.NoticeKinds {
		fmt.Fprintf(out, "%-8s %s\n", k+":", p.Level(k))
	}
	return nil
}

// dndUntil reads "45m", "2h" or the next "18:00".
func dndUntil(s string, now time.Time) (time.Time, error) {
	if d, err := time.ParseDuration(s); err == nil && d > 0 && d <= 7*24*time.Hour {
		return now.Add(d), nil
	}
	if t, err := time.ParseInLocation("15:04", s, now.Location()); err == nil {
		u := time.Date(now.Year(), now.Month(), now.Day(), t.Hour(), t.Minute(), 0, 0, now.Location())
		if !u.After(now) {
			u = u.AddDate(0, 0, 1)
		}
		return u, nil
	}
	return time.Time{}, errors.New("dnd: on, off, a time to last (45m, 2h) or a time of day (18:00)")
}
