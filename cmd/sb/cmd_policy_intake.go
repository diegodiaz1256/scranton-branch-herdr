package main

// sb policy intake / explain / the sign-off view of held items: the human's
// side of intake review (internal/policy/intake.go) and the dry run that
// shows what the detectors and levels would do to a text.

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"sort"
	"strconv"
	"strings"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
	"scranton-branch-herdr/internal/policy"
)

func init() {
	policy.Notify = func(h *hive.Hive, title, body string) { office.Announce(herdr.New(), office.NoticeMail, title, body) }
}

// kindTag marks the items that are not mail going down a level.
func kindTag(it policy.Item) string {
	switch it.Kind {
	case policy.KindIntake:
		return "[intake] "
	case policy.KindConnector:
		return "[connector result] "
	}
	return ""
}

// describeItem is `sb policy signoff show`. It shows the human the original
// values of an intake item (they are the one deciding), counts only in logs.
func describeItem(it policy.Item) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s: %s%s (%s) -> %s (%s), %s\n", it.ID, kindTag(it), it.From, it.FromLevel, it.To, it.ToLevel, it.Status)
	if it.Kind != "" {
		fmt.Fprintf(&b, "Source: %s · rule: %s\nFound: %s · looks like: %s\n", it.Source, it.Rule, redactionSummary(it.Entities), it.Suggested)
	}
	fmt.Fprintf(&b, "Redactions: %s\n\n", redactionSummary(it.Redactions))
	if it.Kind == "" {
		fmt.Fprintf(&b, "Subject: %s\n\n%s\n", it.Subject, it.Body)
		return b.String()
	}
	fmt.Fprintf(&b, "As received:\nSubject: %s\n\n%s\n\nRedacted for %s (what --redacted delivers):\nSubject: %s\n\n%s\n",
		it.Original.Subject, it.Original.Body, it.To, it.Subject, it.Body)
	return b.String()
}

func policyIntake(h *hive.Hive, args []string) error {
	p, err := needPolicy(h)
	if err != nil {
		return err
	}
	sub := "show"
	if len(args) > 0 {
		sub, args = args[0], args[1:]
	}
	switch sub {
	case "show", "list":
		if len(p.Intake) == 0 {
			fmt.Println("No intake rules: nothing incoming is held for your review.\nAdd one: sb policy intake add from connector when label>=confidential")
		}
		for i, r := range p.Intake {
			fmt.Printf("%d. %s\n", i+1, r)
		}
		return nil
	case "add":
		r, err := policy.ParseIntakeRule(p, args)
		if err != nil {
			return fmt.Errorf("%w\n  rule: from any|human|trigger[:NAME]|agent[:NAME]|connector[:NAME]  to any|god|agent:NAME  when always|detected|label>=LEVEL", err)
		}
		np := *p
		np.Intake = append(append([]policy.IntakeRule{}, p.Intake...), r)
		return saveIntake(h, &np, "added: "+r.String())
	case "rm", "remove":
		if len(args) != 1 {
			return errors.New("usage: sb policy intake rm N")
		}
		n, err := strconv.Atoi(args[0])
		if err != nil || n < 1 || n > len(p.Intake) {
			return fmt.Errorf("no rule %q (1..%d)", args[0], len(p.Intake))
		}
		np := *p
		np.Intake = append(append([]policy.IntakeRule{}, p.Intake[:n-1]...), p.Intake[n:]...)
		return saveIntake(h, &np, "removed: "+p.Intake[n-1].String())
	}
	return errors.New("usage: sb policy intake [add RULE | rm N]")
}

func saveIntake(h *hive.Hive, p *policy.Policy, msg string) error {
	diff, err := policy.Save(h, p, policyWho())
	if err != nil {
		return err
	}
	fmt.Println(msg)
	for _, l := range diff {
		fmt.Println(" ", l)
	}
	return nil
}

