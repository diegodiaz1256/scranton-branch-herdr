package policy

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"scranton-branch-herdr/internal/anon"
	"scranton-branch-herdr/internal/hive"
)

func init() {
	hive.MailGate = gate
	hive.MailLogSubject = logSubject
	hive.MailForHuman = forHuman
}

// SecretValues, set by office, lists the vault's secret values so the mail
// redactor and the gateway know them.
var SecretValues func(h *hive.Hive) []string

func secrets(h *hive.Hive) []string {
	if SecretValues == nil {
		return nil
	}
	return SecretValues(h)
}

// logSubject: the subject written in the office log, which every agent
// reads. A message from above the lowest level is logged without it.
func logSubject(h *hive.Hive, m hive.Message) string {
	p, _ := Load(h)
	if p == nil || hive.Reserved(m.From) || m.From == "human" {
		return m.Subject
	}
	if p.Rank(ClearanceOf(h, p, m.From)) > 0 {
		return "(subject withheld: " + ClearanceOf(h, p, m.From) + ")"
	}
	return m.Subject
}

// mailRules is the gateway's rules turned irreversible: a mail has no way
// back, so a pseudonym would be a mask.
func mailRules(h *hive.Hive, p *Policy, level string) anon.Rules {
	r := p.AnonRules(level, secrets(h))
	acts := map[string]string{}
	for k, v := range r.Actions {
		if v == anon.Pseudonymize {
			v = anon.Mask
		}
		acts[k] = v
	}
	r.Actions = acts
	if r.Default == "" || r.Default == anon.Pseudonymize {
		r.Default = anon.Mask
	}
	return r
}

// Redact takes the sensitive values of text out under level's rules.
func Redact(h *hive.Hive, p *Policy, level, text string) (string, anon.Result, error) {
	e, err := anon.NewEngine(mailRules(h, p, level))
	if err != nil {
		return "", anon.Result{}, err
	}
	s, err := anon.NewSession(e, "")
	if err != nil {
		return "", anon.Result{}, err
	}
	out, res := s.Anonymize(text)
	return out, res, nil
}

func notify(h *hive.Hive, to, conv, subject, body string) {
	if !hive.NameRe.MatchString(to) {
		return
	}
	_ = h.Deliver(hive.Message{
		ID: h.MintID(), Conversation: conv, From: "system", To: to, Act: "inform",
		Subject: subject, Body: body, CreatedAt: time.Now().UTC().Format(time.RFC3339Nano),
	}, to)
}

// gate is hive.MailGate: judge the delivery, then put back the mail
// placeholders (mailmap.go) the recipient is cleared for.
func gate(h *hive.Hive, m hive.Message, to string) (hive.Message, bool) {
	out, ok := judge(h, m, to)
	if !ok || hive.Reserved(to) || to == "human" {
		return out, ok
	}
	if p, err := Load(h); err == nil && p != nil {
		if _, e := h.Role(to); e == nil {
			out = restoreFor(h, p, out, to)
		}
	}
	return out, ok
}

