// Package office starts and stops hive agents in herdr panes: the
// per-agent config (sandbox, guard, hooks, MCP, role prompt), the pane and
// `agent.start`. Scranton Branch's hire.ts / spawnAgentCore / workerLaunch,
// with herdr doing the terminals and the agent lifecycle.
package office

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/sandbox"
)

// HireOpts is one hire request.
type HireOpts struct {
	Name         string
	Kind         string // herdr agent kind (claude, codex, gemini, ...)
	Role         string
	Goal         string
	Cwd          string
	Orchestrator bool
	Model        string // the engine's model id or alias (claude: --model)
	Auto         bool // claude: --permission-mode bypassPermissions (the sandbox and guard stay)
	Workspace    string
	Unsafe       bool // run without an OS sandbox (explicit opt-out; the guard stays)
	Args         []string
	SbBin        string
	Timeout      time.Duration
	Expose       []string // cloud credential sets this agent may read
}

// Result says what happened.
type Result struct {
	Name    string `json:"name"`
	Pane    string `json:"pane_id"`
	Status  string `json:"status"`
	Sandbox string `json:"sandbox"`
	Adopted bool   `json:"adopted,omitempty"`
	Note    string `json:"note,omitempty"`
}

// ErrNoSandbox is returned (fail closed) when no OS sandbox can hold the agent.
var ErrNoSandbox = errors.New("no OS sandbox available")

// controlFiles inside each agent's hive folder: what configures its CLI,
// its hooks and its guard (toolGuard.ts AGENT_CONTROL_FILES + sb's own).
var controlFiles = []string{"settings.json", "mcp.json", "guard.json", "role.json", "identity.md", "sandbox.sb",
	".codex/config.toml", ".gemini-hive", ".pi-agent/extensions", ".pi-agent/extensions.json",
	".opencode/plugin", ".opencode/plugins", ".opencode/opencode.json"}

// ControlPatterns: every agent's controls (`*` = any agent), the hive's bin/
// and the project's Claude settings (a settings.local.json there would widen
// the next session's sandbox).
func ControlPatterns(root, cwd string) []string {
	var out []string
	for _, f := range controlFiles {
		out = append(out, filepath.Join(root, "agents", "*", f))
	}
	out = append(out, filepath.Join(root, "bin"), filepath.Join(root, "office.json"))
	if cwd != "" {
		out = append(out, filepath.Join(cwd, ".claude", "settings.json"), filepath.Join(cwd, ".claude", "settings.local.json"))
	}
	return out
}

// controlsNow: the patterns with `*` spelled out for every agent folder there
// is now (sandbox denyWrite takes real paths only), plus self.
func controlsNow(h *hive.Hive, cwd, self string) []string {
	ids := h.Members()
	if !contains(ids, self) {
		ids = append(ids, self)
	}
	star := string(filepath.Separator) + "*" + string(filepath.Separator)
	var out []string
	for _, p := range ControlPatterns(h.Root, cwd) {
		if strings.Contains(p, star) {
			for _, id := range ids {
				out = append(out, strings.Replace(p, star, string(filepath.Separator)+id+string(filepath.Separator), 1))
			}
		} else {
			out = append(out, p)
		}
	}
	return out
}

