package office

// Supervised launch: an agent's pane runs `sb run <name>`, never a shell.
// The supervisor starts the CLI as the pane's foreground job and starts it
// again (resuming the session) when it exits by accident, so typing /exit
// or Ctrl-D in an agent's pane does not leave a bare shell behind. The
// launch spec lives in hive/.launch/, outside every agent's writable set:
// a restart runs exactly what sb prepared, never something an agent wrote.

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"scranton-branch-herdr/internal/avatar"
	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/procinfo"
	"scranton-branch-herdr/internal/sandbox"
)

// LaunchSpec is hive/.launch/<name>.json.
type LaunchSpec struct {
	Name        string            `json:"name"`
	Kind        string            `json:"kind"`
	Bin         string            `json:"bin"`
	Args        []string          `json:"args"`
	Wrap        []string          `json:"wrap,omitempty"` // the OS sandbox around the CLI (bwrap … --); empty for claude, which brings its own
	Env         map[string]string `json:"env"`
	Cwd         string            `json:"cwd"`
	Prompt      string            `json:"prompt,omitempty"` // first prompt for CLIs without a system-prompt flag
	SessionID   string            `json:"session_id,omitempty"`
	Continue    bool              `json:"continue,omitempty"`     // legacy agent without a session id: claude --continue
	Resumed     bool              `json:"resumed,omitempty"`      // the supervisor's last start resumed a session (no role prompt again)
	ResumeFirst bool              `json:"resume_first,omitempty"` // a restart: the supervisor's first start resumes too
	// Set by an edit (edit.go): start a new session next time, or tell a
	// resumed one its new role prompt.
	Fresh    bool     `json:"fresh,omitempty"`
	Reprompt bool     `json:"reprompt,omitempty"`
	Pane     string   `json:"pane,omitempty"`
	Opts     HireOpts `json:"opts"`
}

// Command is what the supervisor starts: argv itself, or argv inside its
// sandbox. Only the CLI goes in: the supervisor stays outside, where it can
// keep its pid file, take start tokens and write the launch spec. `sb
// foreground` gives the CLI its own process group in there, so Ctrl-C
// never hits the sandbox's own process.
func (s *LaunchSpec) Command(argv []string, sbBin string) []string {
	if len(s.Wrap) == 0 {
		return argv
	}
	return append(append(append([]string{}, s.Wrap...), sbBin, "foreground"), argv...)
}

// MissingWrap: this agent must run in a sandbox sb wraps around it and the
// spec has none (written by an older sb). It must not start as it is.
func (s *LaunchSpec) MissingWrap() bool {
	return s.Kind != "claude" && !s.Opts.Unsafe && len(s.Wrap) == 0
}

// Refresh prepares the agent again for its next start in the same pane
// (its supervisor, between two starts): connectors granted, skills added
// and guard changes since the last start reach it, and the gateway is up.
func (s *LaunchSpec) Refresh(h *hive.Hive) error {
	pr, err := Prepare(h, s.Opts)
	if err != nil {
		return err
	}
	s.Args, s.Wrap, s.Env = pr.Args, pr.Wrap, pr.Env
	if s.Kind != "claude" {
		s.Prompt = pr.Prompt
	}
	return SaveSpec(h, s)
}

// HerdrProxySocket is where name's supervisor serves the sandboxed agent
// its narrow herdr socket (herdr.ServeProxy).
func HerdrProxySocket(h *hive.Hive, name string) string {
	sum := sha256.Sum256([]byte(filepath.Clean(h.Root) + "\x00" + name))
	return filepath.Join(hive.RunDir(), "a"+hex.EncodeToString(sum[:7])+".sock")
}

var uuidRe = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func launchDir(h *hive.Hive) string { return filepath.Join(h.Root, ".launch") }

// SpecPath is where an agent's launch spec is kept.
func SpecPath(h *hive.Hive, name string) string {
	return filepath.Join(launchDir(h), name+".json")
}

// StopPath is the marker that tells a supervisor its agent was fired or
// stopped through sb: exit instead of restarting.
func StopPath(h *hive.Hive, name string) string {
	return filepath.Join(launchDir(h), name+".stop")
}

