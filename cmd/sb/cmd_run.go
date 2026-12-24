package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
	"golang.org/x/term"

	"scranton-branch-herdr/internal/connect"
	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
	"scranton-branch-herdr/internal/policy"
	"scranton-branch-herdr/internal/procinfo"
)

func registerRunCmds() {
	register("run", "internal: an agent pane's supervisor (sb run --hive DIR <name>); restarts the CLI, resuming it", cmdRun)
	register("foreground", "internal: run a command as the terminal's foreground job (inside an agent's sandbox)", cmdForeground)
	register("restart", "restart an agent, resuming its session; an offline one comes back (sb restart <name> [--force]: also mid-turn)", cmdRestart)
}

// Restart budget: past this many exits in the window the supervisor asks
// before starting again.
const (
	maxRestarts   = 3
	restartWindow = 5 * time.Minute
	resumeDelay   = 2 * time.Second
)

func cmdRun(args []string) error {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	root := fs.String("hive", "", "hive root (default: SB_HIVE or the session's)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: sb run --hive DIR <agent>")
	}
	name := fs.Arg(0)
	if !hive.NameRe.MatchString(name) {
		return fmt.Errorf("bad agent name %q", name)
	}
	h := &hive.Hive{Root: *root}
	if h.Root == "" {
		_, hh, err := openHive()
		if err != nil {
			return err
		}
		h = hh
	}
	pidFile := office.PidPath(h, name)
	_ = os.MkdirAll(filepath.Dir(pidFile), 0o755)
	_ = os.WriteFile(pidFile, []byte(strconv.Itoa(os.Getpid())+" "+orDefaultStr(os.Getenv("HERDR_PANE_ID"), "-")+" "+office.SupervisorMarker+"\n"), 0o644)
	defer os.Remove(pidFile)
	tty := term.IsTerminal(0)
	signal.Ignore(syscall.SIGTTOU, syscall.SIGTTIN)
	// Diagnostics: SIGUSR1 writes every goroutine's stack next to the pid
	// file (a supervisor that seems stuck can be inspected without killing it).
	// SIGUSR2 (office.Recycle: r in Office: manage): end the running CLI,
	// whatever its engine, and start it again at once, resumed.
	var cur atomic.Pointer[exec.Cmd]
	var recycle atomic.Bool
	// SIGINT (office.Halt for an engine without sb's hook): Ctrl-C to the
	// running CLI, as if typed; the supervisor itself keeps running.
	intr := make(chan os.Signal, 1)
	signal.Notify(intr, syscall.SIGINT)
	go func() {
		for range intr {
			signalCLI(cur.Load(), syscall.SIGINT)
		}
	}()
	usr2 := make(chan os.Signal, 1)
	signal.Notify(usr2, syscall.SIGUSR2)
	go func() {
		for range usr2 {
			if p := cur.Load(); p != nil {
				recycle.Store(true)
				signalCLI(p, syscall.SIGTERM)
			}
		}
	}()
	usr1 := make(chan os.Signal, 1)
	signal.Notify(usr1, syscall.SIGUSR1)
	go func() {
		for range usr1 {
			buf := make([]byte, 1<<20)
			_ = os.WriteFile(pidFile+".stack", buf[:runtime.Stack(buf, true)], 0o644)
		}
	}()
	c := herdr.New()
	self := newSelfBin()
	reexec := os.Getenv("SB_REEXEC") == "1"
	os.Unsetenv("SB_REEXEC")
	// Started by sb (a hire, a restart, a message) or in an office the human
	// opened in this herdr server: go. Otherwise herdr's session restore
	// brought the pane back: nothing starts until the human says so. A
	// supervisor that replaced itself with a new sb goes on.
	if !reexec && !office.TakeGo(c, h, name) && !office.IsActive(c, h) {
		if !waitForHuman(c, h, name, tty) {
			return nil
		}
	}
	// Mail or a chat turn held back while the human was writing on the
	// agent's prompt line goes in once the line is free.
	go func() {
		for range time.Tick(office.DraftPoll()) {
			if office.DraftWaiting(h, name) || office.NudgeRetryDue(h, name, time.Now()) {
				_, _ = office.RouteAndWake(c, h)
			}
			// A nudge whose Enter was lost (a CLI still loading): Enter again.
			if office.NudgeCheckDue(h, name, time.Now()) {
				office.CheckNudge(c, h, name, time.Now())
			}
		}
	}()
	// A Docker daemon started after the CLI: its socket was not there to
	// hide (bwrap), and the sandbox would reach it. The CLI starts again,
	// resumed, sandboxed anew; the human is told.
	var wrapNow atomic.Pointer[[]string]
	if runtime.GOOS == "linux" {
		go func() {
			acted := "" // once per set of sockets: a start that could not hide them does not loop
			for range time.Tick(dockerWatchEvery) {
				w, p := wrapNow.Load(), cur.Load()
				if w == nil || p == nil {
					continue
				}
				u := office.UnhiddenDockerSockets(*w)
				if len(u) == 0 || strings.Join(u, "\n") == acted {
					continue
				}
				if wrapNow.CompareAndSwap(w, nil) {
					acted = strings.Join(u, "\n")
					h.Log(map[string]any{"kind": "docker-socket-appeared", "agent": name, "sockets": u})
					toast(c, "sb: "+name+" restarts", "A Docker daemon started after it: restarted (resumed) so its sandbox hides the daemon's socket.")
					recycle.Store(true)
					signalCLI(p, syscall.SIGTERM)
				}
			}
		}()
	}
	// bwrap dies with the thread that started it (--die-with-parent).
	runtime.LockOSThread()
	var exits []time.Time
	var stopProxy func()
	envWarned := false // the unresolved-secret toast, once per supervisor
	defer func() {
		if stopProxy != nil {
			stopProxy()
		}
	}()
	// SSH through the office (cmd_access.go): served while this supervisor runs.
	ssh := &sshRelayServer{h: h, name: name, cli: func() int {
		if p := cur.Load(); p != nil && p.Process != nil {
			return p.Process.Pid
		}
		return 0
	}}
	defer ssh.stop()
	// Git over SSH through the office (cmd_gitssh.go): its gateway, likewise.
	gitgw := &gitSSHServer{h: h, name: name, cli: ssh.cli}
	defer gitgw.stop()
	// Docker through the office (cmd_docker.go): its filtering proxy, likewise.
	dock := &dockerProxyServer{h: h, name: name, cli: ssh.cli}
	defer dock.stop()
	// The AI gateway of its sensitivity zone (cmd_aigw.go), likewise.
	aiGw := &aiGateway{h: h, name: name}
	defer aiGw.stop()
	started := reexec
	defer office.ClearCrashed(h, name) // a crash-loop mark ends with its supervisor
	for {
		if office.Stopped(h, name) {
			return nil
		}
		if started && self.changed() {
			// sb was updated: this supervisor is the old code, and what it
			// would prepare (the sandbox, the environment, the engine's
			// folders) too. The new one takes over, same pane, same pid.
			h.Log(map[string]any{"kind": "supervisor-update", "agent": name})
			fmt.Printf("\r\n\x1b[36msb was updated: %s restarts with the new version.\x1b[0m\r\n", name)
			if stopProxy != nil {
				stopProxy()
				stopProxy = nil
			}
			ssh.stop()
			gitgw.stop()
			dock.stop()
			aiGw.stop()
			if err := self.exec(append(os.Environ(), "SB_REEXEC=1")); err != nil {
				fmt.Printf("\r\n\x1b[33msb was updated but this supervisor could not reload (%v): press q, then start %s again to apply it.\x1b[0m\r\n", err, name)
				h.Log(map[string]any{"kind": "supervisor-update-failed", "agent": name, "error": err.Error()})
			}
		}
		spec, err := office.LoadSpec(h, name)
		if err != nil {
			fmt.Printf("\r\nsb: no launch spec for %s (%v). Press a key to close.\r\n", name, err)
			waitKey(tty, 0)
			return err
		}
		// sb opens the pane first and records it after: a spec read before
		// that and saved below would lose it, and nothing finds the agent.
		// (Not the pane id it was started with: the human may have moved it.)
		if p := orDefaultStr(office.SupervisorPane(h, name), os.Getenv("HERDR_PANE_ID")); p != "" {
			spec.Pane = p
		}
		if started && syscall.Access(filepath.Dir(pidFile), 2) == nil {
			if err := spec.Refresh(h); err != nil {
				if errors.Is(err, policy.ErrRefused) {
					// The policy no longer lets it start as it was: no older settings.
					fmt.Printf("\r\n\x1b[31m%v\x1b[0m\r\nNot started. Press a key to close.\r\n", err)
					h.Log(map[string]any{"kind": "policy-refused-start", "agent": name})
					waitKey(tty, 0)
					return err
				}
				fmt.Printf("\r\n\x1b[33msb: kept %s's last settings: %v\x1b[0m\r\n", name, err)
				h.Log(map[string]any{"kind": "refresh-failed", "agent": name, "error": err.Error()})
			}
		}
		if spec.MissingWrap() && syscall.Access(filepath.Dir(pidFile), 2) == nil {
			// (An older sb ran this supervisor inside the sandbox: there the
			// launch folder is read-only, and it goes on as before.)
			fmt.Printf("\r\nsb: %s was prepared by an older sb, without its sandbox in the launch spec: not started. Run: sb restart %s\r\nPress a key to close.\r\n", name, name)
			waitKey(tty, 0)
			return errors.New("launch spec without a sandbox")
		}
		if spec.Kind == "claude" && spec.SessionID != "" && (started || spec.ResumeFirst) {
			// Resumed under another account, Claude Code copied the session
			// to a new id: go on with the copy, not the old one again.
			if id := office.FollowClaudeForks(office.ClaudeProjects(), spec.SessionID); id != spec.SessionID {
				h.Log(map[string]any{"kind": "session-fork-followed", "agent": name, "from": spec.SessionID, "to": id})
				spec.SessionID = id
				_ = office.SaveSpec(h, spec)
			}
		}
		argv, note := spec.ArgvNote(started || spec.ResumeFirst, office.ClaudeTranscriptExists)
		if note != "" {
			fmt.Printf("\r\n\x1b[33msb: %s\x1b[0m\r\n", note)
		}
		if r := (started || spec.ResumeFirst) && note == ""; r != spec.Resumed {
			spec.Resumed = r
			_ = office.SaveSpec(h, spec)
		}
		if _, err := exec.LookPath(argv[0]); err != nil {
			fmt.Printf("\r\nsb: cannot start %s: %v\r\nPress a key to close.\r\n", argv[0], err)
			waitKey(tty, 0)
			return err
		}
		if !office.SetupDone(h, name) {
			// A new worktree: its setup (dependencies, a build) first, in the
			// agent's sandbox; a failure is shown, the agent starts anyway.
			fmt.Printf("\r\n\x1b[36msb: running %s's worktree setup…\x1b[0m\r\n", name)
			if note, err := office.RunWorktreeHook(h, name, "setup", false); err != nil {
				fmt.Printf("\r\n\x1b[33msb: worktree setup failed: %v\x1b[0m\r\n", err)
			} else if note != "" {
				fmt.Printf("\r\nsb: %s\r\n", note)
			}
		}
		if argv = spec.Command(argv, sbBin()); len(spec.Wrap) > 0 && stopProxy == nil {
			if stopProxy, err = herdr.ServeProxy(c, office.HerdrProxySocket(h, name), os.Getenv("HERDR_PANE_ID"),
				map[string]func(){wakeGatewayCall: func() { office.GatewayStarter(h, sbBin()) }}); err != nil {
				h.Log(map[string]any{"kind": "herdr-proxy-failed", "agent": name, "error": err.Error()})
			}
		}
		cmd := exec.Command(argv[0], argv[1:]...)
		cmd.Dir = spec.Cwd
		// Not the human's whole shell (cleanenv.go): the system, its engine's
		// login, and what follows.
		cmd.Env = office.CleanEnv(os.Environ(), spec.Kind)
		// Links as terminal hyperlinks (OSC 8): herdr hands a Ctrl+click on
		// one to sb's link handler. A plain URL the outer terminal (Windows
		// Terminal) takes for itself and gives the browser.
		cmd.Env = append(cmd.Env, "FORCE_HYPERLINK=1")
		// The office's CA bundle (ca.go): Node, Python, curl, git and Go
		// trust it; the office's own variables below may still override.
		cmd.Env = append(cmd.Env, office.CAEnv(h)...)
		for k, v := range spec.Env {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
		// The office's variables and the provider keys (env.go): only
		// here, in the CLI's environment, never in a file of the hive.
		var unresolved []string
		for k, v := range office.AgentEnv(h, name, spec.Kind, spec.Opts.Model) {
			if r, err := connect.Resolve(v); err == nil {
				cmd.Env = append(cmd.Env, k+"="+r)
			} else {
				h.Log(map[string]any{"kind": "env-unresolved", "agent": name, "var": k})
				unresolved = append(unresolved, k)
			}
		}
		if pane, title, body := secretWarning(name, unresolved); pane != "" {
			// Said where the human looks: this pane, and once a toast.
			fmt.Print(pane)
			if !envWarned {
				envWarned = true
				toast(c, title, body)
			}
		}
		// Its worktree's ports and name (wtsetup.go): parallel dev servers
		// never collide.
		for k, v := range office.WorktreeEnv(h, name) {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
		if len(spec.Wrap) > 0 {
			cmd.Env = append(cmd.Env, "HERDR_SOCKET_PATH="+office.HerdrProxySocket(h, name))
		}
		// Git over SSH: git's ssh is `sb git-ssh`, and the agent never gets
		// an ssh-agent, not even the raw relay.
		if spec.Opts.GitSSH {
			cmd.Env = office.WithoutSSHAgent(cmd.Env)
			if sock := gitgw.ensure(true, spec.Cwd); sock != "" {
				shim := office.GitSSHShimDir(h, name)
				if err := office.GitSSHShim(sbBin(), shim, sock); err != nil {
					h.Log(map[string]any{"kind": "git-ssh-shim-failed", "agent": name, "error": err.Error()})
					shim = ""
				}
				cmd.Env = office.GitSSHEnv(cmd.Env, sbBin(), sock, shim)
			}
		} else {
			gitgw.stop()
			if sock := ssh.ensure(spec.Opts.SSH); sock != "" {
				cmd.Env = append(cmd.Env, "SSH_AUTH_SOCK="+sock)
			}
		}
		if sock := dock.ensure(spec.Opts.Docker); sock != "" {
			cmd.Env = append(cmd.Env, dockerEnv(h, name, sock)...)
		}
		// Sensitivity zone: its model traffic goes through the gateway or the
		// agent does not start.
		gwEnv, gerr := startGateway(aiGw, spec)
		if gerr != nil {
			fmt.Printf("\r\n\x1b[31m%s needs the AI gateway of its sensitivity zone and it cannot run: %v\x1b[0m\r\nNot started. Press a key to close.\r\n", name, gerr)
			h.Log(map[string]any{"kind": "ai-gateway-failed", "agent": name, "error": gerr.Error()})
			waitKey(tty, 0)
			return gerr
		}
		cmd.Env = append(cmd.Env, gwEnv...)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		if tty {
			// The CLI is the terminal's foreground job, as under a shell:
			// herdr recognises it, and Ctrl-C reaches it, not us.
			cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Foreground: true, Ctty: 0}
		}
		wrapNow.Store(nil)
		if len(spec.Wrap) > 0 && spec.Wrap[0] == "bwrap" {
			w := spec.Wrap
			wrapNow.Store(&w)
		}
		runErr := cmd.Start()
		if runErr == nil && started {
			// Started again (r, an sb update's reload, a crash): a nudge
			// written before this CLI was ready went nowhere, even one from
			// an older supervisor that does not wait. Its unread mail is
			// announced again once it settles.
			office.Restarted(h, name)
		}
		if runErr == nil {
			cur.Store(cmd)
			runErr = cmd.Wait()
			cur.Store(nil)
		}
		if tty {
			_ = unix.IoctlSetPointerInt(0, unix.TIOCSPGRP, unix.Getpgrp())
		}
		var exitErr *exec.ExitError
		if runErr != nil && !errors.As(runErr, &exitErr) {
			fmt.Printf("\r\nsb: cannot start %s: %v\r\nPress a key to close.\r\n", argv[0], runErr)
			waitKey(tty, 0)
			return runErr
		}
		started = true
		if office.Stopped(h, name) {
			return nil
		}
		if recycle.Swap(false) {
			fmt.Printf("\r\n\x1b[33m%s restarting (resumed)\x1b[0m\r\n", name)
			continue
		}
		now := time.Now()
		exits = recentExits(append(exits, now), now)
		if len(exits) > maxRestarts {
			fmt.Printf("\r\n\x1b[33m%s exited %d times in %s.\x1b[0m Enter: start it again (resumed) · q: really quit (a message to it also starts it)\r\n", name, len(exits), restartWindow)
			if !tty {
				return nil
			}
			// The dashboard and the sidebar show it as crashed, and a toast
			// says so: nobody watches this pane.
			office.MarkCrashed(h, name, len(exits))
			office.NotifyCrashed(c, h, name, len(exits), restartWindow)
			_, _ = office.RouteAndWake(c, h)
			for {
				// A message, r in Office: manage or sb restart (a start
				// token) counts as Enter: the human asked for it.
				if office.TakeGo(c, h, name) {
					exits = nil
					office.ClearCrashed(h, name)
					break
				}
				k := waitKey(tty, time.Second)
				if k == '\r' || k == '\n' {
					exits = nil
					office.ClearCrashed(h, name)
					break
				}
				if k == 'q' || k == 3 || k == 4 {
					return nil
				}
				if office.Stopped(h, name) {
					return nil
				}
			}
			continue
		}
		fmt.Printf("\r\n\x1b[33m%s exited — resuming in %s.\x1b[0m Press q or Ctrl-C to really quit (it goes offline; a message to it starts it again).\r\n", name, resumeDelay)
		if k := waitKey(tty, resumeDelay); k == 'q' || k == 3 {
			return nil
		}
		// It starts again anyway: a start token a racing message wrote is spent.
		_ = office.TakeGo(c, h, name)
	}
}

