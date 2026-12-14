package hive

// The human edits task cards (tasks.json) from the office view. The
// orchestrator writes the same file with its own tools, so an edit here:
//   - runs under the hive's "tasks" lock (two views never race),
//   - starts from what is on disk now and changes only the fields the human
//     changed on that one card: every other card keeps its bytes,
//   - refuses a file it cannot parse (an agent is halfway through writing
//     it: it is read again for a moment first), so nothing is lost,
//   - checks right before writing that the file did not change meanwhile and
//     starts over if it did.
// Whoever was on the card, and the orchestrator, are then told by hive mail
// (TaskNotices), as in the original app (src/shared/taskEdit.ts): the
// orchestrator would otherwise rewrite the card from its own stale picture.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// TaskStatuses are the states a card can have.
var TaskStatuses = []string{"backlog", "todo", "doing", "blocked", "done", "cancelled"}

// ErrTasksBusy: tasks.json is not valid JSON, even after a short wait.
var ErrTasksBusy = errors.New("tasks.json cannot be read right now (an agent is writing it, or it is not valid JSON): nothing was changed")

// ErrNoTask: no card has that id any more.
var ErrNoTask = errors.New("that card is not in tasks.json any more")

// TaskNotice is one hive message about a card the human changed.
type TaskNotice struct{ To, Subject, Body string }

// taskFile is tasks.json: a bare list, or an object with a "tasks" list
// whose other fields are kept.
type taskFile struct {
	wrap  map[string]json.RawMessage
	cards []json.RawMessage
	st    os.FileInfo // the file read (nil: there was none)
}

func (h *Hive) tasksPath() string { return filepath.Join(h.Root, "tasks.json") }

func (h *Hive) readTasks() (*taskFile, error) {
	p := h.tasksPath()
	st, err := os.Lstat(p)
	if errors.Is(err, os.ErrNotExist) {
		return &taskFile{}, nil
	}
	if err != nil {
		return nil, err
	}
	b, err := ReadNoFollow(h.Root, p)
	if err != nil {
		return nil, err
	}
	f := &taskFile{st: st}
	if len(bytes.TrimSpace(b)) == 0 {
		// Truncated by a writer, or emptied: only an old one is empty.
		if time.Since(st.ModTime()) < time.Second {
			return nil, ErrTasksBusy
		}
		return f, nil
	}
	if json.Unmarshal(b, &f.cards) == nil {
		return f, nil
	}
	if json.Unmarshal(b, &f.wrap) != nil {
		return nil, ErrTasksBusy
	}
	if raw, ok := f.wrap["tasks"]; ok && json.Unmarshal(raw, &f.cards) != nil {
		return nil, ErrTasksBusy
	}
	return f, nil
}