func LoadSpec(h *hive.Hive, name string) (*LaunchSpec, error) {
	if !hive.NameRe.MatchString(name) {
		return nil, fmt.Errorf("bad agent name %q", name)
	}
	// The supervisor runs this unsandboxed: never through a link, never a
	// file someone else (or anyone else) can write.
	p := SpecPath(h, name)
	b, err := hive.ReadNoFollow(h.Root, p)
	if err != nil {
		return nil, err
	}
	if st, err := os.Lstat(p); err != nil || st.Mode().Perm()&0o022 != 0 || !ownedByMe(st) {
		return nil, fmt.Errorf("launch spec %s is writable by others or not yours: refused", p)
	}
	var s LaunchSpec
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, err
	}
	return &s, nil
}

func SaveSpec(h *hive.Hive, s *LaunchSpec) error {
	if err := hive.SafeDir(h.Root, launchDir(h), true); err != nil {
		return err
	}
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return hive.WriteNoFollow(h.Root, SpecPath(h, s.Name), append(b, '\n'), 0o600)
}

// MarkStopped writes the stop marker (Fire, StopAll).
func MarkStopped(h *hive.Hive, name string) {
	_ = os.MkdirAll(launchDir(h), 0o755)
	_ = os.WriteFile(StopPath(h, name), []byte(time.Now().UTC().Format(time.RFC3339)+"\n"), 0o644)
}

// PidPath holds the pid of the agent's running supervisor (sb run).
func PidPath(h *hive.Hive, name string) string {
	return filepath.Join(launchDir(h), name+".pid")
}

// SupervisorAlive: is a supervisor for name running on this machine? While
// it is, the agent is between two starts, not offline: a restart must wait
// for it instead of opening a second pane on the same session.
// Staleness of a running supervisor after sb was replaced on disk.
const (
	StaleNo     = iota
	StaleAuto   // it reloads itself at the agent's next start
	StaleManual // older than that: the human must q and start it
)

// SupervisorMarker: what a supervisor that reloads itself writes in its
// pid file, after the pid and the pane.
const SupervisorMarker = "self-update"

// SupervisorStale: does name's running supervisor run a replaced sb?
func SupervisorStale(h *hive.Hive, name string) int {
	b, err := os.ReadFile(PidPath(h, name))
	if err != nil {
		return StaleNo
	}
	f := strings.Fields(string(b))
	if len(f) == 0 {
		return StaleNo
	}
	pid, err := strconv.Atoi(f[0])
	if err != nil || pid <= 1 || !procinfo.RanReplaced(pid, selfExe.Path) {
		return StaleNo
	}
	if slices.Contains(f[1:], SupervisorMarker) {
		return StaleAuto
	}
	return StaleManual
}

func SupervisorAlive(h *hive.Hive, name string) bool {
	b, err := os.ReadFile(PidPath(h, name))
	if err != nil {
		return false
	}
	f := strings.Fields(string(b))
	if len(f) == 0 {
		return false
	}
	pid, err := strconv.Atoi(f[0])
	if err != nil || pid <= 1 {
		return false
	}
	if err := syscall.Kill(pid, 0); err != nil && !errors.Is(err, syscall.EPERM) {
		return false
	}
	if args, err := procinfo.Cmdline(pid); err == nil {
		// Pid reuse: the process must still be an sb run for this agent.
		return slices.Contains(args, "run") && slices.Contains(args, name)
	}
	return true
}

// Stopped reports whether sb stopped this agent on purpose.
func Stopped(h *hive.Hive, name string) bool {
	_, err := os.Stat(StopPath(h, name))
	return err == nil
}

// binFor is the executable of a herdr agent kind.
func binFor(kind string) string {
	switch kind {
	case "cursor":
		return "cursor-agent"
	case "claude-code":
		return "claude"
	}
	return kind
}

func newUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	x := hex.EncodeToString(b)
	return x[:8] + "-" + x[8:12] + "-" + x[12:16] + "-" + x[16:20] + "-" + x[20:]
}

