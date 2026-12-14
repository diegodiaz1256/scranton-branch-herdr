package hive

// Taking work back. Two things can be cancelled or superseded, by the human
// (sb task), the orchestrator, or whoever sent a request (the MCP tools):
//   - a card of tasks.json: "cancelled" is kept on the board as history,
//     only the human reopens it, and a card the orchestrator's next rewrite
//     brings back is cancelled again (KeepCancelled);
//   - a request (a mail id): taken out of the recipient's inbox when it was
//     never shown, else the recipient is told to stop.
//
// Finished work is never touched: a done card or an answered request cannot
// be cancelled or superseded. The file itself is changed through EditTasks
// (tasks.go), which also holds the human's edits of a card.

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// ErrFinished: the work is done; it is not reverted.
var ErrFinished = errors.New("it is already finished: finished work is not taken back. Ask for the change as a new task")

// ErrNoWork: neither a card nor a request has this id.
var ErrNoWork = errors.New("no task card and no request has this id")

func cardStatus(c map[string]any) string {
	s := strings.ToLower(cardStr(c, "status", "state"))
	if s == "" {
		return "todo"
	}
	return s
}

func cardTitle(c map[string]any) string { return cardStr(c, "title", "name", "subject") }
func cardOwner(c map[string]any) string { return cardStr(c, "assignee", "owner", "agent") }

func finished(status string) bool { return status == "done" || status == "completed" }

// Task is one card for a list.
type Task struct{ ID, Title, Status, Assignee, SupersededBy string }

// findCard is the card with this id and its place.
func findCard(cards []json.RawMessage, id string) (int, map[string]any) {
	for i, raw := range cards {
		if c := card(raw); c != nil && id != "" && cardStr(c, "id") == id {
			return i, c
		}
	}
	return -1, nil
}

// Tasks lists the cards in the file's order.
func (h *Hive) Tasks() ([]Task, error) {
	f, err := h.readTasks()
	if err != nil {
		return nil, err
	}
	var out []Task
	for _, raw := range f.cards {
		if m := card(raw); m != nil {
			out = append(out, Task{ID: cardStr(m, "id"), Title: cardTitle(m), Status: cardStatus(m), Assignee: cardOwner(m), SupersededBy: cardStr(m, "supersededBy")})
		}
	}
	return out, nil
}

// TaskResult says what a change did, for the caller.
type TaskResult struct {
	ID    string   // the card or request changed
	NewID string   // the card or request that replaced it
	Told  []string // who got a message
}

const stopText = "Stop working on it now: do not start or continue anything for it. If you have unfinished changes for it, leave them as they are and say so in your next message to god. No reply needed."

// CancelTask cancels a card or a request. by is who asks: "human", or an
// agent (the orchestrator for cards; a request only by its sender or the
// orchestrator).
func (h *Hive) CancelTask(id, reason, by string) (TaskResult, error) {
	return h.changeTask(id, "", strings.TrimSpace(reason), by)
}

// SupersedeTask replaces a card or a request with new instructions. The old
// one is cancelled; the new one goes to whoever had the old one.
func (h *Hive) SupersedeTask(id, text, by string) (TaskResult, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return TaskResult{}, errors.New("say what replaces it")
	}
	return h.changeTask(id, text, "", by)
}

func (h *Hive) changeTask(id, replacement, reason, by string) (TaskResult, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return TaskResult{}, ErrNoWork
	}
	if len([]rune(replacement)) > 8000 {
		return TaskResult{}, errors.New("the new instructions are over 8000 characters: put them in a file under research/ and give its path")
	}
	res, err := h.changeCard(id, replacement, reason, by)
	if !errors.Is(err, ErrNoWork) {
		return res, err
	}
	return h.changeRequest(id, replacement, reason, by)
}

func (h *Hive) isBoss(who string) bool { return who == "human" || who == h.Office().Orchestrator }

func whoText(by string) string {
	if by == "human" {
		return "The human"
	}
	return by
}

func firstLineOf(s string, n int) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	if r := []rune(strings.TrimSpace(s)); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return strings.TrimSpace(s)
}

