package main

// sb policy: the office's sensitivity zones (internal/policy): the levels a
// company AI policy defines, each agent's clearance, the labels on folders,
// connectors, secrets and runners, the sign-off queue for mail going down a
// level, and the AI gateway's state. All of it is the human's: an agent (a
// process with SB_AGENT set) cannot change any of it.

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
	"scranton-branch-herdr/internal/policy"
)

func init() {
	register("policy", "sensitivity zones: policy [status] | init [--from FILE|default] | import FILE [--dry-run] | show | validate FILE | diff [FILE|vN] | history | default [FILE|rm] | clear AGENT [LEVEL] | endpoint [AGENT URL|auto] | label path|deliverable|connector|trigger|secret|runner KEY LEVEL | unlabel KIND KEY | prompt AGENT | check | intake [add|rm] | explain | signoff [list|show|approve|reject] | audit [N] | gateway [AGENT] | prune", cmdPolicy)
}

const policyUsage = `usage:
  sb policy [status]                         levels, clearances, gateways, held mail
  sb policy init [--from FILE|default] [--force]   start the office policy (a company file, the user default, or the template)
  sb policy import FILE [--dry-run]          replace the policy by a YAML or JSON file; shows the diff, logs the change
  sb policy show [--json]                    the policy as stored
  sb policy validate FILE                    check a file without applying it
  sb policy diff [FILE|vN]                   what a file (or an older version) differs in from the current policy
  sb policy history                          the stored versions
  sb policy default [FILE|rm]                the user-level default policy (the template for new offices)
  sb policy clear AGENT [LEVEL]              give an agent a clearance (no LEVEL: the default applies); the human only
  sb policy label path GLOB LEVEL            label a folder or glob (~ ok; ** crosses folders)
  sb policy label deliverable TOPIC LEVEL    label research/TOPIC
  sb policy label connector|trigger|secret|runner NAME LEVEL
  sb policy unlabel path|deliverable|connector|trigger|secret|runner KEY
  sb policy prompt AGENT                     the policy block in the agent's role prompt
  sb policy endpoint [AGENT URL|auto]       where an agent's model API is (what sb reads, or your override for what it cannot see)
  sb policy check                            would each agent start under the policy now? (engine, model, folders)
  sb policy intake [add RULE|rm N]           which incoming work is held for your review (rule: from X [to Y] [when Z])
  sb policy explain [--to AGENT|--level L] [TEXT|-]   dry run: what the detectors and the levels do to a text
  sb policy signoff [list|show ID|approve ID [--redacted] [--reroute AGENT] [--edit FILE]|reject ID [--reason TEXT]]   mail and results held for you
  sb policy audit [N]                        the last audit events (counts, never values)
  sb policy gateway [AGENT]                  AI gateway state per agent
  sb policy prune                            apply the levels' retention (audit log, filed mail)`

func policyWho() string {
	if u, err := user.Current(); err == nil && u.Username != "" {
		return u.Username
	}
	return "human"
}

func cmdPolicy(args []string) error {
	if err := cmdPolicyRun(args); err != errPolicyHelp {
		return err
	}
	return nil
}