func policyExplain(h *hive.Hive, args []string) error {
	p, err := needPolicy(h)
	if err != nil {
		return err
	}
	fs := flag.NewFlagSet("explain", flag.ContinueOnError)
	to := fs.String("to", "", "an agent: its level, and the intake rules for it")
	lv := fs.String("level", "", "one level")
	pos, err := parseAnywhere(fs, args)
	if err != nil {
		return err
	}
	text := strings.Join(pos, " ")
	if text == "-" {
		b, err := io.ReadAll(io.LimitReader(os.Stdin, 4<<20))
		if err != nil {
			return err
		}
		text = string(b)
	}
	if strings.TrimSpace(text) == "" {
		return errors.New("usage: sb policy explain [--to AGENT|--level LEVEL] TEXT   (or - to read stdin)")
	}
	var levels []string
	switch {
	case *to != "" && *lv != "":
		return errors.New("--to and --level together: pick one")
	case *to != "":
		if _, err := h.Role(*to); err != nil {
			return fmt.Errorf("%s is not an agent of this office", *to)
		}
		levels = []string{policy.ClearanceOf(h, p, *to)}
	case *lv != "":
		levels = []string{*lv}
	}
	x, err := policy.Explain(h, p, text, levels, *to)
	if err != nil {
		return err
	}
	fmt.Print(renderExplain(x, *to))
	return nil
}

func renderExplain(x *policy.Explanation, to string) string {
	var b strings.Builder
	if len(x.Entities) == 0 {
		b.WriteString("Nothing sensitive found by the detectors.\n")
	} else {
		fmt.Fprintf(&b, "Found %d sensitive value(s):\n", len(x.Entities))
		for _, e := range x.Entities {
			fmt.Fprintf(&b, "  %-12s %q  at %d-%d  ← %s\n", e.Type, e.Value, e.Start, e.End, e.Rule)
		}
	}
	for _, l := range x.Levels {
		gw := "gateway not required"
		if l.Required {
			gw = "gateway required"
		}
		who := "level " + l.Level
		if to != "" {
			who += " (" + to + ")"
		}
		fmt.Fprintf(&b, "\n== %s: %s ==\n", who, gw)
		if len(l.Blocked) > 0 {
			fmt.Fprintf(&b, "  BLOCKED: the gateway refuses the request (%s is never allowed through at this level)\n", strings.Join(l.Blocked, ", "))
		}
		if len(l.Counts) > 0 {
			fmt.Fprintf(&b, "  replaced: %s\n", redactionSummary(l.Counts))
		}
		b.WriteString("  towards the model:\n")
		for _, ln := range strings.Split(strings.TrimRight(l.Text, "\n"), "\n") {
			b.WriteString("    | " + ln + "\n")
		}
		fmt.Fprintf(&b, "  mail written at this level: as is to %s\n", orNoone(l.Same))
		if len(l.Lower) > 0 {
			fmt.Fprintf(&b, "  to lower-cleared %s: mail_down=%s: %s\n", strings.Join(l.Lower, ", "), l.MailDown, l.MailLower)
		}
	}
	fmt.Fprintf(&b, "\nMail from you is never judged by mail_down; god (%s, cleared %s) is.\n", x.God, x.GodLevel)
	if len(x.Rules) == 0 {
		b.WriteString("No intake rules: nothing incoming is held.\n")
	} else {
		b.WriteString("\nIntake rules:\n")
		ns := make([]policy.RuleExplain, len(x.Rules))
		copy(ns, x.Rules)
		sort.Slice(ns, func(i, j int) bool { return ns[i].N < ns[j].N })
		for _, r := range ns {
			fmt.Fprintf(&b, "  %d. %s -> holds: %s (%s)\n", r.N, r.Rule, r.Holds, r.Reason)
		}
	}
	return b.String()
}

func orNoone(s []string) string {
	if len(s) == 0 {
		return "nobody"
	}
	return strings.Join(s, ", ")
}
