package office

// Schedules: a task or a message to an agent on an interval, by a calendar
// rule or once. Ported from the original app's missions (config.ts,
// missionRequests.ts, weeklySchedule.ts and the timers of index.ts). The
// rule arithmetic is internal/schedule; this file keeps the list and runs
// what is due.
//
// The list is hive/control/schedules.json: no agent can write there. The
// orchestrator asks for changes with files in agents/<id>/schedule/
// (ProcessScheduleRequests), like the original.
//
// A run is stamped and saved BEFORE its message is sent, under a lock, so
// however many router passes look at once it runs once; a crash in between
// loses a run, it never repeats one. Missed runs count as one.

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/schedule"
)

// Schedule is one entry of the list.
type Schedule struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	// To: an agent, "temp" (one temp per run) or "temp:<agent>" (a one-job
	// copy of that agent).
	To   string `json:"to"`
	Act  string `json:"act"` // request (a task, it wants a done) | inform (a message)
	Body string `json:"body"`
	Kind string `json:"kind,omitempty"` // "" | standup | heartbeat (built in)
	schedule.Rule
	Enabled  bool      `json:"enabled"`
	Created  time.Time `json:"created"`
	Since    time.Time `json:"since,omitempty"` // last resumed or re-timed: runs before it are not owed
	LastRun  time.Time `json:"last_run,omitempty"`
	NotUntil time.Time `json:"not_until,omitempty"` // heartbeat: backing off
	By       string    `json:"by"`                  // human | the agent that asked
	LastMsg  string    `json:"last_msg,omitempty"`
	LastTo   string    `json:"last_to,omitempty"`
	LastNote string    `json:"last_note,omitempty"` // what the last run did
}

// Limits on what is scheduled (missionRequests.ts).
const (
	MaxSchedules = 50
	// MinAgentGap: a schedule is a prompt to an agent, so spend. The
	// orchestrator may not ask for one tighter than this.
	MinAgentGap = 5 * time.Minute

	heartbeatQuiet = 5 * time.Minute
	heartbeatBack  = 2.5
)

// BuiltIn: switched and re-timed, never rewritten or removed.
func (s Schedule) BuiltIn() bool { return s.Kind != "" }

func (s Schedule) floor() time.Time {
	f := s.Created
	for _, t := range []time.Time{s.Since, s.LastRun} {
		if t.After(f) {
			f = t
		}
	}
	return f
}

// Next is when it runs next, as far as the clock goes (zero: never, or
// switched off).
func (s Schedule) Next(now time.Time) time.Time {
	if !s.Enabled {
		return time.Time{}
	}
	n := s.Rule.Next(now.Local(), s.floor())
	if !n.IsZero() && n.Before(s.NotUntil) {
		return s.NotUntil
	}
	return n
}

func (s Schedule) due(now time.Time) bool {
	return s.Enabled && !now.Before(s.NotUntil) && s.Rule.Due(now.Local(), s.floor())
}

// builtIns ship switched off: nothing runs that the human did not ask for.
func builtIns() []Schedule {
	return []Schedule{
		{ID: "ops-standup", Label: "Hourly ops standup", To: "god", Act: "request", Kind: "standup", Rule: schedule.Rule{Every: "1h"}, By: "sb",
			Body: "Hourly ops standup. Review every agent: who is doing what, and confirm each is still running (not stalled or idle-stale). Check tasks.json: are in-flight tasks on track, and is anything blocked or unowned? Flag stale agents and at-risk tasks, and keep the board accurate."},
		{ID: "heartbeat", Label: "Floor heartbeat", To: "god", Act: "request", Kind: "heartbeat", Rule: schedule.Rule{Every: "2m"}, By: "sb",
			Body: "When the floor has been quiet for 5 minutes, or the orchestrator has mail it did not read, it gets a digest and re-engages whoever is stalled."},
	}
}

