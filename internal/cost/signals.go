package cost

// More breaker signals (Scranton Branch src/main/breaker.ts arms (a)-(c)),
// read from the same hooks as the caps:
//   - error storm: error_storm API errors (transcript error records that
//     are not a usage limit, and StopFailure hook events) within
//     error_window_secs;
//   - token velocity: more than token_velocity_per_min work tokens a
//     minute, measured over the last few minutes of ingests;
//   - no progress: no_progress_mins without a file written, a hive message
//     sent or a human prompt while the agent keeps spending; a cheap scan
//     of its folder (or worktree) for a newer file clears it first (a
//     shell tool writes files too).
// A trip climbs a ladder, one step per ladder_step_secs while the signal
// holds: warn (log and toast), steer (a note in the running turn), then,
// only when breaker_ladder asks for it, halt (as the caps do) and stop (the
// router closes the agent's pane). A signal that clears resets the ladder.
// Every step is kept in State.Trips (the Cost view, sb limits list).

import (
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
	"time"

	"scranton-branch-herdr/internal/hive"
)

// Sample is the agent's work tokens today at a time.
type Sample struct {
	At   time.Time `json:"at"`
	Work int64     `json:"work"`
}

// Trip is one step of the ladder.
type Trip struct {
	At     time.Time `json:"at"`
	Signal string    `json:"signal"` // errors | velocity | noprogress
	Action string    `json:"action"` // warn | steer | halt | stop | clear
	Why    string    `json:"why"`
}

// Ladder steps.
const (
	stepWarn = 1 + iota
	stepSteer
	stepHalt
	stepStop
)

var stepNames = map[int]string{stepWarn: "warn", stepSteer: "steer", stepHalt: "halt", stepStop: "stop"}

const (
	maxErrors  = 64
	maxSamples = 64
	maxTrips   = 20
	sampleKeep = 30 * time.Minute
	velWindow  = 5 * time.Minute
)

// ScanEvery: how often the no-progress arm may walk the agent's folder; a
// variable for tests.
var ScanEvery = time.Minute

// scanCap: entries one walk looks at, at most.
const scanCap = 20000

// SignalCaps are the defaults filled in.
type SignalCaps struct {
	ErrorStorm  int
	ErrorWindow time.Duration
	Velocity    int64
	NoProgress  time.Duration
	Top         int // the highest step: steer, halt or stop
	Step        time.Duration
}

// Signals reads the office's settings for the new arms.
func Signals(c hive.Caps) SignalCaps {
	s := SignalCaps{ErrorStorm: c.ErrorStorm, ErrorWindow: time.Duration(c.ErrorWindowSecs) * time.Second,
		Velocity: c.TokenVelocity, NoProgress: time.Duration(c.NoProgressMins) * time.Minute, Step: time.Duration(c.LadderStepSecs) * time.Second}
	switch {
	case s.ErrorStorm == 0:
		s.ErrorStorm = 5
	case s.ErrorStorm < 0:
		s.ErrorStorm = 0
	}
	if s.ErrorWindow <= 0 {
		s.ErrorWindow = 5 * time.Minute
	}
	if s.Step <= 0 {
		s.Step = 2 * time.Minute
	}
	switch strings.ToLower(c.BreakerLadder) {
	case "halt":
		s.Top = stepHalt
	case "stop", "hardstop", "hard-stop":
		s.Top = stepStop
	default:
		s.Top = stepSteer
	}
	return s
}

// NoteError counts one API error at t.
func (s *State) NoteError(t time.Time) {
	s.Errors = append(s.Errors, t)
	if len(s.Errors) > maxErrors {
		s.Errors = s.Errors[len(s.Errors)-maxErrors:]
	}
}

// noteSample keeps the work tokens at now (ingest calls it).
func (s *State) noteSample(now time.Time) {
	if n := len(s.Samples); n > 0 && s.Samples[n-1].Work > s.Work {
		s.Samples = nil // a new day
	}
	s.Samples = append(s.Samples, Sample{now, s.Work})
	i := 0
	for i < len(s.Samples)-1 && now.Sub(s.Samples[i].At) > sampleKeep {
		i++
	}
	s.Samples = s.Samples[i:]
	if len(s.Samples) > maxSamples {
		s.Samples = s.Samples[len(s.Samples)-maxSamples:]
	}
}