// ClaudeTranscriptExists: has Claude Code written this session yet?
// (--resume of a session with no transcript fails, so the first start and
// a start that never got a prompt use --session-id instead.)
func ClaudeTranscriptExists(id string) bool {
	home, _ := os.UserHomeDir()
	m, _ := filepath.Glob(filepath.Join(home, ".claude", "projects", "*", id+".jsonl"))
	return len(m) > 0
}

// Argv is the command the supervisor runs for one start. restart says the
// CLI ran before in this pane (or this agent ran before): resume it.
func (s *LaunchSpec) Argv(restart bool, transcript func(string) bool) []string {
	argv, _ := s.ArgvNote(restart, transcript)
	return argv
}

// resumeFlags: how each engine resumes a session by id on its command
// line (agentProvider.ts resumeFlag). codex resumes with a subcommand;
// qwen, opencode and kimi have no resume on the command line.
var resumeFlags = map[string]string{
	"gemini": "--resume", "grok": "--resume", "copilot": "--resume", "cursor": "--resume",
	"crush": "--session", "agy": "--conversation", "pi": "--session",
}

// ArgvNote is the command line, and on a restart that cannot resume, a
// note for the pane ("starts fresh").
func (s *LaunchSpec) ArgvNote(restart bool, transcript func(string) bool) ([]string, string) {
	argv := append([]string{s.Bin}, s.Args...)
	if s.Kind == "claude" {
		switch {
		case s.SessionID != "" && uuidRe.MatchString(s.SessionID):
			if restart && transcript(s.SessionID) {
				return append(argv, "--resume", s.SessionID), ""
			}
			return append(argv, "--session-id", s.SessionID), ""
		case s.Continue && restart:
			return append(argv, "--continue"), ""
		}
		return argv, ""
	}
	if !restart {
		return argv, ""
	}
	id := s.SessionID
	if id != "" && !sessionIDRe.MatchString(id) {
		id = ""
	}
	switch {
	case s.Kind == "codex":
		// Its own CODEX_HOME (agents/<name>/.codex) holds only its sessions:
		// --last is this agent's latest.
		r := []string{s.Bin, "resume"}
		if id != "" {
			r = append(r, id)
		} else {
			r = append(r, "--last")
		}
		return append(r, s.Args...), ""
	case s.Kind == "gemini" && !cliHas(s.Bin, "--resume"):
		return argv, "this gemini has no --resume: it starts a fresh session"
	case s.Kind == "gemini":
		if id == "" {
			id = "latest"
		}
		return append(argv, "--resume", id), ""
	case s.Kind == "pi" && id == "":
		// herdr reports pi's session as a file, not an id; its own folder
		// (PI_CODING_AGENT_DIR) holds only its sessions: the latest is its.
		return append(argv, "--continue"), ""
	case resumeFlags[s.Kind] != "" && id != "":
		return append(argv, resumeFlags[s.Kind], id), ""
	case resumeFlags[s.Kind] != "":
		return argv, s.Kind + ": no session id known yet, so it starts a fresh session"
	}
	return argv, s.Kind + " cannot resume a session from sb: it starts a fresh one"
}

// sessionIDRe: a session id safe on a command line.
var sessionIDRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)

// recordSession keeps the CLI's own session id (herdr's agent_session) in
// the launch spec of an engine sb does not name the session of, so a
// restart resumes it.
func recordSession(h *hive.Hive, s *LaunchSpec, a herdr.Agent) {
	if s.Kind == "claude" || a.AgentSession == nil || a.AgentSession.Kind != "id" {
		return
	}
	v := a.AgentSession.Value
	if v == "" || v == s.SessionID || !sessionIDRe.MatchString(v) {
		return
	}
	s.SessionID = v
	if SaveSpec(h, s) == nil {
		h.Log(map[string]any{"kind": "session-recorded", "agent": s.Name, "engine": s.Kind})
	}
}

// cwdShared: does another hive agent work in this folder? (claude
// --continue picks the folder's latest session, which could be theirs.)
func cwdShared(h *hive.Hive, name, cwd string) bool {
	for _, n := range h.Members() {
		if n == name {
			continue
		}
		if r, err := h.Role(n); err == nil && r.Cwd == cwd {
			return true
		}
	}
	return false
}

