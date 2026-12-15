package office

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
)

// The stall check: a weak model can end its turn without answering what it
// owns, and then nothing on the floor moves (no status change, no event).
// When every agent is idle, no mail is unread and a request is still open
// for StallAfter, the office nudges:
//   - each idle worker that owns an unanswered request, with that request;
//   - god, when it owns one (the human's goal) or a worker ran out of
//     nudges, with a short status of the floor.
// No daemon: herdr's status events start one short-lived sleeper (held by a
// flock, so never two); it exits when the floor is busy, nothing is open,
// or every nudge is spent. Backoff: StallAfter, then x2, x4; 3 per open set.

// MaxStallNudges is how many times one owner is nudged for the same open set.
const MaxStallNudges = 3

// StallAfter is how long the floor may sit quiet with work open (0: off).
func StallAfter(h *hive.Hive) time.Duration {
	if s := os.Getenv("SB_STALL_SECS"); s != "" {
		if n, err := strconv.Atoi(s); err == nil {
			if n <= 0 {
				return 0
			}
			return time.Duration(n) * time.Second
		}
	}
	n := h.Office().StallSeconds
	switch {
	case n < 0:
		return 0
	case n == 0:
		return 60 * time.Second
	}
	return time.Duration(n) * time.Second
}

type stallMark struct {
	Key   string    `json:"key"`
	Count int       `json:"count"`
	Last  time.Time `json:"last"`
}

func stallFile(h *hive.Hive) string { return filepath.Join(h.Root, ".stall.json") }

func loadMarks(h *hive.Hive) map[string]stallMark {
	m := map[string]stallMark{}
	if b, err := os.ReadFile(stallFile(h)); err == nil {
		_ = json.Unmarshal(b, &m)
	}
	return m
}

// StallCheck is one check at now. It returns who was nudged and when to
// look again (0: no need; the next status event starts a new sleeper).
func StallCheck(c *herdr.Client, h *hive.Hive, now time.Time) (nudged []string, next time.Duration) {
	after := StallAfter(h)
	if after == 0 {
		return nil, 0
	}
	agents, err := c.Agents()
	if err != nil {
		return nil, 0
	}
	live := map[string]herdr.Agent{}
	for n, a := range localAgents(h, agents) {
		// A halted or provider-limited agent is not pinged (limits.go).
		if !Paused(h, n, now) {
			live[n] = a
		}
	}
	members := h.Members()
	for _, n := range members {
		if a, ok := live[n]; ok && a.Status != "idle" && a.Status != "done" {
			return nil, 0 // someone works or waits on the human: not a stall
		}
	}
	for _, n := range members {
		if _, ok := live[n]; ok && len(h.Unseen(n, "nudged", h.Pending(n))) > 0 {
			return nil, 0 // the router wakes it
		}
	}
	floor := h.ReadFloor()
	if quiet := now.Sub(floor.LastActivity); quiet < after {
		return nil, after - quiet
	}
	god := h.Office().Orchestrator
	byOwner := map[string][]hive.OpenRequest{}
	for _, r := range floor.Open {
		if _, ok := live[r.Owner]; ok {
			byOwner[r.Owner] = append(byOwner[r.Owner], r)
		}
	}
	// An unread request an idle agent was already woken for is open work too.
	for _, n := range members {
		if _, ok := live[n]; !ok {
			continue
		}
		for _, m := range h.Pending(n) {
			// Unread answers and notices (done, inform...) are not work.
			if !hive.Terminal(m.Act) && !hasOpen(byOwner[n], m.ID) {
				byOwner[n] = append(byOwner[n], hive.OpenRequest{ID: m.ID, From: m.From, Owner: n, Act: m.Act, Subject: m.Subject})
			}
		}
	}
	if len(byOwner) == 0 {
		return nil, 0
	}
	marks := loadMarks(h)
	var capped []string
	due := func(owner string, open []hive.OpenRequest) (bool, time.Duration) {
		ids := make([]string, 0, len(open))
		for _, r := range open {
			ids = append(ids, r.ID)
		}
		sort.Strings(ids)
		k := strings.Join(ids, ",")
		m := marks[owner]
		if m.Key != k {
			m = stallMark{Key: k}
			marks[owner] = m
		}
		if m.Count >= MaxStallNudges {
			return false, 0
		}
		wait := after << m.Count
		if m.Count > 0 && now.Sub(m.Last) < wait {
			return false, wait - now.Sub(m.Last)
		}
		return true, 0
	}
	bump := func(owner string) {
		m := marks[owner]
		m.Count++
		m.Last = now
		marks[owner] = m
	}
	soon := func(d time.Duration) {
		if d > 0 && (next == 0 || d < next) {
			next = d
		}
	}
	owners := make([]string, 0, len(byOwner))
	for o := range byOwner {
		owners = append(owners, o)
	}
	sort.Strings(owners)
	for _, o := range owners {
		if o == god {
			continue
		}
		ok, wait := due(o, byOwner[o])
		if !ok {
			if wait == 0 {
				capped = append(capped, o)
			}
			soon(wait)
			continue
		}
		if InDialog(h, o) || LineHeld(c, h, o, live[o].PaneID) {
			continue
		}
		if err := c.AgentPrompt(live[o].PaneID, workerStallText(byOwner[o]), 0); err == nil {
			bump(o)
			nudged = append(nudged, o)
			h.Log(map[string]any{"kind": "stall", "agent": o, "open": len(byOwner[o])})
			soon(after << marks[o].Count)
		}
	}
	// god: its own open requests, plus workers out of nudges.
	if _, ok := live[god]; ok {
		godOpen := append([]hive.OpenRequest{}, byOwner[god]...)
		for _, o := range capped {
			godOpen = append(godOpen, byOwner[o]...)
		}
		if len(godOpen) > 0 {
			// Keyed on god's own open work when it has some, so a worker
			// running out of nudges does not restart god's count.
			keyed := byOwner[god]
			if len(keyed) == 0 {
				keyed = godOpen
			}
			ok, wait := due(god, keyed)
			if ok && !InDialog(h, god) && !LineHeld(c, h, god, live[god].PaneID) {
				if err := c.AgentPrompt(live[god].PaneID, godStallText(h, live, floor, godOpen, after), 0); err == nil {
					bump(god)
					nudged = append(nudged, god)
					h.Log(map[string]any{"kind": "stall", "agent": god, "open": len(godOpen)})
					soon(after << marks[god].Count)
				}
			} else {
				soon(wait)
			}
		}
	}
	_ = hive.WriteJSONAtomic(stallFile(h), marks)
	if len(nudged) > 0 {
		_ = c.Notify("Office stalled", "open work, nobody moving: nudged "+strings.Join(nudged, ", "))
	}
	return nudged, next
}

