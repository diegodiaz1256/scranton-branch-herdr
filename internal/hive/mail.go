package hive

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// MailGate, when set (internal/policy does), judges each delivery of a
// message to one recipient: the message to deliver instead (redacted), or
// false to deliver nothing (blocked, or held for the human).
var MailGate func(h *Hive, m Message, to string) (Message, bool)

// MailLogSubject, when set, gives the subject to write in log.jsonl (which
// every agent can read) instead of the real one.
var MailLogSubject func(h *Hive, m Message) string

// MailForHuman, when set, gives the copy written to the human's inbox (the
// policy puts back the mail placeholders: the human is cleared for all).
var MailForHuman func(h *Hive, m Message) Message

// Message is the hive's FIPA-lite message (HIVE.md §4), field for field
// compatible with Scranton Branch's HiveMessage.
type Message struct {
	ID            string  `json:"id"`
	Conversation  string  `json:"conversation"`
	InReplyTo     *string `json:"in_reply_to"`
	From          string  `json:"from"`
	To            string  `json:"to"`
	Act           string  `json:"act"`
	Subject       string  `json:"subject"`
	Body          string  `json:"body"`
	Hops          int     `json:"hops"`
	RequiresReply bool    `json:"requires_reply"`
	NeedsHuman    bool    `json:"needs_human"`
	CreatedAt     string  `json:"created_at"`
	AgentIDHint   string  `json:"agent_id_hint,omitempty"`
	// Source: which trigger a message from the trigger sender comes from (set
	// by the harness only: intake rules match "trigger:NAME" on it).
	Source string `json:"source,omitempty"`
	// Cc: members who also get the message (set by the router: a reply's
	// written recipient when it was rerouted, and god for a completion).
	Cc []string `json:"cc,omitempty"`
}

var acts = map[string]bool{"request": true, "inform": true, "propose": true, "query": true, "agree": true, "refuse": true, "done": true}

// stampOf is a filesystem- and sort-safe timestamp: 2026-05-30T14-03-11-123Z.
func stampOf(t time.Time) string {
	return strings.NewReplacer(":", "-", ".", "-").Replace(t.UTC().Format("2006-01-02T15:04:05.000Z"))
}

// MintID returns a new message id from the hive's monotonic sequence:
// strictly increasing across every sender (field report: order per sender
// is guaranteed only if ids never go backwards, even when the clock does).
// Format: <stamp>-<seq>, time-sortable like Scranton Branch's ids.
func (h *Hive) MintID() string {
	unlock := h.lock("seq")
	defer unlock()
	p := filepath.Join(h.Root, ".seq")
	var last struct {
		Ms  int64 `json:"ms"`
		Seq int64 `json:"seq"`
	}
	if b, err := os.ReadFile(p); err == nil {
		_ = json.Unmarshal(b, &last)
	}
	ms := time.Now().UnixMilli()
	if ms <= last.Ms {
		ms = last.Ms + 1
	}
	last.Ms, last.Seq = ms, last.Seq+1
	b, _ := json.Marshal(last)
	_ = WriteAtomic(p, b)
	return fmt.Sprintf("%s-%06d", stampOf(time.UnixMilli(ms)), last.Seq%1000000)
}

// lock takes an exclusive flock on hive/.<name>.lock; it returns the unlock.
func (h *Hive) lock(name string) func() {
	f, err := os.OpenFile(filepath.Join(h.Root, "."+name+".lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return func() {}
	}
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_EX)
	return func() { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN); f.Close() }
}