func contains(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

// GuardFile is agents/<name>/guard.json: the PreToolUse guard's policy
// (toolGuard.ts GuardPolicy) and what the hook needs around it.
type GuardFile struct {
	Policy    map[string]any `json:"policy"`
	Sandboxed bool           `json:"sandboxed"`
	Sandbox   string         `json:"sandbox"`
	AgentsDir string         `json:"agentsDir"`
	Self      string         `json:"self"`
	HiveRoot     string   `json:"hiveRoot,omitempty"`
	HiveWritable []string `json:"hiveWritable,omitempty"`
}

// SandboxFor decides the OS sandbox of an agent of this kind, or fails
// closed. claude-native: Claude Code's own sandbox (bubblewrap on Linux,
// Seatbelt on macOS); bwrap / seatbelt: sb wraps the pane's shell.
func SandboxFor(kind string, unsafe bool) (string, error) {
	k, _ := sandbox.Available()
	if unsafe {
		return "none", nil
	}
	if k == sandbox.None {
		return "", fmt.Errorf("%w for a %s agent on %s: refusing to start it unsandboxed.\n%s\n(To run it anyway, knowingly without an OS sandbox, pass --unsafe-no-sandbox: the tool guard still applies, but its shell tool is refused.)",
			ErrNoSandbox, kind, runtime.GOOS, sandbox.InstallHint())
	}
	if kind == "claude" {
		return "claude-native", nil
	}
	return string(k), nil
}

// Hire creates (or re-attaches) one agent. One agent per request: a name
// already live is adopted, never started twice; a slow start is adopted,
// not retried.
func Hire(c *herdr.Client, h *hive.Hive, o HireOpts) (*Result, error) {
	if o.Kind == "" {
		o.Kind = "claude"
	}
	if !hive.NameRe.MatchString(o.Name) {
		return nil, fmt.Errorf("agent name %q must match [a-z][a-z0-9_-]{0,31}", o.Name)
	}
	if o.Name == "human" || o.Name == "broadcast" {
		return nil, fmt.Errorf("%q is a mail address, not an agent name", o.Name)
	}
	if live, err := c.AgentGet(o.Name); err == nil && live != nil && live.Name == o.Name {
		if _, rerr := h.Role(o.Name); rerr == nil {
			return &Result{Name: o.Name, Pane: live.PaneID, Status: live.Status, Adopted: true, Note: "already running: adopted, not started again"}, nil
		}
		return nil, fmt.Errorf("a herdr agent named %q already exists and is not a hive agent", o.Name)
	}
	pr, err := Prepare(h, o)
	if err != nil {
		return nil, err
	}
	cwd, mode, args, paneCmd, env, prompt := pr.Cwd, pr.Mode, pr.Args, pr.PaneCmd, pr.Env, pr.Prompt
	h.Log(map[string]any{"kind": "hire", "agent": o.Name, "engine": o.Kind, "sandbox": mode, "cwd": cwd, "orchestrator": o.Orchestrator})
	if o.Orchestrator {
		_ = h.SetOffice(hive.Office{Orchestrator: o.Name, AllowUnsandboxed: o.Unsafe, Model: o.Model, Auto: o.Auto})
	}

	ws := o.Workspace
	if ws == "" {
		ws = os.Getenv("HERDR_WORKSPACE_ID")
	}
	if ws == "" {
		if list, err := c.Workspaces(); err == nil && len(list) > 0 {
			ws = list[0]
		} else if ws, err = c.WorkspaceCreate(cwd, "office"); err != nil {
			return nil, err
		}
	}
	pane, err := c.NewTabWithPane(ws, o.Name, herdr.LayoutPane{Command: paneCmd, Cwd: cwd, Env: env, Label: o.Name})
	if err != nil {
		return nil, fmt.Errorf("opening a pane: %w", err)
	}
	res := &Result{Name: o.Name, Pane: pane, Sandbox: mode}
	timeout := o.Timeout
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	// The pane's shell must be at its prompt before agent.start types into it.
	time.Sleep(300 * time.Millisecond)
	ag, err := c.AgentStart(o.Name, o.Kind, pane, args, timeout)
	if err != nil {
		// A slow or blocked start: adopt what is in the pane, never start a
		// second agent for the same request.
		if a2, gerr := c.AgentGet(o.Name); gerr == nil && a2 != nil {
			res.Status, res.Adopted, res.Note = a2.Status, true, "slow start adopted: "+err.Error()
		} else {
			res.Status, res.Note = "starting", "agent.start did not confirm ("+err.Error()+"); the pane is kept, not retried"
		}
		h.Log(map[string]any{"kind": "hire-slow", "agent": o.Name, "pane": pane, "error": err.Error()})
	} else {
		res.Status = ag.Status
	}
	_ = c.ReportMetadata(pane, map[string]any{
		"display_agent": displayName(o.Name, o.Role, o.Orchestrator),
		"tokens":        map[string]any{"sb_role": orDefault(o.Role, "agent"), "sb_sandbox": mode},
	})
	if o.Kind != "claude" && res.Status != "starting" {
		// Their role prompt and protocol go in as the first prompt.
		_ = c.AgentPrompt(o.Name, prompt, 0)
	}
	return res, nil
}

// WriteMCPConfig writes agents/<name>/mcp.json: the sb MCP server plus the
// connectors the agent may use (connectors.go).
func WriteMCPConfig(h *hive.Hive, name, sbBin string, env map[string]string) error {
	servers := map[string]any{
		"sb": map[string]any{"type": "stdio", "command": sbBin, "args": []string{"mcp"}, "env": env},
	}
	for id, s := range ConnectorServers(h, name) {
		servers[id] = s
	}
	return hive.WriteJSONAtomic(filepath.Join(h.AgentDir(name), "mcp.json"), map[string]any{"mcpServers": servers})
}

func displayName(name, role string, god bool) string {
	if god {
		return name + " · orchestrator"
	}
	if role == "" {
		return name
	}
	d := name + " · " + role
	if len(d) > 60 {
		d = d[:60]
	}
	return d
}

func otherAgentDirs(h *hive.Hive, self string) []string {
	var out []string
	for _, m := range h.Members() {
		if m != self {
			out = append(out, h.AgentDir(m))
		}
	}
	return out
}

// toolStateDirs: what a CLI must write under $HOME to work at all
// (bwrapSandbox.ts cliStateMounts, extended to the kinds herdr knows).
func toolStateDirs(kind, home string) []string {
	j := func(p ...string) string { return filepath.Join(append([]string{home}, p...)...) }
	switch kind {
	case "codex":
		return []string{j(".codex")}
	case "gemini":
		return []string{j(".gemini")}
	case "agy":
		return []string{j(".gemini", "antigravity-cli"), j(".cache", "antigravity")}
	case "pi":
		return []string{j(".pi")}
	case "opencode":
		return []string{j(".local", "share", "opencode"), j(".local", "state", "opencode"), j(".cache", "opencode")}
	}
	return []string{j(".cache")}
}

func hiddenHomePaths(home string, expose []string) (dirs, files []string) {
	ex := map[string]bool{}
	for _, e := range expose {
		ex[e] = true
	}
	for _, d := range sandbox.SecretHomeDirs {
		dirs = append(dirs, filepath.Join(home, d))
	}
	for _, s := range sandbox.CloudCredentials {
		if ex[s.ID] {
			continue
		}
		for _, d := range s.Dirs {
			dirs = append(dirs, filepath.Join(home, d))
		}
		for _, f := range s.Files {
			files = append(files, filepath.Join(home, f))
		}
	}
	return
}

func existing(xs []string) []string {
	var out []string
	for _, x := range xs {
		if sandbox.Exists(x) {
			out = append(out, x)
		}
	}
	return out
}

func uniq(xs []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, x := range xs {
		if x != "" && !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	return out
}

func oneLine(s string) string { return strings.Join(strings.Fields(strings.ReplaceAll(s, "\n", " — ")), " ") }

func orDefault(s, d string) string {
	if strings.TrimSpace(s) == "" {
		return d
	}
	return s
}

func shellQuote(s string) string {
	if s != "" && !strings.ContainsAny(s, " \t'\"$`\\!*?[]{}()<>|&;#~") {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// Prepared is an agent ready to launch: its config is on disk.
type Prepared struct {
	Cwd, Mode, Prompt string
	Args, PaneCmd     []string
	Env               map[string]string
}

// autoLoaded: what a CLI loads by itself from the agent's folder (its
// settings, hooks, plugins, extensions, MCP config). Wiped on every start.
var autoLoaded = []string{"settings.json", "mcp.json", "guard.json", "sandbox.sb", "role.json", "identity.md",
	".claude", ".mcp.json", ".codex", ".gemini", ".gemini-hive", ".pi-agent", ".opencode", "opencode.json", ".cursor"}

// WipeControls removes every auto-loaded config from an agent's folder.
func WipeControls(dir string) error {
	for _, f := range autoLoaded {
		if err := os.RemoveAll(filepath.Join(dir, f)); err != nil {
			return fmt.Errorf("cleaning %s: %w", f, err)
		}
	}
	return nil
}

// Prepare writes one agent's folder and config and computes its launch
// (no herdr call): fail closed without a sandbox, wipe then write.
func Prepare(h *hive.Hive, o HireOpts) (*Prepared, error) {
	if o.Cwd == "" {
		o.Cwd, _ = os.Getwd()
	}
	cwd, err := filepath.Abs(o.Cwd)
	if err != nil {
		return nil, err
	}
	if st, err := os.Stat(cwd); err != nil || !st.IsDir() {
		return nil, fmt.Errorf("cwd %s is not a folder", cwd)
	}
	mode, err := SandboxFor(o.Kind, o.Unsafe)
	if err != nil {
		h.Log(map[string]any{"kind": "hire-refused", "agent": o.Name, "reason": "no-sandbox"})
		return nil, err
	}
	// Everything the CLI auto-loads from the agent's folder is rewritten
	// from scratch on every start: nothing pre-staged there survives.
	if err := WipeControls(h.AgentDir(o.Name)); err != nil {
		return nil, err
	}
	role := hive.Role{Name: o.Name, Kind: o.Kind, Role: o.Role, Goal: o.Goal, Cwd: cwd, Orchestrator: o.Orchestrator, Sandbox: mode, Auto: o.Auto, Args: o.Args}
	if err := h.EnsureAgent(role); err != nil {
		return nil, err
	}
	dir := h.AgentDir(o.Name)
	home, _ := os.UserHomeDir()
	tmp := os.TempDir()
	// The OS sandbox is the real barrier (the guard on a shell command is a
	// fence: variables, scripts, archives get past it). So the hive root is
	// NOT writable: only the agent's own folder, research/, and for the
	// orchestrator the board and the task cards. Other agents' folders are
	// never writable.
	writable := uniq([]string{cwd, dir, filepath.Join(h.Root, "research")})
	var writableFiles []string
	if o.Orchestrator {
		writableFiles = []string{filepath.Join(h.Root, "board.md"), filepath.Join(h.Root, "tasks.json")}
	}
	gf := GuardFile{
		Policy: map[string]any{
			"cwd":       cwd,
			"roots":     uniq(append(append([]string{}, writable...), append(writableFiles, tmp, "/tmp", filepath.Join(home, ".claude", "projects"))...)),
			"git":       true,
			"contained": true,
			"home":      home,
			"controls":  ControlPatterns(h.Root, cwd),
			"vars":      map[string]string{"TMPDIR": tmp, "TEMP": tmp, "TMP": tmp},
		},
		Sandboxed: mode != "none",
		Sandbox:   mode,
		AgentsDir:    filepath.Join(h.Root, "agents"),
		Self:         o.Name,
		HiveRoot:     h.Root,
		HiveWritable: append([]string{dir, filepath.Join(h.Root, "research")}, writableFiles...),
	}
	if err := hive.WriteJSONAtomic(filepath.Join(dir, "guard.json"), gf); err != nil {
		return nil, err
	}
	fence := fmt.Sprintf("FOLDERS: you may write only in %s, your hive folder and %s (god also board.md and tasks.json). Reading elsewhere is fine. A tool guard and an OS sandbox (%s) enforce this.", cwd, filepath.Join(h.Root, "research"), mode)
	prompt := oneLine(h.SystemPrompt(role, fence))

	env := map[string]string{"SB_AGENT": o.Name, "SB_HIVE": h.Root, "SB_AGENT_DIR": dir, "SB_BIN": o.SbBin}
	args := append([]string{}, o.Args...)
	paneCmd := []string{}
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "/bin/bash"
	}
	hiddenDirs, hiddenFiles := hiddenHomePaths(home, o.Expose)

	switch o.Kind {
	case "claude":
		others := otherAgentDirs(h, o.Name)
		settings := sandbox.ClaudeSettings(sandbox.ClaudeOpts{
			HookCommand:     shellQuote(o.SbBin) + " hook claude",
			Writable:        append(append([]string{}, writable...), writableFiles...),
			ControlsNow:     append(controlsNow(h, cwd, o.Name), others...),
			ControlPatterns: ControlPatterns(h.Root, cwd),
			DenyRead:        existing(hiddenDirs),
			DenyReadFiles:   existing(hiddenFiles),
			RequireSandbox:  mode != "none",
		})
		if mode == "none" {
			settings["sandbox"] = map[string]any{"enabled": false}
		}
		if err := hive.WriteJSONAtomic(filepath.Join(dir, "settings.json"), settings); err != nil {
			return nil, err
		}
		if err := WriteMCPConfig(h, o.Name, o.SbBin, env); err != nil {
			return nil, err
		}
		args = append(args, "--settings", filepath.Join(dir, "settings.json"),
			"--mcp-config", filepath.Join(dir, "mcp.json"),
			// Only the user's own settings load besides ours: a project
			// .claude/settings*.json or .mcp.json someone staged is ignored.
			"--setting-sources", "user", "--strict-mcp-config",
			// No --add-dir: Claude asks to trust each one at startup (a
			// dialog that blocks a headless start). settings.json carries
			// them as permissions.additionalDirectories instead.
			"--append-system-prompt", prompt)
		if o.Auto {
			args = append(args, "--permission-mode", "bypassPermissions")
		}
		if o.Model != "" {
			args = append(args, "--model", o.Model)
		}
	default:
		// Other CLIs: sb has no hook in them yet; the OS sandbox around the
		// whole pane is the fence. The role prompt goes in as their first prompt.
		prof := sandbox.Profile{
			Writable:      append(append([]string{}, writable...), toolStateDirs(o.Kind, home)...),
			WritableFiles: writableFiles,
			ReadOnly: []string{filepath.Join(h.Root, "agents")},
			Controls: controlsNow(h, cwd, o.Name),
			Home:     home,
			Expose:   o.Expose,
		}
		switch mode {
		case "bwrap":
			paneCmd = append([]string{"bwrap"}, sandbox.BwrapArgs(prof, sandbox.Exists)...)
			paneCmd = append(paneCmd, "--", shell, "-l")
		case "seatbelt":
			sbFile := filepath.Join(dir, "sandbox.sb")
			if err := os.WriteFile(sbFile, []byte(sandbox.SeatbeltProfile(prof)), 0o644); err != nil {
				return nil, err
			}
			paneCmd = []string{"sandbox-exec", "-f", sbFile, shell, "-l"}
		}
	}
	return &Prepared{Cwd: cwd, Mode: mode, Prompt: prompt, Args: args, PaneCmd: paneCmd, Env: env}, nil
}
