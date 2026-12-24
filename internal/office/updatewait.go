package office

// What a restart of an agent would lose: a turn under way, commands it left
// running in the background (its tests, a server), the human's unsent text
// on its prompt line, a question that waits for an answer. sb update leaves
// such an agent alone; the human may have it restart as soon as it is free.

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/procinfo"
)

// RestartBlockers says what a restart of name, live as a, would lose. Empty:
// it is free.
func RestartBlockers(c *herdr.Client, h *hive.Hive, name string, a herdr.Agent) []string {
	var out []string
	switch {
	case InDialog(h, name) || a.Status == "blocked":
		out = append(out, "it waits for your answer")
	case a.Status != "idle" && a.Status != "done":
		out = append(out, "it is working")
	}
	jobs := agentShells(h, name)
	for _, j := range jobs {
		if l := JobLabel(j); l == "tests" {
			out = append(out, "runs tests")
		} else {
			out = append(out, "runs in the background: "+l)
		}
	}
	if t := h.LastTurn(name); len(jobs) == 0 && len(out) == 0 && t.Background > 0 && time.Since(t.Ended) < hive.HoldMax {
		out = append(out, strconv.Itoa(t.Background)+" background job(s)")
	}
	if text, err := c.PaneRead(a.PaneID, "visible", "ansi", 60); err == nil {
		if d := PromptDraft(text); d != "" && !hive.IsNudge(d) { // a nudge is sb's: announced again after the restart
			out = append(out, "your unsent text: “"+hive.Clean(cutRunes(d, 40), 60)+"”")
		}
	}
	return out
}

func cutRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

// shellProc is a process as agentShellsIn needs it.
type shellProc struct {
	pid, ppid int
	args      []string
}

var (
	ownCmdRe  = regexp.MustCompile(`\bsb['"]? (hook|statusline)\b`)
	evalRe    = regexp.MustCompile(`(?s)\beval ('(?:[^']|'\\''|'"'"')*'|"(?:[^"\\]|\\.)*")`)
	shellsRun = map[string]bool{"sh": true, "bash": true, "zsh": true, "dash": true, "fish": true, "ksh": true}
)

// agentShells are the commands name's CLI has running now: the shells it
// started (its tool calls), not its MCP servers.
func agentShells(h *hive.Hive, name string) []string {
	b, err := os.ReadFile(PidPath(h, name))
	if err != nil {
		return nil
	}
	f := strings.Fields(string(b))
	if len(f) == 0 {
		return nil
	}
	pid, err := strconv.Atoi(f[0])
	if err != nil {
		return nil
	}
	ps, err := procinfo.All()
	if err != nil {
		return nil
	}
	var in []shellProc
	for _, p := range descendants(ps, pid) {
		args := p.Args
		if len(args) == 0 {
			args, _ = procinfo.Cmdline(p.PID)
		}
		in = append(in, shellProc{p.PID, p.PPID, args})
	}
	return shellCommands(in)
}

// descendants of pid.
func descendants(ps []procinfo.Proc, pid int) []procinfo.Proc {
	kids := map[int][]procinfo.Proc{}
	for _, p := range ps {
		kids[p.PPID] = append(kids[p.PPID], p)
	}
	var out []procinfo.Proc
	seen := map[int]bool{pid: true}
	for todo := []int{pid}; len(todo) > 0; todo = todo[1:] {
		for _, k := range kids[todo[0]] {
			if !seen[k.PID] {
				seen[k.PID] = true
				out, todo = append(out, k), append(todo, k.PID)
			}
		}
	}
	return out
}