// encode is compact-safe JSON without HTML escapes.
func encode(v any, indent bool) ([]byte, error) {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	if indent {
		e.SetIndent("", "  ")
	}
	if err := e.Encode(v); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

func (f *taskFile) bytes() ([]byte, error) {
	if f.cards == nil {
		f.cards = []json.RawMessage{}
	}
	if f.wrap == nil {
		return encode(f.cards, true)
	}
	raw, err := encode(f.cards, false)
	if err != nil {
		return nil, err
	}
	f.wrap["tasks"] = raw
	return encode(f.wrap, true)
}

// unchanged: tasks.json is still the file that was read.
func (f *taskFile) unchanged(p string) bool {
	st, err := os.Lstat(p)
	if f.st == nil {
		return errors.Is(err, os.ErrNotExist)
	}
	return err == nil && os.SameFile(st, f.st) && st.ModTime().Equal(f.st.ModTime()) && st.Size() == f.st.Size()
}

// EditTasks runs fn on the cards of tasks.json and writes what it returns.
func (h *Hive) EditTasks(fn func(cards []json.RawMessage) ([]json.RawMessage, error)) error {
	unlock := h.lock("tasks")
	defer unlock()
	p := h.tasksPath()
	err := ErrTasksBusy
	for try := 0; try < 10; try++ {
		if try > 0 {
			time.Sleep(120 * time.Millisecond)
		}
		var f *taskFile
		if f, err = h.readTasks(); err != nil {
			if errors.Is(err, ErrTasksBusy) {
				continue
			}
			return err
		}
		if f.cards, err = fn(f.cards); err != nil {
			return err
		}
		var b []byte
		if b, err = f.bytes(); err != nil {
			return err
		}
		if !f.unchanged(p) {
			err = ErrTasksBusy
			continue
		}
		if h.tasksBound() && f.st != nil {
			return writeInPlace(p, b)
		}
		return WriteNoFollow(h.Root, p, b, 0o644)
	}
	return err
}

// tasksBound: the orchestrator runs inside bubblewrap, which binds
// tasks.json itself into its sandbox. A rename over it would leave the
// orchestrator on the old file for good, so the file is written in place.
func (h *Hive) tasksBound() bool {
	r, err := h.Role(h.Office().Orchestrator)
	return err == nil && r.Sandbox == "bwrap"
}

func writeInPlace(p string, b []byte) error {
	f, err := os.OpenFile(p, os.O_WRONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	if _, err = f.WriteAt(b, 0); err == nil {
		err = f.Truncate(int64(len(b)))
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

func card(raw json.RawMessage) map[string]any {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var m map[string]any
	if d.Decode(&m) != nil {
		return nil
	}
	if _, err := d.Token(); err != io.EOF {
		return nil
	}
	return m
}

func cardStr(m map[string]any, keys ...string) string {
	for _, k := range keys {
		switch v := m[k].(type) {
		case string:
			if strings.TrimSpace(v) != "" {
				return strings.TrimSpace(v)
			}
		case json.Number:
			return v.String()
		}
	}
	return ""
}

// PatchTask changes the fields in patch on card id (a nil value removes the
// field) and returns the card before and after. A card with no id is found
// by its title.
func (h *Hive) PatchTask(id string, patch map[string]any) (before, after map[string]any, err error) {
	err = h.EditTasks(func(cards []json.RawMessage) ([]json.RawMessage, error) {
		at := -1
		for i, raw := range cards {
			m := card(raw)
			if m == nil {
				continue
			}
			cid := cardStr(m, "id")
			if cid == id || (cid == "" && cardStr(m, "title", "name", "subject") == id) {
				at, before, after = i, m, card(raw)
				break
			}
		}
		if at < 0 {
			return nil, ErrNoTask
		}
		for k, v := range patch {
			if v == nil {
				delete(after, k)
			} else {
				after[k] = v
			}
		}
		was, is := cardStr(before, "status"), cardStr(after, "status")
		if is == "cancelled" && was != "cancelled" {
			after["cancelledAt"] = time.Now().UTC().Format(time.RFC3339)
		} else if was == "cancelled" && is != "cancelled" {
			delete(after, "cancelledAt")
		}
		raw, err := encode(after, false)
		if err != nil {
			return nil, err
		}
		out := append([]json.RawMessage{}, cards...)
		out[at] = raw
		return out, nil
	})
	if err == nil {
		h.humanEdited(after) // supersede.go: the router keeps a cancelled card cancelled
	}
	return before, after, err
}

// AddTask appends a card; it gets an id no other card has.
func (h *Hive) AddTask(fields map[string]any) (map[string]any, error) {
	m := map[string]any{"status": "todo", "dependsOn": []string{}, "createdAt": time.Now().UTC().Format(time.RFC3339), "createdBy": "human"}
	for k, v := range fields {
		if v != nil {
			m[k] = v
		}
	}
	err := h.EditTasks(func(cards []json.RawMessage) ([]json.RawMessage, error) {
		used := map[string]bool{}
		for _, raw := range cards {
			used[cardStr(card(raw), "id")] = true
		}
		for n := len(cards) + 1; ; n++ {
			id := fmt.Sprintf("h-%d", n)
			if !used[id] {
				m["id"] = id
				break
			}
		}
		raw, err := encode(m, false)
		if err != nil {
			return nil, err
		}
		return append(append([]json.RawMessage{}, cards...), raw), nil
	})
	return m, err
}

func activeStatus(s string) bool {
	return s == "todo" || s == "doing" || s == "blocked" || s == "in_progress"
}

// TaskNotices: who hears about the human's change from before (nil: a new
// card) to after, and what to say. god always hears it; the assignee when
// the card was its job and it was cancelled, given away or rewritten.
func TaskNotices(god string, before, after map[string]any) []TaskNotice {
	id := cardStr(after, "id")
	title := `"` + Clean(cardStr(after, "title", "name", "subject"), 160) + `"`
	label := strings.TrimSpace(id + " " + title)
	isGod := func(s string) bool { return s == god || s == "god" }
	owner := cardStr(after, "assignee", "owner", "agent")
	if before == nil {
		body := "The human added task " + label + " to tasks.json (status " + cardStr(after, "status") + ")."
		switch {
		case owner == "":
			body += " It has no owner: pick one and dispatch it when it fits the plan."
		case isGod(owner):
			body += " It is yours."
		default:
			body += " It is assigned to " + owner + ": dispatch it to them with the card as the brief."
		}
		if d := cardStr(after, "description"); d != "" {
			body += "\n\nDescription:\n" + d
		}
		return []TaskNotice{{god, "New task from the human: " + label, body}}
	}
	was, is := cardStr(before, "status"), cardStr(after, "status")
	prev := cardStr(before, "assignee", "owner", "agent")
	stop := " Stop working on it now: do not start or continue anything for it. Leave unfinished changes as they are and say so in your next message to " + god + ". No reply needed."
	var out []TaskNotice
	var tell []string
	worker := prev != "" && !isGod(prev) && activeStatus(was)
	told := ""
	if worker {
		told = " " + prev + " was told to stop."
	}
	switch {
	case is == "cancelled" && was != "cancelled":
		if worker {
			out = append(out, TaskNotice{prev, "Task cancelled: " + label, "The human cancelled task " + label + "." + stop + ` Do not move the card out of "cancelled".`})
		}
		tell = append(tell, "The human cancelled task "+label+"."+told+` Keep the card in "cancelled" and do not dispatch it again; it stays on the board as history.`)
	case was == "cancelled" && is != "cancelled":
		tell = append(tell, `The human reopened the cancelled task `+label+`: it is "`+is+`" again. Dispatch it again if it needs work.`)
	case was != is:
		tell = append(tell, `The human moved task `+label+` from "`+was+`" to "`+is+`".`)
	}
	cancelled := is == "cancelled"
	if owner != prev && !cancelled {
		if worker {
			to := "away from you (it has no owner now)"
			if owner != "" {
				to = "to " + owner
			}
			out = append(out, TaskNotice{prev, "Task reassigned: " + label, "The human reassigned task " + label + " " + to + ". It is no longer yours." + stop})
		}
		s := "The human unassigned task " + label + ". It waits for an owner."
		switch {
		case owner != "" && isGod(owner):
			s = "The human assigned task " + label + " to you."
		case owner != "":
			s = "The human assigned task " + label + " to " + owner + ". Dispatch it to them with the card as the brief."
		}
		tell = append(tell, s+told)
	}
	var changed []string
	for _, k := range []string{"title", "description", "priority"} {
		if cardStr(before, k) != cardStr(after, k) {
			changed = append(changed, k)
		}
	}
	if len(changed) > 0 && !cancelled {
		if owner == prev && owner != "" && !isGod(owner) && activeStatus(is) {
			out = append(out, TaskNotice{owner, "Task changed: " + label, "The human edited task " + id + ", which is yours. Follow the card as it is now:\n\nTitle: " + cardStr(after, "title") +
				"\n\nDescription:\n" + orDefault(cardStr(after, "description"), "(none)") + "\n\nNo reply needed unless the change stops you."})
		}
		tell = append(tell, "The human edited task "+label+" ("+strings.Join(changed, ", ")+"). Keep these changes when you write tasks.json.")
	}
	if len(tell) > 0 {
		out = append(out, TaskNotice{god, "Task changed by the human: " + label, strings.Join(tell, "\n")})
	}
	return out
}