// secretWarning is what the pane and the toast say when variables of the
// agent's environment could not be resolved ("" when none).
func secretWarning(name string, vars []string) (pane, title, body string) {
	if len(vars) == 0 {
		return "", "", ""
	}
	vs := append([]string(nil), vars...)
	sort.Strings(vs)
	list := strings.Join(vs, ", ")
	pane = "\r\n\x1b[33msb: " + name + " starts without " + list + ": the secret could not be read (vault locked, or the secret was removed). Fix it in Office: manage (Setup or Secrets), then r restarts it.\x1b[0m\r\n"
	return pane, name + ": secret not available", list + " could not be read: it starts without. Check the office's secrets, then restart it."
}

// dockerWatchEvery: how often a supervisor looks for a Docker daemon
// started after its CLI.
const dockerWatchEvery = 3 * time.Second

// signalCLI signals the running CLI's process group. Inside a sandbox the
// CLI is bwrap's child, in its own group (cmdForeground): bwrap itself
// must not get the signal, or it would take the CLI down with it.
func signalCLI(cmd *exec.Cmd, sig syscall.Signal) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	pid := cmd.Process.Pid
	if filepath.Base(cmd.Path) == "bwrap" {
		if kid := childLeader(pid); kid > 0 {
			pid = kid
		}
	}
	if syscall.Kill(-pid, sig) != nil {
		_ = syscall.Kill(pid, sig)
	}
}

