// Package office starts and stops hive agents in herdr panes: the
// per-agent config (sandbox, guard, hooks, MCP, role prompt), the pane and
// `agent.start`. Scranton Branch's hire.ts / spawnAgentCore / workerLaunch,
// with herdr doing the terminals and the agent lifecycle.
package office

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/policy"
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
	Auto         bool   // claude: --permission-mode bypassPermissions (the sandbox and guard stay)
	Workspace    string
	Unsafe       bool // run without an OS sandbox (explicit opt-out; the guard stays)
	NoSandbox    bool // the human's "run without sandbox" (claude): a free shell; the file fence and control files stay
	Args         []string
	SbBin        string
	Timeout      time.Duration
	Expose       []string // cloud credential sets this agent may read
	Effort       string   // claude, codex: how hard it thinks
	Perm         string   // claude: PermAuto (empty), PermAsk or PermEdits (Auto: asks nothing)
	Blocked      []string // claude: tools it may not use
	Folders      []string // folders it may write in besides Cwd
	Instructions string   // the human's own words, added to the role prompt
	SSH          bool     // SSH through the office (officeaccess.go): its supervisor serves it an ssh-agent relay
	GitSSH       bool     // git over SSH through the office (gitssh.go): `sb git-ssh` is its ssh
	Web          string   // the office web tools: WebDefault (by engine), WebOn or WebOff
	Docker       string   // Docker through the office (dockeraccess.go): DockerOff, DockerRead or DockerManage
	Temp         bool     // a temp (rolemodels.go: the temps' default model and effort)
	Worktree     bool     // work in its own git worktree of Cwd (branch sb/<name>/work)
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
	".codex/config.toml", ".gemini-hive", ".pi-agent/extensions", ".pi-agent/extensions.json", ".pi-agent/mcp.json", ".pi-agent/settings.json", ".pi-agent/models.json", ".pi-agent/trust.json",
	".opencode/plugin", ".opencode/plugins", ".opencode/opencode.json"}

// ControlPatterns: every agent's controls (`*` = any agent), the hive's bin/
// and the project's Claude settings (a settings.local.json there would widen
// the next session's sandbox).
func ControlPatterns(root, cwd string) []string {
	var out []string
	for _, f := range controlFiles {
		out = append(out, filepath.Join(root, "agents", "*", f))
	}
	out = append(out, filepath.Join(root, "bin"), filepath.Join(root, "office.json"),
		// launch specs (run unsandboxed by the supervisor), pending hires,
		// connector secrets.
		filepath.Join(root, ".launch"), filepath.Join(root, ".hires"), filepath.Join(root, "connectors.json"),
		// the human's halt and steer notes.
		filepath.Join(root, "control"))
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
	Policy       map[string]any `json:"policy"`
	Sandboxed    bool           `json:"sandboxed"`
	Sandbox      string         `json:"sandbox"`
	AgentsDir    string         `json:"agentsDir"`
	Self         string         `json:"self"`
	HiveRoot     string         `json:"hiveRoot,omitempty"`
	HiveWritable []string       `json:"hiveWritable,omitempty"`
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
	if err := sandbox.Probe(); err != nil {
		return "", fmt.Errorf("%w for a %s agent: %v", ErrNoSandbox, kind, err)
	}
	if kind == "claude" {
		return "claude-native", nil
	}
	return string(k), nil
}

// SandboxOff is the mode of an agent the human let run without its OS
// sandbox: its shell runs like the human's; the guard still fences its file
// tools and the office's control files.
const SandboxOff = "off"

// ModeFor is SandboxFor, or SandboxOff for the human's "run without sandbox"
// (Claude Code only).
func ModeFor(kind string, unsafe, off bool) (string, error) {
	if off {
		if kind != "claude" {
			return "", fmt.Errorf("only a Claude Code agent can run without its sandbox (this one is %s)", kind)
		}
		return SandboxOff, nil
	}
	return SandboxFor(kind, unsafe)
}