func cmdPolicyRun(args []string) error {
	if os.Getenv("SB_AGENT") != "" && len(args) > 0 {
		switch args[0] {
		case "show", "prompt", "status", "":
		default:
			return policy.ErrAgent
		}
	}
	sub := "status"
	if len(args) > 0 {
		sub, args = args[0], args[1:]
	}
	if sub == "help" || sub == "-h" || sub == "--help" {
		fmt.Println(policyUsage)
		return nil
	}
	// --help / -h anywhere (never a file called --help). Not in an explain
	// text or an intake rule, where it is a word.
	if sub != "explain" && sub != "intake" {
		for _, a := range args {
			if a == "-h" || a == "--help" {
				fmt.Println(policyUsage)
				return nil
			}
		}
	}
	// The user-level default needs no office.
	if sub == "default" {
		return policyDefault(args)
	}
	if sub == "validate" {
		if len(args) != 1 {
			return errors.New("usage: sb policy validate FILE")
		}
		p, err := policy.ReadFile(args[0])
		if err != nil {
			return err
		}
		fmt.Printf("ok: %d levels (%s)\n", len(p.Levels), strings.Join(levelNames(p), " < "))
		return nil
	}
	_, h, err := openHive()
	if err != nil {
		return err
	}
	switch sub {
	case "status", "":
		return policyStatus(h)
	case "init":
		return policyInit(h, args)
	case "import":
		return policyImport(h, args)
	case "show":
		return policyShow(h, args)
	case "diff":
		return policyDiff(h, args)
	case "history":
		for _, v := range policy.History(h) {
			fmt.Printf("v%d\n", v)
		}
		return nil
	case "clear":
		return policyClear(h, args)
	case "label":
		return policyLabel(h, args, true)
	case "unlabel":
		return policyLabel(h, args, false)
	case "prompt":
		if len(args) != 1 {
			return errors.New("usage: sb policy prompt AGENT")
		}
		b := policy.PromptBlock(h, args[0])
		if b == "" {
			return errors.New("this office has no policy (sb policy init)")
		}
		fmt.Println(b)
		return nil
	case "check":
		return policyCheck(h)
	case "endpoint":
		return policyEndpoint(h, args)
	case "signoff":
		return policySignoff(h, args)
	case "intake":
		return policyIntake(h, args)
	case "explain":
		return policyExplain(h, args)
	case "audit":
		n := 30
		if len(args) > 0 {
			if v, err := strconv.Atoi(args[0]); err == nil && v > 0 {
				n = v
			}
		}
		for _, l := range policy.AuditTail(h, n) {
			fmt.Println(l)
		}
		return nil
	case "gateway":
		return policyGateway(h, args)
	case "prune":
		return policyPrune(h)
	}
	fmt.Fprintln(os.Stderr, policyUsage)
	return fmt.Errorf("unknown policy command %q", sub)
}

func levelNames(p *policy.Policy) []string {
	var n []string
	for _, l := range p.Levels {
		n = append(n, l.Name)
	}
	return n
}

func needPolicy(h *hive.Hive) (*policy.Policy, error) {
	p, err := policy.Load(h)
	if err != nil {
		return nil, err
	}
	if p == nil {
		return nil, errors.New("this office has no policy yet: sb policy init (or sb policy import FILE)")
	}
	return p, nil
}

func policyStatus(h *hive.Hive) error {
	p, err := policy.Load(h)
	if err != nil {
		return err
	}
	if p == nil {
		fmt.Println("No sensitivity policy in this office.\nStart one: sb policy init   (or import your company's file: sb policy import FILE)")
		return nil
	}
	fmt.Printf("Policy %q v%d: %s\n", p.Name, p.Version, strings.Join(levelNames(p), " < "))
	fmt.Printf("default clearance %s, default label %s\n\n", p.DefaultClear(), p.DefaultLab())
	fmt.Printf("%-18s %-14s %s\n", "AGENT", "CLEARANCE", "GATEWAY")
	for _, n := range office.Order(h) {
		lv := policy.ClearanceOf(h, p, n)
		gw := "-"
		if _, _, req := policy.GatewayLevel(h, n); req {
			gw = "required, down"
			if s, up := policy.ReadGatewayState(h, n); up {
				gw = fmt.Sprintf("on, %d req, %d blocked", s.Requests, s.Blocked)
			}
		}
		fmt.Printf("%-18s %-14s %s\n", n, lv, gw)
	}
	if n := policy.PendingSignoffs(h); n > 0 {
		fmt.Printf("\n%d message(s) held for your sign-off: sb policy signoff\n", n)
	}
	return nil
}