// childLeader is the child of pid that leads its own process group, or 0.
func childLeader(pid int) int {
	ps, err := procinfo.All()
	if err != nil {
		return 0
	}
	return procinfo.Leader(ps, pid)
}

// cmdForeground makes this process the leader of its own group and the
// terminal's foreground job, then becomes the command.
func cmdForeground(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: sb foreground <command> [args]")
	}
	bin, err := exec.LookPath(args[0])
	if err != nil {
		return err
	}
	signal.Ignore(syscall.SIGTTOU, syscall.SIGTTIN)
	if syscall.Setpgid(0, 0) == nil && term.IsTerminal(0) {
		_ = unix.IoctlSetPointerInt(0, unix.TIOCSPGRP, os.Getpid())
	}
	return syscall.Exec(bin, args, os.Environ())
}

// waitForHuman is a restored pane's idle screen: one line, then wait for
// Enter (start, resumed), q / Ctrl-C (close the pane), or sb starting it
// (a message, Office: open, r in Office: manage). false: do not start.
func waitForHuman(c *herdr.Client, h *hive.Hive, name string, tty bool) bool {
	fmt.Printf("\x1b[H\x1b[2J%s · office %s — press Enter to resume, q to close\r\n", name, h.Name())
	for {
		if office.Stopped(h, name) {
			return false
		}
		if office.TakeGo(c, h, name) || office.IsActive(c, h) {
			return true
		}
		if !tty {
			time.Sleep(time.Second)
			continue
		}
		switch waitKey(tty, time.Second) {
		case '\r', '\n':
			office.Activate(c, h) // other open offices keep running
			return true
		case 'q', 3, 4:
			return false
		}
	}
}

