package hive

// The state of each message in an agent's inbox: new (not shown to it yet:
// the router will announce it), seen (shown by its hook, a wake or
// hive_inbox), in progress (it said so: hive_start, or an answer that leaves
// the request open). One that expects no answer needs nothing more once shown
// (a notice), and is filed after the turn that read it in full. Done is
// inbox/.done. And how its last turn ended: with
// work still running in the background, or not.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// HoldMax is how long a "waiting for" note or a background job keeps the
// office from reminding an agent: a note nobody cleared, or a server left
// running, must not hide its mail for good.
const HoldMax = time.Hour

// Started is one message in progress.
type Started struct {
	At         time.Time `json:"at"`
	WaitingFor string    `json:"waiting_for,omitempty"`
}

// startedPath is in the agent's own folder: a sandboxed agent writes it.
func (h *Hive) startedPath(name string) string {
	return filepath.Join(h.AgentDir(name), ".started.json")
}

// StartedMail is name's messages in progress, by id.
func (h *Hive) StartedMail(name string) map[string]Started {
	m := map[string]Started{}
	if b, err := ReadNoFollow(h.Root, h.startedPath(name)); err == nil {
		_ = json.Unmarshal(b, &m)
	}
	return m
}

// StartMail marks a message of name's inbox as in progress; waitingFor
// ("" for nothing) says what it waits for. Again: the new note and time.
func (h *Hive) StartMail(name, id, waitingFor string) error {
	old, now := h.StartedMail(name), map[string]Started{}
	var msg []Message
	for _, m := range h.Pending(name) {
		if s, ok := old[m.ID]; ok {
			now[m.ID] = s
		}
		if m.ID == id {
			msg = []Message{m}
		}
	}
	if msg == nil {
		return fmt.Errorf("no message %q in your inbox; check hive_inbox for the id", Clean(id, 64))
	}
	now[id] = Started{At: time.Now().UTC(), WaitingFor: Clean(waitingFor, 80)}
	h.MarkShown(name, msg)
	return h.writeJSON(h.startedPath(name), now)
}

// MarkShown records that name was given these messages: neither its hook nor
// the router announces them again.
func (h *Hive) MarkShown(name string, msgs []Message) {
	h.MarkSeen(name, "steered", msgs)
	h.MarkSeen(name, "nudged", msgs)
}

// ExpectsReply: the message stays open until it is answered. The others
// (inform, done, refuse, agree) only have to be read.
func ExpectsReply(m Message) bool {
	return m.RequiresReply || m.Act == "request" || m.Act == "query" || m.Act == "propose"
}

// readPath is in the agent's own folder: a sandboxed agent writes it.
func (h *Hive) readPath(name string) string { return filepath.Join(h.AgentDir(name), ".read.json") }

// ReadMail is when name last read each message in full (hive_inbox), by id.
func (h *Hive) ReadMail(name string) map[string]time.Time {
	m := map[string]time.Time{}
	if b, err := ReadNoFollow(h.Root, h.readPath(name)); err == nil {
		_ = json.Unmarshal(b, &m)
	}
	return m
}

// MarkRead records that name was given the full text of these messages of
// pending, its whole inbox.
func (h *Hive) MarkRead(name string, msgs, pending []Message) {
	if len(msgs) == 0 {
		return
	}
	old, now := h.ReadMail(name), map[string]time.Time{}
	for _, m := range pending { // the filed ones are forgotten
		if at, ok := old[m.ID]; ok {
			now[m.ID] = at
		}
	}
	for _, m := range msgs {
		now[m.ID] = time.Now().UTC()
	}
	_ = h.writeJSON(h.readPath(name), now)
}

// FileRead moves the messages that expect no answer, and that name read in
// full after since and not after until, to inbox/.done. Call it when the
// turn that read them is over. One it marked as in progress stays.
func (h *Hive) FileRead(name string, since, until time.Time) int {
	read := h.ReadMail(name)
	if len(read) == 0 || !NameRe.MatchString(name) || name == "human" {
		return 0
	}
	started := h.StartedMail(name)
	var ids []string
	for _, m := range h.Pending(name) {
		at, ok := read[m.ID]
		_, on := started[m.ID]
		if ok && !on && !ExpectsReply(m) && at.After(since) && !at.After(until) {
			ids = append(ids, m.ID)
		}
	}
	if len(ids) == 0 {
		return 0
	}
	n := h.MarkDone(name, ids)
	h.Log(map[string]any{"kind": "mail-filed", "agent": name, "count": n})
	return n
}

// MailCount is an inbox by state. New, Seen and InProgress need something
// from the agent; Notices do not.
type MailCount struct {
	New        int    `json:"new"`
	Seen       int    `json:"seen"` // shown, and still to be answered
	InProgress int    `json:"in_progress"`
	Notices    int    `json:"notices"`     // shown, and expect no answer
	WaitingFor string `json:"waiting_for"` // the newest note, "" for none
}