func judge(h *hive.Hive, m hive.Message, to string) (hive.Message, bool) {
	p, err := Load(h)
	if err != nil {
		// A policy that cannot be read: nothing goes down a level unseen
		// would need it; fail closed for agent mail.
		if _, e := h.Role(m.From); e == nil {
			h.Log(map[string]any{"kind": "policy-unreadable", "id": m.ID})
			return m, false
		}
		return m, true
	}
	// Intake review comes first: the human decides what is held on the way in,
	// whoever the sender is (the down-a-level rules below judge only agents).
	if p != nil && intakeHold(h, p, m, to) {
		return m, false
	}
	if p == nil || hive.Reserved(m.From) || m.From == "human" || hive.Reserved(to) || to == "human" {
		return m, true
	}
	if _, e := h.Role(m.From); e != nil {
		return m, true
	}
	if _, e := h.Role(to); e != nil {
		return m, true
	}
	fromLv, toLv := ClearanceOf(h, p, m.From), ClearanceOf(h, p, to)
	if !p.Above(fromLv, toLv) {
		return m, true
	}
	l := p.Level(fromLv)
	action := l.MailDown
	if action == "" {
		action = MailBlock
	}
	base := map[string]any{"kind": "mail-down", "id": m.ID, "from": m.From, "to": to, "from_level": fromLv, "to_level": toLv, "action": action}
	switch action {
	case MailAllow:
		Audit(h, base)
		return m, true
	case MailBlock:
		Audit(h, base)
		h.Log(map[string]any{"kind": "policy-blocked-mail", "id": m.ID, "from": m.From, "to": to})
		notify(h, m.From, m.Conversation, "[policy] message to "+to+" not delivered",
			fmt.Sprintf("Your message %s to %s was not delivered: you are cleared %s and %s only %s, and the policy blocks mail going down. Write it again without anything from %s, or ask the human.", m.ID, to, fromLv, to, toLv, fromLv))
		return m, false
	}
	subj, r1, e1 := Redact(h, p, fromLv, m.Subject)
	body, r2, e2 := Redact(h, p, fromLv, m.Body)
	if e1 != nil || e2 != nil {
		Audit(h, base)
		return m, false
	}
	r1.Merge(r2)
	base["redactions"] = r1.Counts
	if len(r1.Blocked) > 0 {
		base["action"] = "block"
		base["blocked_entities"] = r1.Blocked
		Audit(h, base)
		notify(h, m.From, m.Conversation, "[policy] message to "+to+" not delivered",
			fmt.Sprintf("Your message %s to %s holds %s, which the policy never lets go down to %s. Write it again without it.", m.ID, to, strings.Join(r1.Blocked, ", "), toLv))
		return m, false
	}
	if action == MailPseudonymize {
		ps, r, err := Pseudonymize(h, p, fromLv, m.Subject, m.Body)
		if err != nil {
			h.Log(map[string]any{"kind": "mail-pseudonymize-failed", "id": m.ID, "error": err.Error()})
			Audit(h, base)
			return m, false
		}
		base["pseudonymized"] = r.Counts
		Audit(h, base)
		out := m
		out.Subject, out.Body = ps[0], ps[1]
		if r.Total() > 0 {
			out.Body += fmt.Sprintf("\n\n[policy: %d sensitive value(s) in this message are placeholders such as «MAIL-EMAIL_n»: it came from a %s zone. Use them as they are; the office puts the real value back for whoever is cleared for it]", r.Total(), fromLv)
		}
		return out, true
	}
	if action == MailRedact {
		Audit(h, base)
		out := m
		out.Subject, out.Body = subj, body
		if r1.Total() > 0 {
			out.Body += fmt.Sprintf("\n\n[policy: %d sensitive value(s) removed from this message: it came from a %s zone]", r1.Total(), fromLv)
		}
		return out, true
	}
	// signoff
	it := Item{ID: m.ID + "-" + to, Created: time.Now().UTC().Format(time.RFC3339), From: m.From, To: to,
		FromLevel: fromLv, ToLevel: toLv, Original: m, Subject: subj, Body: body, Redactions: r1.Counts, Status: StatusPending}
	if err := saveItem(h, it); err != nil {
		h.Log(map[string]any{"kind": "signoff-failed", "id": m.ID, "error": err.Error()})
		return m, false
	}
	base["item"] = it.ID
	Audit(h, base)
	h.Log(map[string]any{"kind": "policy-held-mail", "id": m.ID, "from": m.From, "to": to})
	notify(h, m.From, m.Conversation, "[policy] message to "+to+" held for the human",
		fmt.Sprintf("Your message %s to %s goes from %s down to %s: the human reviews it first. Go on with other work; you will hear if it is not approved.", m.ID, to, fromLv, toLv))
	return m, false
}

// ---- sign-off queue (the app's SignoffQueue) ----

// Sign-off states.
const (
	StatusPending  = "pending"
	StatusApproved = "approved"
	StatusRejected = "rejected"
)