// Hire creates (or re-attaches) one agent. One agent per request: a name
// already live is adopted, never started twice; a slow start is adopted,
// not retried.
func Hire(c *herdr.Client, h *hive.Hive, o HireOpts) (*Result, error) {
	o.Role = hive.Clean(o.Role, 80) // shown in the sidebar and the roster
	if o.Kind == "" {
		o.Kind = "claude"
	}
	if !hive.NameRe.MatchString(o.Name) {
		return nil, fmt.Errorf("agent name %q must match [a-z][a-z0-9_-]{0,31}", o.Name)
	}
	defer h.Lock("start-" + o.Name)()
	if hive.Reserved(o.Name) {
		return nil, fmt.Errorf("%q is a mail address, not an agent name", o.Name)
	}
	if live, err := LiveAgent(c, h, o.Name); live != nil {
		return &Result{Name: o.Name, Pane: live.PaneID, Status: live.Status, Adopted: true, Note: "already running: adopted, not started again"}, nil
	} else if err != nil {
		if _, rerr := h.Role(o.Name); rerr == nil {
			return nil, err
		}
		return nil, fmt.Errorf("a herdr agent named %q already exists and is not a hive agent", HerdrName(h, o.Name))
	}
	// Its supervisor is up (a hire a moment ago, still starting): adopt it,
	// never a second pane on the same agent.
	if _, err := h.Role(o.Name); err == nil && SupervisorAlive(h, o.Name) {
		return &Result{Name: o.Name, Pane: SupervisorPane(h, o.Name), Adopted: true, Note: "already starting: its supervisor is running"}, nil
	}
	// The office's default model and effort for this kind of agent (rolemodels.go).
	applyRoleDefaults(h, &o)
	if o.SbBin == "" {
		o.SbBin = HireBin
	}
	if o.Worktree && !hasWorktreeCwd(h, o) {
		base := o.Cwd
		if base == "" {
			base = h.Office().Project
		}
		wt, made, err := addWorktree(h, o.Name, base)
		if err != nil {
			return nil, err
		}
		o.Cwd = wt
		h.Log(map[string]any{"kind": "worktree", "agent": o.Name, "path": wt})
		res, err := launch(c, h, o, false)
		if err != nil {
			rollbackWorktree(h, o.Name, made) // the original app's rollback on a failed start
		}
		return res, err
	}
	return launch(c, h, o, false)
}

// WriteMCPConfig writes agents/<name>/mcp.json: the sb MCP server plus the
// connectors the agent may use (connectors.go).
func WriteMCPConfig(h *hive.Hive, name, sbBin string, env map[string]string) error {
	servers := map[string]any{
		"sb": map[string]any{"type": "stdio", "command": sbBin, "args": []string{"mcp"}, "env": env},
	}
	for id, s := range ConnectorServers(h, name, sbBin) {
		servers[id] = s
	}
	b, err := json.MarshalIndent(map[string]any{"mcpServers": servers}, "", "  ")
	if err != nil {
		return err
	}
	// 0600: a remote connector's headers may hold its token.
	return hive.WriteNoFollow(h.Root, filepath.Join(h.AgentDir(name), "mcp.json"), append(b, '\n'), 0o600)
}

func displayName(name, role string, god bool) string {
	if god {
		return name + " · orchestrator"
	}
	if role == "" {
		return name
	}
	return hive.Clean(name+" · "+role, 60) // cut by characters, never inside one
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

// toolState: what a CLI must write under $HOME to work at all (its login,
// sessions and history), never its whole config folder: its config and
// hook files stay read-only (an agent could otherwise widen its next
// session), and ~/.cache is not opened by default.
type toolState struct {
	Dirs     []string // writable folders (made on the host if missing)
	Files    []string // writable single files (bound only if they exist)
	Controls []string // read-only, even inside a writable folder
	// Placeholders: controls inside a writable folder made on the host when
	// missing (a folder for a name without an extension, else "{}"), so the
	// read-only bind holds them and the agent cannot create them for the
	// user's own CLI to load outside the sandbox.
	Placeholders []string
}

// makePlaceholders creates the missing ones.
func makePlaceholders(ps []string) {
	for _, p := range ps {
		if _, err := os.Lstat(p); err == nil {
			continue
		}
		if filepath.Ext(p) == "" {
			_ = os.MkdirAll(p, 0o700)
		} else if f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600); err == nil {
			_, _ = f.WriteString("{}\n")
			f.Close()
		}
	}
}

func piControls(j func(p ...string) string) []string {
	var out []string
	for _, n := range []string{"settings.json", "models.json", "mcp.json", "trust.json", "extensions", "bin", "skills"} {
		out = append(out, j(".pi", "agent", n))
	}
	return out
}