// workSince: the work tokens spent since t (by the samples), and whether
// the samples reach back that far.
func (s State) workSince(t time.Time) (int64, bool) {
	if len(s.Samples) == 0 {
		return 0, false
	}
	base := -1
	for i, x := range s.Samples {
		if !x.At.After(t) {
			base = i
		}
	}
	if base < 0 {
		return s.Samples[len(s.Samples)-1].Work - s.Samples[0].Work, false
	}
	return s.Samples[len(s.Samples)-1].Work - s.Samples[base].Work, true
}

// velocity: work tokens a minute over the last velWindow (at least a minute
// of samples), 0 when it cannot be told.
func (s State) velocity(now time.Time) float64 {
	if len(s.Samples) < 2 {
		return 0
	}
	last := s.Samples[len(s.Samples)-1]
	first := s.Samples[0]
	for _, x := range s.Samples {
		if now.Sub(x.At) <= velWindow {
			first = x
			break
		}
	}
	mins := last.At.Sub(first.At).Minutes()
	if mins < 1 {
		return 0
	}
	return float64(last.Work-first.Work) / mins
}

// Signal is what trips now ("" nothing) and why. cwdNewer says whether a
// file in the agent's folder is newer than a time (nil: not checked).
func Signal(c SignalCaps, s *State, now time.Time, cwdNewer func(time.Time) (time.Time, bool)) (sig, why string) {
	if c.ErrorStorm > 0 {
		n := 0
		for _, t := range s.Errors {
			if now.Sub(t) <= c.ErrorWindow {
				n++
			}
		}
		if n >= c.ErrorStorm {
			return "errors", fmt.Sprintf("error storm: %d API errors in %s", n, fmtDur(c.ErrorWindow))
		}
	}
	if c.Velocity > 0 {
		if v := s.velocity(now); v > float64(c.Velocity) {
			return "velocity", fmt.Sprintf("token velocity: %d work tokens/min (over %d/min)", int64(v), c.Velocity)
		}
	}
	if c.NoProgress > 0 {
		if s.LastProgress.IsZero() {
			s.LastProgress = now
		}
		if now.Sub(s.LastProgress) >= c.NoProgress {
			spent, _ := s.workSince(now.Add(-c.NoProgress))
			if spent > 0 {
				if cwdNewer != nil && now.Sub(s.LastScan) >= ScanEvery {
					s.LastScan = now
					if t, ok := cwdNewer(s.LastProgress); ok {
						s.LastProgress = t
						return "", ""
					}
				}
				if now.Sub(s.LastProgress) >= c.NoProgress {
					return "noprogress", fmt.Sprintf("no progress: nothing written or sent in %s while spending %d tokens", fmtDur(now.Sub(s.LastProgress)), spent)
				}
			}
		}
	}
	return "", ""
}

func fmtDur(d time.Duration) string {
	if d >= time.Hour {
		return fmt.Sprintf("%dh%02dm", int(d.Hours()), int(d.Minutes())%60)
	}
	if d >= time.Minute {
		return fmt.Sprintf("%d min", int(d.Minutes()))
	}
	return fmt.Sprintf("%ds", int(d.Seconds()))
}

// climb moves the ladder for what Signal said. It returns the step taken
// now (0: none) for the caller to act on.
func climb(c SignalCaps, s *State, sig, why string, now time.Time) int {
	if sig == "" {
		if s.Signal != "" {
			s.addTrip(Trip{At: now, Signal: s.Signal, Action: "clear", Why: "cleared"})
			s.Signal, s.Level, s.LevelAt = "", 0, time.Time{}
		}
		return 0
	}
	if sig != s.Signal {
		s.Signal, s.Level, s.LevelAt = sig, stepWarn, now
	} else if s.Level < c.Top && now.Sub(s.LevelAt) >= c.Step {
		s.Level++
		s.LevelAt = now
	} else {
		return 0
	}
	s.addTrip(Trip{At: now, Signal: sig, Action: stepNames[s.Level], Why: why})
	return s.Level
}