// Item is a message held for the human.
type Item struct {
	ID        string       `json:"id"`
	Created   string       `json:"created"`
	From      string       `json:"from"`
	To        string       `json:"to"`
	FromLevel string       `json:"from_level"`
	ToLevel   string       `json:"to_level"`
	Original  hive.Message `json:"original"` // the full message: the human may compare
	Subject   string       `json:"subject"`  // redacted
	Body      string       `json:"body"`     // redacted
	// Redactions: how many of each kind the redactor took out.
	Redactions map[string]int `json:"redactions,omitempty"`
	Status     string         `json:"status"`
	Decided    string         `json:"decided,omitempty"`
	By         string         `json:"by,omitempty"`
	Reason     string         `json:"reason,omitempty"`
	// Intake review (intake.go). Kind: "" mail going down a level, "intake",
	// "connector". Entities counts what the detectors found (never values).
	Kind      string         `json:"kind,omitempty"`
	Source    string         `json:"source,omitempty"`
	Rule      string         `json:"rule,omitempty"`
	Entities  map[string]int `json:"entities,omitempty"`
	Suggested string         `json:"suggested,omitempty"` // the level the text looks like
	Release   string         `json:"release,omitempty"`   // connector: what the agent gets
	Redacted  bool           `json:"redacted,omitempty"`
	Rerouted  string         `json:"rerouted,omitempty"`
}

func signoffDir(h *hive.Hive) string { return filepath.Join(Dir(h), "signoff") }

func saveItem(h *hive.Hive, it Item) error {
	return writeJSON(filepath.Join(signoffDir(h), it.ID+".json"), it)
}

// Signoffs lists the queue, pending first, oldest first.
func Signoffs(h *hive.Hive, all bool) []Item {
	ents, _ := os.ReadDir(signoffDir(h))
	var out []Item
	for _, e := range ents {
		b, err := os.ReadFile(filepath.Join(signoffDir(h), e.Name()))
		var it Item
		if err != nil || json.Unmarshal(b, &it) != nil {
			continue
		}
		if all || it.Status == StatusPending {
			out = append(out, it)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if (out[i].Status == StatusPending) != (out[j].Status == StatusPending) {
			return out[i].Status == StatusPending
		}
		return out[i].Created < out[j].Created
	})
	return out
}

// PendingSignoffs counts the held messages.
func PendingSignoffs(h *hive.Hive) int { return len(Signoffs(h, false)) }

// Signoff finds one item by id (or a unique prefix).
func Signoff(h *hive.Hive, id string) (Item, error) {
	var hit []Item
	for _, it := range Signoffs(h, true) {
		if it.ID == id {
			return it, nil
		}
		if strings.HasPrefix(it.ID, id) {
			hit = append(hit, it)
		}
	}
	if len(hit) == 1 {
		return hit[0], nil
	}
	if len(hit) > 1 {
		return Item{}, fmt.Errorf("%q matches %d items", id, len(hit))
	}
	return Item{}, fmt.Errorf("no sign-off item %q", id)
}

// Decision is what the human does with a held item.
type Decision struct {
	Edit    string // deliver this text instead
	Redact  bool   // intake: apply the recipient level's gateway rules, irreversibly
	Reroute string // intake: deliver to this agent instead
}

// Approve delivers a held message as shown, or with the human's own text.
// Only the human: refused from an agent's environment.
func Approve(h *hive.Hive, id, editedBody, who string) error {
	return Release(h, id, Decision{Edit: editedBody}, who)
}

