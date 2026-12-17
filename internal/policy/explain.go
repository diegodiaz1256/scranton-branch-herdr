package policy

// Explain is `sb policy explain`: a dry run of what the policy would do to
// a text. It reads nothing from the office but the policy, the clearances
// and the vault's secret values; it writes nothing, logs nothing.

import (
	"fmt"
	"sort"

	"scranton-branch-herdr/internal/anon"
	"scranton-branch-herdr/internal/hive"
)

// LevelExplain is what happens to the text for one level.
type LevelExplain struct {
	Level    string
	Required bool           // the level requires the AI gateway
	Text     string         // as the model would see it (the gateway's rules for the level)
	Counts   map[string]int // what the gateway replaces
	Blocked  []string       // entities the level never lets through: the request is refused
	// Agents cleared at this level or above receive mail written at it as is;
	// Lower are those below it, reached through the level's mail_down.
	Same, Lower []string
	MailDown    string
	// MailLower is what mail_down would do to this text, going down.
	MailLower string
	MailBlock []string
}

// RuleExplain says whether an intake rule would hold the text.
type RuleExplain struct {
	N      int
	Rule   IntakeRule
	Holds  string // "yes", "no" or "depends"
	Reason string
}

// Explanation is the whole dry run.
type Explanation struct {
	Entities []anon.Entity
	Levels   []LevelExplain
	Rules    []RuleExplain
	// God's clearance: mail from god goes down by it; mail from the human is
	// never judged by mail_down.
	God, GodLevel string
}

// Explain runs the detectors over text. levels: which to show (empty: all).
// to: an agent whose intake rules are matched (empty: any recipient).
func Explain(h *hive.Hive, p *Policy, text string, levels []string, to string) (*Explanation, error) {
	// Every detector on, whatever the levels allow: show all that is there.
	base := p.AnonRules("", secrets(h))
	e, err := anon.NewEngine(base)
	if err != nil {
		return nil, err
	}
	x := &Explanation{Entities: e.Scan(text), God: h.Office().Orchestrator}
	x.GodLevel = ClearanceOf(h, p, x.God)
	if len(levels) == 0 {
		levels = p.names()
	}
	clear := LoadClearance(h)
	members := h.Members()
	sort.Strings(members)
	for _, name := range levels {
		l := p.Level(name)
		if l == nil {
			return nil, fmt.Errorf("unknown level %q (levels: %v)", name, p.names())
		}
		le := LevelExplain{Level: name, Required: l.Gateway.Required, MailDown: orStr(l.MailDown, MailBlock)}
		eng, err := anon.NewEngine(p.AnonRules(name, secrets(h)))
		if err != nil {
			return nil, err
		}
		s, err := anon.NewSession(eng, "")
		if err != nil {
			return nil, err
		}
		var res anon.Result
		le.Text, res = s.Anonymize(text)
		le.Counts, le.Blocked = res.Counts, res.Blocked
		for _, a := range members {
			lv := p.DefaultClear()
			if c, ok := clear[a]; ok && p.Rank(c) >= 0 {
				lv = c
			}
			if p.Above(name, lv) {
				le.Lower = append(le.Lower, a+" ("+lv+")")
			} else {
				le.Same = append(le.Same, a+" ("+lv+")")
			}
		}
		if len(le.Lower) > 0 {
			// What mail_down does to this text going to the lower agents.
			rs, err := anon.NewEngine(mailRules(h, p, name))
			if err != nil {
				return nil, err
			}
			ss, err := anon.NewSession(rs, "")
			if err != nil {
				return nil, err
			}
			_, r := ss.Anonymize(text)
			le.MailBlock = r.Blocked
			switch {
			case le.MailDown == MailAllow:
				le.MailLower = "delivered as written"
			case le.MailDown == MailBlock:
				le.MailLower = "blocked: the sender is told"
			case len(r.Blocked) > 0:
				le.MailLower = "blocked: it holds " + joinNames(r.Blocked) + ", which never goes down"
			case le.MailDown == MailRedact:
				le.MailLower = fmt.Sprintf("delivered redacted (%d value(s) removed)", r.Total())
			case le.MailDown == MailPseudonymize:
				le.MailLower = fmt.Sprintf("delivered with %d value(s) as placeholders, put back in replies to cleared agents", r.Total())
			default:
				le.MailLower = fmt.Sprintf("held for your sign-off, redacted (%d value(s) removed)", r.Total())
			}
		}
		x.Levels = append(x.Levels, le)
	}
	for i, r := range p.Intake {
		re := RuleExplain{N: i + 1, Rule: r}
		if k, n := splitSel(r.to()); to != "" && ((k == "agent" && n != to) || (k == "god" && to != x.God)) {
			re.Holds, re.Reason = "no", "another recipient"
			x.Rules = append(x.Rules, re)
			continue
		}
		switch w := r.when(); {
		case w == "always":
			re.Holds, re.Reason = "yes", "every item that matches the source"
		case w == "detected":
			re.Reason = "the detectors find something"
			re.Holds = "no"
			if len(x.Entities) > 0 {
				re.Holds = "yes"
			}
		default:
			re.Holds, re.Reason = "depends", "on how the source is labelled ("+w+"), not on the text"
		}
		x.Rules = append(x.Rules, re)
	}
	return x, nil
}

func joinNames(s []string) string {
	out := ""
	for i, v := range s {
		if i > 0 {
			out += ", "
		}
		out += v
	}
	return out
}