func toolStateFor(kind, home string) toolState {
	j := func(p ...string) string { return filepath.Join(append([]string{home}, p...)...) }
	switch kind {
	case "codex":
		return toolState{
			Dirs:     []string{j(".codex", "sessions"), j(".codex", "archived_sessions"), j(".codex", "log")},
			Files:    []string{j(".codex", "auth.json"), j(".codex", "history.jsonl")},
			Controls: []string{j(".codex", "config.toml"), j(".codex", "hooks.json"), j(".codex", "AGENTS.md")},
		}
	case "gemini":
		return toolState{
			Dirs:     []string{j(".gemini", "tmp"), j(".gemini", "history")},
			Files:    []string{j(".gemini", "oauth_creds.json"), j(".gemini", "google_accounts.json"), j(".gemini", "installation_id"), j(".gemini", "user_id")},
			Controls: []string{j(".gemini", "settings.json"), j(".gemini", "GEMINI.md"), j(".gemini", "extensions")},
		}
	case "agy":
		return toolState{
			Dirs:     []string{j(".gemini", "antigravity-cli"), j(".cache", "antigravity")},
			Controls: []string{j(".gemini", "settings.json")},
		}
	case "pi":
		return toolState{
			// pi locks a file with a <file>.lock folder beside it and keeps
			// models-store.json there: its folder is writable; what pi runs
			// or trusts outside the sandbox stays read-only.
			Dirs:         []string{j(".pi", "agent")},
			Controls:     piControls(j),
			Placeholders: piControls(j),
		}
	case "opencode":
		return toolState{
			Dirs:     []string{j(".local", "share", "opencode"), j(".local", "state", "opencode"), j(".cache", "opencode")},
			Controls: []string{j(".config", "opencode")},
		}
	}
	return toolState{}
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

func oneLine(s string) string {
	return strings.Join(strings.Fields(strings.ReplaceAll(s, "\n", " — ")), " ")
}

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
	Args              []string
	Wrap              []string // the sandbox around the CLI (empty for claude)
	Env               map[string]string
}

