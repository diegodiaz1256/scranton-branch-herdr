package policy

// Intake review ("revisión de entrada"): the human decides which incoming
// work is held for review before it reaches its recipient (usually god). The
// rules live in the policy (secrets folder: no agent reads or changes them).
// A held mail goes into the same sign-off queue as mail going down a level
// (mail.go), as an Item of kind "intake"; a held connector result (the
// gateway's tool call answer) as kind "connector".

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"scranton-branch-herdr/internal/anon"
	"scranton-branch-herdr/internal/hive"
)

// Kinds of sign-off item ("" is mail going down a level).
const (
	KindIntake    = "intake"
	KindConnector = "connector"
)

// IntakeRule: work matching From, To and When is held for review. The first
// matching rule is the one recorded. An empty field means any / always.
//
//	from: any | human | trigger[:name] | agent[:name] | connector[:name]
//	to:   any | god | agent:NAME
//	when: always | detected | label>=LEVEL
//
// "detected": the gateway's detectors find a sensitive entity in subject and
// body. "label>=LEVEL": the source (a connector or trigger, as labelled in
// the policy) is at or above LEVEL. System mail (scheduler, closing time,
// the harness) is never held.
type IntakeRule struct {
	From string `json:"from,omitempty"`
	To   string `json:"to,omitempty"`
	When string `json:"when,omitempty"`
}

var intakeNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._\-]{0,63}$`)

// splitSel cuts "kind:name".
func splitSel(s string) (kind, name string) {
	k, n, _ := strings.Cut(s, ":")
	return k, n
}

func (r IntakeRule) from() string { return orStr(r.From, "any") }
func (r IntakeRule) to() string   { return orStr(r.To, "any") }
func (r IntakeRule) when() string { return orStr(r.When, "always") }

func orStr(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

// String is the rule as `sb policy intake` shows and accepts it.
func (r IntakeRule) String() string {
	return "from " + r.from() + " to " + r.to() + " when " + r.when()
}

func (r IntakeRule) validate(p *Policy) error {
	k, n := splitSel(r.from())
	switch k {
	case "any", "human":
		if n != "" {
			return fmt.Errorf("from %q: %s takes no name", r.From, k)
		}
	case "trigger", "agent", "connector":
		if n != "" && !intakeNameRe.MatchString(n) {
			return fmt.Errorf("from %q: bad name", r.From)
		}
	default:
		return fmt.Errorf("from %q: any, human, trigger[:name], agent[:name] or connector[:name]", r.From)
	}
	k, n = splitSel(r.to())
	switch {
	case k == "any" && n == "", k == "god" && n == "":
	case k == "agent" && intakeNameRe.MatchString(n):
	default:
		return fmt.Errorf("to %q: any, god or agent:NAME", r.To)
	}
	switch w := r.when(); {
	case w == "always", w == "detected":
	case strings.HasPrefix(w, "label>="):
		lv := strings.TrimPrefix(w, "label>=")
		if p.Rank(lv) < 0 {
			return fmt.Errorf("when %q: unknown level %q (levels: %s)", w, lv, strings.Join(p.names(), ", "))
		}
	default:
		return fmt.Errorf("when %q: always, detected or label>=LEVEL", r.When)
	}
	return nil
}

// ParseIntakeRule reads "from X to Y when Z" (words in any order, each
// optional) or the same as from=X to=Y when=Z. It validates against p.
func ParseIntakeRule(p *Policy, words []string) (IntakeRule, error) {
	var r IntakeRule
	var toks []string
	for _, w := range words {
		for _, f := range strings.Fields(w) {
			if k, v, ok := strings.Cut(f, "="); ok && (k == "from" || k == "to" || k == "when") && !strings.HasPrefix(v, "=") {
				toks = append(toks, k, v)
			} else {
				toks = append(toks, f)
			}
		}
	}
	for i := 0; i < len(toks); i += 2 {
		if i+1 >= len(toks) {
			return r, fmt.Errorf("%q needs a value", toks[i])
		}
		switch toks[i] {
		case "from":
			r.From = toks[i+1]
		case "to":
			r.To = toks[i+1]
		case "when":
			r.When = toks[i+1]
		default:
			return r, fmt.Errorf("%q: write from X, to Y, when Z", toks[i])
		}
	}
	if len(toks) == 0 {
		return r, errors.New("an empty rule would hold everything: say at least from, to or when")
	}
	return r, r.validate(p)
}

// Source is where incoming work comes from.
type Source struct {
	Kind string // human, trigger, agent, connector
	Name string // the trigger id, agent or connector ("" : unknown)
}

func (s Source) String() string {
	if s.Name == "" {
		return s.Kind
	}
	return s.Kind + ":" + s.Name
}

// SourceOf is the intake source of a mail (ok false: system mail, which is
// never held).
func SourceOf(h *hive.Hive, m hive.Message) (Source, bool) {
	switch {
	case m.From == "human":
		return Source{Kind: "human"}, true
	case m.From == hive.Trigger:
		return Source{Kind: "trigger", Name: m.Source}, true
	case hive.Reserved(m.From):
		return Source{}, false
	}
	if _, err := h.Role(m.From); err != nil {
		return Source{}, false
	}
	return Source{Kind: "agent", Name: m.From}, true
}

// SourceLabel is the level of what the source is: a connector's or trigger's
// label, an agent's clearance, the lowest level for the human.
func (p *Policy) SourceLabel(h *hive.Hive, s Source) string {
	switch s.Kind {
	case "connector":
		return p.labelOf(p.Labels.Connectors, s.Name)
	case "trigger":
		return p.labelOf(p.Labels.Triggers, s.Name)
	case "agent":
		return ClearanceOf(h, p, s.Name)
	}
	return p.Lowest()
}

// matchRule: does r hold work from src to recipient? found() says whether
// the text has a sensitive entity (asked only when the rule needs it).
func (p *Policy) matchRule(h *hive.Hive, r IntakeRule, src Source, to string, found func() bool) bool {
	k, n := splitSel(r.from())
	if k != "any" && (k != src.Kind || (n != "" && n != src.Name)) {
		return false
	}
	k, n = splitSel(r.to())
	switch k {
	case "god":
		if to != h.Office().Orchestrator {
			return false
		}
	case "agent":
		if to != n {
			return false
		}
	}
	switch w := r.when(); {
	case w == "detected":
		return found()
	case strings.HasPrefix(w, "label>="):
		return !p.Above(strings.TrimPrefix(w, "label>="), p.SourceLabel(h, src))
	}
	return true
}

// IntakeMatch is the index of the first rule that holds work from src to
// recipient (-1: none).
func (p *Policy) IntakeMatch(h *hive.Hive, src Source, to string, found func() bool) int {
	for i, r := range p.Intake {
		if p.matchRule(h, r, src, to, found) {
			return i
		}
	}
	return -1
}

// scanRules is what the detectors look for in text going to an agent cleared
// at level: that level's own rules, so an entity it allows is not sensitive.
func scanRules(h *hive.Hive, p *Policy, level string) anon.Rules {
	return p.AnonRules(level, secrets(h))
}

// Scan lists the entities of text as the gateway would see them for level.
func Scan(h *hive.Hive, p *Policy, level, text string) ([]anon.Entity, error) {
	e, err := anon.NewEngine(scanRules(h, p, level))
	if err != nil {
		return nil, err
	}
	return e.Scan(text), nil
}

func counts(es []anon.Entity) map[string]int {
	m := map[string]int{}
	for _, e := range es {
		m[e.Type]++
	}
	return m
}

// SuggestLevel: the level the text looks like: the lowest that turns the
// gateway on, when entities were found (else the lowest), never below the
// source's own label.
func (p *Policy) SuggestLevel(found bool, srcLabel string) string {
	lv := p.Lowest()
	if found {
		for _, l := range p.Levels {
			if l.Gateway.Required {
				lv = l.Name
				break
			}
		}
	}
	return p.Higher(lv, srcLabel)
}

// Notify shows the human a toast (set by the binary; nil in tests).
var Notify func(h *hive.Hive, title, body string)

func toast(h *hive.Hive, title, body string) {
	if Notify != nil {
		Notify(h, title, body)
	}
}

// intakeHold is called by the mail gate: when a rule holds m for to, it
// files an intake item, tells the human and the sender, and returns true
// (the message is not delivered).
func intakeHold(h *hive.Hive, p *Policy, m hive.Message, to string) bool {
	if len(p.Intake) == 0 || hive.Reserved(to) || to == m.From {
		return false
	}
	if _, err := h.Role(to); err != nil {
		return false // unknown recipient: the router bounces it to god, who is gated then
	}
	src, ok := SourceOf(h, m)
	if !ok {
		return false
	}
	toLv := ClearanceOf(h, p, to)
	var ents []anon.Entity
	scanned := false
	scan := func() []anon.Entity {
		if !scanned {
			scanned = true
			ents, _ = Scan(h, p, toLv, m.Subject+"\n"+m.Body)
		}
		return ents
	}
	idx := p.IntakeMatch(h, src, to, func() bool { return len(scan()) > 0 })
	if idx < 0 {
		return false
	}
	srcLv := p.SourceLabel(h, src)
	subj, r1, e1 := Redact(h, p, toLv, m.Subject)
	body, r2, e2 := Redact(h, p, toLv, m.Body)
	if e1 != nil || e2 != nil {
		subj, body = "", "(the redacted preview could not be made)"
	}
	r1.Merge(r2)
	it := Item{ID: m.ID + "-" + to, Created: time.Now().UTC().Format(time.RFC3339), Kind: KindIntake,
		From: m.From, To: to, FromLevel: srcLv, ToLevel: toLv, Original: m, Subject: subj, Body: body,
		Redactions: r1.Counts, Status: StatusPending,
		Source: src.String(), Rule: p.Intake[idx].String(), Entities: counts(scan()),
		Suggested: p.SuggestLevel(len(scan()) > 0, srcLv)}
	if err := saveItem(h, it); err != nil {
		h.Log(map[string]any{"kind": "intake-failed", "id": m.ID, "error": err.Error()})
		return false // fail open for intake: it is the human's own filter, not a barrier
	}
	Audit(h, map[string]any{"kind": "intake-held", "item": it.ID, "source": it.Source, "to": to, "rule": idx, "entities": it.Entities})
	h.Log(map[string]any{"kind": "intake-held", "id": m.ID, "source": it.Source, "to": to})
	toast(h, "sb: held for your review: "+it.Source+" -> "+to, "sb policy signoff (or the Sensitivity zones view)")
	if src.Kind == "agent" {
		notify(h, m.From, m.Conversation, "[policy] message to "+to+" held for the human",
			fmt.Sprintf("Your message %s to %s is held: the human reviews incoming work first. Go on with other work; you will hear if it is not approved.", m.ID, to))
	}
	return true
}

// ---- connector results ----

// IntakeWait is how long a held connector result waits for the human, and
// IntakePoll how often it looks (variables for tests).
var (
	IntakeWait = 50 * time.Second
	IntakePoll = 250 * time.Millisecond
)

// HoldConnectorResult is the connector gateway's check of one tool call's
// text result for agent: a rule `from connector[:name]` that matches holds
// it for the human, who approves (as is, redacted, edited) or rejects. It
// returns the text to give the agent, or msg (non-empty) to give instead.
// An approval is kept per identical result, so the agent's retry passes.
func HoldConnectorResult(h *hive.Hive, agent, connector, tool, text string) (out, msg string) {
	p, err := Load(h)
	if err != nil || p == nil || len(p.Intake) == 0 || text == "" {
		return text, ""
	}
	toLv := ClearanceOf(h, p, agent)
	src := Source{Kind: "connector", Name: connector}
	var ents []anon.Entity
	scanned := false
	scan := func() []anon.Entity {
		if !scanned {
			scanned = true
			ents, _ = Scan(h, p, toLv, text)
		}
		return ents
	}
	idx := p.IntakeMatch(h, src, agent, func() bool { return len(scan()) > 0 })
	if idx < 0 {
		return text, ""
	}
	sum := sha256.Sum256([]byte(agent + "\x00" + connector + "\x00" + tool + "\x00" + text))
	id := "cx-" + hex.EncodeToString(sum[:8])
	it, err := Signoff(h, id)
	if err != nil { // none yet: file it
		srcLv := p.SourceLabel(h, src)
		red, res, e := Redact(h, p, toLv, text)
		if e != nil {
			red = "(the redacted preview could not be made)"
		}
		it = Item{ID: id, Created: time.Now().UTC().Format(time.RFC3339), Kind: KindConnector,
			From: "connector:" + connector, To: agent, FromLevel: srcLv, ToLevel: toLv,
			Original: hive.Message{ID: id, From: "connector:" + connector, To: agent, Subject: hive.Clean(tool, 80), Body: text},
			Subject:  hive.Clean(tool, 80), Body: red, Redactions: res.Counts, Status: StatusPending,
			Source: src.String(), Rule: p.Intake[idx].String(), Entities: counts(scan()),
			Suggested: p.SuggestLevel(len(scan()) > 0, srcLv)}
		if err := saveItem(h, it); err != nil {
			return "", "this result needs the human's review and it could not be filed: " + err.Error()
		}
		Audit(h, map[string]any{"kind": "intake-held", "item": id, "source": it.Source, "to": agent, "tool": hive.Clean(tool, 80), "rule": idx, "entities": it.Entities})
		h.Log(map[string]any{"kind": "intake-held", "id": id, "source": it.Source, "to": agent})
		toast(h, "sb: "+agent+" waits for your review of "+src.String()+" ("+hive.Clean(tool, 40)+")", "sb policy signoff approve "+id+"  (or the Sensitivity zones view)")
	}
	end := time.Now().Add(IntakeWait)
	for {
		switch it.Status {
		case StatusApproved:
			return it.Release, ""
		case StatusRejected:
			why := it.Reason
			if why == "" {
				why = "no reason given"
			}
			return "", "The human did not release this " + connector + " result: " + why
		}
		if !time.Now().Before(end) {
			return "", "This " + connector + " result is waiting for the human's review: call again after they approve."
		}
		time.Sleep(IntakePoll)
		if n, err := Signoff(h, id); err == nil {
			it = n
		}
	}
}
