package office

// Editing an agent after it was hired: role, goal, model, engine, folder and
// permission mode. The change is kept in its launch spec and role.json, and
// reaches the CLI on its next start (a running one is started again).

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
)

// AgentEdit is what the human can change. The name is not here: it is the
// agent's folder, mail address and branch.
type AgentEdit struct {
	Role, Goal, Model, Kind, Cwd string
	Auto                         bool
}

var modelRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/\[\]-]{0,99}$`)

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
	o := HireOpts{Name: name, Kind: r.Kind, Role: r.Role, Goal: r.Goal, Cwd: r.Cwd, Orchestrator: r.Orchestrator, Auto: r.Auto, Args: r.Args, Unsafe: r.Sandbox == "none"}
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
	return AgentEdit{Role: o.Role, Goal: o.Goal, Model: o.Model, Kind: orDefault(o.Kind, "claude"), Cwd: orDefault(s.Cwd, o.Cwd), Auto: o.Auto}, nil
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
	e.Model, e.Kind, e.Cwd = strings.TrimSpace(e.Model), strings.TrimSpace(e.Kind), strings.TrimSpace(e.Cwd)
	if e.Role != was.Role {
		e.Role = hive.Clean(strings.TrimSpace(e.Role), 80)
	}
	if e.Goal != was.Goal {
		e.Goal = hive.Clean(strings.TrimSpace(e.Goal), 2000)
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
	}
	if e.Model != "" && e.Model != was.Model && !modelRe.MatchString(e.Model) {
		return false, false, fmt.Errorf("model %q: a model name or alias, without spaces", e.Model)
	}
	if e == was {
		return false, false, nil
	}
	mode, err := SandboxFor(e.Kind, s.Opts.Unsafe)
	if err != nil {
		return false, false, err
	}
	moved = e.Kind != was.Kind || canonPath(e.Cwd) != canonPath(was.Cwd)
	o := &s.Opts
	o.Role, o.Goal, o.Model, o.Auto = e.Role, e.Goal, e.Model, e.Auto
	if moved {
		if e.Kind != was.Kind {
			o.Args = nil // the other engine's flags
		}
		o.Kind, o.Cwd, o.Worktree = e.Kind, e.Cwd, false
		s.Fresh = true
	} else if e.Role != was.Role || e.Goal != was.Goal {
		s.Reprompt = e.Kind != "claude" // claude takes it as a flag
	}
	r, err := h.Role(name)
	if err != nil {
		return false, false, err
	}
	r.Role, r.Goal, r.Kind, r.Cwd, r.Auto, r.Args, r.Sandbox = o.Role, o.Goal, e.Kind, e.Cwd, o.Auto, o.Args, mode
	if err := h.EnsureAgent(*r); err != nil {
		return false, false, err
	}
	if o.Orchestrator {
		_ = h.UpdateOffice(func(off *hive.Office) { off.Model, off.Auto = o.Model, o.Auto })
	}
	if err := SaveSpec(h, s); err != nil {
		return false, false, err
	}
	h.Log(map[string]any{"kind": "edit", "agent": name, "role": o.Role, "engine": e.Kind, "model": o.Model, "cwd": e.Cwd, "auto": o.Auto})
	return true, moved, nil
}

// Edit saves e and starts a running agent again with it, unless it is in
// the middle of a turn. It says what happened.
func Edit(c *herdr.Client, h *hive.Hive, name string, e AgentEdit) (string, error) {
	changed, moved, err := SaveEdit(h, name, e)
	if err != nil {
		return "", err
	}
	if !changed {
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
