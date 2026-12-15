package main

// sb secret and sb runner: the environment vault from the human's side
// (office/vault.go). A secret's value is read from stdin, never from the
// command line (where ps and the shell's history would show it), and is
// never printed again.

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/term"

	"scranton-branch-herdr/internal/connect"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

func init() {
	register("secret", "secrets agents use through runners but never see: secret [list] | set NAME [--agent a]... [--op|--env] [--note TEXT] (the value from stdin) | test NAME | rename OLD NEW | import FILE [--agent a]... [--replace] | export FILE | rm NAME", cmdSecret)
	register("runner", "commands that run with secrets: runner [list] | add NAME [--secret S]... [--approval always|on-change|never] [--timeout SEC] [--description TEXT] -- COMMAND | rm NAME | run NAME [--agent a] | off|on NAME | rename OLD NEW | lock | unlock | asks | approve ID [--always] | deny ID | grants | revoke [--agent a] [--runner r]", cmdRunner)
}

const secretUsage = `usage:
  sb secret [list]
  sb secret set NAME [--agent a]... [--note TEXT]   the value from stdin (typed without echo on a terminal)
  sb secret set NAME --op [--agent a]...            a 1Password reference op://vault/item/field from stdin
  sb secret set NAME --env [--agent a]...           a variable of sb's environment (its NAME from stdin), read when used
  sb secret test NAME                               does it resolve? (says how long it is, never the value)
  sb secret rename OLD NEW                          runners that use it follow
  sb secret import FILE [--agent a]... [--replace]  every NAME=value of a .env file
  sb secret export FILE                             names, kinds, references and runners: never a value
  sb secret rm NAME`

// readSecretValue reads a value from stdin: on a terminal without echo,
// else all of it (a PEM key spans lines), trailing newlines dropped.
var readSecretValue = func(prompt string) (string, error) {
	if term.IsTerminal(int(os.Stdin.Fd())) {
		fmt.Fprint(os.Stderr, prompt)
		b, err := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Fprintln(os.Stderr)
		return strings.TrimRight(string(b), "\r\n"), err
	}
	b, err := io.ReadAll(io.LimitReader(os.Stdin, 64<<10+1))
	return strings.TrimRight(string(b), "\r\n"), err
}

// secretState is how a secret shows: never its value.
func secretState(h *hive.Hive, v office.SecretVar) string {
	st := "set"
	switch {
	case v.Kind == "op":
		st = "1Password " + v.Ref
	case v.Kind == "env":
		st = "read from $" + strings.TrimPrefix(v.Ref, "env:")
	case !office.HasSecretValue(h, v.Name):
		st = "NO VALUE"
	}
	if !v.Changed.IsZero() {
		st += " · last changed " + v.Changed.Local().Format("2006-01-02 15:04")
	}
	return st
}

func whoFor(agents []string) string {
	if len(agents) == 0 {
		return "every agent"
	}
	return strings.Join(agents, ", ")
}

func cmdSecret(args []string) error {
	_, h, err := openHive()
	if err != nil {
		return err
	}
	return secretCmd(h, args, os.Stdout)
}

func secretCmd(h *hive.Hive, args []string, w io.Writer) error {
	if len(args) == 0 || args[0] == "list" {
		vs := office.LoadSecrets(h)
		if len(vs) == 0 {
			fmt.Fprintln(w, "No secrets. sb secret set NAME stores one (the value from stdin).")
		}
		for _, v := range vs {
			fmt.Fprintf(w, "%-24s %s  (%s)\n", v.Name, secretState(h, v), whoFor(v.Agents))
		}
		return nil
	}
	switch args[0] {
	case "rm", "remove", "unset":
		if len(args) != 2 {
			return errors.New(secretUsage)
		}
		return office.RemoveSecret(h, args[1])
	case "test":
		if len(args) != 2 {
			return errors.New(secretUsage)
		}
		txt, err := connect.TestSecret(h, args[1])
		if err != nil {
			return err
		}
		fmt.Fprintln(w, txt)
		return nil
	case "rename", "mv":
		if len(args) != 3 {
			return errors.New(secretUsage)
		}
		return office.RenameSecret(h, args[1], args[2])
	case "export":
		if len(args) != 2 {
			return errors.New(secretUsage)
		}
		if err := office.ExportVaultMeta(h, args[1]); err != nil {
			return err
		}
		fmt.Fprintln(w, "wrote "+args[1]+" (no values)")
		return nil
	case "import":
		if len(args) < 2 {
			return errors.New(secretUsage)
		}
		var agents []string
		replace := false
		for i := 2; i < len(args); i++ {
			switch {
			case args[i] == "--replace":
				replace = true
			case (args[i] == "--agent" || args[i] == "--agents") && i+1 < len(args):
				i++
				agents = append(agents, strings.Split(args[i], ",")...)
			default:
				return errors.New(secretUsage)
			}
		}
		added, skipped, err := office.ImportDotEnv(h, args[1], agents, replace)
		if err != nil {
			return err
		}
		fmt.Fprintf(w, "imported %d: %s\n", len(added), strings.Join(added, ", "))
		for _, s := range skipped {
			fmt.Fprintln(w, "skipped "+s)
		}
		return nil
	case "set":
		if len(args) < 2 || strings.HasPrefix(args[1], "-") {
			return errors.New(secretUsage)
		}
		name := args[1]
		if strings.Contains(name, "=") {
			return errors.New("the value never goes on the command line: sb secret set NAME, then type or pipe it")
		}
		var agents []string
		op, env, note := false, false, ""
		for i := 2; i < len(args); i++ {
			switch {
			case args[i] == "--op":
				op = true
			case args[i] == "--env":
				env = true
			case (args[i] == "--agent" || args[i] == "--agents") && i+1 < len(args):
				i++
				agents = append(agents, strings.Split(args[i], ",")...)
			case args[i] == "--note" && i+1 < len(args):
				i++
				note = args[i]
			default:
				return errors.New(secretUsage)
			}
		}
		prompt := name + " (never shown again): "
		if op {
			prompt = name + " 1Password reference (op://vault/item/field): "
		}
		if env {
			prompt = name + ": the name of the variable to read from sb's environment: "
		}
		v, err := readSecretValue(prompt)
		if err != nil {
			return err
		}
		switch {
		case op:
			err = office.SetOpSecret(h, name, v, agents, note)
		case env:
			err = office.SetEnvRefSecret(h, name, strings.TrimPrefix(v, "env:"), agents, note)
		default:
			err = office.SetSecret(h, name, v, agents, note)
		}
		if err != nil {
			return err
		}
		fmt.Fprintln(w, "saved: runners that name "+name+" get it; no agent ever sees it")
		return nil
	}
	return errors.New(secretUsage)
}

