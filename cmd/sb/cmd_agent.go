package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
	"scranton-branch-herdr/internal/sandbox"
)

func registerAgentCmds() {
	register("hire", "start a sandboxed hive agent in its own herdr pane", cmdHire)
	register("orchestrator", "start the orchestrator (god) agent", cmdOrchestrator)
	register("sandbox", "show which OS sandbox agents would get here", cmdSandbox)
}

// openHive opens the hive of the herdr session sb talks to.
func openHive() (*herdr.Client, *hive.Hive, error) {
	c := herdr.New()
	h, err := hive.Open(hive.DefaultRoot(herdr.SessionName(c.Socket)))
	office.HireBin = sbBin()
	return c, h, err
}

func sbBin() string {
	if p := os.Getenv("SB_BIN"); p != "" {
		return p
	}
	p, err := os.Executable()
	if err != nil {
		return "sb"
	}
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return p
}

type listFlag []string

func (l *listFlag) String() string     { return strings.Join(*l, ",") }
func (l *listFlag) Set(v string) error { *l = append(*l, v); return nil }

func hireFlags(name string) (*flag.FlagSet, *office.HireOpts, *bool, *listFlag) {
	o := &office.HireOpts{}
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.StringVar(&o.Kind, "kind", "claude", "herdr agent kind (claude, codex, gemini, opencode, pi, ...)")
	fs.StringVar(&o.Role, "role", "", "one-line role")
	fs.StringVar(&o.Goal, "goal", "", "standing goal")
	fs.StringVar(&o.Cwd, "cwd", "", "folder it works in (default: current)")
	fs.StringVar(&o.Workspace, "workspace", "", "herdr workspace id (default: current or first)")
	fs.StringVar(&o.Model, "model", "", "model id or alias (claude: haiku, sonnet, opus...)")
	fs.BoolVar(&o.Auto, "auto", false, "claude: --permission-mode bypassPermissions (sandbox and guard stay on)")
	fs.BoolVar(&o.Unsafe, "unsafe-no-sandbox", false, "start without an OS sandbox (its shell tool is then refused by the guard)")
	fs.DurationVar(&o.Timeout, "timeout", 60*time.Second, "how long agent.start may take")
	asJSON := fs.Bool("json", false, "print the result as JSON")
	var expose listFlag
	fs.Var(&expose, "expose", "cloud login this agent may read (gh, aws, git, ...); repeatable")
	return fs, o, asJSON, &expose
}

func cmdHire(args []string) error {
	fs, o, asJSON, expose := hireFlags("hire")
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: sb hire <name> [--kind claude] [--role ...] [--cwd DIR] [--auto] [-- agent args]")
		fs.PrintDefaults()
	}
	if len(args) > 0 && args[0] == "--interactive" {
		return interactiveHire()
	}
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		fs.Usage()
		return errors.New("sb hire: a name is required")
	}
	o.Name = args[0]
	rest, extra := splitDashDash(args[1:])
	if err := fs.Parse(rest); err != nil {
		return err
	}
	o.Args, o.Expose = extra, *expose
	return runHire(o, *asJSON)
}

func cmdOrchestrator(args []string) error {
	fs, o, asJSON, expose := hireFlags("orchestrator")
	name := fs.String("name", "", "agent name (default: god)")
	rest, extra := splitDashDash(args)
	if err := fs.Parse(rest); err != nil {
		return err
	}
	o.Name = *name
	if o.Name == "" {
		o.Name = "god"
	}
	o.Orchestrator, o.Args, o.Expose = true, extra, *expose
	if o.Role == "" {
		o.Role = "orchestrator"
	}
	if o.Cwd == "" {
		if c := os.Getenv("HERDR_PLUGIN_CONTEXT_JSON"); c != "" {
			var ctx map[string]any
			if json.Unmarshal([]byte(c), &ctx) == nil {
				if s, ok := ctx["cwd"].(string); ok {
					o.Cwd = s
				}
			}
		}
	}
	return runHire(o, *asJSON)
}

func runHire(o *office.HireOpts, asJSON bool) error {
	c, h, err := openHive()
	if err != nil {
		return err
	}
	o.SbBin = sbBin()
	res, err := office.Hire(c, h, *o)
	if err != nil {
		return err
	}
	if asJSON {
		return json.NewEncoder(os.Stdout).Encode(res)
	}
	fmt.Printf("%s: pane %s, %s, sandbox %s", res.Name, res.Pane, res.Status, res.Sandbox)
	if res.Note != "" {
		fmt.Printf(" (%s)", res.Note)
	}
	fmt.Println()
	return nil
}