func policyInit(h *hive.Hive, args []string) error {
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	from := fs.String("from", "", "a policy file, or \"default\" for the user-level default")
	force := fs.Bool("force", false, "replace an existing policy")
	if pos, err := parseAnywhere(fs, args); err != nil {
		return err
	} else if len(pos) > 0 {
		return errors.New("usage: sb policy init [--from FILE|default] [--force]")
	}
	if policy.Active(h) && !*force {
		return errors.New("this office already has a policy (use import to change it, or --force)")
	}
	var p *policy.Policy
	var err error
	switch *from {
	case "":
		if q, e := policy.ReadFile(policy.UserDefaultPath()); e == nil {
			p = q
			fmt.Println("starting from the user-level default", policy.UserDefaultPath())
		} else {
			p = policy.Template()
			fmt.Println("starting from the built-in template: edit it, or import your company's policy file")
		}
	case "default":
		p, err = policy.ReadFile(policy.UserDefaultPath())
	default:
		p, err = policy.ReadFile(*from)
	}
	if err != nil {
		return err
	}
	if _, err := policy.Save(h, p, policyWho()); err != nil {
		return err
	}
	fmt.Println("policy saved. Next: sb policy clear AGENT LEVEL for each agent (default clearance:", p.DefaultClear()+"), sb policy label path ~/folder LEVEL")
	return nil
}

func policyImport(h *hive.Hive, args []string) error {
	fs := flag.NewFlagSet("import", flag.ContinueOnError)
	dry := fs.Bool("dry-run", false, "show the diff, change nothing")
	pos, err := parseAnywhere(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return errors.New("usage: sb policy import FILE [--dry-run]")
	}
	np, err := policy.ReadFile(pos[0])
	if err != nil {
		return err
	}
	old, err := policy.Load(h)
	if err != nil {
		return err
	}
	cp := *np
	if old != nil {
		cp.Version = old.Version
	}
	diff := policy.Diff(old, &cp)
	if len(diff) == 0 {
		fmt.Println("no change")
		return nil
	}
	for _, l := range diff {
		fmt.Println(l)
	}
	if *dry {
		fmt.Printf("(%d change(s); dry run)\n", len(diff))
		reportRefused(h, &cp, "with this policy")
		return nil
	}
	if _, err := policy.Save(h, np, policyWho()); err != nil {
		return err
	}
	cur, _ := policy.Load(h)
	fmt.Printf("policy v%d saved (%d change(s)); running agents are told their new policy prompt at their next start.\n", cur.Version, len(diff))
	fmt.Print(policyReloadNote(h, cur))
	reportRefused(h, cur, "under this policy")
	return nil
}

// policyReloadNote: which running AI gateways pick the new rules up (all,
// before their next request), and the policy's example placeholders.
func policyReloadNote(h *hive.Hive, p *policy.Policy) string {
	var b strings.Builder
	var up []string
	members := office.Order(h)
	for _, n := range members {
		if _, ok := policy.ReadGatewayState(h, n); ok {
			up = append(up, n)
		}
	}
	if len(up) > 0 {
		fmt.Fprintf(&b, "AI gateways running for %s load the new rules (dictionary, regexes, actions, internal domains) before their next request, keeping their placeholders; their level stays until the agent restarts. Check: sb policy gateway\n", strings.Join(up, ", "))
	}
	if ex := p.ExampleTokens(); len(ex) > 0 {
		fmt.Fprintf(&b, "note: the levels' texts cite %s: no value is ever given those placeholders, but write examples as «PERSON_n» so agents do not copy a real-looking one.\n", strings.Join(ex, ", "))
		for a, toks := range policy.ExampleClashes(h, p, members) {
			fmt.Fprintf(&b, "warning: %s's gateway already gave %s to a real value (before it was reserved); it is still restored there. Change the example in the policy's text.\n", a, strings.Join(toks, ", "))
		}
	}
	return b.String()
}

func policyShow(h *hive.Hive, args []string) error {
	p, err := needPolicy(h)
	if err != nil {
		return err
	}
	b, _ := json.MarshalIndent(p, "", "  ")
	fmt.Println(string(b))
	return nil
}