const runnerUsage = `usage:
  sb runner [list]
  sb runner add NAME [--secret S]... [--approval always|on-change|never] [--timeout SEC] [--description TEXT] -- COMMAND...
  sb runner rm NAME
  sb runner run NAME [--agent a]     (with --agent: in its folder and sandbox; else in the office's project folder)
  sb runner off|on NAME              switch it off (nobody runs it) or back on
  sb runner rename OLD NEW
  sb runner lock|unlock              every runner of the office at once
  sb runner grants                   what you approved, per agent
  sb runner revoke [--agent a] [--runner r]
  sb runner asks                     runs and proposals waiting for you
  sb runner approve ID [--always]    (a proposal's missing secrets: sb secret set them first)
  sb runner deny ID`

func runnerLine(h *hive.Hive, r office.Runner) string {
	s := fmt.Sprintf("%-16s %-9s %s", r.Name, r.Approval, r.Command)
	if len(r.Secrets) > 0 {
		s += "  [" + strings.Join(r.Secrets, ", ") + "]"
	}
	if err := office.RunnerUsable(h, r, ""); err != nil {
		s += "  (" + err.Error() + ")"
	}
	if r.Disabled {
		s += "  [off]"
	}
	return s
}

// askText is a waiting question, for the CLI and the TUI.
func askText(a office.RunnerAsk) []string {
	if a.Kind == "ssh" {
		return sshAskText(a)
	}
	if a.Kind == "git" {
		return gitAskText(a)
	}
	if a.Kind == "docker" {
		return dockerAskText(a)
	}
	r := a.Runner
	var l []string
	if a.Kind == "propose" {
		l = append(l, fmt.Sprintf("%s proposes runner %s", a.Agent, r.Name))
		if a.Why != "" {
			l = append(l, "why: "+a.Why)
		}
	} else {
		what := "wants to run"
		if a.Changed {
			what += " (its folder changed since you last allowed it)"
		}
		l = append(l, fmt.Sprintf("%s %s %s", a.Agent, what, r.Name))
	}
	l = append(l, "command: "+r.Command)
	if len(r.Secrets) > 0 {
		l = append(l, "secrets: "+strings.Join(r.Secrets, ", "))
	}
	if len(a.Missing) > 0 {
		l = append(l, "not set yet: "+strings.Join(a.Missing, ", "))
	}
	if a.Cwd != "" {
		l = append(l, "in: "+a.Cwd)
	}
	return l
}

func cmdRunner(args []string) error {
	_, h, err := openHive()
	if err != nil {
		return err
	}
	return runnerCmd(h, args, os.Stdout)
}