func (h *Hive) changeCard(id, replacement, reason, by string) (TaskResult, error) {
	res := TaskResult{ID: id}
	var title, owner, newTitle string
	var active, already bool
	err := h.EditTasks(func(cards []json.RawMessage) ([]json.RawMessage, error) {
		at, c := findCard(cards, id)
		if c == nil {
			return nil, ErrNoWork
		}
		if !h.isBoss(by) {
			return nil, errors.New("only the orchestrator and the human change task cards: ask god")
		}
		status := cardStatus(c)
		switch {
		case finished(status):
			return nil, fmt.Errorf("%s (status %s): %w", id, status, ErrFinished)
		case status == "cancelled" && replacement == "":
			already = true
			return cards, nil
		case status == "cancelled":
			return nil, fmt.Errorf("%s is already cancelled: add the new work as a new task", id)
		}
		now := time.Now().UTC().Format(time.RFC3339)
		title, owner, active = cardTitle(c), cardOwner(c), status != "backlog"
		setStatus(c, "cancelled")
		c["cancelledAt"] = now
		if reason != "" {
			c["cancelReason"] = Clean(reason, 500)
		}
		out := slices.Clone(cards)
		if replacement != "" {
			newTitle = firstLineOf(replacement, 80)
			for n := 2; ; n++ {
				res.NewID = fmt.Sprintf("%s-v%d", strings.TrimSuffix(id, versionRe.FindString(id)), n)
				if _, taken := findCard(cards, res.NewID); taken == nil {
					break
				}
			}
			c["supersededBy"] = res.NewID
			next := map[string]any{"id": res.NewID, "title": newTitle, "description": replacement, "status": "todo", "supersedes": id, "createdAt": now, "createdBy": by}
			if !active {
				next["status"] = "backlog"
			}
			for _, k := range []string{"assignee", "owner", "agent", "priority", "parent", "dependsOn", "deps"} {
				if v, ok := c[k]; ok {
					next[k] = v
				}
			}
			raw, err := encode(next, false)
			if err != nil {
				return nil, err
			}
			out = append(out, raw)
		}
		raw, err := encode(c, false)
		out[at] = raw
		return out, err
	})
	if err != nil {
		return TaskResult{}, err
	}
	if already {
		return res, nil
	}
	h.rememberCancelled(id, res.NewID)
	// The requests about this card are taken back with it: nobody is
	// reminded of them.
	for _, r := range h.ReadFloor().Open {
		if r.Owner == owner && aboutCard(r.Subject, id, title) {
			h.Log(map[string]any{"kind": "cancelled", "id": r.ID, "to": r.Owner, "by": by, "task": id})
			h.MarkDone(r.Owner, []string{r.ID})
		}
	}
	h.Log(map[string]any{"kind": "task-cancelled", "task": id, "by": by, "superseded_by": res.NewID})
	god := h.Office().Orchestrator
	label := id + ` "` + Clean(title, 100) + `"`
	why := ""
	if reason != "" {
		why = " Reason: " + Clean(reason, 500) + "."
	}
	isGod := owner == god || owner == "god"
	if owner != "" && !isGod && active && h.isMember(owner) {
		if replacement != "" {
			h.tell(owner, by, "Task replaced: "+label, whoText(by)+" replaced task "+label+" with "+res.NewID+". "+stopText+" Work you already finished stays. The card to follow now is "+res.NewID+":\n\n"+replacement)
		} else {
			h.tell(owner, by, "Task cancelled: "+label, whoText(by)+" cancelled task "+label+"."+why+" "+stopText)
		}
		res.Told = append(res.Told, owner)
	}
	if by == "human" {
		told := ""
		if len(res.Told) > 0 {
			told = " " + owner + " has been told."
		}
		if replacement != "" {
			h.tell(god, by, "Task replaced by the human: "+label, "The human replaced task "+label+" with the card "+res.NewID+" (in tasks.json)."+told+" Follow the new card; keep "+id+" in \"cancelled\" and do not dispatch it again. The new instructions:\n\n"+replacement)
		} else {
			h.tell(god, by, "Task cancelled by the human: "+label, "The human cancelled task "+label+"."+why+told+" Keep the card in \"cancelled\" and do not dispatch it again: it stays on the board as history.")
		}
		res.Told = append(res.Told, god)
	}
	return res, nil
}