// recentExits keeps the exits inside the restart window.
func recentExits(exits []time.Time, now time.Time) []time.Time {
	var out []time.Time
	for _, t := range exits {
		if now.Sub(t) <= restartWindow {
			out = append(out, t)
		}
	}
	return out
}

// waitKey reads one key in raw mode; 0 on timeout (timeout 0: wait forever)
// or without a terminal.
func waitKey(tty bool, timeout time.Duration) byte {
	if !tty {
		if timeout > 0 {
			time.Sleep(timeout)
		}
		return 0
	}
	old, err := term.MakeRaw(0)
	if err != nil {
		return 0
	}
	defer term.Restore(0, old)
	ms := -1
	if timeout > 0 {
		ms = int(timeout / time.Millisecond)
	}
	fds := []unix.PollFd{{Fd: 0, Events: unix.POLLIN}}
	n, err := unix.Poll(fds, ms)
	if err != nil || n == 0 {
		return 0
	}
	var b [1]byte
	if k, _ := os.Stdin.Read(b[:]); k == 1 {
		return b[0]
	}
	return 0
}

func cmdRestart(args []string) error {
	force := len(args) == 2 && args[1] == "--force"
	if force {
		args = args[:1]
	}
	if len(args) != 1 || strings.HasPrefix(args[0], "-") {
		return errors.New("usage: sb restart <agent> [--force]")
	}
	c, h, err := openHive()
	if err != nil {
		return err
	}
	msg, err := restartAgent(c, h, args[0], force, "cli")
	if err != nil {
		return err
	}
	fmt.Println(msg)
	return nil
}