// Release carries out an approval. A message held for going down a level is
// delivered redacted (what the human saw); an intake item as written unless
// Redact; a connector result is handed to the waiting gateway call.
func Release(h *hive.Hive, id string, d Decision, who string) error {
	if os.Getenv("SB_AGENT") != "" {
		return ErrAgent
	}
	defer h.Lock("policy-signoff")()
	it, err := Signoff(h, id)
	if err != nil {
		return err
	}
	if it.Status != StatusPending {
		return fmt.Errorf("%s was already %s", it.ID, it.Status)
	}
	if d.Reroute != "" && it.Kind != KindIntake {
		return errors.New("only a held message can be rerouted")
	}
	switch it.Kind {
	case KindConnector:
		it.Release = it.Original.Body
		if d.Redact {
			it.Release = it.Body
		}
		if d.Edit != "" {
			it.Release = d.Edit
		}
	default:
		out := it.Original
		to := it.To
		redacted := it.Kind == ""
		if it.Kind == KindIntake {
			redacted = d.Redact
			if d.Reroute != "" {
				if _, err := h.Role(d.Reroute); err != nil || hive.Reserved(d.Reroute) {
					return fmt.Errorf("%s is not an agent of this office", d.Reroute)
				}
				to, out.To = d.Reroute, d.Reroute
				it.Rerouted = to
			}
		}
		if redacted {
			out.Subject, out.Body = it.Subject, it.Body
			if to != it.To { // another recipient, another level's rules
				if p, _ := Load(h); p != nil {
					lv := ClearanceOf(h, p, to)
					out.Subject, _, _ = Redact(h, p, lv, it.Original.Subject)
					out.Body, _, _ = Redact(h, p, lv, it.Original.Body)
				}
			}
		}
		if d.Edit != "" {
			out.Body = d.Edit
		}
		if p, _ := Load(h); p != nil {
			out = restoreFor(h, p, out, to)
		}
		if !h.Deliver(out, to) {
			return errors.New("could not deliver to " + to)
		}
	}
	it.Redacted = d.Redact
	it.Status, it.Decided, it.By = StatusApproved, time.Now().UTC().Format(time.RFC3339), who
	Audit(h, map[string]any{"kind": "signoff", "item": it.ID, "decision": "approved", "by": who, "edited": d.Edit != "", "redacted": d.Redact,
		"rerouted": it.Rerouted, "item_kind": it.Kind, "from": it.From, "to": it.To})
	h.Log(map[string]any{"kind": "policy-signoff", "item": it.ID, "decision": "approved"})
	return saveItem(h, it)
}

// Reject sends the reason back to the sender (a connector call hears it
// from the gateway; a trigger or the human has no inbox to tell).
func Reject(h *hive.Hive, id, reason, who string) error {
	if os.Getenv("SB_AGENT") != "" {
		return ErrAgent
	}
	defer h.Lock("policy-signoff")()
	it, err := Signoff(h, id)
	if err != nil {
		return err
	}
	if it.Status != StatusPending {
		return fmt.Errorf("%s was already %s", it.ID, it.Status)
	}
	it.Status, it.Decided, it.By, it.Reason = StatusRejected, time.Now().UTC().Format(time.RFC3339), who, reason
	if reason == "" {
		reason = "no reason given"
	}
	if _, e := h.Role(it.From); it.Kind != KindConnector && e == nil {
		notify(h, it.From, it.Original.Conversation, "[policy] message to "+it.To+" not approved",
			fmt.Sprintf("The human did not approve your message %s to %s: %s", it.Original.ID, it.To, reason))
	}
	Audit(h, map[string]any{"kind": "signoff", "item": it.ID, "decision": "rejected", "by": who, "item_kind": it.Kind, "from": it.From, "to": it.To})
	h.Log(map[string]any{"kind": "policy-signoff", "item": it.ID, "decision": "rejected"})
	return saveItem(h, it)
}

// RedactOutbound takes the sensitive values out of text an agent's words
// carry outside the office (a trigger's reply to Slack, GitHub, Linear): an
// agent at the lowest level is not touched, the others get their level's
// rules turned irreversible.
func RedactOutbound(h *hive.Hive, agent, text string) string {
	p, err := Load(h)
	if err != nil || p == nil {
		return text
	}
	lv := ClearanceOf(h, p, agent)
	if p.Rank(lv) <= 0 {
		return text
	}
	out, _, err := Redact(h, p, lv, text)
	if err != nil {
		return "[withheld: the sensitivity rules could not be applied]"
	}
	return out
}
