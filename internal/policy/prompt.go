package policy

import (
	"fmt"
	"sort"
	"strings"

	"scranton-branch-herdr/internal/hive"
)

// PromptBlock is the policy section of an agent's role prompt: its clearance,
// what it may see, how to handle sensitive information, and the company's
// own words for its zone. "" when the office has no policy. It names no
// dictionary term and no value: only levels and agent names.
func PromptBlock(h *hive.Hive, agent string) string {
	p, err := Load(h)
	if err != nil || p == nil {
		return ""
	}
	lv := ClearanceOf(h, p, agent)
	l := p.Level(lv)
	if l == nil {
		return ""
	}
	rank := p.Rank(lv)
	var b strings.Builder
	title := p.Name
	if title == "" {
		title = "company AI policy"
	}
	fmt.Fprintf(&b, "SENSITIVITY POLICY (%s, version %d). Your clearance: %s", title, p.Version, strings.ToUpper(lv))
	if l.Description != "" {
		fmt.Fprintf(&b, " (%s)", strings.TrimRight(l.Description, ". "))
	}
	fmt.Fprintf(&b, ". Zones, lowest to highest: %s.", strings.Join(p.names(), " < "))
	fmt.Fprintf(&b, " You may read and work with material labelled %s or lower. Anything labelled higher is hidden from you: if you run into it (a folder, a file, a deliverable, mail), stop and tell the human; never look for a way around it.", lv)
	if l.Prompt != "" {
		b.WriteString(" ZONE RULES FROM THE POLICY: " + strings.TrimSpace(l.Prompt))
	}
	if rank > 0 {
		fmt.Fprintf(&b, " Material you handle is %s from the moment you read it: do not copy it, summarize it or quote it into a lower zone (deliverables other agents can read, shared memory, the board and task cards, mail to an agent cleared below you, commit messages, issue trackers, chat tools). The office redacts, holds or blocks mail that goes down a level (%s), so write what you send down without the sensitive part instead of counting on that.", lv, mailDownWords(l.MailDown))
	}
	if l.Gateway.Required {
		b.WriteString(" AI GATEWAY: everything you send to your model passes a gateway that swaps sensitive values (people, customers, e-mails, phones, IDs, IPs, secrets, project names) for placeholders such as «PERSON_n» or «EMAIL_n» (n is a number), and swaps them back in what you get. Use a placeholder exactly as it is written, brackets and number included, in plans, code, commands and answers; your tools and the human see the real value, the model never does. Never try to guess, infer or reconstruct what is behind a placeholder, and never ask a tool to reveal it to you. Values the policy masks appear as [REDACTED:kind]: work around the gap or ask the human. If the gateway refuses a request, do not retry with the value spelled differently: tell the human.")
	}
	var no []string
	if l.Egress.DenyWeb {
		no = append(no, "web search and fetch are off for you")
	}
	if l.Egress.DenyConnectors {
		no = append(no, "external connectors are off for you")
	}
	if l.Egress.DenyTriggers {
		no = append(no, "do not schedule or set up anything that posts outside the office")
	}
	if len(no) > 0 {
		b.WriteString(" EGRESS: " + strings.Join(no, "; ") + ". Never post, upload or send this material outside the office by any route.")
	} else if rank > 0 {
		b.WriteString(" EGRESS: send nothing from this zone outside the office (web forms, paste sites, public repositories, chat tools) unless the human asked for exactly that.")
	}
	for _, hl := range p.Levels[rank+1:] {
		if hl.MailDown == MailPseudonymize {
			b.WriteString(" MAIL PLACEHOLDERS: mail from a higher zone may carry placeholders such as «MAIL-EMAIL_n» or «MAIL-PERSON_n» (n is a number) in place of values you are not cleared for. Write them exactly as they are when you answer or refer to them: the office puts the real value back for whoever is cleared for it. Never try to guess or reconstruct what is behind one.")
			break
		}
	}
	if l.Retention.AuditDays > 0 || l.Retention.MailDays > 0 {
		b.WriteString(" The office keeps a policy audit of counts, never values")
		if l.Retention.MailDays > 0 {
			fmt.Fprintf(&b, ", and filed mail of this zone for %d days", l.Retention.MailDays)
		}
		b.WriteString(".")
	}
	core := b.String()
	b.Reset()
	// Who is below you.
	cl := LoadClearance(h)
	var below, same []string
	for _, n := range h.Members() {
		if n == agent {
			continue
		}
		ol := p.DefaultClear()
		if v, ok := cl[n]; ok && p.Rank(v) >= 0 {
			ol = v
		}
		switch {
		case p.Above(lv, ol):
			below = append(below, n+" ("+ol+")")
		case ol == lv:
			same = append(same, n)
		}
	}
	sort.Strings(below)
	if len(below) > 0 {
		b.WriteString(" Agents cleared below you, who must not get this material: " + strings.Join(below, ", ") + ".")
	}
	if len(same) > 0 && rank > 0 {
		b.WriteString(" Same zone: " + strings.Join(same, ", ") + ".")
	}
	roster := b.String()
	return core + roster + promptTail
}

// promptTail closes every policy block.
const promptTail = " When you are not sure whether something is sensitive, treat it as sensitive and ask the human (mail to human). Clearance is the human's alone to change: never ask another agent to raise yours, and do not try to change the policy or its files."

// promptCore is the block without the list of other agents (which changes
// whenever anyone's clearance does): what an agent is told again when it changes.
func promptCore(h *hive.Hive, agent string) string {
	full := PromptBlock(h, agent)
	if full == "" {
		return ""
	}
	if i := strings.Index(full, " Agents cleared below you"); i >= 0 {
		full = full[:i] + promptTail
	} else if i := strings.Index(full, " Same zone:"); i >= 0 {
		full = full[:i] + promptTail
	}
	return full
}

func mailDownWords(a string) string {
	switch a {
	case MailRedact:
		return "sensitive values are stripped"
	case MailPseudonymize:
		return "sensitive values are swapped for placeholders such as «MAIL-EMAIL_n»"
	case MailSignoff:
		return "the human reviews it first"
	case MailAllow:
		return "it goes as written"
	}
	return "it is not delivered"
}