// Claim names the agent herdr detected in a supervised pane after each
// start (herdr clears a name when its agent exits), sets its sidebar
// metadata and, for CLIs without a system-prompt flag, sends the role
// prompt. Run by every router pass and right after a launch.
func Claim(c *herdr.Client, h *hive.Hive) []string {
	agents, err := c.Agents()
	if err != nil {
		return nil
	}
	byPane := map[string]herdr.Agent{}
	named := map[string]bool{}
	for _, a := range agents {
		byPane[a.PaneID] = a
		if a.Name != "" {
			named[a.Name] = true
		}
	}
	var claimed []string
	for _, n := range h.Members() {
		s, err := LoadSpec(h, n)
		if err == nil && s.Pane == "" && SupervisorAlive(h, n) {
			s.Pane = SupervisorPane(h, n)
		}
		if err == nil && s.Pane != "" {
			recordSession(h, s, byPane[s.Pane])
		}
		if err != nil || s.Pane == "" || named[HerdrName(h, n)] {
			continue
		}
		a, ok := byPane[s.Pane]
		if !ok || a.Name != "" {
			continue
		}
		// A new herdr server hands out the same pane ids again: without its
		// supervisor, an agent in that pane is the human's own, not this one.
		if !SupervisorAlive(h, n) {
			continue
		}
		// Its herdr name has the office in front (HerdrName): offices run
		// side by side, and herdr names are unique per server.
		if err := c.Call("agent.rename", map[string]any{"target": s.Pane, "name": HerdrName(h, n)}, nil); err != nil {
			h.Log(map[string]any{"kind": "claim-failed", "agent": n, "pane": s.Pane, "error": err.Error()})
			continue
		}
		av := avatar.For(n, s.Opts.Role, s.Kind, s.Opts.Orchestrator, IconMode(h))
		_ = c.ReportMetadata(s.Pane, map[string]any{
			"display_agent": KeyPrefix(h, n) + av.Prefix() + SidebarName(DisplayName(h, n), s.Opts.Orchestrator),
			"tokens":        map[string]any{"sb_role": ShortRole(s.Opts.Role), "sb_line": orDefault(ShortRole(s.Opts.Role), "agent"), "sb_sandbox": roleSandbox(h, n)},
		})
		if s.Kind != "claude" && s.Prompt != "" && (!s.Resumed || s.Reprompt) {
			// A resumed session already has its role: only a fresh one
			// gets the role prompt.
			if c.AgentPrompt(s.Pane, s.Prompt, 0) == nil && s.Reprompt {
				s.Reprompt = false
				_ = SaveSpec(h, s)
			}
		}
		h.Log(map[string]any{"kind": "claim", "agent": n, "pane": s.Pane})
		claimed = append(claimed, n)
	}
	return claimed
}

func roleSandbox(h *hive.Hive, n string) string {
	if r, err := h.Role(n); err == nil {
		return r.Sandbox
	}
	return ""
}

// waitAgentInPane waits until herdr recognises an agent in pane.
func waitAgentInPane(c *herdr.Client, pane string, timeout time.Duration) *herdr.Agent {
	a, _ := waitStart(c, pane, timeout)
	return a
}

// ErrPaneGone: the pane closed before an agent came up in it (the CLI or
// the sandbox failed at once).
var ErrPaneGone = errors.New("the pane closed before the agent started")

// waitStart waits for an agent in pane; ErrPaneGone as soon as the pane
// is gone, instead of waiting out the timeout.
func waitStart(c *herdr.Client, pane string, timeout time.Duration) (*herdr.Agent, error) {
	deadline := time.Now().Add(timeout)
	missing := 0
	for time.Now().Before(deadline) {
		if as, err := c.Agents(); err == nil {
			for _, a := range as {
				if a.PaneID == pane {
					return &a, nil
				}
			}
		}
		if ps, err := c.Panes(""); err == nil && pane != "" && len(ps) > 0 {
			found := false
			for _, p := range ps {
				if p.PaneID == pane {
					found = true
				}
			}
			if found {
				missing = 0
			} else if missing++; missing >= 2 {
				return nil, ErrPaneGone
			}
		}
		time.Sleep(300 * time.Millisecond)
	}
	return nil, nil
}

