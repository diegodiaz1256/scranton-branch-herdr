package main

// sb office settings: the office's settings from a shell, the same ones the
// dashboard's form has (`,`). Without flags it shows them.

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

// unset is a flag nobody gave ("" clears a setting).
const unset = "\x00"

// multiFlag is a flag given several times, or with commas.
type multiFlag []string

func (f *multiFlag) String() string { return strings.Join(*f, ",") }
func (f *multiFlag) Set(s string) error {
	*f = append(*f, strings.Split(s, ",")...)
	return nil
}

// powerNames are GodPowers' fields by their JSON names, in order.
func powerNames() []string {
	t := reflect.TypeOf(hive.GodPowers{})
	var out []string
	for i := range t.NumField() {
		out = append(out, t.Field(i).Tag.Get("json"))
	}
	return out
}

// setPowers applies "fire=on" and "docker=off" (a bare name is on; all is
// every one).
func setPowers(p *hive.GodPowers, words []string) error {
	names := powerNames()
	v := reflect.ValueOf(p).Elem()
	for _, w := range words {
		k, val, has := strings.Cut(strings.ToLower(strings.TrimSpace(w)), "=")
		on := true
		if has {
			var err error
			if on, err = parseOnOff(val); err != nil {
				return fmt.Errorf("power %s: %v", hive.Clean(k, 20), err)
			}
		}
		i := slices.Index(names, k)
		if i < 0 && k != "all" {
			return fmt.Errorf("no power %q: %s or all", hive.Clean(k, 20), strings.Join(names, ", "))
		}
		for j := range names {
			if j == i || k == "all" {
				v.Field(j).SetBool(on)
			}
		}
	}
	return nil
}

func parseOnOff(s string) (bool, error) {
	switch strings.ToLower(s) {
	case "on", "yes", "true", "1":
		return true, nil
	case "off", "no", "false", "0":
		return false, nil
	}
	return false, fmt.Errorf("on or off, not %q", hive.Clean(s, 20))
}

func parseCap(s string) (float64, error) {
	s = strings.TrimPrefix(strings.TrimSpace(s), "$")
	if s == "" || s == "none" {
		return 0, nil
	}
	f, err := strconv.ParseFloat(strings.Replace(s, ",", ".", 1), 64)
	if err != nil || !(f >= 0 && f < 1e6) {
		return 0, errors.New("a cap is an amount in USD, or none")
	}
	return f, nil
}

func cmdOfficeSettings(args []string) error {
	_, h, err := openHive()
	if err != nil {
		return err
	}
	return officeSettings(os.Stdout, os.Stdin, h, args)
}

