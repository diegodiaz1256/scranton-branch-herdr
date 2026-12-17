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
	register("fire", "fire an agent: close its pane, archive its folder (sb fire <name> [--remove-worktree [--force]])", cmdFire)
	register("stop-all", "stop every agent of the office; folders, mail and memory stay (--graceful: closing time first)", cmdStopAll)
}

// openHive opens the hive of the office this command is for (officeRoot).
func openHive() (*herdr.Client, *hive.Hive, error) {
	c := herdr.New()
	office.HireBin = sbBin()
	root, err := officeRoot(c)
	if err != nil {
		return c, nil, err
	}
	h, err := hive.Open(root)
	if err == nil {
		office.InstallCA(h) // sb's own HTTPS clients trust the office's CA bundle
	}
	return c, h, err
}

// officeRoot finds the office a command is for, never a hidden default:
// SB_HIVE (agents, supervisors), SB_OFFICE, the office bound to the
// workspace (a popup's, the plugin action's, the pane's), the office open
// in this herdr server, an office whose agents are running. Else
// hive.ErrNoOffice: the human picks one (Office: open).
func officeRoot(c *herdr.Client) (string, error) {
	if r := os.Getenv("SB_HIVE"); r != "" {
		return r, nil
	}
	s := office.Session(c)
	if n := os.Getenv("SB_OFFICE"); n != "" {
		if !hive.NameRe.MatchString(n) {
			return "", fmt.Errorf("bad office name %q", n)
		}
		if n != hive.DefaultOffice && !hive.OfficeExists(s, n) {
			return "", fmt.Errorf("no office %q (sb office new %s --project DIR)", n, n)
		}
		return hive.OfficeRoot(s, n), nil
	}
	for _, ws := range []string{os.Getenv("SB_WORKSPACE"), readPluginCtx().WorkspaceID, os.Getenv("HERDR_WORKSPACE_ID")} {
		if n := hive.OfficeForWorkspace(s, ws); n != "" {
			return hive.OfficeRoot(s, n), nil
		}
	}
	if os.Getenv("SB_WORKSPACE") != "" {
		// A plugin action or popup for a workspace bound to no office:
		// the human picks one (README: no hidden default office).
		return "", hive.ErrNoOffice
	}
	if n := hive.ActiveOffice(s, c.ServerID()); n != "" {
		return hive.OfficeRoot(s, n), nil
	}
	if n := office.LiveOffice(c); n != "" {
		// Agents of this office run (started before offices existed): it
		// is the open one.
		_ = hive.SetActive(s, n, c.ServerID())
		return hive.OfficeRoot(s, n), nil
	}
	return "", hive.ErrNoOffice
}