// CountMail counts name's pending messages by state.
func (h *Hive) CountMail(name string, pending []Message) MailCount {
	var c MailCount
	if len(pending) == 0 {
		return c
	}
	started, read, fresh := h.StartedMail(name), h.ReadMail(name), map[string]bool{}
	for _, m := range h.Unseen(name, "nudged", pending) {
		_, was := read[m.ID]
		fresh[m.ID] = !was // read, and to be announced again: not new
	}
	var last time.Time
	for _, m := range pending {
		s, ok := started[m.ID]
		switch {
		case ok:
			c.InProgress++
			if s.WaitingFor != "" && !s.At.Before(last) {
				c.WaitingFor, last = Clean(s.WaitingFor, 80), s.At
			}
		case fresh[m.ID]:
			c.New++
		case ExpectsReply(m):
			c.Seen++
		default:
			c.Notices++
		}
	}
	return c
}

// Open is what needs the agent: new messages and unanswered requests.
func (c MailCount) Open() int { return c.New + c.Seen + c.InProgress }

// String is "1 new, 1 seen, 1 in progress"; "" when nothing needs it.
func (c MailCount) String() string {
	var p []string
	add := func(n int, what string) {
		if n > 0 {
			p = append(p, fmt.Sprintf("%d %s", n, what))
		}
	}
	add(c.New, "new")
	add(c.Seen, "seen")
	add(c.InProgress, "in progress")
	return strings.Join(p, ", ")
}

// Detail is String with what it waits for, and the notices apart:
// "1 new, 1 in progress, waiting for: the tests; 2 notices".
func (c MailCount) Detail() string {
	s := c.String()
	if c.WaitingFor != "" {
		s += ", waiting for: " + c.WaitingFor
	}
	if c.Notices == 0 {
		return s
	}
	if s != "" {
		s += "; "
	}
	if c.Notices == 1 {
		return s + "1 notice"
	}
	return s + fmt.Sprintf("%d notices", c.Notices)
}

// MailText is the one-line wake/steer text for name: its inbox by state,
// then the new messages of fresh (what is announced now). With none new
// (announced again after a failed turn or a restart) it lists those again.
func (h *Hive) MailText(name string, fresh, pending []Message) string {
	started, read := h.StartedMail(name), h.ReadMail(name)
	var list []Message
	isNew := map[string]bool{}
	for _, m := range fresh {
		_, on := started[m.ID]
		if _, was := read[m.ID]; !on && !was {
			list, isNew[m.ID] = append(list, m), true
		}
	}
	doing, done, unread := 0, 0, 0
	for _, m := range pending {
		_, on := started[m.ID]
		_, was := read[m.ID]
		switch {
		case isNew[m.ID]:
		case on:
			doing++
		case was:
			done++
		default:
			unread++ // announced before by its subject only
		}
	}
	head, label := fmt.Sprintf("%d new", len(list)), "New"
	if len(list) == 0 {
		head, label, list = "nothing new", "Still open", fresh
	}
	rest := ""
	for _, p := range []struct {
		n    int
		what string
	}{{doing, "in progress"}, {done, "read"}, {unread, "not read yet"}} {
		if p.n > 0 {
			rest += fmt.Sprintf(", %d %s", p.n, p.what)
		}
	}
	if rest != "" || label != "New" {
		head += rest + ". " + label
	}
	return nudgeText(head, list)
}

// Turn is how an agent's last turn ended.
type Turn struct {
	Ended      time.Time `json:"ended"`
	Background int       `json:"background"`     // jobs still running, whose end wakes it
	What       string    `json:"what,omitempty"` // the first one, as the CLI names it
}

func (h *Hive) turnPath(name string) string {
	return filepath.Join(h.Root, ".wake", name+".turn.json")
}

// EndTurn records the end of a turn (the Stop hook).
func (h *Hive) EndTurn(name string, background int, what string) {
	if !NameRe.MatchString(name) {
		return
	}
	_ = os.MkdirAll(filepath.Join(h.Root, ".wake"), 0o755)
	_ = h.writeJSON(h.turnPath(name), Turn{Ended: time.Now().UTC(), Background: background, What: Clean(what, 200)})
}

// ForgetTurn: the CLI (re)started, its background jobs are gone.
func (h *Hive) ForgetTurn(name string) {
	if NameRe.MatchString(name) {
		_ = os.Remove(h.turnPath(name))
	}
}

// LastTurn is name's last turn end; zero when it has none on record.
func (h *Hive) LastTurn(name string) Turn {
	var t Turn
	if b, err := ReadNoFollow(h.Root, h.turnPath(name)); err == nil {
		_ = json.Unmarshal(b, &t)
	}
	return t
}

// Holding is how much longer name, idle, counts as working: it has a
// background job, or a message in progress that waits for something (each
// for HoldMax at most). 0: it does not.
func (h *Hive) Holding(name string, pending []Message, now time.Time) time.Duration {
	var left time.Duration
	hold := func(since time.Time) { left = max(left, min(since.Add(HoldMax).Sub(now), HoldMax)) }
	if t := h.LastTurn(name); t.Background > 0 {
		hold(t.Ended)
	}
	started := h.StartedMail(name)
	for _, m := range pending {
		if s := started[m.ID]; s.WaitingFor != "" {
			hold(s.At)
		}
	}
	return left
}