// deadPane finds the pane an offline agent left behind: its recorded pane,
// or (agents started before supervision) another one, as long as it still
// has the agent's label and no agent runs there. The id alone is no proof:
// after a herdr restart it may be the human's own shell.
func deadPane(c *herdr.Client, name, recorded string) string {
	panes, err := c.Panes("")
	if err != nil {
		return ""
	}
	for _, p := range panes {
		if p.Agent == "" && recorded != "" && p.PaneID == recorded && p.Label == name {
			return p.PaneID
		}
	}
	for _, p := range panes {
		if p.Agent == "" && p.Label == name {
			return p.PaneID
		}
	}
	return ""
}

// ErrNotMember: the name has no hive folder.
var ErrNotMember = errors.New("not a hive agent")

// Restart brings an offline agent back with the options it was hired with,
// resuming its session (claude). A live agent is left alone; a supervisor
// that is up (between two starts, or waiting on a restored pane) is told
// to go. Otherwise a pane it left behind is closed and a fresh one opens
// with the supervisor as its command.
func Restart(c *herdr.Client, h *hive.Hive, name string, timeout time.Duration) (*Result, error) {
	if !hive.NameRe.MatchString(name) {
		return nil, fmt.Errorf("bad agent name %q", name)
	}
	// One start of an agent at a time: racing callers (a double message,
	// r, sb restart) queue here and then find it running.
	defer h.Lock("start-" + name)()
	r, err := h.Role(name)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, ErrNotMember)
	}
	if a, err := LiveAgent(c, h, name); err != nil {
		return nil, err
	} else if a != nil {
		return &Result{Name: name, Pane: a.PaneID, Status: a.Status, Sandbox: r.Sandbox, Adopted: true, Note: "already running"}, nil
	}
	var o HireOpts
	recorded := ""
	if s, err := LoadSpec(h, name); err == nil {
		o, recorded = s.Opts, s.Pane
	} else {
		// Hired before supervision: rebuild the options from its role.
		o = HireOpts{Name: name, Kind: r.Kind, Role: r.Role, Goal: r.Goal, Cwd: r.Cwd, Orchestrator: r.Orchestrator, Auto: r.Auto, Args: r.Args, Instructions: r.Instructions, Unsafe: r.Sandbox == "none", NoSandbox: r.Sandbox == SandboxOff}
		if r.Orchestrator {
			off := h.Office()
			o.Model = off.Model
		}
	}
	// The office's workspace wins over the one recorded at hire time: after
	// a herdr restart or a re-open the office may live elsewhere, and its
	// agents follow it instead of splitting it across two workspaces.
	if ws := h.Office().Workspace; ws != "" {
		o.Workspace = ws
	}
	o.Timeout = timeout
	if o.SbBin == "" || HireBin != "" {
		o.SbBin = HireBin
	}
	if pane := SupervisorPane(h, name); pane != "" {
		recorded = pane
	}
	if SupervisorAlive(h, name) {
		// Its supervisor is up: between two starts (an /exit a moment ago)
		// or waiting on a restored pane for the human. Let it go and name
		// the agent it starts; never open a second pane on the session.
		// If the supervisor quits meanwhile (q), start it the usual way.
		Activate(c, h)
		_ = WriteGo(c, h, name)
		deadline := time.Now().Add(timeout)
		for time.Now().Before(deadline) && SupervisorAlive(h, name) {
			if a := waitAgentInPane(c, recorded, time.Second); recorded != "" && a != nil {
				Claim(c, h)
				return &Result{Name: name, Pane: recorded, Status: a.Status, Sandbox: r.Sandbox, Adopted: true, Note: "its supervisor started it"}, nil
			}
		}
		if SupervisorAlive(h, name) {
			return nil, fmt.Errorf("%s: its supervisor (pane %s) is running but no agent came up", name, recorded)
		}
		_ = os.Remove(GoPath(h, name))
		if a, _ := LiveAgent(c, h, name); a != nil {
			return &Result{Name: name, Pane: a.PaneID, Status: a.Status, Sandbox: r.Sandbox, Adopted: true, Note: "already running"}, nil
		}
	}
	// A pane it left behind (an old-style agent's bare shell) is closed: a
	// fresh pane runs the supervisor as its command, so nothing is ever
	// typed into a shell.
	if p := deadPane(c, name, recorded); p != "" {
		_ = c.PaneClose(p)
	}
	res, err := launch(c, h, o, true)
	if err == nil {
		// A nudge it was given before went nowhere if the restart cut its
		// turn: its unread mail is announced again once it has settled.
		Restarted(h, name)
	}
	return res, err
}