// sbBin is the sb binary agents are configured with: SB_BIN, else the
// stable ~/.local/bin/sb when it exists (build.sh --install puts a copy
// there: on WSL a repo under /mnt/c is slow to start from), else this one.
func sbBin() string {
	if p := os.Getenv("SB_BIN"); p != "" {
		return p
	}
	if home, err := os.UserHomeDir(); err == nil {
		p := filepath.Join(home, ".local", "bin", "sb")
		if st, err := os.Stat(p); err == nil && st.Mode()&0o111 != 0 {
			return p
		}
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
	fs.BoolVar(&o.Worktree, "worktree", false, "work in its own git worktree of --cwd (branch sb/<name>)")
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
		if !plainUI() {
			return popupTUI("hire", "", "")
		}
		return interactiveHire()
	}
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		fs.Usage()
		return errors.New("sb hire: a name is required")
	}
	clr := fs.String("clearance", "", "sensitivity zones: its clearance level (sb policy)")
	o.Name = args[0]
	rest, extra := splitDashDash(args[1:])
	if err := fs.Parse(rest); err != nil {
		return err
	}
	if err := presetClearance(o.Name, *clr); err != nil {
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
	if o.Cwd == "" && os.Getenv("HERDR_PLUGIN_CONTEXT_JSON") != "" {
		o.Cwd = readPluginCtx().cwd()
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
	fmt.Printf("%s: pane %s, %s, sandbox %s", res.Name, res.Pane, displayState(res.Status), res.Sandbox)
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

// interactiveHire asks for a hire in a herdr popup. Esc (or Ctrl-C)
// cancels at any question; a bad name or folder is asked again.
func interactiveHire() error {
	r := bufio.NewReader(os.Stdin)
	cancelled := false
	ask := func(q, def string) string {
		if cancelled {
			return ""
		}
		fmt.Printf("%s [%s]: ", q, def)
		l, ok := readInput(r)
		if !ok {
			cancelled = true
			return ""
		}
		if l == "" {
			return def
		}
		return l
	}
	fmt.Println("\x1b[1mHire an agent\x1b[0m (sandboxed, in its own pane) · Esc cancels")
	_, h, err := openHive()
	if err != nil {
		fmt.Println(err)
		pause(r)
		return nil
	}
	var name string
	for {
		name = ask("name ([a-z][a-z0-9_-]{0,31})", "")
		if cancelled || name == "" {
			return nil
		}
		if err := checkNewName(h, name); err != nil {
			fmt.Println("  " + err.Error())
			continue
		}
		break
	}
	o := &office.HireOpts{Name: name, Kind: ask("engine (herdr kind)", "claude"), Role: ask("role", ""), Goal: ask("standing goal", ""), Timeout: 60 * time.Second}
	if cancelled {
		return nil
	}
	cwd := os.Getenv("SB_CWD")
	if cwd == "" {
		cwd = readPluginCtx().cwd()
	}
	o.Workspace = os.Getenv("SB_WORKSPACE")
	for {
		o.Cwd = expandPath(ask("working folder (~ and relative paths are fine)", cwd), cwd)
		if cancelled {
			return nil
		}
		if st, err := os.Stat(o.Cwd); err != nil || !st.IsDir() {
			fmt.Printf("  %s is not a folder\n", o.Cwd)
			continue
		}
		break
	}
	if office.IsGitRepo(o.Cwd) {
		o.Worktree = strings.EqualFold(ask("own git worktree (branch sb/"+name+")? y/N", "n"), "y")
		if cancelled {
			return nil
		}
	}
	if err := runHire(o, false); err != nil {
		fmt.Println("\n" + err.Error())
	}
	fmt.Print("\npress Enter to close")
	r.ReadString('\n')
	return nil
}

// checkNewName: a herdr agent name that no member of the office has.
func checkNewName(h *hive.Hive, name string) error {
	if !hive.NameRe.MatchString(name) {
		return fmt.Errorf("%q: use a lowercase letter, then up to 31 of a-z 0-9 _ -", name)
	}
	if name == "human" || name == "broadcast" {
		return fmt.Errorf("%q is reserved", name)
	}
	if _, err := h.Role(name); err == nil {
		return fmt.Errorf("%s is already in office %s", name, h.Name())
	}
	return nil
}

// sandboxRun is `sb sandbox --agent <name> -- <command>`: run a shell
// command in the OS sandbox (bubblewrap, or seatbelt on macOS) built from that agent's own sandbox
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
	b, err := hive.ReadNoFollow(h.Root, filepath.Join(h.AgentDir(name), "settings.json"))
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
	kind, bin := sandbox.Available()
	var cmd *exec.Cmd
	switch kind {
	case sandbox.Seatbelt:
		cmd = exec.Command(bin, "-p", sandbox.SeatbeltProfile(prof), "/bin/sh", "-c", strings.Join(rest, " "))
	case sandbox.Bwrap:
		argv := append(sandbox.BwrapArgs(prof, sandbox.Exists), "--", "/bin/sh", "-c", strings.Join(rest, " "))
		cmd = exec.Command(bin, argv...)
	default:
		return errors.New("no OS sandbox on this machine: " + sandbox.InstallHint())
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			os.Exit(ee.ExitCode())
		}
		return err
	}
	return nil
}

func cmdFire(args []string) error {
	rmWT, force, prune := false, false, false
	for len(args) > 1 && (args[len(args)-1] == "--remove-worktree" || args[len(args)-1] == "--force" || args[len(args)-1] == "--prune-docker") {
		rmWT, force = rmWT || args[len(args)-1] == "--remove-worktree", force || args[len(args)-1] == "--force"
		prune = prune || args[len(args)-1] == "--prune-docker"
		args = args[:len(args)-1]
	}
	if len(args) != 1 || strings.HasPrefix(args[0], "-") {
		return errors.New("usage: sb fire <name> [--remove-worktree [--force]] [--prune-docker]")
	}
	c, h, err := openHive()
	if err != nil {
		return err
	}
	docker := office.DockerMode(h, args[0]) != office.DockerOff
	dst, err := office.Fire(c, h, args[0])
	if err != nil {
		return err
	}
	fmt.Printf("%s fired, archived in %s\n", args[0], dst)
	switch {
	case prune:
		if err := dockerPrune(h, args[0], os.Stdout); err != nil {
			fmt.Println("Docker clean-up: " + err.Error())
		}
	case docker:
		fmt.Printf("its Docker containers, volumes, networks and images stay; to remove them: sb access docker prune %s\n", args[0])
	}
	if wt := office.Worktree(h, args[0]); wt != "" {
		if !rmWT {
			fmt.Printf("its worktree stays: %s (branch sb/%s); to remove it: git worktree remove %s\n", wt, args[0], wt)
		} else if err := office.RemoveWorktree(h, args[0], force); err != nil {
			return fmt.Errorf("worktree kept: %w", err)
		} else {
			fmt.Println("worktree removed (branch sb/" + args[0] + " kept)")
		}
	}
	return nil
}

func cmdStopAll(args []string) error {
	mode, rest, err := parseClose("stop-all", args)
	if err != nil || len(rest) != 0 {
		return errors.New("usage: sb stop-all [--graceful|--now] [--timeout 5m]")
	}
	c, h, err := openHive()
	if err != nil {
		return err
	}
	if mode.gracefulFor(h) {
		return gracefulClose(c, h, mode.timeout, true)
	}
	stopped, err := office.StopAll(c, h)
	if err != nil {
		return err
	}
	fmt.Printf("stopped %d agent(s) of office %s: %s\n", len(stopped), h.Name(), strings.Join(stopped, ", "))
	return nil
}
