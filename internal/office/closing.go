package office

// Closing time (the original app's src/main/closingTime.ts): a graceful
// close. Killing the panes mid-thought loses what the agents hold in
// working memory: uncommitted work, notes not written down. Closing time
// closes the floor the way an office does:
//  1. every live agent gets a request from "closing-time": finish the step
//     it is on, commit its work in progress on its branch (when it works in
//     a worktree), write down its state and next steps in memory.md, then
//     answer ACK with hive_reply;
//  2. sb waits for every ACK (an idle agent is woken by the router; a busy
//     one gets the mail through its hook, at its next step), with a timeout;
//     an agent whose pane went away counts as gone, not as waited for;
//  3. the office closes (CloseOffice), whoever did not answer.
// Everything rides the hive's mail: nothing is typed into a pane. The ACK
// goes to the "closing-time" sender, which the router files without
// delivering it to anyone (hive/mail.go); sb reads it from outbox/.sent.
//
// The run is control/closing.json, so the dashboard and `sb office close`
// can show its progress.

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
)

// DefaultClosingTimeout: how long closing time waits for the ACKs.
const DefaultClosingTimeout = 5 * time.Minute

// ClosingRun is one closing time under way.
type ClosingRun struct {
	Started  time.Time            `json:"started"`
	Deadline time.Time            `json:"deadline"`
	Agents   map[string]string    `json:"agents"` // name → the brief's message id
	Acked    map[string]time.Time `json:"acked,omitempty"`
	Gone     []string             `json:"gone,omitempty"`
}

// ClosingTimeout is the office's setting (0: DefaultClosingTimeout).
func ClosingTimeout(h *hive.Hive) time.Duration {
	if n := h.Office().ClosingTimeoutSecs; n > 0 {
		return time.Duration(n) * time.Second
	}
	return DefaultClosingTimeout
}

// GracefulByDefault: close and stop-all run closing time first unless asked
// not to (office.json graceful_close).
func GracefulByDefault(h *hive.Hive) bool { return h.Office().GracefulClose }

func closingPath(h *hive.Hive) string { return filepath.Join(h.Root, "control", "closing.json") }

// LoadClosing is the run under way, nil when there is none.
func LoadClosing(h *hive.Hive) *ClosingRun {
	var r ClosingRun
	if b, err := hive.ReadNoFollow(h.Root, closingPath(h)); err != nil || json.Unmarshal(b, &r) != nil {
		return nil
	}
	return &r
}

func saveClosing(h *hive.Hive, r *ClosingRun) error {
	if err := os.MkdirAll(filepath.Dir(closingPath(h)), 0o755); err != nil {
		return err
	}
	return hive.WriteJSONAtomic(closingPath(h), r)
}

var ackRe = regexp.MustCompile(`(?i)closing[-_\s]*time[-_\s]*ack|^\s*ack\b`)

// closingBrief is what one agent is asked.
func closingBrief(h *hive.Hive, name string, timeout time.Duration) string {
	var b strings.Builder
	b.WriteString("CLOSING TIME: the human is closing the office. Finish the step you are on, do not start new work and do not accept new tasks. Then, in this order:\n\n")
	n := 1
	if wt := Worktree(h, name); wt != "" {
		fmt.Fprintf(&b, "%d. Commit your work in progress in your worktree %s on your branch %s (git add -A, then git commit -m \"WIP: <what it is>\"). Do not merge, rebase or push.\n", n, wt, WorktreeBranch(h, name))
		n++
	} else {
		fmt.Fprintf(&b, "%d. Save every file you are editing. Do not commit to the project unless that is part of your job.\n", n)
		n++
	}
	fmt.Fprintf(&b, "%d. Append to your memory.md: what you were doing, where it stands, and the concrete next steps, so you (or someone else) can pick it up after a restart. Anything the whole office should know: memory_remember.\n", n)
	n++
	fmt.Fprintf(&b, "%d. Answer this message with hive_reply (act \"done\", body \"ACK: <one line on where you left off>\"). That ACK is all the office waits for.\n\n", n)
	fmt.Fprintf(&b, "The office closes once everyone has answered, or in %s whatever happens.", fmtMinutes(timeout))
	return b.String()
}

func fmtMinutes(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%d seconds", int(d.Seconds()))
	}
	if m := int(d.Minutes()); m != 1 {
		return fmt.Sprintf("%d minutes", m)
	}
	return "1 minute"
}

