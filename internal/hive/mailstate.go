package hive

// The state of each message in an agent's inbox: new (not shown to it yet:
// the router will announce it), seen (shown by its hook, a wake or
// hive_inbox), in progress (it said so: hive_start, or an answer that leaves
// the request open). Done is inbox/.done. And how its last turn ended: with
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

// MailCount is an inbox by state.
type MailCount struct {
	New        int    `json:"new"`
	Seen       int    `json:"seen"`
	InProgress int    `json:"in_progress"`
	WaitingFor string `json:"waiting_for"` // the newest note, "" for none
}

// CountMail counts name's pending messages by state.
func (h *Hive) CountMail(name string, pending []Message) MailCount {
	var c MailCount
	if len(pending) == 0 {
		return c
	}
	started, fresh := h.StartedMail(name), map[string]bool{}
	for _, m := range h.Unseen(name, "nudged", pending) {
		fresh[m.ID] = true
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
		default:
			c.Seen++
		}
	}
	return c
}

// String is "1 new, 1 seen, 1 in progress"; "" for an empty inbox.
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

// Detail is String with what it waits for.
func (c MailCount) Detail() string {
	if c.WaitingFor == "" {
		return c.String()
	}
	return c.String() + ", waiting for: " + c.WaitingFor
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