func policyDiff(h *hive.Hive, args []string) error {
	cur, err := needPolicy(h)
	if err != nil {
		return err
	}
	if len(args) != 1 {
		return errors.New("usage: sb policy diff FILE|vN")
	}
	var other *policy.Policy
	if n, e := strconv.Atoi(strings.TrimPrefix(args[0], "v")); e == nil && strings.HasPrefix(args[0], "v") {
		other, err = policy.Version(h, n)
	} else {
		other, err = policy.ReadFile(args[0])
	}
	if err != nil {
		return err
	}
	cp := *other
	cp.Version = cur.Version
	d := policy.Diff(cur, &cp)
	if len(d) == 0 {
		fmt.Println("no difference")
	}
	for _, l := range d {
		fmt.Println(l)
	}
	return nil
}

func policyDefault(args []string) error {
	path := policy.UserDefaultPath()
	switch {
	case len(args) == 0:
		p, err := policy.ReadFile(path)
		if err != nil {
			fmt.Println("no user-level default:", path)
			return nil
		}
		fmt.Printf("%s: %q, %s\n", path, p.Name, strings.Join(levelNames(p), " < "))
		return nil
	case args[0] == "rm":
		return os.Remove(path)
	}
	p, err := policy.ReadFile(args[0])
	if err != nil {
		return err
	}
	b, _ := json.MarshalIndent(p, "", "  ")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(path, append(b, '\n'), 0o600); err != nil {
		return err
	}
	fmt.Println("user-level default set:", path)
	return nil
}