func splitDashDash(args []string) ([]string, []string) {
	for i, a := range args {
		if a == "--" {
			return args[:i], args[i+1:]
		}
	}
	return args, nil
}

func cmdSandbox(args []string) error {
	if len(args) >= 2 && args[0] == "--agent" {
		return sandboxRun(args[1], args[2:])
	}
	k, p := sandbox.Available()
	if k == sandbox.None {
		fmt.Println("none: agents are refused (fail closed) unless started with --unsafe-no-sandbox")
		fmt.Println(sandbox.InstallHint())
		return nil
	}
	fmt.Printf("%s (%s): claude agents use Claude Code's native sandbox; other CLIs run in a %s-wrapped pane\n", k, p, k)
	return nil
}

// interactiveHire asks for a hire in a herdr popup.
func interactiveHire() error {
	r := bufio.NewReader(os.Stdin)
	ask := func(q, def string) string {
		fmt.Printf("%s [%s]: ", q, def)
		l, _ := r.ReadString('\n')
		if l = strings.TrimSpace(l); l == "" {
			return def
		}
		return l
	}
	fmt.Println("\x1b[1mHire an agent\x1b[0m (sandboxed, in its own pane)")
	name := ask("name ([a-z][a-z0-9_-]{0,31})", "")
	if name == "" {
		return nil
	}
	o := &office.HireOpts{Name: name, Kind: ask("engine (herdr kind)", "claude"), Role: ask("role", ""), Goal: ask("standing goal", ""), Timeout: 60 * time.Second}
	cwd, _ := os.Getwd()
	if c := os.Getenv("HERDR_PLUGIN_CONTEXT_JSON"); c != "" {
		var ctx map[string]any
		if json.Unmarshal([]byte(c), &ctx) == nil {
			if s, ok := ctx["cwd"].(string); ok && s != "" {
				cwd = s
			}
		}
	}
	o.Cwd = ask("working folder", cwd)
	err := runHire(o, false)
	if err != nil {
		fmt.Println("\n" + err.Error())
	}
	fmt.Print("\npress Enter to close")
	r.ReadString('\n')
	return nil
}

// sandboxRun is `sb sandbox --agent <name> -- <command>`: run a shell
// command in a bubblewrap sandbox built from that agent's own sandbox
// settings (allowWrite, denyWrite, denyRead), so a test harness can check
// the barrier without asking a model to attack it. Exit code passes through.
func sandboxRun(name string, rest []string) error {
	if len(rest) > 0 && rest[0] == "--" {
		rest = rest[1:]
	}
	if len(rest) == 0 {
		return errors.New("usage: sb sandbox --agent <name> -- <command>")
	}
	_, h, err := openHive()
	if err != nil {
		return err
	}
	b, err := os.ReadFile(filepath.Join(h.AgentDir(name), "settings.json"))
	if err != nil {
		return err
	}
	var st struct {
		Sandbox struct {
			Filesystem struct {
				AllowWrite []string `json:"allowWrite"`
				DenyWrite  []string `json:"denyWrite"`
				DenyRead   []string `json:"denyRead"`
			} `json:"filesystem"`
		} `json:"sandbox"`
	}
	if err := json.Unmarshal(b, &st); err != nil {
		return err
	}
	home, _ := os.UserHomeDir()
	prof := sandbox.Profile{ReadOnly: []string{filepath.Join(h.Root, "agents")}, Controls: st.Sandbox.Filesystem.DenyWrite, Home: home}
	for _, w := range st.Sandbox.Filesystem.AllowWrite {
		if fi, err := os.Stat(w); err == nil && !fi.IsDir() {
			prof.WritableFiles = append(prof.WritableFiles, w)
		} else {
			prof.Writable = append(prof.Writable, w)
		}
	}
	for _, r := range st.Sandbox.Filesystem.DenyRead {
		if fi, err := os.Stat(r); err == nil && !fi.IsDir() {
			prof.HideFiles = append(prof.HideFiles, r)
		} else {
			prof.Hide = append(prof.Hide, r)
		}
	}
	argv := append(sandbox.BwrapArgs(prof, sandbox.Exists), "--", "/bin/sh", "-c", strings.Join(rest, " "))
	cmd := exec.Command("bwrap", argv...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			os.Exit(ee.ExitCode())
		}
		return err
	}
	return nil
}