// launch prepares the agent's folder and starts its supervisor as the
// command of a new pane (a new tab in the office's workspace).
func launch(c *herdr.Client, h *hive.Hive, o HireOpts, resume bool) (*Result, error) {
	o.Cwd = AgentCwd(h, o)
	if o.Cwd == h.AgentDir(o.Name) {
		_ = os.MkdirAll(o.Cwd, 0o755)
	}
	pr, err := Prepare(h, o)
	if err != nil {
		return nil, err
	}
	h.Log(map[string]any{"kind": map[bool]string{true: "restart", false: "hire"}[resume], "agent": o.Name, "engine": o.Kind, "sandbox": pr.Mode, "cwd": pr.Cwd, "orchestrator": o.Orchestrator})
	if o.Orchestrator {
		_ = h.UpdateOffice(func(off *hive.Office) {
			off.Orchestrator, off.AllowUnsandboxed, off.Model, off.Auto = o.Name, o.Unsafe, o.Model, o.Auto
		})
	}
	spec := &LaunchSpec{Name: o.Name, Kind: o.Kind, Bin: binFor(o.Kind), Args: pr.Args, Wrap: pr.Wrap, Env: pr.Env, Cwd: pr.Cwd, Opts: o}
	spec.Opts.Timeout = 0
	prev, prevErr := LoadSpec(h, o.Name)
	if prevErr == nil {
		if prev.Fresh {
			resume = false
		}
		spec.Reprompt = prev.Reprompt && resume
	}
	spec.ResumeFirst = resume
	if o.Kind != "claude" {
		spec.Prompt = pr.Prompt
	}
	if o.Kind != "claude" && resume && prevErr == nil && prev.Kind == o.Kind && (prev.Cwd == "" || prev.Cwd == pr.Cwd) {
		spec.SessionID = prev.SessionID // the CLI's own id, recorded from herdr
	}
	if o.Kind == "claude" {
		// A Claude session belongs to its folder: a different folder than
		// last time (god moved off $HOME) starts a fresh session.
		sameCwd := prevErr == nil && (prev.Cwd == "" || prev.Cwd == pr.Cwd)
		switch {
		case resume && sameCwd && prev.SessionID != "":
			spec.SessionID = prev.SessionID
		case resume && sameCwd && prev.Continue:
			spec.Continue = true
		case resume && prevErr != nil && legacyCwd(h, o.Name) == pr.Cwd && !cwdShared(h, o.Name, pr.Cwd):
			// Legacy agent: no session id on record. --continue resumes the
			// folder's latest session, unless another agent shares the folder.
			spec.Continue = true
		default:
			spec.SessionID = newUUID()
		}
		if strings.HasPrefix(pr.Cwd, h.Root+string(filepath.Separator)) {
			// A folder sb owns (the agent's hive folder): accept Claude's
			// trust dialog for it, so a start never blocks on it.
			if err := TrustClaudeFolder(h, pr.Cwd); err != nil {
				h.Log(map[string]any{"kind": "trust-failed", "agent": o.Name, "error": err.Error()})
			}
		}
	}
	_ = os.Remove(StopPath(h, o.Name))
	if IsActive(c, h) {
		// Already open: an agent starting (mail, a restart) does not make
		// it the office of every command that says nothing else.
		_ = h.UpdateOffice(func(of *hive.Office) { of.LastUsed = time.Now().UTC().Format(time.RFC3339) })
	} else {
		Activate(c, h)
	}
	if err := WriteGo(c, h, o.Name); err != nil {
		return nil, err
	}
	run := []string{o.SbBin, "run", "--hive", h.Root, o.Name}
	if pr.Mode == "bwrap" && strings.HasPrefix(o.SbBin, "/tmp/") {
		// The sandbox mounts an empty /tmp: sb under /tmp vanishes inside
		// it and the pane dies at once.
		p := o.SbBin
		return nil, fmt.Errorf("%s is under /tmp, which the sandbox hides: install sb elsewhere (sb runs agents from ~/.local/bin/sb when it exists)", p)
	}
	res := &Result{Name: o.Name, Sandbox: pr.Mode}
	ws := officeWorkspace(c, h, o.Workspace)
	if ws == "" {
		var err error
		if ws, err = c.WorkspaceCreate(pr.Cwd, h.Name()); err != nil {
			return nil, err
		}
		BindOffice(c, h, ws)
	} else if old := h.Office().Workspace; old != ws {
		if list, err := c.Workspaces(); err == nil && !slices.Contains(list, old) {
			BindOffice(c, h, ws) // its old workspace died with a herdr restart
		}
	}
	// Save first (the supervisor reads it at once), then record the pane.
	if err := SaveSpec(h, spec); err != nil {
		return nil, err
	}
	pane, err := c.NewTabWithPane(ws, DisplayName(h, o.Name), herdr.LayoutPane{Command: run, Cwd: pr.Cwd, Env: pr.Env, Label: DisplayName(h, o.Name)})
	if err != nil {
		return nil, fmt.Errorf("opening a pane: %w", err)
	}
	if cur, err := LoadSpec(h, o.Name); err == nil {
		spec = cur // its supervisor may have written to it already
	}
	spec.Pane = pane
	if err := SaveSpec(h, spec); err != nil {
		return nil, err
	}
	res.Pane = pane
	timeout := o.Timeout
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	a, werr := waitStart(c, res.Pane, timeout)
	if errors.Is(werr, ErrPaneGone) {
		h.Log(map[string]any{"kind": "start-failed", "agent": o.Name, "pane": res.Pane, "sandbox": pr.Mode})
		reason := ""
		if pr.Mode == "bwrap" || pr.Mode == "claude-native" {
			if err := sandbox.Probe(); err != nil {
				reason = ": " + err.Error()
			}
		}
		return nil, fmt.Errorf("%s did not start: %w (sandbox %s)%s; run `%s` in a shell to see why", o.Name, ErrPaneGone, pr.Mode, reason, strings.Join(run, " "))
	}
	if a != nil {
		// herdr can lose sight of a CLI for a moment while it starts: try
		// until it has its name, or nothing would find it by that name.
		for i := 0; i < 20; i++ {
			Claim(c, h)
			if live, err := LiveAgent(c, h, o.Name); err != nil || live != nil {
				break
			}
			time.Sleep(250 * time.Millisecond)
		}
		res.Status = a.Status
	} else {
		res.Status = "starting"
		res.Note = "herdr has not recognised the agent yet; the router names it when it does"
		h.Log(map[string]any{"kind": "hire-slow", "agent": o.Name, "pane": res.Pane})
	}
	return res, nil
}

func ownedByMe(st os.FileInfo) bool {
	s, ok := st.Sys().(*syscall.Stat_t)
	return !ok || int(s.Uid) == os.Getuid()
}

// Recycle asks an agent's supervisor to end the running CLI and start it
// again at once, resumed: any engine (no /exit typed into it).
func Recycle(h *hive.Hive, name string) error {
	if !SupervisorAlive(h, name) {
		return fmt.Errorf("%s has no running supervisor", name)
	}
	Restarted(h, name) // as Restart: its unread mail is announced again
	b, err := os.ReadFile(PidPath(h, name))
	if err != nil {
		return err
	}
	f := strings.Fields(string(b))
	pid, err := strconv.Atoi(f[0])
	if err != nil {
		return err
	}
	return syscall.Kill(pid, syscall.SIGUSR2)
}