// Normalize fills a partial message the way hive.ts normalize does. The
// harness owns id, from and hops: an agent-chosen id travels as a hint.
func (h *Hive) Normalize(partial map[string]any, from string) Message {
	str := func(k string) string {
		if s, ok := partial[k].(string); ok {
			return s
		}
		return ""
	}
	act := str("act")
	if !acts[act] {
		act = "inform"
	}
	m := Message{
		ID:           h.MintID(),
		Conversation: str("conversation"),
		From:         from,
		To:           str("to"),
		Act:          act,
		Subject:      str("subject"),
		Body:         messageBody(partial),
		CreatedAt:    time.Now().UTC().Format(time.RFC3339Nano),
	}
	if m.Conversation == "" {
		m.Conversation = "conv-" + randHex(3)
	}
	if r := str("in_reply_to"); r != "" {
		m.InReplyTo = &r
	}
	if m.To == "" && m.InReplyTo == nil {
		m.To = "god" // a reply's recipient is found by the router
	}
	if hops, ok := partial["hops"].(float64); ok {
		m.Hops = max(0, min(int(hops), HopCap))
	}
	if v, ok := partial["requires_reply"].(bool); ok {
		m.RequiresReply = v
	} else {
		m.RequiresReply = act == "request" || act == "query" || act == "propose"
	}
	if v, ok := partial["needs_human"].(bool); ok {
		m.NeedsHuman = v
	}
	if from == Trigger {
		m.Source = Clean(str("source"), 64)
	}
	if hint := strings.TrimSpace(str("id")); hint != "" {
		if len(hint) > 128 {
			hint = hint[:128]
		}
		m.AgentIDHint = hint
	}
	return m
}

// messageBody: body as text (a structured body is kept as JSON).
func messageBody(p map[string]any) string {
	switch b := p["body"].(type) {
	case string:
		return b
	case nil:
		if s, ok := p["text"].(string); ok {
			return s
		}
		return ""
	default:
		j, _ := json.Marshal(b)
		return string(j)
	}
}

// Deliver writes msg atomically into a member's inbox.
func (h *Hive) Deliver(m Message, to string) bool {
	if !SafeMsgID.MatchString(m.ID) || !NameRe.MatchString(to) {
		return false
	}
	inbox := filepath.Join(h.AgentDir(to), "inbox")
	if SafeDir(h.Root, inbox, false) != nil {
		return false
	}
	return h.writeJSON(filepath.Join(inbox, m.ID+".json"), m) == nil
}

// Send routes a message written by the harness or a human (from "human").
func (h *Hive) Send(partial map[string]any, from string, live map[string]bool) Message {
	m := h.Normalize(partial, from)
	h.routeMessage(m, live)
	return m
}

