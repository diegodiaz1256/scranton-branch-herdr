package main

import (
	"errors"
	"flag"
	"fmt"
	"strings"
	"time"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

const scheduleUsage = `usage: sb schedule
  list
  add "<text>" (--every 2h | --weekly "mon,fri 09:00" | --cron "0 9 * * 1-5" | --at "2026-12-24 09:00")
      [--to <agent>|temp|temp:<agent>] [--name LABEL] [--message] [--paused]
  edit <id> [the same flags, --text "<text>"]
  pause <id> | resume <id> | run <id> | remove <id>`

func init() {
	register("schedule", "tasks and messages to agents on a clock: list | add | edit | pause | resume | run | remove", cmdSchedule)
}

// parseMixed parses flags that may come before or after the words.
func parseMixed(fs *flag.FlagSet, args []string) ([]string, error) {
	var words []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		args = fs.Args()
		if len(args) == 0 {
			return words, nil
		}
		words, args = append(words, args[0]), args[1:]
	}
}

func cmdSchedule(args []string) error {
	sub := "list"
	if len(args) > 0 {
		sub, args = args[0], args[1:]
	}
	c, h, err := openHive()
	if err != nil {
		return err
	}
	if sub == "wake" { // internal: the office's clock (office.RunClock)
		office.RunClock(c, h, office.RealClock(), func() { _, _ = office.RouteAndWake(c, h) })
		return nil
	}
	fs := flag.NewFlagSet("schedule "+sub, flag.ContinueOnError)
	every := fs.String("every", "", "interval: 30m, 2h, 1d, 1w")
	weekly := fs.String("weekly", "", "days and time: \"mon,fri 09:00\", \"weekdays 09:00\", \"daily 18:00\"")
	cron := fs.String("cron", "", "cron rule, local time: \"0 9 * * 1-5\"")
	at := fs.String("at", "", "once: \"2026-12-24 09:00\", 09:00 or +2h")
	to := fs.String("to", "", "agent, temp, or temp:<agent> (default: the orchestrator)")
	name := fs.String("name", "", "label")
	text := fs.String("text", "", "what to ask for")
	message := fs.Bool("message", false, "a message that needs no answer, not a task")
	paused := fs.Bool("paused", false, "add it switched off")
	words, err := parseMixed(fs, args)
	if err != nil {
		return err
	}
	set := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
	now := time.Now()
	rule, timed, err := office.ParseRule(*every, *weekly, *cron, *at, now)
	if err != nil {
		return err
	}
	act := "request"
	if *message {
		act = "inform"
	}
	one := func() (string, error) {
		if len(words) != 1 {
			return "", errors.New(scheduleUsage)
		}
		return words[0], nil
	}
	var s office.Schedule
	switch sub {
	case "list", "ls":
		fmt.Println(scheduleText(h, now))
		return nil
	case "add":
		body := strings.TrimSpace(*text + " " + strings.Join(words, " "))
		if body == "" || !timed {
			return errors.New(scheduleUsage)
		}
		s, err = office.AddSchedule(h, office.Schedule{Label: *name, Body: body, To: *to, Act: act, Rule: rule, Enabled: !*paused}, "human", now)
	case "edit":
		id, e := one()
		if e != nil {
			return e
		}
		s, err = office.UpdateSchedule(h, id, "human", now, func(s *office.Schedule) {
			if set["name"] {
				s.Label = *name
			}
			if set["text"] {
				s.Body = *text
			}
			if set["to"] {
				s.To = *to
			}
			if set["message"] {
				s.Act = act
			}
			if timed {
				s.Rule = rule
			}
		})
	case "pause", "resume":
		id, e := one()
		if e != nil {
			return e
		}
		s, err = office.EnableSchedule(h, id, sub == "resume", "human", now)
	case "remove", "rm":
		id, e := one()
		if e != nil {
			return e
		}
		if err := office.RemoveSchedule(h, id, "human"); err != nil {
			return err
		}
		fmt.Println(id, "removed")
		return nil
	case "run":
		id, e := one()
		if e != nil {
			return e
		}
		note, err := office.RunNow(c, h, id, sbBin(), now)
		if err != nil {
			return err
		}
		_, _ = office.RouteAndWake(c, h)
		fmt.Printf("%s: %s\n", id, note)
		return nil
	default:
		return errors.New(scheduleUsage)
	}
	if err != nil {
		return err
	}
	office.EnsureClock(c, h, sbBin())
	fmt.Printf("%s  \"%s\"  %s  to %s  %s\n", s.ID, hive.Clean(s.Label, 60), s.Rule, s.To, scheduleState(s, now))
	if s.Enabled && !office.IsActive(c, h) {
		fmt.Println("the office is closed: schedules run only while it is open")
	}
	return nil
}

func scheduleState(s office.Schedule, now time.Time) string {
	if !s.Enabled {
		if s.At != nil && !s.LastRun.IsZero() {
			return "done"
		}
		return "paused"
	}
	return "next " + office.WhenText(s.Next(now), now)
}

func scheduleText(h *hive.Hive, now time.Time) string {
	var b strings.Builder
	for _, s := range office.Schedules(h) {
		fmt.Fprintf(&b, "%-22s %-28s %-24s to %-14s %s", s.ID, hive.Clean(s.Label, 28), s.Rule, s.To, scheduleState(s, now))
		if !s.LastRun.IsZero() {
			fmt.Fprintf(&b, "  (last %s: %s)", s.LastRun.Local().Format("Jan 2 15:04"), hive.Clean(s.LastNote, 80))
		}
		b.WriteByte('\n')
	}
	if h.OfficePaused() {
		b.WriteString("the office is paused: nothing runs until sb resume\n")
	}
	return strings.TrimRight(b.String(), "\n")
}
