package office

// Editing an agent after it was hired: role, goal, instructions, engine, model,
// effort, permissions and folders. The change is kept in its launch spec and role.json, and
// reaches the CLI on its next start (a running one is started again).

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
)

// AgentEdit is what the human can change. The name is not here: it is the
// agent's folder, mail address and branch. Blocked and Folders are comma
// separated lists, as typed.
type AgentEdit struct {
	Role, Goal, Instructions string
	Kind, Model, Effort      string
	Perm                     string // PermAsk, PermEdits, PermNever
	Blocked, Folders, Cwd    string
	NoSandbox                bool   // claude: its shell runs without an OS sandbox (the human only)
	Display                  string // the name shown (empty: its name)
	SSH                      bool   // SSH through the office (officeaccess.go)
	GitSSH                   bool   // git over SSH through the office (gitssh.go)
	Web                      string // the office web tools: WebDefault, WebOn, WebOff
	Docker                   string // Docker through the office: DockerOff, DockerRead, DockerManage
}

var modelRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/\[\]-]{0,99}$`)

func isFolder(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

// CleanText is hive.Clean for a text of several lines.
func CleanText(s string, n int) string {
	var out []string
	for _, l := range strings.Split(strings.ReplaceAll(s, "\r", ""), "\n") {
		out = append(out, strings.TrimRight(hive.Clean(l, n), " "))
	}
	r := []rune(strings.TrimSpace(strings.Join(out, "\n")))
	return string(r[:min(len(r), n)])
}

// blockTools adds the human's blocked tools to Claude's settings.
func blockTools(settings map[string]any, tools []string) {
	if p, ok := settings["permissions"].(map[string]any); ok {
		d, _ := p["deny"].([]string)
		p["deny"] = append(append([]string{}, d...), tools...)
	}
}

// agentSpec is name's launch spec, or one rebuilt from its role (an agent
// hired before specs existed).
func agentSpec(h *hive.Hive, name string) (*LaunchSpec, error) {
	r, err := h.Role(name)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, ErrNotMember)
	}
	if s, err := LoadSpec(h, name); err == nil {
		return s, nil
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	o := HireOpts{Name: name, Kind: r.Kind, Role: r.Role, Goal: r.Goal, Cwd: r.Cwd, Orchestrator: r.Orchestrator, Auto: r.Auto, Args: r.Args, Instructions: r.Instructions, Unsafe: r.Sandbox == "none", NoSandbox: r.Sandbox == SandboxOff}
	if r.Orchestrator {
		o.Model = h.Office().Model
	}
	return &LaunchSpec{Name: name, Kind: r.Kind, Bin: binFor(r.Kind), Cwd: r.Cwd, Opts: o}, nil
}

// CurrentEdit is the agent as it is, to edit.
func CurrentEdit(h *hive.Hive, name string) (AgentEdit, error) {
	s, err := agentSpec(h, name)
	if err != nil {
		return AgentEdit{}, err
	}
	o := s.Opts
	e := AgentEdit{Role: o.Role, Goal: o.Goal, Instructions: o.Instructions, Model: o.Model, Effort: o.Effort, Perm: orDefault(o.Perm, PermAuto),
		Kind: orDefault(o.Kind, "claude"), Cwd: orDefault(s.Cwd, o.Cwd), Blocked: strings.Join(o.Blocked, ", "), Folders: strings.Join(o.Folders, ", "), NoSandbox: o.NoSandbox, SSH: o.SSH, GitSSH: o.GitSSH, Web: o.Web, Docker: o.Docker}
	if r, err := h.Role(name); err == nil {
		e.Display = r.Display
	}
	if o.Auto {
		e.Perm = PermNever
	}
	return e, nil
}

// SaveEdit keeps e for name's next start. moved: it needs a new pane (and a
// new session), for another engine or folder.
func SaveEdit(h *hive.Hive, name string, e AgentEdit) (changed, moved bool, err error) {
	defer h.Lock("start-" + name)()
	s, err := agentSpec(h, name)
	if err != nil {
		return false, false, err
	}
	was, _ := CurrentEdit(h, name)
	for _, p := range []*string{&e.Model, &e.Kind, &e.Cwd, &e.Effort, &e.Blocked, &e.Folders} {
		*p = strings.TrimSpace(*p)
	}
	if e.Role != was.Role {
		e.Role = hive.Clean(strings.TrimSpace(e.Role), 80)
	}
	if e.Goal != was.Goal {
		e.Goal = CleanText(e.Goal, 2000)
	}
	if e.Instructions != was.Instructions {
		e.Instructions = CleanText(e.Instructions, 8000)
	}
	if e.Display != was.Display {
		e.Display = hive.Clean(strings.TrimSpace(e.Display), 32)
		if e.Display == name {
			e.Display = ""
		}
		// A new name shown changes no start: saved at once.
		r, err := h.Role(name)
		if err != nil {
			return false, false, err
		}
		r.Display = e.Display
		if err := h.EnsureAgent(*r); err != nil {
			return false, false, err
		}
		h.Log(map[string]any{"kind": "rename", "agent": name, "display": e.Display})
		was.Display = e.Display
	}
	if e.Cwd != was.Cwd {
		if s.Opts.Orchestrator {
			return false, false, fmt.Errorf("the orchestrator works in its own folder; change the office's project instead")
		}
		if e.Cwd, err = filepath.Abs(e.Cwd); err != nil {
			return false, false, err
		}
		if st, err := os.Stat(e.Cwd); err != nil || !st.IsDir() {
			return false, false, fmt.Errorf("%s is not a folder", e.Cwd)
		}
		if err := CheckCwd(h, e.Cwd, name); err != nil {
			return false, false, err
		}
	}
	if e.Kind != was.Kind {
		if !KindRe.MatchString(e.Kind) {
			return false, false, fmt.Errorf("engine %q: use a herdr agent kind (claude, codex, gemini, opencode, pi...)", e.Kind)
		}
		if _, err := exec.LookPath(binFor(e.Kind)); err != nil {
			return false, false, fmt.Errorf("engine %s: %s is not installed", e.Kind, binFor(e.Kind))
		}
		if e.Model == was.Model {
			e.Model = "" // the other engine's
		}
		if !slices.Contains(Efforts(e.Kind), e.Effort) {
			e.Effort = ""
		}
	}
	if e.Effort != "" && e.Effort != was.Effort && !slices.Contains(Efforts(e.Kind), e.Effort) {
		return false, false, fmt.Errorf("effort %q: %s", e.Effort, orDefault(strings.Join(Efforts(e.Kind), ", "), e.Kind+" has none"))
	}
	if e.Web != WebDefault && e.Web != WebOn && e.Web != WebOff {
		return false, false, fmt.Errorf("web tools %q: on, off or empty (by engine)", e.Web)
	}
	if err := CheckDockerMode(e.Docker); err != nil {
		return false, false, err
	}
	e.Perm = orDefault(e.Perm, PermAuto)
	if e.Perm != PermAuto && e.Perm != PermAsk && e.Perm != PermEdits && e.Perm != PermNever {
		return false, false, fmt.Errorf("permissions %q: %s, %s, %s or %s", e.Perm, PermAuto, PermAsk, PermEdits, PermNever)
	}
	blocked, err := ParseTools(e.Blocked)
	if err != nil {
		return false, false, err
	}
	folders := s.Opts.Folders
	if e.Folders != was.Folders {
		if folders, err = ParseFolders(h, name, e.Folders); err != nil {
			return false, false, err
		}
	}
	if e.Model != "" && !TakesModel(e.Kind) {
		return false, false, fmt.Errorf("%s takes its model from its own config, not from sb", e.Kind)
	}
	if e.Model != "" && e.Model != was.Model && !modelRe.MatchString(e.Model) {
		return false, false, fmt.Errorf("model %q: a model name or alias, without spaces", e.Model)
	}
	if e == was {
		return false, false, nil
	}
	mode, err := ModeFor(e.Kind, s.Opts.Unsafe, e.NoSandbox)
	if err != nil {
		return false, false, err
	}
	moved = e.Kind != was.Kind || canonPath(e.Cwd) != canonPath(was.Cwd)
	o := &s.Opts
	o.Role, o.Goal, o.Instructions, o.Model, o.Effort = e.Role, e.Goal, e.Instructions, e.Model, e.Effort
	o.Auto, o.Perm, o.Blocked, o.Folders, o.NoSandbox = e.Perm == PermNever, "", blocked, folders, e.NoSandbox
	o.SSH, o.GitSSH, o.Web, o.Docker = e.SSH, e.GitSSH, e.Web, e.Docker
	if e.Perm == PermEdits || e.Perm == PermAsk {
		o.Perm = e.Perm
	}
	if moved {
		if e.Kind != was.Kind {
			o.Args = nil // the other engine's flags
		}
		o.Kind, o.Cwd, o.Worktree = e.Kind, e.Cwd, false
		s.Fresh = true
	} else if e.Role != was.Role || e.Goal != was.Goal || e.Instructions != was.Instructions {
		s.Reprompt = e.Kind != "claude" // claude takes it as a flag
	}
	r, err := h.Role(name)
	if err != nil {
		return false, false, err
	}
	r.Role, r.Goal, r.Kind, r.Cwd, r.Auto, r.Args, r.Sandbox, r.Instructions = o.Role, o.Goal, e.Kind, e.Cwd, o.Auto, o.Args, mode, o.Instructions
	if err := h.EnsureAgent(*r); err != nil {
		return false, false, err
	}
	if o.Orchestrator {
		_ = h.UpdateOffice(func(off *hive.Office) { off.Model, off.Auto = o.Model, o.Auto })
	}
	if err := SaveSpec(h, s); err != nil {
		return false, false, err
	}
	h.Log(map[string]any{"kind": "edit", "agent": name, "role": o.Role, "engine": e.Kind, "model": o.Model, "effort": o.Effort, "cwd": e.Cwd, "permissions": e.Perm, "blocked": o.Blocked, "folders": o.Folders, "no_sandbox": o.NoSandbox, "ssh": o.SSH, "git_ssh": o.GitSSH, "web": o.Web, "docker": o.Docker})
	return true, moved, nil
}

// Edit saves e and starts a running agent again with it, unless it is in
// the middle of a turn. It says what happened.
func Edit(c *herdr.Client, h *hive.Hive, name string, e AgentEdit) (string, error) {
	shown := DisplayName(h, name)
	changed, moved, err := SaveEdit(h, name, e)
	if err != nil {
		return "", err
	}
	renamed := ""
	if now := DisplayName(h, name); now != shown {
		_, _ = RouteAndWake(c, h) // the sidebar shows it now
		if a, _ := LiveAgent(c, h, name); a != nil && a.TabID != "" {
			_ = c.Call("tab.rename", map[string]any{"tab_id": a.TabID, "label": now}, nil) // and its tab
		}
		renamed = name + " is shown as " + now + ". "
	}
	if !changed {
		if renamed != "" {
			return strings.TrimSpace(renamed), nil
		}
		return name + ": nothing changed", nil
	}
	a, err := LiveAgent(c, h, name)
	switch {
	case err != nil || a == nil:
		return name + " saved: it applies when it starts", nil
	case a.Status != "idle" && a.Status != "done":
		if moved {
			return name + " saved, but it is " + hive.Clean(a.Status, 12) + ": close it with q when it ends, then r starts it with the new engine or folder", nil
		}
		return name + " saved, but it is " + hive.Clean(a.Status, 12) + ": restart it (r) when it ends its turn", nil
	case !moved:
		if err := Recycle(h, name); err != nil {
			return "", fmt.Errorf("%s saved, not restarted: %w", name, err)
		}
		return name + " saved: restarting with it, session resumed", nil
	}
	// Another engine or folder: its pane closes and a new one opens.
	MarkStopped(h, name)
	if err := c.PaneClose(a.PaneID); err != nil {
		_ = os.Remove(StopPath(h, name))
		return "", fmt.Errorf("%s saved, not restarted: %w", name, err)
	}
	for i := 0; i < 40; i++ {
		live, _ := LiveAgent(c, h, name)
		if live == nil && !SupervisorAlive(h, name) {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if _, err := Restart(c, h, name, 60*time.Second); err != nil {
		return "", fmt.Errorf("%s saved, not restarted: %w", name, err)
	}
	return name + " saved: started again in a new session", nil
}