func (s *State) addTrip(t Trip) {
	t.Why = hive.Clean(t.Why, 200)
	s.Trips = append(s.Trips, t)
	if len(s.Trips) > maxTrips {
		s.Trips = s.Trips[len(s.Trips)-maxTrips:]
	}
}

// LastTrip is the ladder step in force, nil when no signal holds.
func (s State) LastTrip() *Trip {
	if s.Signal == "" {
		return nil
	}
	for i := len(s.Trips) - 1; i >= 0; i-- {
		if s.Trips[i].Signal == s.Signal && s.Trips[i].Action != "clear" {
			return &s.Trips[i]
		}
	}
	return nil
}

func signalSteer(sig, why string, c SignalCaps) string {
	next := "If it goes on, the office tells the human."
	if c.Top >= stepHalt {
		next = fmt.Sprintf("If it goes on for %s more, the office halts you.", fmtDur(c.Step))
	}
	switch sig {
	case "errors":
		return "Office breaker: " + why + ". Retrying is not working: stop, do not loop on the failing call, reply to whoever asked (hive_reply) with what fails. " + next
	case "velocity":
		return "Office breaker: " + why + ". You are spending very fast: finish the current step with less output, avoid re-reading large files, and reply with what you have (hive_reply). " + next
	}
	return "Office breaker: " + why + ". If you are stuck, say so now with hive_reply instead of going on; write your progress down. " + next
}

// signalStep runs the new arms for one hook (called under the agent's lock,
// after the caps said nothing). It returns a verdict like Evaluate's.
func signalStep(h *hive.Hive, name string, caps hive.Caps, s *State, cwd string, now time.Time) Verdict {
	c := Signals(caps)
	var newer func(time.Time) (time.Time, bool)
	if cwd != "" {
		newer = func(t time.Time) (time.Time, bool) { return NewestAfter(cwd, t) }
	}
	sig, why := Signal(c, s, now, newer)
	step := climb(c, s, sig, why, now)
	switch step {
	case 0:
		return Verdict{}
	case stepWarn:
		h.Log(map[string]any{"kind": "breaker-trip", "agent": name, "signal": sig, "action": "warn", "reason": why})
		notify(name+": breaker "+sig, why)
		return Verdict{}
	case stepSteer:
		h.Log(map[string]any{"kind": "breaker-trip", "agent": name, "signal": sig, "action": "steer", "reason": why})
		notify(name+" steered by the office breaker", why)
		return Verdict{Key: fmt.Sprintf("signal:%s:%d", sig, now.Unix()), Why: why, Steer: signalSteer(sig, why, c)}
	case stepHalt:
		return Verdict{Halt: true, Key: "signal:" + sig, Why: why}
	case stepStop:
		s.StopReq = true
		h.Log(map[string]any{"kind": "breaker-trip", "agent": name, "signal": sig, "action": "stop", "reason": why})
		return Verdict{Halt: true, Key: "signal:" + sig, Why: why + " (stopped)"}
	}
	return Verdict{}
}

// NewestAfter walks dir (no hidden folders, no node_modules, at most
// scanCap entries) for a regular file changed after t; its time.
func NewestAfter(dir string, t time.Time) (time.Time, bool) {
	var found time.Time
	n := 0
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		n++
		if n > scanCap {
			return filepath.SkipAll
		}
		if d.IsDir() {
			if p != dir && (strings.HasPrefix(d.Name(), ".") || d.Name() == "node_modules") {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		if info, err := d.Info(); err == nil && info.ModTime().After(t) && info.ModTime().After(found) {
			found = info.ModTime()
		}
		return nil
	})
	return found, !found.IsZero()
}

// TakeStop: the router asks whether the breaker wants name's pane closed
// (the top of a "stop" ladder), and clears the request.
func TakeStop(h *hive.Hive, name string) (why string, ok bool) {
	if !LoadState(h, name).StopReq {
		return "", false
	}
	s := Update(h, name, func(s *State) { s.StopReq = false })
	return s.Reason, true
}