func policyClear(h *hive.Hive, args []string) error {
	p, err := needPolicy(h)
	if err != nil {
		return err
	}
	switch len(args) {
	case 0:
		cl := policy.LoadClearance(h)
		var names []string
		for n := range cl {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range names {
			fmt.Printf("%-18s %s\n", n, cl[n])
		}
		return nil
	case 1, 2:
		lv := ""
		if len(args) == 2 {
			lv = args[1]
		}
		if err := policy.SetClearance(h, p, args[0], lv, policyWho()); err != nil {
			return err
		}
		fmt.Printf("%s: clearance %s. It applies at its next start (sandbox, connectors, gateway and prompt are rebuilt then): sb restart %s\n", args[0], orDefaultStr(lv, p.DefaultClear()+" (default)"), args[0])
		reportRefused(h, p, "at this clearance")
		return nil
	}
	return errors.New("usage: sb policy clear AGENT [LEVEL]")
}

func policyLabel(h *hive.Hive, args []string, set bool) error {
	p, err := needPolicy(h)
	if err != nil {
		return err
	}
	want := 3
	if !set {
		want = 2
	}
	if len(args) == 0 {
		for _, l := range p.Labels.Paths {
			fmt.Printf("path         %-40s %s\n", l.Glob, l.Level)
		}
		for _, l := range p.Labels.Deliverables {
			fmt.Printf("deliverable  %-40s %s\n", l.Glob, l.Level)
		}
		for _, m := range []struct {
			n string
			v map[string]string
		}{{"connector", p.Labels.Connectors}, {"trigger", p.Labels.Triggers}, {"secret", p.Labels.Secrets}, {"runner", p.Labels.Runners}} {
			var ks []string
			for k := range m.v {
				ks = append(ks, k)
			}
			sort.Strings(ks)
			for _, k := range ks {
				fmt.Printf("%-12s %-40s %s\n", m.n, k, m.v[k])
			}
		}
		return nil
	}
	if len(args) != want {
		return errors.New("usage: sb policy label KIND KEY LEVEL | sb policy unlabel KIND KEY (kinds: path, deliverable, connector, trigger, secret, runner)")
	}
	kind, key, level := args[0], args[1], ""
	if set {
		level = args[2]
	}
	np := *p
	np.Labels = p.Labels
	cpMap := func(m map[string]string) map[string]string {
		o := map[string]string{}
		for k, v := range m {
			o[k] = v
		}
		return o
	}
	setList := func(l []policy.PathLabel) []policy.PathLabel {
		var out []policy.PathLabel
		for _, x := range l {
			if x.Glob != key {
				out = append(out, x)
			}
		}
		if set {
			out = append(out, policy.PathLabel{Glob: key, Level: level})
		}
		return out
	}
	setMap := func(m map[string]string) map[string]string {
		o := cpMap(m)
		if set {
			o[key] = level
		} else {
			delete(o, key)
		}
		return o
	}
	switch kind {
	case "path":
		np.Labels.Paths = setList(p.Labels.Paths)
	case "deliverable":
		np.Labels.Deliverables = setList(p.Labels.Deliverables)
	case "connector":
		np.Labels.Connectors = setMap(p.Labels.Connectors)
	case "trigger":
		np.Labels.Triggers = setMap(p.Labels.Triggers)
	case "secret":
		np.Labels.Secrets = setMap(p.Labels.Secrets)
	case "runner":
		np.Labels.Runners = setMap(p.Labels.Runners)
	default:
		return fmt.Errorf("unknown kind %q", kind)
	}
	diff, err := policy.Save(h, &np, policyWho())
	if err != nil {
		return err
	}
	if kind == "deliverable" && set {
		_ = policy.LabelDeliverable(h, &np, key, level) // the recorded label too: it takes effect now
	}
	for _, l := range diff {
		fmt.Println(l)
	}
	if len(diff) == 0 {
		fmt.Println("no change")
	}
	return nil
}

func policySignoff(h *hive.Hive, args []string) error {
	sub := "list"
	if len(args) > 0 {
		sub, args = args[0], args[1:]
	}
	switch sub {
	case "list":
		items := policy.Signoffs(h, false)
		if len(items) == 0 {
			fmt.Println("nothing waits for your sign-off")
		}
		for _, it := range items {
			fmt.Printf("%s  %s%s (%s) -> %s (%s)  %q  [%s]\n", it.ID, kindTag(it), it.From, it.FromLevel, it.To, it.ToLevel, it.Subject, redactionSummary(it.Redactions))
		}
		return nil
	case "show":
		if len(args) != 1 {
			return errors.New("usage: sb policy signoff show ID")
		}
		it, err := policy.Signoff(h, args[0])
		if err != nil {
			return err
		}
		fmt.Print(describeItem(it))
		return nil
	case "approve":
		fs := flag.NewFlagSet("approve", flag.ContinueOnError)
		edit := fs.String("edit", "", "deliver the text of this file instead")
		red := fs.Bool("redacted", false, "intake: deliver with the recipient level's gateway rules applied, irreversibly")
		reroute := fs.String("reroute", "", "intake: deliver to this agent instead")
		// reorderFlags cannot tell a bool flag from one with a value: take
		// the ID out first.
		var id string
		var rest []string
		for i, a := range args {
			valueOfPrev := i > 0 && (strings.Trim(args[i-1], "-") == "edit" || strings.Trim(args[i-1], "-") == "reroute") && strings.HasPrefix(args[i-1], "-")
			if id == "" && !strings.HasPrefix(a, "-") && !valueOfPrev {
				id = a
				continue
			}
			rest = append(rest, a)
		}
		if err := fs.Parse(rest); err != nil {
			return err
		}
		if id == "" || fs.NArg() != 0 {
			return errors.New("usage: sb policy signoff approve ID [--redacted] [--reroute AGENT] [--edit FILE]")
		}
		d := policy.Decision{Redact: *red, Reroute: *reroute}
		if *edit != "" {
			b, err := os.ReadFile(*edit)
			if err != nil {
				return err
			}
			d.Edit = string(b)
		}
		if err := policy.Release(h, id, d, policyWho()); err != nil {
			return err
		}
		fmt.Println("approved and released")
		return nil
	case "reject":
		fs := flag.NewFlagSet("reject", flag.ContinueOnError)
		reason := fs.String("reason", "", "what the sender is told")
		if err := fs.Parse(reorderFlags(args)); err != nil {
			return err
		}
		if fs.NArg() != 1 {
			return errors.New("usage: sb policy signoff reject ID [--reason TEXT]")
		}
		if err := policy.Reject(h, fs.Arg(0), *reason, policyWho()); err != nil {
			return err
		}
		fmt.Println("rejected; the sender is told")
		return nil
	}
	return fmt.Errorf("unknown signoff command %q", sub)
}

// reorderFlags moves flags before the positional arguments (flag stops at
// the first non-flag).
func reorderFlags(args []string) []string {
	var fl, pos []string
	for i := 0; i < len(args); i++ {
		if strings.HasPrefix(args[i], "-") {
			fl = append(fl, args[i])
			if !strings.Contains(args[i], "=") && i+1 < len(args) {
				i++
				fl = append(fl, args[i])
			}
		} else {
			pos = append(pos, args[i])
		}
	}
	return append(fl, pos...)
}

func redactionSummary(c map[string]int) string {
	if len(c) == 0 {
		return "nothing found"
	}
	var ks []string
	for k := range c {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	var parts []string
	for _, k := range ks {
		parts = append(parts, fmt.Sprintf("%d %s", c[k], k))
	}
	return strings.Join(parts, ", ")
}

func policyGateway(h *hive.Hive, args []string) error {
	names := args
	if len(names) == 0 {
		names = office.Order(h)
	}
	for _, n := range names {
		p, lv, req := policy.GatewayLevel(h, n)
		if lv == "" {
			return errors.New("this office has no policy")
		}
		s, up := policy.ReadGatewayState(h, n)
		ex := ""
		if req {
			if r, err := h.Role(n); err == nil {
				model := ""
				if sp, err := office.LoadSpec(h, n); err == nil {
					model = sp.Opts.Model
				}
				ep := office.EndpointOf(h, office.HireOpts{Name: n, Kind: r.Kind, Model: model})
				if pr, ok := p.GatewayExempt(lv, r.Kind, model, ep); ok {
					ex = pr.Endpoint
				}
			}
		}
		switch {
		case ex != "":
			fmt.Printf("%-16s %-12s exempt: on-prem endpoint %s (gateway_exempt), no gateway\n", n, lv, ex)
		case !req:
			fmt.Printf("%-16s %-12s not required\n", n, lv)
		case !up:
			fmt.Printf("%-16s %-12s required, DOWN (the agent does not run, or its supervisor has not started it)\n", n, lv)
		default:
			var ents []string
			for k, v := range s.Entities {
				ents = append(ents, fmt.Sprintf("%s=%d", k, v))
			}
			sort.Strings(ents)
			rules := fmt.Sprintf("rules of policy v%d", s.PolicyVersion)
			switch {
			case s.ReloadError != "":
				rules += " (the newer ones do not load: " + s.ReloadError + ")"
			case s.PolicyVersion != 0 && p.Version != s.PolicyVersion:
				rules += fmt.Sprintf(" (v%d loads before its next request)", p.Version)
			case s.PolicyVersion == 0:
				rules = "rules of an older sb: restart the agent to see the version"
			}
			fmt.Printf("%-16s %-12s up %s since %s, %s: %d requests, %d blocked, %d errors; %s\n", n, lv, s.Addr, s.Started, rules, s.Requests, s.Blocked, s.Errors, strings.Join(ents, " "))
		}
	}
	return nil
}

func policyPrune(h *hive.Hive) error {
	p, err := needPolicy(h)
	if err != nil {
		return err
	}
	rep := policy.Prune(h, p, time.Now())
	fmt.Printf("audit lines dropped: %d; filed mail removed: %d\n", rep.AuditLines, rep.Mail)
	return nil
}

// presetClearance applies --clearance of sb hire / sb orchestrator before
// the agent exists (the human's command line only).
func presetClearance(name, level string) error {
	if level == "" {
		return nil
	}
	_, h, err := openHive()
	if err != nil {
		return err
	}
	p, err := needPolicy(h)
	if err != nil {
		return err
	}
	return policy.PresetClearance(h, p, name, level, policyWho())
}