// setStatus changes a card's status under the name it uses for it.
func setStatus(c map[string]any, status string) {
	_, st := c["status"]
	if _, ok := c["state"]; ok {
		c["state"] = status
		if !st {
			return
		}
	}
	c["status"] = status
}

var versionRe = regexp.MustCompile(`-v\d+$`)

// aboutCard: the request's subject is the card's title, or names its id.
func aboutCard(subject, id, title string) bool {
	if title != "" && strings.EqualFold(strings.TrimSpace(subject), title) {
		return true
	}
	return slices.Contains(strings.FieldsFunc(subject, func(r rune) bool {
		return !(r == '-' || r == '_' || r == '.' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z')
	}), id)
}

func (h *Hive) tell(to, by, subject, body string) {
	h.Send(map[string]any{"to": to, "act": "inform", "requires_reply": false, "subject": subject, "body": body}, by, nil)
}

func (h *Hive) changeRequest(id, replacement, reason, by string) (TaskResult, error) {
	if !SafeMsgID.MatchString(id) {
		return TaskResult{}, ErrNoWork
	}
	var open []OpenRequest
	for _, r := range h.ReadFloor().Open {
		if r.ID == id {
			open = append(open, r)
		}
	}
	if len(open) == 0 {
		for _, n := range h.Members() {
			if _, ok := h.Received(n, id); ok {
				return TaskResult{}, fmt.Errorf("%s: %w", id, ErrFinished)
			}
		}
		return TaskResult{}, fmt.Errorf("%s: %w", id, ErrNoWork)
	}
	if by != open[0].From && !h.isBoss(by) {
		return TaskResult{}, errors.New("only who sent a request (or the orchestrator) takes it back")
	}
	res := TaskResult{ID: id}
	for _, r := range open {
		msg, _ := h.Received(r.Owner, id)
		unread := slices.ContainsFunc(h.Pending(r.Owner), func(m Message) bool { return m.ID == id })
		shown := len(h.Unseen(r.Owner, "nudged", []Message{{ID: id}})) == 0 || len(h.Unseen(r.Owner, "steered", []Message{{ID: id}})) == 0
		h.Log(map[string]any{"kind": "cancelled", "id": id, "to": r.Owner, "by": by})
		h.MarkDone(r.Owner, []string{id})
		label := `"` + Clean(r.Subject, 100) + `" [` + id + `]`
		switch {
		case replacement != "":
			// One message with the new contract: never "stop" and "start" apart.
			m := h.Send(map[string]any{"to": r.Owner, "act": r.Act, "conversation": msg.Conversation, "subject": firstLineOf(replacement, 80),
				"body": "This replaces the earlier request " + label + ": drop that one (no answer needed) and do this instead. Work you already finished stays; do not undo it.\n\n" + replacement}, by, nil)
			res.NewID = m.ID
			res.Told = append(res.Told, r.Owner)
		case unread && !shown:
			// Never seen: gone without costing a turn.
		default:
			why := ""
			if reason != "" {
				why = " Reason: " + Clean(reason, 500) + "."
			}
			h.tell(r.Owner, by, "Request cancelled: "+Clean(r.Subject, 100), whoText(by)+" cancelled the request "+label+"."+why+" "+stopText)
			res.Told = append(res.Told, r.Owner)
		}
	}
	return res, nil
}

// ReopenTask puts a cancelled card back to todo (the human only).
func (h *Hive) ReopenTask(id string) error {
	var c map[string]any
	err := h.EditTasks(func(cards []json.RawMessage) ([]json.RawMessage, error) {
		var at int
		if at, c = findCard(cards, id); c == nil {
			return nil, ErrNoWork
		}
		if st := cardStatus(c); st != "cancelled" {
			return nil, fmt.Errorf("%s is not cancelled (status %s)", id, st)
		}
		if by := cardStr(c, "supersededBy"); by != "" {
			return nil, fmt.Errorf("%s was replaced by %s: cancel that one first, or add a new task", id, by)
		}
		setStatus(c, "todo")
		delete(c, "cancelledAt")
		delete(c, "cancelReason")
		raw, err := encode(c, false)
		out := slices.Clone(cards)
		out[at] = raw
		return out, err
	})
	if err != nil {
		return err
	}
	h.forgetCancelled(id)
	h.Log(map[string]any{"kind": "task-reopened", "task": id, "by": "human"})
	owner := cardOwner(c)
	tail := " It has no owner; pick one if it needs work."
	if owner != "" {
		tail = " Owner: " + owner + "; dispatch it to them again if it needs work."
	}
	h.tell(h.Office().Orchestrator, "human", "Task reopened by the human: "+id, "The human reopened the cancelled task "+id+` "`+Clean(cardTitle(c), 100)+`": it is "todo" again.`+tail)
	return nil
}

// cancelledPath remembers what was cancelled through the office, out of
// the orchestrator's reach.
func (h *Hive) cancelledPath() string {
	return filepath.Join(h.controlDir(), "cancelled-tasks.json")
}

func (h *Hive) loadCancelled() map[string]string {
	t := map[string]string{}
	if b, err := ReadNoFollow(h.Root, h.cancelledPath()); err == nil {
		_ = json.Unmarshal(b, &t)
	}
	return t
}

func (h *Hive) rememberCancelled(id, by string) {
	defer h.lock("cancelled")()
	t := h.loadCancelled()
	t[id] = by
	_ = h.writeJSON(h.cancelledPath(), t)
}

func (h *Hive) forgetCancelled(id string) {
	defer h.lock("cancelled")()
	t := h.loadCancelled()
	if _, ok := t[id]; ok {
		delete(t, id)
		_ = h.writeJSON(h.cancelledPath(), t)
	}
}

// humanEdited keeps that memory right after the human's own edit of a card
// (PatchTask): cancelled there too, or brought back on purpose.
func (h *Hive) humanEdited(after map[string]any) {
	id := cardStr(after, "id")
	switch {
	case id == "":
	case cardStatus(after) == "cancelled":
		h.rememberCancelled(id, cardStr(after, "supersededBy"))
	default:
		h.forgetCancelled(id)
	}
}

// KeepCancelled cancels again a card the orchestrator's rewrite of
// tasks.json brought back (it edits the whole file from its own picture).
// A card it marked done or removed is left alone. Run by the router.
func (h *Hive) KeepCancelled() []string {
	t := h.loadCancelled()
	if len(t) == 0 {
		return nil
	}
	revived := func(c map[string]any) bool {
		_, ours := t[cardStr(c, "id")]
		return c != nil && ours && cardStatus(c) != "cancelled" && !finished(cardStatus(c))
	}
	f, err := h.readTasks()
	if err != nil || !slices.ContainsFunc(f.cards, func(raw json.RawMessage) bool { return revived(card(raw)) }) {
		return nil
	}
	var back []string
	err = h.EditTasks(func(cards []json.RawMessage) ([]json.RawMessage, error) {
		back, t = nil, h.loadCancelled() // the human may have reopened it just now
		out := slices.Clone(cards)
		for i, raw := range cards {
			c := card(raw)
			if !revived(c) {
				continue
			}
			id := cardStr(c, "id")
			setStatus(c, "cancelled")
			c["cancelledAt"] = time.Now().UTC().Format(time.RFC3339)
			if t[id] != "" {
				c["supersededBy"] = t[id]
			}
			b, err := encode(c, false)
			if err != nil {
				return nil, err
			}
			out[i], back = b, append(back, id)
		}
		return out, nil
	})
	if err != nil || len(back) == 0 {
		return nil
	}
	slices.Sort(back)
	h.Log(map[string]any{"kind": "task-kept-cancelled", "tasks": back})
	return back
}