// routeMessage resolves recipients: god/human → the orchestrator,
// broadcast → every live member but the sender, unknown → bounced to god.
func (h *Hive) routeMessage(m Message, live map[string]bool) []string {
	god := h.Office().Orchestrator
	if !h.enforceReply(&m, god) {
		// An answer to an answer ("done" to a "done") is how two agents
		// loop forever: file both, deliver nothing.
		h.MarkDone(m.From, []string{*m.InReplyTo})
		h.Log(map[string]any{"kind": "drop", "reason": "answer-to-answer", "id": m.ID, "from": m.From, "act": m.Act, "in_reply_to": *m.InReplyTo})
		return nil
	}
	if m.To == "" {
		m.To = "god"
	}
	resolve := func(to string) string {
		if to == "god" || to == "human" {
			return god
		}
		return to
	}
	var targets []string
	if m.To == "broadcast" {
		for _, a := range h.Members() {
			if a != m.From && (live == nil || live[a]) {
				targets = append(targets, a)
			}
		}
	} else if t := resolve(m.To); t != m.From {
		targets = []string{t}
	}
	for _, c := range m.Cc {
		if t := resolve(c); t != m.From && !contains(targets, t) {
			targets = append(targets, t)
		}
	}
	var delivered []string
	for _, t := range targets {
		if t == ClosingTime {
			delivered = append(delivered, t) // an ACK: sb reads it from .sent
			continue
		}
		dm := m
		if MailGate != nil {
			// Sensitivity zones (internal/policy): a message that goes down a
			// level is blocked, redacted or held for the human.
			gm, ok := MailGate(h, m, t)
			if !ok {
				continue
			}
			dm = gm
		}
		if h.Deliver(dm, t) {
			delivered = append(delivered, t)
			continue
		}
		if t == god {
			h.Log(map[string]any{"kind": "drop", "reason": "no-orchestrator", "from": m.From, "to": m.To, "id": m.ID})
			continue
		}
		// Unknown recipient: bounce to god, who knows the floor.
		b := m
		b.Hops++
		if b.Hops > HopCap {
			h.Log(map[string]any{"kind": "drop", "reason": "hop-cap", "from": m.From, "to": m.To, "id": m.ID})
			continue
		}
		b.Subject = fmt.Sprintf("[undeliverable — no agent %q on the floor; route it or tell the sender] %s", t, m.Subject)
		if MailGate != nil {
			gm, ok := MailGate(h, b, god)
			if !ok {
				continue
			}
			b = gm
		}
		if h.Deliver(b, god) {
			delivered = append(delivered, god)
		}
	}
	// The human reads mail in herdr (toast + inbox popup): a copy of what
	// is written to them, or flagged needs_human, goes to hive/human/inbox.
	if m.From != "human" && (m.To == "human" || m.NeedsHuman) && SafeMsgID.MatchString(m.ID) {
		inbox := filepath.Join(h.HumanDir(), "inbox")
		hm := m
		if MailForHuman != nil {
			hm = MailForHuman(h, m)
		}
		if h.writeJSON(filepath.Join(inbox, m.ID+".json"), hm) == nil {
			delivered = append(delivered, "human")
		}
	}
	entry := map[string]any{"kind": "msg", "id": m.ID, "from": m.From, "to": m.To, "act": m.Act, "subject": m.Subject, "delivered": delivered}
	if MailLogSubject != nil {
		entry["subject"] = MailLogSubject(h, m)
	}
	if m.InReplyTo != nil {
		entry["in_reply_to"] = *m.InReplyTo
	}
	if len(m.Cc) > 0 {
		entry["cc"] = m.Cc
	}
	h.Log(entry)
	return delivered
}

// enforceReply makes routing, not the model, decide where a reply goes
// (real-Claude E2E: a worker reported completion to a peer and god waited
// forever):
//   - a message with in_reply_to goes to the sender of the message it
//     answers, whatever "to" the model wrote; a different written recipient
//     still gets a copy, and the rewrite is logged;
//   - a completion (done / refuse, or an inform that answers something)
//     between workers also reaches god, who assigned the work;
//   - a terminal answer (done / refuse / inform) to a terminal message is
//     not delivered (false): nothing answers an answer.
func (h *Hive) enforceReply(m *Message, god string) bool {
	if m.InReplyTo == nil || !SafeMsgID.MatchString(*m.InReplyTo) {
		return true
	}
	orig, ok := h.Received(m.From, *m.InReplyTo)
	if !ok || orig.From == "" {
		return true
	}
	if Terminal(orig.Act) && Terminal(m.Act) {
		return false
	}
	if orig.From == "system" {
		return true
	}
	want := orig.From
	if want == Scheduler || want == Trigger {
		want = "god" // a scheduled run or a trigger is answered to the orchestrator
	}
	if m.To != want {
		wrote := m.To
		h.Log(map[string]any{"kind": "reply-rerouted", "id": m.ID, "from": m.From, "wrote": wrote, "to": want, "in_reply_to": *m.InReplyTo})
		m.To = want
		if wrote != "" && wrote != "broadcast" && wrote != m.From && (wrote == "god" || wrote == "human" || h.isMember(wrote)) {
			m.Cc = appendUniq(m.Cc, wrote)
		}
	}
	godish := func(s string) bool { return s == god || s == "god" || s == "human" }
	if Terminal(m.Act) && !godish(m.From) && !godish(want) && want != ClosingTime {
		m.Cc = appendUniq(m.Cc, "god")
	}
	return true
}

// Terminal acts close a thread: nobody answers them.
func Terminal(act string) bool { return act == "done" || act == "refuse" || act == "inform" }