// StartClosing asks every live agent of the office to wrap up and records
// the run. An office with nobody running gives a run with no agents.
func StartClosing(c *herdr.Client, h *hive.Hive, timeout time.Duration, now time.Time) (*ClosingRun, error) {
	if timeout <= 0 {
		timeout = ClosingTimeout(h)
	}
	live, err := LiveAgents(c, h)
	if err != nil {
		return nil, err
	}
	r := &ClosingRun{Started: now, Deadline: now.Add(timeout), Agents: map[string]string{}, Acked: map[string]time.Time{}}
	names := make([]string, 0, len(live))
	for n := range live {
		if _, err := h.Role(n); err == nil {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	for _, n := range names {
		m := h.Send(map[string]any{"to": n, "act": "request", "subject": "CLOSING TIME: save your work and ACK", "body": closingBrief(h, n, timeout), "requires_reply": true}, hive.ClosingTime, nil)
		r.Agents[n] = m.ID
	}
	if err := saveClosing(h, r); err != nil {
		return nil, err
	}
	h.Log(map[string]any{"kind": "closing-time", "agents": names, "deadline": r.Deadline.UTC().Format(time.RFC3339)})
	_, _ = RouteAndWake(c, h)
	return r, nil
}

// acked: did name answer its brief (a reply to it, or an ACK subject) since
// the run started?
func acked(h *hive.Hive, name, id string, since time.Time) bool {
	for _, s := range sentSince(h, name, since) {
		if s.m.InReplyTo != nil && *s.m.InReplyTo == id || ackRe.MatchString(s.m.Subject) || ackRe.MatchString(s.m.Body) && s.m.To == hive.ClosingTime {
			return true
		}
	}
	return false
}

// Update reads the ACKs and who is gone now; true when nobody is left to
// wait for.
func (r *ClosingRun) Update(h *hive.Hive, live map[string]herdr.Agent, now time.Time) bool {
	if r.Acked == nil {
		r.Acked = map[string]time.Time{}
	}
	for n, id := range r.Agents {
		if _, ok := r.Acked[n]; ok || slices.Contains(r.Gone, n) {
			continue
		}
		switch {
		case acked(h, n, id, r.Started):
			r.Acked[n] = now
		case live != nil:
			if _, ok := live[n]; !ok {
				r.Gone = append(r.Gone, n)
			}
		}
	}
	sort.Strings(r.Gone)
	return len(r.Waiting()) == 0
}

// Waiting are the agents that neither answered nor went away.
func (r *ClosingRun) Waiting() []string {
	var out []string
	for n := range r.Agents {
		if _, ok := r.Acked[n]; !ok && !slices.Contains(r.Gone, n) {
			out = append(out, n)
		}
	}
	sort.Strings(out)
	return out
}

// Progress is one line: "2/3 saved (waiting: jim)".
func (r *ClosingRun) Progress() string {
	s := fmt.Sprintf("%d/%d saved", len(r.Acked), len(r.Agents))
	if w := r.Waiting(); len(w) > 0 {
		s += " (waiting: " + strings.Join(w, ", ") + ")"
	}
	if len(r.Gone) > 0 {
		s += " (gone: " + strings.Join(r.Gone, ", ") + ")"
	}
	return s
}

// ErrClosingCancelled: the run's file was removed while it waited.
var ErrClosingCancelled = errors.New("closing time was cancelled")

// WaitClosing waits for the ACKs, routing the mail every poll, until every
// agent answered or went away, or the deadline. progress hears every new
// ACK (nil: nobody). It returns who never answered.
func WaitClosing(c *herdr.Client, h *hive.Hive, r *ClosingRun, clk Clock, poll time.Duration, progress func(*ClosingRun)) ([]string, error) {
	seen := -1
	for {
		_, _ = RouteAndWake(c, h) // ACKs sit in outboxes until routed
		if LoadClosing(h) == nil {
			return r.Waiting(), ErrClosingCancelled
		}
		live, err := LiveAgents(c, h)
		if err != nil {
			live = nil
		}
		now := clk.Now()
		done := r.Update(h, live, now)
		_ = saveClosing(h, r)
		if n := len(r.Acked) + len(r.Gone); n != seen {
			seen = n
			if progress != nil {
				progress(r)
			}
		}
		if done || !now.Before(r.Deadline) {
			return r.Waiting(), nil
		}
		clk.Sleep(poll)
	}
}

// GracefulClose is closing time, then CloseOffice (stop: StopAll, the
// office stays open). It says what happened.
func GracefulClose(c *herdr.Client, h *hive.Hive, timeout time.Duration, stopOnly bool, clk Clock, progress func(*ClosingRun)) (string, error) {
	r, err := StartClosing(c, h, timeout, clk.Now())
	if err != nil {
		return "", err
	}
	missing, err := WaitClosing(c, h, r, clk, 2*time.Second, progress)
	_ = os.Remove(closingPath(h))
	if errors.Is(err, ErrClosingCancelled) {
		h.Log(map[string]any{"kind": "closing-time-cancelled"})
		return "closing time cancelled: nothing was closed", err
	}
	h.Log(map[string]any{"kind": "closing-time-done", "acked": len(r.Acked), "missing": missing, "gone": r.Gone})
	var stopped []string
	if stopOnly {
		stopped, err = StopAll(c, h)
	} else {
		stopped, err = CloseOffice(c, h)
	}
	if err != nil {
		return "", err
	}
	what := "office " + h.Name() + " closed"
	if stopOnly {
		what = "office " + h.Name() + " stopped"
	}
	msg := fmt.Sprintf("closing time: %s; %s, %d agent(s) stopped", r.Progress(), what, len(stopped))
	if len(missing) > 0 {
		msg += "; no ACK in time from " + strings.Join(missing, ", ")
	}
	return msg, nil
}

// CancelClosing stops a closing time that waits (the next poll gives up)
// and tells the agents to go on.
func CancelClosing(c *herdr.Client, h *hive.Hive) error {
	r := LoadClosing(h)
	if r == nil {
		return errors.New("no closing time is under way")
	}
	_ = os.Remove(closingPath(h))
	for _, n := range r.Waiting() {
		h.Send(map[string]any{"to": n, "act": "inform", "subject": "CLOSING TIME cancelled", "body": "The human cancelled closing time: disregard it and go on with your work. No reply needed.", "requires_reply": false}, "system", nil)
	}
	h.Log(map[string]any{"kind": "closing-time-cancelled"})
	_, _ = RouteAndWake(c, h)
	return nil
}