func schedulesPath(h *hive.Hive) string { return filepath.Join(h.Root, "control", "schedules.json") }

// Schedules is the office's list, the built-ins included.
func Schedules(h *hive.Hive) []Schedule {
	l, _ := readSchedules(h)
	return l
}

func readSchedules(h *hive.Hive) ([]Schedule, error) {
	var l []Schedule
	b, err := hive.ReadNoFollow(h.Root, schedulesPath(h))
	if err == nil {
		if err = json.Unmarshal(b, &l); err != nil {
			return nil, fmt.Errorf("%s: %w", schedulesPath(h), err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	for _, b := range builtIns() {
		if !slices.ContainsFunc(l, func(s Schedule) bool { return s.ID == b.ID }) {
			l = append(l, b)
		}
	}
	// The human's own first, the built-ins after them.
	slices.SortStableFunc(l, func(a, b Schedule) int { return len(a.Kind) - len(b.Kind) })
	return l, nil
}

// editSchedules changes the list under its lock; an error changes nothing.
func editSchedules(h *hive.Hive, fn func(l []Schedule) ([]Schedule, error)) error {
	defer h.Lock("schedules")()
	l, err := readSchedules(h)
	if err != nil {
		return err
	}
	if l, err = fn(l); err != nil {
		return err
	}
	return hive.WriteNoFollow(h.Root, schedulesPath(h), mustJSON(l), 0o644)
}

func findSchedule(l []Schedule, id string) (int, error) {
	id = strings.TrimSpace(id)
	for i, s := range l {
		if s.ID == id {
			return i, nil
		}
	}
	return -1, fmt.Errorf("there is no schedule %q (sb schedule list)", hive.Clean(id, 60))
}

// parseTarget reads a schedule's "to".
func parseTarget(to string) (temp bool, agent string) {
	if to == "temp" {
		return true, ""
	}
	if a, ok := strings.CutPrefix(to, "temp:"); ok {
		return true, a
	}
	return false, to
}

func checkSchedule(h *hive.Hive, s *Schedule, now time.Time) error {
	s.Label = hive.Clean(s.Label, 80)
	s.Body = strings.TrimSpace(s.Body)
	if !s.BuiltIn() {
		if s.Body == "" {
			return errors.New("say what to ask for")
		}
		if len([]rune(s.Body)) > maxObjective {
			return fmt.Errorf("the text is over %d characters: put it in a file under research/ and give its path", maxObjective)
		}
		if s.Label == "" {
			s.Label = hive.Clean(firstWords(s.Body, 60), 60)
		}
		s.To = orDefault(strings.TrimSpace(s.To), h.Office().Orchestrator)
		temp, agent := parseTarget(s.To)
		if !temp && agent == "god" {
			agent = h.Office().Orchestrator
			s.To = agent
		}
		if agent != "" {
			r, err := h.Role(agent)
			if err != nil {
				return fmt.Errorf("there is no agent %q: send it to an agent, to temp, or to temp:<agent>", hive.Clean(agent, 40))
			}
			if temp && (r.Orchestrator || agent == h.Office().Orchestrator) {
				return errors.New("the orchestrator cannot be cloned into a temp")
			}
		}
		switch s.Act {
		case "":
			s.Act = "request"
		case "request", "inform":
		default:
			return fmt.Errorf("act %q: request (a task) or inform (a message)", hive.Clean(s.Act, 20))
		}
		if temp {
			s.Act = "request" // a temp without a task has nothing to do
		}
	}
	if err := s.Rule.Check(now.Local()); err != nil {
		return err
	}
	if s.Kind == "heartbeat" && s.Every == "" {
		return errors.New("the heartbeat takes an interval (every 2m)")
	}
	return nil
}

// AddSchedule adds one. by is "human" or the agent that asked.
func AddSchedule(h *hive.Hive, s Schedule, by string, now time.Time) (Schedule, error) {
	s.Kind, s.By, s.Created, s.LastRun, s.Since = "", by, now, time.Time{}, time.Time{}
	if err := checkSchedule(h, &s, now); err != nil {
		return s, err
	}
	if err := checkAgentGap(s, by, now); err != nil {
		return s, err
	}
	err := editSchedules(h, func(l []Schedule) ([]Schedule, error) {
		if len(l)-len(builtIns()) >= MaxSchedules {
			return nil, fmt.Errorf("the office already has %d schedules: remove one first", MaxSchedules)
		}
		base := orDefault(slug(orDefault(s.ID, s.Label), 40), "schedule")
		s.ID = base
		for i := 2; slices.ContainsFunc(l, func(x Schedule) bool { return x.ID == s.ID }); i++ {
			s.ID = fmt.Sprintf("%s-%d", base, i)
		}
		return append(l, s), nil
	})
	if err == nil {
		h.Log(map[string]any{"kind": "schedule-add", "id": s.ID, "to": s.To, "when": s.Rule.String(), "by": by})
	}
	return s, err
}

func checkAgentGap(s Schedule, by string, now time.Time) error {
	if by == "human" || s.At != nil {
		return nil
	}
	if g := s.Rule.MinGap(now.Local()); g < MinAgentGap {
		return fmt.Errorf("%s is too often: at least %d minutes between two runs", s.Rule.String(), int(MinAgentGap.Minutes()))
	}
	return nil
}

// UpdateSchedule changes one with fn; what it may change of a built-in is
// when it runs and whether it is on.
func UpdateSchedule(h *hive.Hive, id, by string, now time.Time, fn func(*Schedule)) (Schedule, error) {
	var out Schedule
	err := editSchedules(h, func(l []Schedule) ([]Schedule, error) {
		i, err := findSchedule(l, id)
		if err != nil {
			return nil, err
		}
		old, s := l[i], l[i]
		fn(&s)
		s.ID, s.Kind, s.By, s.Created, s.LastRun = old.ID, old.Kind, old.By, old.Created, old.LastRun
		if old.BuiltIn() && (s.Label != old.Label || s.To != old.To || s.Act != old.Act || s.Body != old.Body) {
			return nil, fmt.Errorf("%s is built in: it can be paused, resumed and re-timed, not rewritten", id)
		}
		retimed := s.Rule.String() != old.Rule.String()
		if err := checkSchedule(h, &s, now); err != nil {
			return nil, err
		}
		if retimed {
			if err := checkAgentGap(s, by, now); err != nil {
				return nil, err
			}
		}
		if retimed || s.Enabled && !old.Enabled {
			s.Since, s.NotUntil = now, time.Time{}
		}
		if s.Enabled && s.At != nil && !s.At.After(s.floor()) {
			return nil, fmt.Errorf("%s already ran or its time passed: give it a new time", id)
		}
		l[i], out = s, s
		return l, nil
	})
	if err == nil {
		h.Log(map[string]any{"kind": "schedule-update", "id": id, "enabled": out.Enabled, "when": out.Rule.String(), "by": by})
	}
	return out, err
}

// EnableSchedule resumes or pauses one.
func EnableSchedule(h *hive.Hive, id string, on bool, by string, now time.Time) (Schedule, error) {
	return UpdateSchedule(h, id, by, now, func(s *Schedule) { s.Enabled = on })
}

// RemoveSchedule deletes one (a built-in is only switched off).
func RemoveSchedule(h *hive.Hive, id, by string) error {
	err := editSchedules(h, func(l []Schedule) ([]Schedule, error) {
		i, err := findSchedule(l, id)
		if err != nil {
			return nil, err
		}
		if l[i].BuiltIn() {
			return nil, fmt.Errorf("%s is built in: pause it instead (sb schedule pause %s)", l[i].ID, l[i].ID)
		}
		return slices.Delete(l, i, i+1), nil
	})
	if err == nil {
		h.Log(map[string]any{"kind": "schedule-remove", "id": id, "by": by})
	}
	return err
}

// RunDue runs what is due, once each. live is herdr's state. Returns the
// ids run. A paused or closed office runs nothing.
func RunDue(c *herdr.Client, h *hive.Hive, sbBin string, live map[string]herdr.Agent, now time.Time) []string {
	if h.OfficePaused() || !IsActive(c, h) || !slices.ContainsFunc(Schedules(h), func(s Schedule) bool { return s.due(now) || s.missed(now) }) {
		return nil
	}
	var run, missed []Schedule
	err := editSchedules(h, func(l []Schedule) ([]Schedule, error) {
		for i := range l {
			s := &l[i]
			if s.missed(now) {
				s.Enabled, s.LastNote = false, "missed: the office was closed at its time"
				missed = append(missed, *s)
				continue
			}
			if !s.due(now) {
				continue
			}
			why := s.hold(h, live, now)
			s.LastRun, s.LastNote = now, why
			if s.At != nil {
				s.Enabled = false
			}
			if why == "" {
				if s.Kind == "heartbeat" {
					d, _ := schedule.ParseEvery(s.Every)
					s.NotUntil = now.Add(time.Duration(float64(d) * heartbeatBack))
				}
				run = append(run, *s)
			}
		}
		return l, nil
	})
	if err != nil {
		return nil // not stamped: nothing is sent
	}
	for _, s := range missed {
		informSystem(h, "human", "Schedule missed: "+s.Label, "\""+s.Label+"\" was set for "+s.At.Local().Format("2006-01-02 15:04")+" and the office was closed for more than 6 hours after that. It did not run. Run it now with: sb schedule run "+s.ID)
	}
	var ids []string
	for _, s := range run {
		sendRun(c, h, s, sbBin, live, now)
		ids = append(ids, s.ID)
	}
	return ids
}

func (s Schedule) missed(now time.Time) bool { return s.Enabled && s.Rule.Missed(now, s.floor()) }

// hold is why a due run is skipped ("" : run it). The clock moves on either
// way: a skipped run is not owed.
func (s Schedule) hold(h *hive.Hive, live map[string]herdr.Agent, now time.Time) string {
	if s.stillWaiting(h) {
		return "skipped: the last run is still unread or running"
	}
	switch s.Kind {
	case "standup":
		if !s.LastRun.IsZero() && !floorActiveSince(h, live, s.LastRun) {
			return "skipped: nothing happened since the last one"
		}
	case "heartbeat":
		if _, up := live[h.Office().Orchestrator]; !up {
			return "skipped: the orchestrator is not running"
		}
		if !floorQuiet(h, live, now) && actionableMail(h) == 0 {
			return "the floor is busy"
		}
	}
	return ""
}

// stillWaiting: the last run's message is unread, or its temp still works.
// Runs never pile up in front of an agent that is busy or away.
func (s Schedule) stillWaiting(h *hive.Hive) bool {
	if s.LastTo == "" {
		return false
	}
	if t := LoadTemp(h, s.LastTo); t != nil {
		return true
	}
	return s.LastMsg != "" && slices.ContainsFunc(h.Pending(s.LastTo), func(m hive.Message) bool { return m.ID == s.LastMsg })
}

var schedulerSenders = []string{hive.Scheduler, "system", "heartbeat", "breaker"}

// actionableMail counts the orchestrator's unread mail from people and
// agents (not the office's own).
func actionableMail(h *hive.Hive) int {
	n := 0
	god := h.Office().Orchestrator
	pending := h.Pending(god)
	fresh := h.Unseen(god, "nudged", pending)
	for _, m := range pending {
		// One that needs no answer and that it was shown waits for nothing.
		open := hive.ExpectsReply(m) || slices.ContainsFunc(fresh, func(f hive.Message) bool { return f.ID == m.ID })
		if open && !slices.Contains(schedulerSenders, m.From) {
			n++
		}
	}
	return n
}

// lastEvent is the newest thing people or agents did on the floor.
func lastEvent(h *hive.Hive) time.Time {
	b := h.LogTail(512 << 10)
	if len(b) == 0 {
		return time.Time{}
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	for i := len(lines) - 1; i >= 0 && i >= len(lines)-500; i-- {
		var e struct {
			TS   time.Time `json:"ts"`
			Kind string    `json:"kind"`
			From string    `json:"from"`
		}
		if json.Unmarshal([]byte(lines[i]), &e) != nil {
			continue
		}
		if e.Kind == "chat" || e.Kind == "hire" || (e.Kind == "msg" && !slices.Contains(schedulerSenders, e.From)) {
			return e.TS
		}
	}
	return time.Time{}
}

func working(live map[string]herdr.Agent) bool {
	for _, a := range live {
		if a.Status != "idle" && a.Status != "done" {
			return true
		}
	}
	return false
}

func floorActiveSince(h *hive.Hive, live map[string]herdr.Agent, t time.Time) bool {
	return working(live) || lastEvent(h).After(t)
}

func floorQuiet(h *hive.Hive, live map[string]herdr.Agent, now time.Time) bool {
	return !working(live) && now.Sub(lastEvent(h)) >= heartbeatQuiet
}

// heartbeatDigest is bounded: names, counts and the board's head.
func heartbeatDigest(h *hive.Hive, live map[string]herdr.Agent, now time.Time) string {
	god := h.Office().Orchestrator
	var b strings.Builder
	if n := actionableMail(h); n > 0 {
		fmt.Fprintf(&b, "Floor heartbeat: %d message(s) from people or agents wait in your inbox. Read them now and act on them.\n", n)
	} else {
		fmt.Fprintf(&b, "Floor heartbeat: quiet for %d minutes.\n", int(min(now.Sub(lastEvent(h)), 24*time.Hour).Minutes()))
	}
	var names, unread []string
	for _, n := range h.Members() {
		if n == god {
			continue
		}
		names = append(names, n+" ("+orDefault(live[n].Status, "offline")+")")
		if k := h.CountMail(n, h.Pending(n)).Open(); k > 0 {
			unread = append(unread, fmt.Sprintf("%s %d", n, k))
		}
	}
	fmt.Fprintf(&b, "Agents: %s.\n", orDefault(strings.Join(names, ", "), "none"))
	if len(unread) > 0 {
		fmt.Fprintf(&b, "Open mail: %s.\n", strings.Join(unread, ", "))
	}
	if open := h.ReadFloor().Open; len(open) > 0 {
		b.WriteString("\nOpen requests:\n")
		for _, r := range open[:min(len(open), 10)] {
			fmt.Fprintf(&b, "- %s: \"%s\" from %s [%s]\n", r.Owner, hive.Clean(r.Subject, 80), r.From, r.ID)
		}
	}
	if board, err := hive.ReadNoFollow(h.Root, filepath.Join(h.Root, "board.md")); err == nil {
		lines := strings.Split(strings.TrimSpace(string(board)), "\n")
		b.WriteString("\nBoard (head):\n" + strings.Join(lines[:min(len(lines), 10)], "\n") + "\n")
	}
	b.WriteString("\nRe-engage anyone stalled or blocked and keep the board accurate, or rest if the work is done.")
	return b.String()
}

// sendRun delivers one run and records where it went.
func sendRun(c *herdr.Client, h *hive.Hive, s Schedule, sbBin string, live map[string]herdr.Agent, now time.Time) string {
	god := h.Office().Orchestrator
	temp, agent := parseTarget(s.To)
	to, body, note := agent, s.Body, ""
	if s.Kind != "" {
		to = god
	}
	if s.Kind == "heartbeat" {
		body = heartbeatDigest(h, live, now)
	}
	if temp {
		to = god
		switch {
		case sbBin == "":
			note = "no sb binary to start a temp with"
		case s.By != "human" && !AutoApproveHires(h):
			// An agent's schedule never hires past the human's review.
			note = "hires wait for the human's review in this office"
		default:
			res, err := StartTemp(c, h, "", TempJob{ID: s.ID, Name: s.Label, Objective: s.Body, CloneOf: agent}, "schedule", "", sbBin)
			if err == nil {
				recordRun(h, s.ID, res.Name, "", "started "+res.Name)
				return "started " + res.Name
			}
			note = err.Error()
		}
		body = "(No temp could be started for this run: " + strings.TrimSuffix(note, ".") + ". It is yours: do it or delegate it.)\n\n" + s.Body
		note = "no temp (" + note + "), sent to " + god
	} else if _, err := h.Role(to); err != nil {
		body = "(Scheduled for " + to + ", who is no longer in the office.)\n\n" + s.Body
		note = to + " is gone, sent to " + god
		to = god
	}
	m := h.Send(map[string]any{"to": to, "act": s.Act, "subject": s.Label, "body": body, "requires_reply": s.Act == "request"}, hive.Scheduler, nil)
	note = orDefault(note, "sent to "+to)
	recordRun(h, s.ID, to, m.ID, note)
	return note
}

func recordRun(h *hive.Hive, id, to, msg, note string) {
	_ = editSchedules(h, func(l []Schedule) ([]Schedule, error) {
		if i, err := findSchedule(l, id); err == nil {
			l[i].LastTo, l[i].LastMsg, l[i].LastNote = to, msg, note
		}
		return l, nil
	})
	h.Log(map[string]any{"kind": "schedule-run", "id": id, "to": to, "msg": msg, "note": note})
}

// RunNow runs one at once, whatever its clock (the human's "run"). Its next
// run by the clock counts from now. The caller routes after it.
func RunNow(c *herdr.Client, h *hive.Hive, id, sbBin string, now time.Time) (string, error) {
	if h.OfficePaused() {
		return "", errors.New("the office is paused: resume it first (sb resume)")
	}
	var s Schedule
	err := editSchedules(h, func(l []Schedule) ([]Schedule, error) {
		i, err := findSchedule(l, id)
		if err != nil {
			return nil, err
		}
		l[i].LastRun = now
		if l[i].At != nil {
			l[i].Enabled = false
		}
		s = l[i]
		return l, nil
	})
	if err != nil {
		return "", err
	}
	live, _ := LiveAgents(c, h)
	return sendRun(c, h, s, sbBin, live, now), nil
}

// scheduleRequest is agents/<orchestrator>/schedule/*.json.
type scheduleRequest struct {
	Op      string  `json:"op"` // create | update | delete
	ID      string  `json:"id"`
	Label   *string `json:"label"`
	To      *string `json:"to"`
	Act     *string `json:"act"`
	Body    *string `json:"body"`
	Every   string  `json:"every"`
	Weekly  string  `json:"weekly"` // "mon,fri 09:00"
	Cron    string  `json:"cron"`
	At      string  `json:"at"`
	Enabled *bool   `json:"enabled"`
}

// ParseRule reads one way to say when; none set gives ok false.
func ParseRule(every, weekly, cron, at string, now time.Time) (r schedule.Rule, ok bool, err error) {
	r.Every, r.Cron = strings.TrimSpace(every), strings.TrimSpace(cron)
	if strings.TrimSpace(weekly) != "" {
		w, err := schedule.Weekly(weekly)
		if err != nil {
			return r, true, err
		}
		if r.Cron != "" {
			return r, true, errors.New("use weekly or cron, not both")
		}
		r.Cron = w
	}
	if strings.TrimSpace(at) != "" {
		t, err := schedule.ParseAt(at, now.Local())
		if err != nil {
			return r, true, err
		}
		r.At = &t
	}
	if r == (schedule.Rule{}) {
		return r, false, nil
	}
	return r, true, r.Check(now.Local())
}

// ProcessScheduleRequests applies the orchestrator's changes. Returns how
// many were applied.
func ProcessScheduleRequests(h *hive.Hive, now time.Time) int {
	n := 0
	god := h.Office().Orchestrator
	for _, who := range h.Members() {
		requestsOf(h, who, scheduleDir, nil, func(r agentRequest) {
			refuse := func(why string) {
				r.end(false, "[schedule refused] "+hive.Clean(r.file, 60), "Nothing was changed: "+why+".")
			}
			if who != god {
				refuse("only the orchestrator manages the schedules; ask god")
				return
			}
			var q scheduleRequest
			if err := json.Unmarshal(r.raw, &q); err != nil {
				refuse("the request is not valid JSON: " + err.Error())
				return
			}
			what, err := applySchedule(h, q, who, now)
			if err != nil {
				refuse(err.Error())
				return
			}
			n++
			r.end(true, "[schedules updated] "+what, what+"\n\n"+ScheduleLines(h, now))
		})
	}
	return n
}

func applySchedule(h *hive.Hive, q scheduleRequest, who string, now time.Time) (string, error) {
	rule, timed, err := ParseRule(q.Every, q.Weekly, q.Cron, q.At, now)
	if err != nil {
		return "", err
	}
	set := func(s *Schedule) {
		for _, f := range []struct{ dst, v *string }{{&s.Label, q.Label}, {&s.To, q.To}, {&s.Act, q.Act}, {&s.Body, q.Body}} {
			if f.v != nil {
				*f.dst = *f.v
			}
		}
		if timed {
			s.Rule = rule
		}
		if q.Enabled != nil {
			s.Enabled = *q.Enabled
		}
	}
	switch q.Op {
	case "create", "":
		s := Schedule{ID: q.ID, Enabled: true}
		set(&s)
		s, err := AddSchedule(h, s, who, now)
		if err != nil {
			return "", err
		}
		return "Created " + s.ID + " (" + s.Rule.String() + ", to " + s.To + ").", nil
	case "update":
		s, err := UpdateSchedule(h, q.ID, who, now, set)
		if err != nil {
			return "", err
		}
		return "Updated " + s.ID + " (" + s.Rule.String() + ", to " + s.To + ").", nil
	case "delete":
		if err := RemoveSchedule(h, q.ID, who); err != nil {
			return "", err
		}
		return "Deleted " + q.ID + ".", nil
	}
	return "", fmt.Errorf("op %q: create, update or delete", hive.Clean(q.Op, 20))
}

// ScheduleLines is the list as text, one per line.
func ScheduleLines(h *hive.Hive, now time.Time) string {
	var out []string
	for _, s := range Schedules(h) {
		state := "paused"
		if s.Enabled {
			state = "next " + WhenText(s.Next(now), now)
		}
		out = append(out, fmt.Sprintf("%s  \"%s\"  %s  to %s  %s", s.ID, hive.Clean(s.Label, 60), s.Rule.String(), s.To, state))
	}
	return strings.Join(out, "\n")
}

// WhenText is an instant for people: "now", "in 12m", "Mon 09:00".
func WhenText(t, now time.Time) string {
	if t.IsZero() {
		return "never"
	}
	d := t.Sub(now)
	t, now = t.Local(), now.Local()
	switch {
	case d < 0 || d < time.Minute && d >= 0:
		return "now"
	case d < time.Hour:
		return fmt.Sprintf("in %dm", int(d.Round(time.Minute).Minutes()))
	case t.YearDay() == now.YearDay() && t.Year() == now.Year():
		return t.Format("15:04")
	case d < 6*24*time.Hour:
		return t.Format("Mon 15:04")
	}
	return t.Format("2006-01-02 15:04")
}