// autoLoaded: what a CLI loads by itself from the agent's folder (its
// settings, hooks, plugins, extensions, MCP config). Wiped on every start.
// .pi-agent is pi's whole home (PI_CODING_AGENT_DIR): only its controls go,
// its sessions/ stay, or --continue never finds the conversation.
var autoLoaded = []string{"settings.json", "mcp.json", "guard.json", "sandbox.sb", "role.json", "identity.md",
	".claude", ".mcp.json", ".codex/config.toml", ".codex/hooks.json", ".codex/AGENTS.md", ".codex/auth.json", ".codex/prompts", ".codex/rules", ".codex/skills", ".codex/plugins", ".gemini", ".gemini-hive",
	".pi-agent/settings.json", ".pi-agent/mcp.json", ".pi-agent/models.json", ".pi-agent/models-store.json", ".pi-agent/auth.json", ".pi-agent/trust.json", ".pi-agent/extensions", ".pi-agent/extensions.json",
	".pi-agent/skills", ".pi-agent/prompts", ".pi-agent/themes", ".pi-agent/AGENTS.md", ".pi-agent/SYSTEM.md", ".pi-agent/APPEND_SYSTEM.md", ".pi-agent/keybindings.json",
	".opencode", "opencode.json", ".cursor"}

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
	// A deliverable folder research/<topic> is created on demand: one level
	// only, with os.Mkdir (no link in between can be followed).
	if filepath.Dir(cwd) == filepath.Join(h.Root, "research") {
		if _, err := os.Lstat(cwd); os.IsNotExist(err) {
			_ = os.Mkdir(cwd, 0o755)
		}
	}
	if st, err := os.Stat(cwd); err != nil || !st.IsDir() {
		return nil, fmt.Errorf("cwd %s is not a folder", cwd)
	}
	if err := CheckCwd(h, cwd, o.Name); err != nil {
		h.Log(map[string]any{"kind": "hire-refused", "agent": o.Name, "reason": "cwd", "cwd": cwd})
		return nil, err
	}
	mode, err := ModeFor(o.Kind, o.Unsafe, o.NoSandbox)
	if err != nil {
		h.Log(map[string]any{"kind": "hire-refused", "agent": o.Name, "reason": "no-sandbox"})
		return nil, err
	}
	// Sensitivity zones (internal/policy): the engine, model, endpoint, sandbox
	// and folders must satisfy the agent's clearance, or it does not start.
	if err := checkPolicyLaunch(h, o, cwd, mode); err != nil {
		h.Log(map[string]any{"kind": "hire-refused", "agent": o.Name, "reason": "policy"})
		return nil, err
	}
	if policy.WebDenied(h, o.Name) {
		o.Web = WebOff
		if o.Kind == "claude" {
			o.Blocked = append(append([]string{}, o.Blocked...), "WebFetch", "WebSearch")
		}
	}
	// Everything the CLI auto-loads from the agent's folder is rewritten
	// from scratch on every start: nothing pre-staged there survives.
	if err := WipeControls(h.AgentDir(o.Name)); err != nil {
		return nil, err
	}
	role := hive.Role{Name: o.Name, Kind: o.Kind, Role: o.Role, Goal: o.Goal, Cwd: cwd, Orchestrator: o.Orchestrator, Sandbox: mode, Auto: o.Auto, Args: o.Args, Instructions: o.Instructions}
	_, known := h.Role(o.Name)
	if err := h.EnsureAgent(role); err != nil {
		return nil, err
	}
	if known != nil {
		if err := seedNewAgentGit(h, o.Name); err != nil {
			return nil, err
		}
	}
	dir := h.AgentDir(o.Name)
	home, _ := os.UserHomeDir()
	tmp := os.TempDir()
	// The OS sandbox is the real barrier (the guard on a shell command is a
	// fence: variables, scripts, archives get past it). So the hive root is
	// NOT writable: only the agent's own folder, research/, and for the
	// orchestrator the board and the task cards. Other agents' folders are
	// never writable.
	extra := extraFolders(h, o)
	writable := uniq(append([]string{cwd, dir, filepath.Join(h.Root, "research")}, extra...))
	// In its own worktree (branch sb/<name>/work): the parts of the repository's
	// git folder a commit there writes; the rest of it stays read-only.
	gitWritable, gitReadOnly := worktreeGitScope(h, o.Name, cwd)
	writable = uniq(append(writable, gitWritable...))
	// What no agent may change: in its folder and in the ones added to it.
	patterns, controls := ControlPatterns(h.Root, cwd), controlsNow(h, cwd, o.Name)
	for _, d := range extra {
		patterns, controls = uniq(append(patterns, ControlPatterns(h.Root, d)...)), uniq(append(controls, controlsNow(h, d, o.Name)...))
	}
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
			"controls":  append(append([]string{}, patterns...), gitReadOnly...),
			"deny":      append([]string{SecretsDir(h)}, policy.DeniedFor(h, o.Name)...),
			"vars":      map[string]string{"TMPDIR": tmp, "TEMP": tmp, "TMP": tmp},
		},
		Sandboxed:    mode != "none",
		Sandbox:      mode,
		AgentsDir:    filepath.Join(h.Root, "agents"),
		Self:         o.Name,
		HiveRoot:     h.Root,
		HiveWritable: append([]string{dir, filepath.Join(h.Root, "research")}, writableFiles...),
	}
	if err := hive.WriteJSONAtomic(filepath.Join(dir, "guard.json"), gf); err != nil {
		return nil, err
	}
	fence := fmt.Sprintf("FOLDERS: you may write only in %s, your hive folder and %s (god also board.md and tasks.json). Reading elsewhere is fine. A tool guard and an OS sandbox (%s) enforce this.", strings.Join(append([]string{cwd}, extra...), ", "), filepath.Join(h.Root, "research"), mode)
	if mode == SandboxOff {
		fence = fmt.Sprintf("FOLDERS: you may write only in %s, your hive folder and %s (god also board.md and tasks.json). Reading elsewhere is fine. The human let your shell run without an OS sandbox: it can reach the whole disk and network, so be careful with it and keep to your folders; a tool guard still fences your file tools and the office's control files.", strings.Join(append([]string{cwd}, extra...), ", "), filepath.Join(h.Root, "research"))
	}
	prompt := oneLine(h.SystemPrompt(role, fence))
	if pb := policy.PromptBlock(h, o.Name); pb != "" {
		prompt = oneLine(prompt + " " + pb)
		policy.NoteStart(h, o.Name, pb)
	}

	env := map[string]string{"SB_AGENT": o.Name, "SB_HIVE": h.Root, "SB_AGENT_DIR": dir, "SB_BIN": o.SbBin}
	// Skills (skills.go): synced on every start, placed per engine.
	sk := syncSkills(h, o.Name)
	skillArgs := placeSkills(h, o.Kind, o.Name, sk, env)
	prompt = oneLine(prompt + skillsPrompt(o.Kind, sk))
	args := append([]string{}, o.Args...)
	wrap := []string{}
	hiddenDirs, hiddenFiles := hiddenHomePaths(home, o.Expose)
	// Connector secrets and the other agents' MCP configs: never readable.
	secrets := SecretsDir(h)
	_ = os.MkdirAll(secrets, 0o700)
	hiddenDirs = append(hiddenDirs, filepath.Dir(secrets)) // every office's, and the provider keys
	hiddenFiles = append(hiddenFiles, legacyConnectorsPath(h))
	// herdr's sockets: whoever reaches one can run anything outside the
	// sandbox. A wrapped agent gets its supervisor's narrow one instead.
	herdrDirs, herdrFiles := herdr.Hidden()
	hiddenDirs = append(hiddenDirs, herdrDirs...)
	hiddenFiles = append(hiddenFiles, herdrFiles...)
	// The Docker daemon's socket is root on the host: hidden from every
	// agent. One switched on gets its supervisor's filtering proxy instead
	// (dockeraccess.go).
	hiddenFiles = append(hiddenFiles, RealDockerSockets()...)
	hiddenDirs = append(hiddenDirs, DockerDesktopWSLDir)
	for _, other := range otherAgentDirs(h, o.Name) {
		hiddenFiles = append(hiddenFiles, filepath.Join(other, "mcp.json"))
	}
	// Mail of a higher zone: the inboxes and outboxes of agents cleared above
	// it, and the human's (mail placeholders are put back there).
	policyDirs := policy.HiddenMailDirs(h, o.Name)
	// Folders, files and deliverables labelled above its clearance.
	for _, d := range policy.DeniedFor(h, o.Name) {
		if st, err := os.Stat(d); err == nil && !st.IsDir() {
			hiddenFiles = append(hiddenFiles, d)
		} else {
			policyDirs = append(policyDirs, d)
		}
	}
	// Claude's denyRead takes them below; a wrapped engine's profile too
	// (Hide), not only its tool guard.
	hiddenDirs = append(hiddenDirs, policyDirs...)

	switch o.Kind {
	case "claude":
		others := otherAgentDirs(h, o.Name)
		if o.SSH || o.GitSSH {
			hiddenFiles = append(hiddenFiles, realSSHAgent()...)
		}
		settings := sandbox.ClaudeSettings(sandbox.ClaudeOpts{
			HookCommand:     shellQuote(o.SbBin) + " hook claude",
			Writable:        append(append([]string{}, writable...), writableFiles...),
			ControlsNow:     append(append(append([]string{}, controls...), others...), gitReadOnly...),
			ControlPatterns: patterns,
			DenyRead:        existing(hiddenDirs),
			DenyReadFiles:   existing(hiddenFiles),
			RequireSandbox:  mode != "none" && mode != SandboxOff,
		})
		if o.SSH && mode != "none" && mode != SandboxOff {
			sandbox.AllowUnixSocket(settings, SSHAgentSocket(h, o.Name), runtime.GOOS == "linux")
		}
		if o.GitSSH && mode != "none" && mode != SandboxOff {
			sandbox.AllowUnixSocket(settings, GitSocket(h, o.Name), runtime.GOOS == "linux")
		}
		if o.Docker != DockerOff && mode != "none" && mode != SandboxOff {
			sandbox.AllowUnixSocket(settings, DockerSocket(h, o.Name), runtime.GOOS == "linux")
		}
		if mode == "none" || mode == SandboxOff {
			settings["sandbox"] = map[string]any{"enabled": false}
		}
		if len(o.Blocked) > 0 {
			blockTools(settings, o.Blocked)
		}
		// The plan's 5-hour and weekly windows reach sb only through the
		// status line's payload (cmd/sb/cmd_statusline.go). Only the
		// agent's settings get it: the human's own statusLine stays theirs.
		settings["statusLine"] = map[string]any{"type": "command", "command": shellQuote(o.SbBin) + " statusline", "padding": 0}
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
		args = append(args, skillArgs...)
		if o.Auto {
			args = append(args, "--permission-mode", "bypassPermissions")
		} else {
			args = append(args, "--permission-mode", orDefault(o.Perm, PermAuto))
		}
		args = append(args, engineArgs(o)...)
	default:
		// Other CLIs: sb has no hook in them yet; the OS sandbox around the
		// whole pane is the fence. The role prompt goes in as their first prompt.
		// sb's hooks, MCP server and connectors for engines that take them.
		extraEnv, lead, err := engineBridge(h, o.Kind, o.Name, o.SbBin, env)
		if err != nil {
			return nil, err
		}
		for k, v := range extraEnv {
			env[k] = v
		}
		if err := writeLocalModel(h, o, env); err != nil { // localmodels.go
			return nil, err
		}
		args = append(append(lead, args...), engineArgs(o)...)
		ts := toolStateFor(o.Kind, home)
		makePlaceholders(ts.Placeholders)
		for _, d := range ts.Dirs {
			_ = os.MkdirAll(d, 0o700) // a bind needs it there; the parent stays read-only
		}
		prof := sandbox.Profile{
			Writable:      append(append([]string{}, writable...), ts.Dirs...),
			WritableFiles: append(append([]string{}, writableFiles...), ts.Files...),
			ReadOnly:      []string{filepath.Join(h.Root, "agents")},
			Controls:      append(append(append([]string{}, controls...), ts.Controls...), gitReadOnly...),
			Home:          home,
			Expose:        o.Expose,
			Hide:          append(append([]string{secrets, DockerDesktopWSLDir}, herdrDirs...), existing(policyDirs)...),
			HideFiles:     existing(append(hiddenFiles, realSSHAgent()...)),
			ReadFiles:     existing([]string{AgentConnectorsPath(h, o.Name), AgentTokenPath(h, o.Name)}),
			DenySockets:   DeniedDockerSockets(),
		}
		// npx and uvx (most stdio connectors) write their caches under the
		// home folder, read-only in here: they get the agent's own. Not the
		// human's caches: a package planted there would run outside.
		for k, sub := range map[string]string{"npm_config_cache": ".npm", "UV_CACHE_DIR": ".uv-cache"} {
			if _, set := env[k]; !set {
				env[k] = filepath.Join(dir, sub)
				_ = os.MkdirAll(env[k], 0o700)
			}
		}
		switch mode {
		case "bwrap":
			wrap = append([]string{"bwrap"}, sandbox.BwrapArgs(prof, sandbox.Exists)...)
			wrap = append(wrap, "--")
		case "seatbelt":
			sbFile := filepath.Join(dir, "sandbox.sb")
			if err := hive.WriteNoFollow(h.Root, sbFile, []byte(sandbox.SeatbeltProfile(prof)), 0o644); err != nil {
				return nil, err
			}
			wrap = []string{"sandbox-exec", "-f", sbFile}
		}
	}
	return &Prepared{Cwd: cwd, Mode: mode, Prompt: prompt, Args: args, Wrap: wrap, Env: env}, nil
}