// restartAgent restarts name, resumed. A running agent's supervisor ends
// the CLI and starts it again (as r in the dashboard), not mid-turn unless
// forced; an offline one comes back. via goes to the log (cli, action).
func restartAgent(c *herdr.Client, h *hive.Hive, name string, force bool, via string) (string, error) {
	if a, err := office.LiveAgent(c, h, name); err != nil {
		return "", err
	} else if a != nil && office.SupervisorAlive(h, name) {
		if (a.Status == "working" || a.Status == "blocked") && !force {
			return "", fmt.Errorf("%s is %s: a restart now cuts its turn; wait until it is idle, or pass --force", name, a.Status)
		}
		if err := office.Recycle(h, name); err != nil {
			return "", err
		}
		h.Log(map[string]any{"kind": "restart", "agent": name, "via": via, "status": a.Status, "force": force})
		return fmt.Sprintf("%s: pane %s, restarting, resuming its session", name, a.PaneID), nil
	}
	res, err := office.Restart(c, h, name, 60*time.Second)
	if err != nil {
		return "", err
	}
	msg := fmt.Sprintf("%s: pane %s, %s, sandbox %s", res.Name, res.Pane, displayState(res.Status), res.Sandbox)
	if res.Note != "" {
		msg += " (" + res.Note + ")"
	}
	return msg, nil
}