func hasOpen(rs []hive.OpenRequest, id string) bool {
	for _, r := range rs {
		if r.ID == id {
			return true
		}
	}
	return false
}

func workerStallText(open []hive.OpenRequest) string {
	var b strings.Builder
	b.WriteString("Office reminder: you have not answered ")
	for i, r := range open {
		if i == 4 {
			fmt.Fprintf(&b, " and %d more", len(open)-4)
			break
		}
		if i > 0 {
			b.WriteString(", ")
		}
		fmt.Fprintf(&b, "[%s] from %s: \"%s\"", hive.Clean(r.ID, 64), hive.Clean(r.From, 40), hive.Clean(r.Subject, 100))
	}
	b.WriteString(". For each one now: if it is finished, call hive_reply(in_reply_to=<id>, act=\"done\", body=<result in 1-3 lines>); " +
		"if you cannot do it, hive_reply with act=\"refuse\" and why; if it was replaced by a later message, hive_reply act=\"done\" saying so. " +
		"If work is left, do it first, then reply.")
	return b.String()
}

func godStallText(h *hive.Hive, live map[string]herdr.Agent, floor hive.Floor, open []hive.OpenRequest, after time.Duration) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Office status: the floor has been quiet for %ds and work is still open. Agents:", int(after.Seconds()))
	god := h.Office().Orchestrator
	for _, n := range h.Members() {
		a, ok := live[n]
		if !ok || n == god {
			continue
		}
		fmt.Fprintf(&b, " %s %s", n, a.Status)
		if s, ok := floor.LastSent[n]; ok {
			fmt.Fprintf(&b, " (last sent to %s, %s: \"%s\")", hive.Clean(s.To, 40), hive.Clean(s.Act, 12), hive.Clean(s.Subject, 80))
		}
		b.WriteString(";")
	}
	b.WriteString(" Open:")
	for i, r := range open {
		if i == 6 {
			fmt.Fprintf(&b, " and %d more", len(open)-6)
			break
		}
		fmt.Fprintf(&b, " [%s] %s to %s: \"%s\";", hive.Clean(r.ID, 64), hive.Clean(r.From, 40), hive.Clean(r.Owner, 40), hive.Clean(r.Subject, 80))
	}
	b.WriteString(" Decide the next step now: check the work, send the next request, or answer the human with hive_reply(in_reply_to=<id>, act=\"done\"). Do not wait for more mail.")
	return b.String()
}

// ScheduleStall starts the sleeper (`sb stall`) unless the check is off;
// a sleeper already running keeps the lock and the new one exits at once.
func ScheduleStall(h *hive.Hive, bin string) {
	if bin == "" || StallAfter(h) == 0 || !openWork(h) {
		return
	}
	cmd := exec.Command(bin, "stall")
	cmd.Env = append(os.Environ(), "SB_HIVE="+h.Root)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if cmd.Start() == nil {
		_ = cmd.Process.Release()
	}
}

// openWork: an unanswered request in the log, or an unread one anywhere.
func openWork(h *hive.Hive) bool {
	if len(h.ReadFloor().Open) > 0 {
		return true
	}
	for _, n := range h.Members() {
		for _, m := range h.Pending(n) {
			if !hive.Terminal(m.Act) {
				return true
			}
		}
	}
	return false
}

// RunStallSleeper is `sb stall`: hold the lock, check, sleep, until there is
// nothing left to watch. At most maxLife in all.
func RunStallSleeper(c *herdr.Client, h *hive.Hive, maxLife time.Duration) {
	f, err := os.OpenFile(filepath.Join(h.Root, ".stall.lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	if syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		return // another sleeper watches
	}
	end := time.Now().Add(maxLife)
	wait := StallAfter(h)
	for wait > 0 && time.Now().Add(wait).Before(end) {
		time.Sleep(wait)
		_, wait = StallCheck(c, h, time.Now())
	}
}