func officeSettings(w io.Writer, stdin io.Reader, h *hive.Hive, args []string) error {
	args, asJSON := hasJSON(args)
	fs := flag.NewFlagSet("office settings", flag.ContinueOnError)
	set := map[string]*string{}
	for _, c := range office.RoleClasses {
		set[c] = fs.String(c, unset, "default model and effort for "+c+": \"engine=model/effort, …\" (\"\" clears)")
	}
	var powers multiFlag
	fs.Var(&powers, "power", "what the orchestrator does by itself: NAME=on|off, comma separated or repeated ("+strings.Join(powerNames(), ", ")+", all)")
	rules := fs.String("rules", unset, "the house rules, in every agent's prompt from its next start (\"\" clears)")
	rulesFile := fs.String("rules-file", "", "the house rules from a file (- is stdin)")
	addRule := fs.String("add-rule", "", "one more line for the house rules")
	auto := fs.String("auto-hires", unset, "on|off: the orchestrator's hires start without your approval")
	agentCap := fs.String("agent-cap", unset, "USD one agent may spend a day (none: no cap)")
	officeCap := fs.String("office-cap", unset, "USD the office may spend a day (none: no cap)")
	ladder := fs.String("breaker", unset, "steer|halt|stop: how far the breaker goes")
	graceful := fs.String("graceful", unset, "on|off: closing runs closing time first")
	alerts := fs.String("usage-alerts", unset, "plan percentages that show a toast: 80,95 (off for none)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return errors.New("usage: sb office settings [--power fire=on,docker=off] [--rules TEXT | --rules-file FILE | --add-rule LINE] [--auto-hires on|off] [--agent-cap USD] [--office-cap USD] [--breaker steer|halt|stop] [--graceful on|off] [--usage-alerts 80,95] [--god|--hire|--temp \"claude=opus/high, codex=gpt-6-sol\"] [--json]")
	}
	changes := 0
	fs.Visit(func(*flag.Flag) { changes++ })
	if changes > 0 && os.Getenv("SB_AGENT") != "" {
		return errors.New("only you change the office's settings")
	}

	// Everything is read before anything is saved.
	var edits []func(o *hive.Office)
	if len(powers) > 0 {
		try := h.Office().Powers()
		if err := setPowers(&try, powers); err != nil {
			return err
		}
		edits = append(edits, func(o *hive.Office) {
			p := o.Powers()
			_ = setPowers(&p, powers)
			o.GodPowers = &p
		})
	}
	if *rulesFile != "" {
		var b []byte
		var err error
		if *rulesFile == "-" {
			b, err = io.ReadAll(io.LimitReader(stdin, 64<<10))
		} else {
			b, err = os.ReadFile(*rulesFile)
		}
		if err != nil {
			return err
		}
		if *rules != unset {
			return errors.New("--rules or --rules-file, not both")
		}
		*rules = string(b)
	}
	if *rules != unset {
		t := office.CleanText(*rules, 8000)
		edits = append(edits, func(o *hive.Office) { o.Instructions = t })
	}
	if *addRule != "" {
		edits = append(edits, func(o *hive.Office) {
			o.Instructions = office.CleanText(strings.TrimSpace(o.Instructions+"\n"+*addRule), 8000)
		})
	}
	for _, f := range []struct {
		name string
		v    *string
		to   func(o *hive.Office, on bool)
	}{
		{"auto-hires", auto, func(o *hive.Office, on bool) { o.AutoApproveHires = on }},
		{"graceful", graceful, func(o *hive.Office, on bool) { o.GracefulClose = on }},
	} {
		if *f.v == unset {
			continue
		}
		on, err := parseOnOff(*f.v)
		if err != nil {
			return fmt.Errorf("--%s: %v", f.name, err)
		}
		edits = append(edits, func(o *hive.Office) { f.to(o, on) })
	}
	for _, f := range []struct {
		v  *string
		to func(o *hive.Office, usd float64)
	}{
		{agentCap, func(o *hive.Office, usd float64) { o.CostCapUSD = usd }},
		{officeCap, func(o *hive.Office, usd float64) { o.OfficeCapUSD = usd }},
	} {
		if *f.v == unset {
			continue
		}
		usd, err := parseCap(*f.v)
		if err != nil {
			return err
		}
		edits = append(edits, func(o *hive.Office) { f.to(o, usd) })
	}
	if *ladder != unset {
		if !slices.Contains([]string{"steer", "halt", "stop"}, *ladder) {
			return errors.New("--breaker is steer, halt or stop")
		}
		edits = append(edits, func(o *hive.Office) { o.BreakerLadder = *ladder })
	}
	if *alerts != unset {
		if _, err := hive.ParseUsageAlerts(*alerts); *alerts != "" && err != nil {
			return err
		}
		edits = append(edits, func(o *hive.Office) { o.UsageAlerts = *alerts })
	}
	for _, c := range office.RoleClasses {
		if *set[c] != unset {
			if err := office.SetRoleDefaults(h, c, *set[c]); err != nil {
				return err
			}
		}
	}
	if len(edits) > 0 {
		if err := h.UpdateOffice(func(o *hive.Office) {
			for _, e := range edits {
				e(o)
			}
		}); err != nil {
			return err
		}
	}
	if changes > 0 {
		h.Log(map[string]any{"kind": "office-settings", "by": "cli"})
	}
	if asJSON {
		o := h.Office()
		return printJSONTo(w, map[string]any{"office": h.Name(), "project": o.Project, "projects": o.Projects, "auto_approve_hires": o.AutoApproveHires,
			"god_powers": o.Powers(), "house_rules": o.Instructions, "agent_cap_usd": o.CostCapUSD, "office_cap_usd": o.OfficeCapUSD,
			"breaker": orDefaultStr(o.BreakerLadder, "steer"), "graceful_close": o.GracefulClose, "usage_alerts": o.UsageAlerts, "role_models": o.RoleModels})
	}
	fmt.Fprint(w, officeSettingsText(h))
	if *rules != unset || *addRule != "" {
		fmt.Fprintln(w, "Agents take the house rules on their next start.")
	}
	return nil
}

func officeSettingsText(h *hive.Hive) string {
	o := h.Office()
	var b strings.Builder
	fmt.Fprintf(&b, "office %s\n", h.Name())
	line := func(k, v string) { fmt.Fprintf(&b, "  %-18s %s\n", k, v) }
	onOff := func(v bool) string { return map[bool]string{true: "on", false: "off"}[v] }
	line("project", orDefaultStr(o.Project, "(none)"))
	line("hire without asking", fmt.Sprint(o.AutoApproveHires))
	v := reflect.ValueOf(o.Powers())
	var on, off []string
	for i, n := range powerNames() {
		if v.Field(i).Bool() {
			on = append(on, n)
		} else {
			off = append(off, n)
		}
	}
	line("god powers", orDefaultStr(strings.Join(on, ", "), "none")+"   (off: "+orDefaultStr(strings.Join(off, ", "), "none")+")")
	line("daily cap, agent", capText(o.CostCapUSD))
	line("daily cap, office", capText(o.OfficeCapUSD))
	line("breaker", orDefaultStr(o.BreakerLadder, "steer"))
	line("graceful close", onOff(o.GracefulClose))
	line("usage alerts", orDefaultStr(o.UsageAlerts, "80,95"))
	for _, c := range office.RoleClasses {
		line(strings.ToLower(roleModelLabels[c]), orDefaultStr(office.FormatRoleDefaults(o.RoleModels[c]), "engine default"))
	}
	if o.Instructions == "" {
		line("house rules", "none")
	} else {
		line("house rules", "")
		for _, l := range strings.Split(o.Instructions, "\n") {
			fmt.Fprintf(&b, "    %s\n", l)
		}
	}
	return b.String()
}