// Received finds a message an agent got (unread or filed) by id.
func (h *Hive) Received(agent, id string) (Message, bool) {
	var m Message
	if !SafeMsgID.MatchString(id) || !NameRe.MatchString(agent) {
		return m, false
	}
	for _, p := range []string{filepath.Join(h.AgentDir(agent), "inbox", id+".json"), filepath.Join(h.AgentDir(agent), "inbox", ".done", id+".json")} {
		if b, err := ReadNoFollow(h.Root, p); err == nil && json.Unmarshal(b, &m) == nil {
			return m, true
		}
	}
	return m, false
}

func (h *Hive) isMember(name string) bool {
	if !NameRe.MatchString(name) {
		return false
	}
	st, err := os.Stat(filepath.Join(h.AgentDir(name), "inbox"))
	return err == nil && st.IsDir()
}

func contains(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

func appendUniq(xs []string, s string) []string {
	if contains(xs, s) {
		return xs
	}
	return append(xs, s)
}

type outFile struct {
	agent, path string
	mtime       time.Time
	name        string
}

// Route drains every outbox into inboxes (Scranton Branch routeOnce). Files
// are taken oldest first (mtime, then name) across the whole hive, so the
// order per sender is the order they were written; ids are minted from the
// hive sequence in that order. Returns the agents that got mail.
// live, when not nil, limits broadcast to live agents.
func (h *Hive) Route(live map[string]bool) []string {
	if !h.CanRoute() {
		return nil // inside a sandbox: the router outside delivers
	}
	unlock := h.lock("route")
	defer unlock()
	var files []outFile
	for _, a := range h.Members() {
		dir := filepath.Join(h.AgentDir(a), "outbox")
		ents, _ := ReadDirNoFollow(h.Root, dir) // an outbox that is a link is not read
		for _, e := range ents {
			if e.Type()&os.ModeSymlink != 0 {
				_ = os.Remove(filepath.Join(dir, e.Name())) // a planted link: drop the link itself
				h.Log(map[string]any{"kind": "drop", "reason": "link-in-outbox", "from": a, "file": trunc(e.Name(), 128)})
				continue
			}
			if !e.Type().IsRegular() || !strings.HasSuffix(e.Name(), ".json") {
				continue
			}
			info, err := e.Info()
			if err != nil {
				continue
			}
			files = append(files, outFile{a, filepath.Join(dir, e.Name()), info.ModTime(), e.Name()})
		}
	}
	sort.SliceStable(files, func(i, j int) bool {
		if !files[i].mtime.Equal(files[j].mtime) {
			return files[i].mtime.Before(files[j].mtime)
		}
		return files[i].name < files[j].name
	})
	got := map[string]bool{}
	for _, f := range files {
		sent := filepath.Join(filepath.Dir(f.path), ".sent")
		if SafeDir(h.Root, sent, true) != nil {
			continue
		}
		raw, err := ReadNoFollow(h.Root, f.path)
		if err != nil {
			if errors.Is(err, ErrUnsafePath) {
				h.Log(map[string]any{"kind": "drop", "reason": "unsafe-file", "from": f.agent, "file": f.name})
				_ = os.Remove(f.path) // the entry itself (a hard link), never its target
			}
			continue
		}
		var partial map[string]any
		if err := json.Unmarshal(raw, &partial); err != nil {
			repaired := repairLineBreaks(string(raw))
			if json.Unmarshal([]byte(repaired), &partial) != nil {
				h.Log(map[string]any{"kind": "drop", "reason": "malformed-json", "from": f.agent, "file": f.name})
				_ = RenameNoFollow(h.Root, f.path, filepath.Join(sent, "bad-"+f.name))
				continue
			}
			h.Log(map[string]any{"kind": "outbox-repair", "from": f.agent, "file": f.name})
		}
		if claimed, ok := partial["from"].(string); ok && claimed != f.agent {
			h.Log(map[string]any{"kind": "outbox-from-replaced", "from": f.agent, "claimed": trunc(claimed, 128)})
		}
		m := h.Normalize(partial, f.agent)
		delivered := h.routeMessage(m, live)
		for _, t := range delivered {
			got[t] = true
		}
		// A reply that closes a thread (done/refuse) files the message it
		// answers, only once the reply was actually routed. agree, query and
		// propose keep it pending: the conversation is still open.
		if len(delivered) > 0 && m.InReplyTo != nil && (m.Act == "done" || m.Act == "refuse") && SafeMsgID.MatchString(*m.InReplyTo) {
			if h.MarkDone(f.agent, []string{*m.InReplyTo}) > 0 {
				h.Log(map[string]any{"kind": "auto-filed", "agent": f.agent, "id": *m.InReplyTo, "by": m.ID})
			}
		}
		b, _ := json.MarshalIndent(m, "", "  ")
		_ = WriteNoFollow(h.Root, filepath.Join(sent, f.name), b, 0o644)
		_ = os.Remove(f.path)
	}
	out := make([]string, 0, len(got))
	for a := range got {
		out = append(out, a)
	}
	sort.Strings(out)
	return out
}

// repairLineBreaks escapes raw newlines inside JSON strings (agents writing
// JSON by hand often leave literal line breaks in "body").
func repairLineBreaks(s string) string {
	var b strings.Builder
	in, esc := false, false
	for _, r := range s {
		switch {
		case esc:
			esc = false
		case r == '\\' && in:
			esc = true
		case r == '"':
			in = !in
		case in && r == '\n':
			b.WriteString(`\n`)
			continue
		case in && r == '\r':
			continue
		case in && r == '\t':
			b.WriteString(`\t`)
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func trunc(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// HumanDir is hive/human: mail for the human (outside agents/, so no
// agent folder and no agent's sandbox includes it).
func (h *Hive) HumanDir() string { return filepath.Join(h.Root, "human") }

// Pending lists an agent's unread inbox messages, oldest first. The name
// "human" reads hive/human/inbox.
func (h *Hive) Pending(name string) []Message {
	dir := filepath.Join(h.AgentDir(name), "inbox")
	if name == "human" {
		dir = filepath.Join(h.HumanDir(), "inbox")
	}
	return h.pendingIn(dir)
}

func (h *Hive) pendingIn(dir string) []Message {
	ents, _ := ReadDirNoFollow(h.Root, dir)
	var out []Message
	for _, e := range ents {
		if !e.Type().IsRegular() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		b, err := ReadNoFollow(h.Root, filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		var m Message
		if json.Unmarshal(b, &m) != nil {
			continue
		}
		if m.ID == "" {
			m.ID = strings.TrimSuffix(e.Name(), ".json")
		}
		out = append(out, m)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// MarkDone moves inbox messages to inbox/.done (by id; "all" for every one).
func (h *Hive) MarkDone(name string, ids []string) int {
	r, _ := h.MarkDoneReport(name, ids)
	return len(r.Moved)
}

// DoneReport says what MarkDoneReport did with each id.
type DoneReport struct {
	Moved   []string
	NotDone []NotDone // the ids it did not move, and why
}

// NotDone is one id MarkDoneReport did not move.
type NotDone struct{ ID, Why string }

// Why an id was not moved.
const (
	WhyAlreadyDone = "already handled: it is in inbox/.done"
	WhyUnknown     = "no such message in this inbox"
	WhyBadID       = "not a message id"
)

// MarkDoneReport moves inbox messages to inbox/.done (ids, or ["all"]) and
// says, per id, what happened. err: the inbox itself could not be used.
func (h *Hive) MarkDoneReport(name string, ids []string) (DoneReport, error) {
	var r DoneReport
	dir := filepath.Join(h.AgentDir(name), "inbox")
	if name == "human" {
		dir = filepath.Join(h.HumanDir(), "inbox")
	}
	if err := SafeDir(h.Root, filepath.Join(dir, ".done"), true); err != nil {
		return r, fmt.Errorf("the inbox of %s cannot be used: %w", name, err)
	}
	all := len(ids) == 1 && ids[0] == "all"
	pending := map[string]bool{}
	var order []string
	for _, m := range h.Pending(name) {
		pending[m.ID] = true
		order = append(order, m.ID)
	}
	move := func(id string) {
		if err := os.Rename(filepath.Join(dir, id+".json"), filepath.Join(dir, ".done", id+".json")); err != nil {
			why := "could not be moved: " + err.Error()
			if os.IsNotExist(err) {
				why = WhyAlreadyDone // another call moved it a moment ago
			}
			r.NotDone = append(r.NotDone, NotDone{id, why})
			return
		}
		r.Moved = append(r.Moved, id)
	}
	if all {
		for _, id := range order {
			move(id)
		}
		return r, nil
	}
	seen := map[string]bool{}
	for _, raw := range ids {
		id := strings.TrimSuffix(strings.TrimSpace(raw), ".json")
		if seen[id] {
			continue
		}
		seen[id] = true
		switch {
		case !SafeMsgID.MatchString(id):
			r.NotDone = append(r.NotDone, NotDone{Clean(raw, 80), WhyBadID})
		case pending[id]:
			move(id)
		default:
			why := WhyUnknown
			if _, err := os.Lstat(filepath.Join(dir, ".done", id+".json")); err == nil {
				why = WhyAlreadyDone
			}
			r.NotDone = append(r.NotDone, NotDone{id, why})
		}
	}
	return r, nil
}

// WriteOutbox writes a message file into an agent's own outbox, with a
// name that sorts in write order.
func (h *Hive) WriteOutbox(name string, partial map[string]any) (string, error) {
	dir := filepath.Join(h.AgentDir(name), "outbox")
	if err := SafeDir(h.Root, dir, true); err != nil {
		return "", err
	}
	fn := stampOf(time.Now()) + "-" + strconv.FormatInt(time.Now().UnixNano()%1000000, 10) + "-" + randHex(2) + ".json"
	return fn, h.writeJSON(filepath.Join(dir, fn), partial)
}

const nudgeHead = "[hive mail]"

// NudgeText is the one-line wake/steer text: the new messages oldest
// first, ids included (hive_reply needs them). The standing rules (order,
// one step, later wins) are in the agent's system prompt, not here.
func NudgeText(dir string, msgs []Message) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s %d new, oldest first:", nudgeHead, len(msgs))
	for i, m := range msgs {
		if i == 8 {
			fmt.Fprintf(&b, " … +%d more;", len(msgs)-8)
			break
		}
		fmt.Fprintf(&b, " [%s] %s from %s: \"%s\";", Clean(m.ID, 64), Clean(m.Act, 12), Clean(m.From, 40), Clean(m.Subject, 100))
	}
	b.WriteString(" Read with hive_inbox, answer each with hive_reply.")
	return b.String()
}

// IsNudge reports whether text is a wake nudge.
func IsNudge(text string) bool { return strings.HasPrefix(strings.TrimSpace(text), nudgeHead) }

// CanRoute reports whether this process may write into other agents'
// inboxes: false inside an agent's sandbox, where the router outside
// (herdr's event hook or `sb watch`) does it instead. Nothing is left
// behind by the probe.
func (h *Hive) CanRoute() bool {
	f, err := os.CreateTemp(filepath.Join(h.Root, "agents"), ".route-probe-*")
	if err != nil {
		return false
	}
	name := f.Name()
	f.Close()
	return os.Remove(name) == nil
}

// idSet is a small persisted set of message ids (steered / nudged).
type idSet struct {
	IDs []string `json:"ids"`
	At  string   `json:"at"`
}

func (h *Hive) readIDSet(p string) map[string]bool {
	var s idSet
	if b, err := ReadNoFollow(h.Root, p); err == nil {
		_ = json.Unmarshal(b, &s)
	}
	out := map[string]bool{}
	for _, id := range s.IDs {
		out[id] = true
	}
	return out
}

func (h *Hive) addIDSet(p string, ids []string) {
	old := h.readIDSet(p)
	var s idSet
	for id := range old {
		s.IDs = append(s.IDs, id)
	}
	for _, id := range ids {
		if !old[id] {
			s.IDs = append(s.IDs, id)
		}
	}
	sort.Strings(s.IDs)
	if len(s.IDs) > 500 {
		s.IDs = s.IDs[len(s.IDs)-500:]
	}
	s.At = time.Now().UTC().Format(time.RFC3339)
	_ = h.writeJSON(p, s)
}

// SeenPath: where announced ids are kept ("steered": by the agent's own
// hook, in its folder; "nudged": by the router, in hive/.wake; any other
// kind, such as "notified" for the human's toasts, in hive/.wake too).
func (h *Hive) SeenPath(name, kind string) string {
	if kind == "steered" {
		return filepath.Join(h.AgentDir(name), ".steered.json")
	}
	_ = os.MkdirAll(filepath.Join(h.Root, ".wake"), 0o755)
	if kind == "nudged" {
		return filepath.Join(h.Root, ".wake", name+".json")
	}
	return filepath.Join(h.Root, ".wake", name+"."+kind+".json")
}

// Unseen returns the pending messages not yet announced through kind.
func (h *Hive) Unseen(name, kind string, pending []Message) []Message {
	seen := h.readIDSet(h.SeenPath(name, kind))
	var out []Message
	for _, m := range pending {
		if !seen[m.ID] {
			out = append(out, m)
		}
	}
	return out
}

// MarkSeen records messages as announced through kind.
func (h *Hive) MarkSeen(name, kind string, msgs []Message) {
	if len(msgs) == 0 {
		return
	}
	ids := make([]string, len(msgs))
	for i, m := range msgs {
		ids[i] = m.ID
	}
	h.addIDSet(h.SeenPath(name, kind), ids)
}

// Clean makes mail-derived text safe to type into a pane (agent.prompt) or
// to put in a hook's additionalContext: C0/C1 controls, DEL, ESC sequences
// and bidi overrides go, whitespace collapses to one line, length is capped
// (in runes). A subject like "\x1b[201~\x03\x03" would otherwise end the
// bracketed paste and Ctrl-C the recipient; "\x15/cmd" would run a command.
func Clean(s string, max int) string {
	var b strings.Builder
	rs := []rune(s)
	for i := 0; i < len(rs); i++ {
		r := rs[i]
		switch {
		case r == 0x1b:
			// Skip a CSI/OSC-style sequence: ESC [ ... final, ESC ] ... BEL/ST, or ESC + one char.
			if i+1 < len(rs) && (rs[i+1] == '[' || rs[i+1] == ']' || rs[i+1] == 'P' || rs[i+1] == '_' || rs[i+1] == '^') {
				osc := rs[i+1] != '['
				j := i + 2
				for ; j < len(rs); j++ {
					if osc && (rs[j] == 0x07 || (rs[j] == 0x1b && j+1 < len(rs) && rs[j+1] == '\\')) {
						if rs[j] == 0x1b {
							j++
						}
						break
					}
					if !osc && rs[j] >= 0x40 && rs[j] <= 0x7e {
						break
					}
				}
				i = j
			} else {
				i++
			}
			b.WriteRune(' ')
		case r == '\t' || r == '\n' || r == '\r' || r == 0x0b || r == 0x0c || r == 0x85 || r == 0x2028 || r == 0x2029:
			b.WriteRune(' ')
		case r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f):
		case (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069) || r == 0x200e || r == 0x200f || r == 0x061c:
		default:
			b.WriteRune(r)
		}
	}
	out := strings.Join(strings.Fields(b.String()), " ")
	if max > 0 && len([]rune(out)) > max {
		out = string([]rune(out)[:max]) + "…"
	}
	return out
}

// Lock takes an exclusive flock on hive/.<name>.lock (one start of an
// agent at a time); it returns the unlock.
func (h *Hive) Lock(name string) func() { return h.lock(name) }

// ForgetNudged lets the router announce name's unread mail again: after a
// turn that failed or a restart, a nudge it was given went nowhere.
func (h *Hive) ForgetNudged(name string) { _ = os.Remove(h.SeenPath(name, "nudged")) }
