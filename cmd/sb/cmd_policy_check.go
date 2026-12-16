package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"sort"
	"strings"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
	"scranton-branch-herdr/internal/policy"
)

// verdict: whether one agent would start under a policy.
type verdict struct {
	Name, Level string
	Err         error
	Running     bool
	Exempt      string // the on-prem endpoint pattern that skips the gateway, if one does
}

// policyVerdicts runs the start check (engine, model, endpoint, sandbox,
// gateway) of every agent against p, the stored policy or one about to be
// saved. Nothing is logged: it is a dry run.
func policyVerdicts(h *hive.Hive, p *policy.Policy) []verdict {
	var out []verdict
	for _, n := range office.Order(h) {
		r, err := h.Role(n)
		if err != nil {
			continue
		}
		model := ""
		if s, err := office.LoadSpec(h, n); err == nil {
			model = s.Opts.Model
		}
		ep := office.EndpointOf(h, office.HireOpts{Name: n, Kind: r.Kind, Model: model})
		in := policy.LaunchInfo{Agent: n, Engine: r.Kind, Model: model, Cwd: r.Cwd, Sandbox: r.Sandbox, Endpoint: ep}
		v := verdict{Name: n, Level: policy.ClearanceOf(h, p, n), Running: office.SupervisorAlive(h, n)}
		v.Err = policy.WouldRefuse(h, p, in)
		if l := p.Level(v.Level); l != nil && l.Gateway.Required {
			if pr, ok := p.GatewayExempt(v.Level, r.Kind, model, ep); ok {
				v.Exempt = pr.Endpoint
			}
		}
		out = append(out, v)
	}
	return out
}

// reportRefused prints the agents that would be refused at their next start
// under p, and which run now (after import, clear).
func reportRefused(h *hive.Hive, p *policy.Policy, when string) {
	bad := 0
	for _, v := range policyVerdicts(h, p) {
		if v.Err == nil {
			continue
		}
		if bad == 0 {
			fmt.Printf("\nAgents that would be refused at their next start %s:\n", when)
		}
		bad++
		run := ""
		if v.Running {
			run = " [running now]"
		}
		fmt.Printf("  %-16s (%s)%s %s\n", v.Name, v.Level, run, strings.ReplaceAll(strings.TrimPrefix(v.Err.Error(), "policy: "), "\n", "\n      "))
	}
	if bad > 0 {
		fmt.Println("Fix the policy or the agent (sb policy check shows this any time); a running agent keeps going until it restarts.")
	}
}

func policyCheck(h *hive.Hive) error {
	p, err := needPolicy(h)
	if err != nil {
		return err
	}
	bad := 0
	for _, v := range policyVerdicts(h, p) {
		switch {
		case v.Err != nil:
			bad++
			fmt.Printf("%-16s (%s) REFUSED: %v\n", v.Name, v.Level, v.Err)
		case v.Exempt != "":
			fmt.Printf("%-16s (%s) ok (gateway exempt: on-prem endpoint %s)\n", v.Name, v.Level, v.Exempt)
		default:
			fmt.Printf("%-16s (%s) ok\n", v.Name, v.Level)
		}
	}
	if bad > 0 {
		return fmt.Errorf("%d agent(s) would not start", bad)
	}
	return nil
}

// errPolicyHelp: usage was shown for -h; not a failure.
var errPolicyHelp = errors.New("help shown")

// parseAnywhere parses fs's flags wherever they are among the positional
// arguments (the flag package stops at the first non-flag).
func parseAnywhere(fs *flag.FlagSet, args []string) ([]string, error) {
	fs.SetOutput(io.Discard)
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				fmt.Println(policyUsage)
				return nil, errPolicyHelp
			}
			return nil, err
		}
		if fs.NArg() == 0 {
			return pos, nil
		}
		pos = append(pos, fs.Arg(0))
		args = fs.Args()[1:]
	}
}

// policyEndpoint: sb policy endpoint [AGENT [URL|auto]].
func policyEndpoint(h *hive.Hive, args []string) error {
	switch len(args) {
	case 0:
		ov := policy.LoadEndpoints(h)
		var names []string
		for n := range ov {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range office.Order(h) {
			r, err := h.Role(n)
			if err != nil {
				continue
			}
			model := ""
			if s, err := office.LoadSpec(h, n); err == nil {
				model = s.Opts.Model
			}
			ep, src := office.ResolveEndpoint(h, office.HireOpts{Name: n, Kind: r.Kind, Model: model})
			u := ep.URL
			if u == "" {
				u = "(" + ep.Kind + ")"
			}
			fmt.Printf("%-16s %-8s %s  [%s]\n", n, r.Kind, u, src)
		}
		return nil
	case 2:
		if err := policy.SetEndpoint(h, args[0], args[1], policyWho()); err != nil {
			return err
		}
		if args[1] == "auto" {
			fmt.Printf("%s: endpoint override removed; sb reads it from the engine's configuration again\n", args[0])
		} else {
			fmt.Printf("%s: endpoint %s (used by the policy checks and the gateway; applies at its next start)\n", args[0], args[1])
		}
		if p, _ := policy.Load(h); p != nil {
			reportRefused(h, p, "with this endpoint")
		}
		return nil
	}
	return errors.New("usage: sb policy endpoint [AGENT URL|auto]")
}