// shellCommands picks the shells an engine started itself (`bash -c …`) and
// says what each one runs. A shell under another shell, npm or npx, or the
// sandbox is part of something else.
func shellCommands(ps []shellProc) []string {
	base := func(args []string) string {
		if len(args) == 0 {
			return ""
		}
		first, _, _ := strings.Cut(args[0], " ") // npm names itself "npm exec …" in one word
		return strings.TrimPrefix(filepath.Base(first), "-")
	}
	by := map[int]shellProc{}
	for _, p := range ps {
		by[p.pid] = p
	}
	var out []string
	for _, p := range ps {
		if !shellsRun[base(p.args)] || len(p.args) < 3 {
			continue
		}
		up, ok := by[p.ppid]
		if !ok {
			continue // the supervisor's own
		}
		b, line := base(up.args), strings.Join(up.args, " ")
		if shellsRun[b] || b == "bwrap" || b == "sandbox-exec" || b == "sb" || strings.HasPrefix(b, "npm") || strings.HasPrefix(b, "npx") ||
			strings.Contains(line, "npx-cli") || strings.Contains(line, "npm-cli") || strings.Contains(line, "_npx") {
			continue
		}
		i := slices.IndexFunc(p.args[1:], func(a string) bool {
			return strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") && strings.HasSuffix(a, "c")
		})
		if i < 0 || i+2 >= len(p.args) {
			continue
		}
		cmd := strings.Join(p.args[i+2:], " ")
		if g := evalRe.FindStringSubmatch(cmd); g != nil { // Claude Code: … && eval 'the command' …
			q := g[1]
			cmd = q[1 : len(q)-1]
			cmd = strings.NewReplacer(`'\''`, `'`, `'"'"'`, `'`, `\"`, `"`).Replace(cmd)
		}
		if ownCmdRe.MatchString(cmd) {
			continue // a hook or the status line
		}
		out = append(out, strings.TrimSpace(cmd))
	}
	return out
}

// ---- Restart when free ----

func whenFreePath(h *hive.Hive, name string) string {
	return filepath.Join(launchDir(h), name+".when-free")
}

// WhenFree marks (or unmarks) name to restart once nothing would be lost.
func WhenFree(h *hive.Hive, name string, on bool) error {
	if !on {
		if err := os.Remove(whenFreePath(h, name)); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	if err := os.MkdirAll(launchDir(h), 0o755); err != nil {
		return err
	}
	return hive.WriteAtomic(whenFreePath(h, name), []byte(strconv.Itoa(supervisorPid(h, name))+"\n"))
}

// WhenFreeList is who restarts when free.
func WhenFreeList(h *hive.Hive) []string {
	var out []string
	for _, n := range h.Members() {
		if _, err := os.Stat(whenFreePath(h, n)); err == nil {
			out = append(out, n)
		}
	}
	return out
}

// stillWaits: the supervisor that ran when name was marked still runs
// (Recycle clears the mark of one that only started its CLI again).
func stillWaits(h *hive.Hive, name string) bool {
	b, _ := os.ReadFile(whenFreePath(h, name))
	pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	return pid > 1 && pid == supervisorPid(h, name) && SupervisorAlive(h, name)
}

// ScheduleWhenFree starts the sleeper that restarts them (`sb update
// --watch`); one that runs already goes on.
func ScheduleWhenFree(h *hive.Hive, bin string) {
	if bin == "" || len(WhenFreeList(h)) == 0 {
		return
	}
	cmd := exec.Command(bin, "update", "--watch")
	cmd.Env = append(os.Environ(), "SB_HIVE="+h.Root)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if cmd.Start() == nil {
		_ = cmd.Process.Release()
	}
}

// RunWhenFree is that sleeper: it looks every poll, until nobody waits.
func RunWhenFree(c *herdr.Client, h *hive.Hive, poll, maxLife time.Duration) {
	f, err := os.OpenFile(filepath.Join(h.Root, ".when-free.lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	if syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		return
	}
	free := map[string]bool{}
	for end := time.Now().Add(maxLife); time.Now().Before(end); time.Sleep(poll) {
		names := WhenFreeList(h)
		if len(names) == 0 {
			return
		}
		live, err := LiveAgents(c, h)
		if err != nil {
			continue
		}
		for _, n := range names {
			a, ok := live[n]
			switch {
			case !ok || !stillWaits(h, n): // it is off, or was started anew meanwhile
				_ = WhenFree(h, n, false)
			case len(RestartBlockers(c, h, n, a)) > 0:
				free[n] = false
			case !free[n]:
				free[n] = true // free now; free at the next look too: restart
			default:
				_ = WhenFree(h, n, false)
				if err := updateAgent(c, h, n, a.PaneID); err != nil {
					h.Log(map[string]any{"kind": "update-failed", "agent": n, "error": err.Error()})
					Announce(c, NoticeCrash, n+" did not restart", err.Error())
				}
			}
		}
	}
}