func runnerCmd(h *hive.Hive, args []string, w io.Writer) (err error) {
	if len(args) == 0 || args[0] == "list" {
		rs := office.LoadRunners(h)
		if len(rs) == 0 {
			fmt.Fprintln(w, "No runners. sb runner add NAME --secret S -- COMMAND adds one.")
		}
		for _, r := range rs {
			fmt.Fprintln(w, runnerLine(h, r))
		}
		if n := len(office.RunnerAsks(h)); n > 0 {
			fmt.Fprintf(w, "%d waiting for you: sb runner asks\n", n)
		}
		return nil
	}
	switch args[0] {
	case "add":
		if len(args) < 2 {
			return errors.New(runnerUsage)
		}
		r := office.Runner{Name: args[1]}
		i := 2
		for ; i < len(args) && args[i] != "--"; i++ {
			switch {
			case args[i] == "--secret" && i+1 < len(args):
				i++
				r.Secrets = append(r.Secrets, strings.Split(args[i], ",")...)
			case args[i] == "--approval" && i+1 < len(args):
				i++
				r.Approval = args[i]
			case args[i] == "--timeout" && i+1 < len(args):
				i++
				if r.TimeoutSec, err = strconv.Atoi(args[i]); err != nil {
					return errors.New("--timeout is in seconds")
				}
			case args[i] == "--description" && i+1 < len(args):
				i++
				r.Description = args[i]
			default:
				return errors.New(runnerUsage)
			}
		}
		if i >= len(args)-1 {
			return errors.New("give the command after --\n" + runnerUsage)
		}
		r.Command = strings.Join(args[i+1:], " ")
		if err := office.SetRunner(h, r); err != nil {
			return err
		}
		fmt.Fprintln(w, "saved runner "+r.Name+": agents run it with runner_run")
		return nil
	case "rm", "remove":
		if len(args) != 2 {
			return errors.New(runnerUsage)
		}
		return office.RemoveRunner(h, args[1])
	case "run":
		if len(args) != 2 && !(len(args) == 4 && args[2] == "--agent") {
			return errors.New(runnerUsage)
		}
		r, ok := office.RunnerByName(h, args[1])
		if !ok {
			return fmt.Errorf("no runner named %s", hive.Clean(args[1], 40))
		}
		place, agent := connect.HumanPlace(h), ""
		if len(args) == 4 {
			agent = args[3]
			if place, err = office.RunnerSandbox(h, agent); err != nil {
				return err
			}
		}
		res, err := connect.ExecRunner(h, r, place, agent)
		if err != nil {
			return err
		}
		fmt.Fprint(w, res.Output)
		if !strings.HasSuffix(res.Output, "\n") && res.Output != "" {
			fmt.Fprintln(w)
		}
		fmt.Fprintf(os.Stderr, "runner %s: exit %d in %s (%s, secrets masked)\n", r.Name, res.Exit, res.Duration.Round(time.Millisecond), res.Mode)
		if res.Exit != 0 {
			return fmt.Errorf("runner %s exited with %d", r.Name, res.Exit)
		}
		return nil
	case "off", "on", "disable", "enable":
		if len(args) != 2 {
			return errors.New(runnerUsage)
		}
		off := args[0] == "off" || args[0] == "disable"
		return office.SetRunnerDisabled(h, args[1], off)
	case "rename", "mv":
		if len(args) != 3 {
			return errors.New(runnerUsage)
		}
		return office.RenameRunner(h, args[1], args[2])
	case "lock", "unlock":
		if len(args) != 1 {
			return errors.New(runnerUsage)
		}
		return office.SetRunnersLocked(h, args[0] == "lock")
	case "grants":
		gs := office.Grants(h)
		if len(gs) == 0 {
			fmt.Fprintln(w, "Nothing approved.")
		}
		for _, g := range gs {
			mode := "while the folder is as it was"
			switch {
			case g.Always:
				mode = "always"
			case g.Once:
				mode = "one run left"
			}
			if !g.Current {
				mode += " (stale: asks again)"
			}
			fmt.Fprintf(w, "%-16s %-16s %s\n", g.Agent, g.Runner, mode)
		}
		return nil
	case "revoke":
		agent, runner := "", ""
		for i := 1; i < len(args); i++ {
			switch {
			case args[i] == "--agent" && i+1 < len(args):
				i++
				agent = args[i]
			case args[i] == "--runner" && i+1 < len(args):
				i++
				runner = args[i]
			default:
				return errors.New(runnerUsage)
			}
		}
		n, err := office.RevokeGrants(h, agent, runner)
		if err != nil {
			return err
		}
		fmt.Fprintf(w, "revoked %d\n", n)
		return nil
	case "asks", "proposals":
		as := office.RunnerAsks(h)
		if len(as) == 0 {
			fmt.Fprintln(w, "Nothing waiting.")
		}
		for _, a := range as {
			fmt.Fprintln(w, a.ID+"  "+strings.Join(askText(a), "\n    "))
		}
		return nil
	case "approve", "deny":
		if len(args) < 2 {
			return errors.New(runnerUsage)
		}
		allow, always := args[0] == "approve", len(args) == 3 && args[2] == "--always"
		if len(args) > 3 || len(args) == 3 && !always {
			return errors.New(runnerUsage)
		}
		a, ok := office.RunnerAskByID(h, args[1])
		if !ok {
			return fmt.Errorf("nothing waiting with id %s (sb runner asks)", hive.Clean(args[1], 40))
		}
		if a.Kind == "propose" {
			err = office.AnswerProposal(h, a.ID, allow, nil, nil)
		} else {
			err = office.AnswerRun(h, a.ID, allow, always)
		}
		if err != nil {
			return err
		}
		fmt.Fprintln(w, map[bool]string{true: "approved", false: "declined"}[allow]+": "+a.Agent+" hears of it")
		return nil
	}
	return errors.New(runnerUsage)
}