// CheckCwd refuses a working folder that would widen an agent's sandbox
// over things it must not write: /, the home folder (or a folder above
// it), the hive or a folder above it, and any folder inside the hive but
// the agent's own. Symlinks are resolved first.
func CheckCwd(h *hive.Hive, cwd, self string) error {
	real := func(p string) string {
		p = filepath.Clean(p)
		if r, err := filepath.EvalSymlinks(p); err == nil {
			return r
		}
		return p
	}
	under := func(p, dir string) bool {
		rel, err := filepath.Rel(dir, p)
		return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
	}
	c := real(cwd)
	root := real(h.Root)
	if c == string(filepath.Separator) || filepath.Dir(c) == c {
		return fmt.Errorf("cwd %s: an agent cannot work in the filesystem root", cwd)
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" && under(real(home), c) {
		return fmt.Errorf("cwd %s: an agent cannot work in the home folder or above it; pick a project folder", cwd)
	}
	if under(root, c) {
		return fmt.Errorf("cwd %s: an agent cannot work in the hive folder or above it", cwd)
	}
	// research/ is already writable by every agent (deliverables), so working
	// in it widens nothing; the rest of the hive stays off limits.
	if under(c, root) && !under(c, real(h.AgentDir(self))) && !under(c, real(filepath.Join(h.Root, "research"))) {
		return fmt.Errorf("cwd %s: inside the hive only the agent's own folder and research/<topic>/ are allowed; leave cwd empty to use the agent's own folder", cwd)
	}
	return nil
}
