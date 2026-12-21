package office

// Offices in the herdr server: which offices are open (hive/offices.go keeps
// the on-disk state), the one-shot start token a supervisor needs before it
// launches its CLI, the folders agents start in, and Claude's trust for the
// folders sb owns.

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
)

// Session is the herdr session a client talks to.
func Session(c *herdr.Client) string { return herdr.SessionName(c.Socket) }

// Activate marks h's office as opened by the human in this herdr server
// (other open offices stay open) and records when it was last used.
func Activate(c *herdr.Client, h *hive.Hive) {
	_ = hive.SetActive(Session(c), h.Name(), c.ServerID())
	_ = h.UpdateOffice(func(o *hive.Office) {
		o.Name = h.Name()
		o.LastUsed = time.Now().UTC().Format(time.RFC3339)
	})
}

// IsActive: is h's office open in this herdr server (one of the open
// offices, not only the last one opened)?
func IsActive(c *herdr.Client, h *hive.Hive) bool {
	return hive.IsOpen(Session(c), h.Name(), c.ServerID())
}

// BindOffice binds a herdr workspace to h's office.
func BindOffice(c *herdr.Client, h *hive.Hive, ws string) {
	if ws == "" {
		return
	}
	_ = hive.BindWorkspace(Session(c), ws, h.Name())
	_ = h.UpdateOffice(func(o *hive.Office) { o.Workspace = ws })
}

// officeWorkspace picks the workspace a new agent pane opens in: the one
// asked for, else the office's own (if herdr still has it and no other open
// office took it). "" when there is none: the hire then creates one named
// after the office. It never falls back to the caller's workspace or to
// "the first one": agents land in the caller's workspace only when the
// human asked for that (open_tabs ask|close|keep passes it as want).
func officeWorkspace(c *herdr.Client, h *hive.Hive, want string) string {
	list, err := c.Workspaces()
	// A workspace remembered from before a herdr restart may be gone: only
	// trust it while herdr still lists it.
	if want != "" && (err != nil || slices.Contains(list, want)) {
		return want
	}
	if ws := h.Office().Workspace; ws != "" && slices.Contains(list, ws) && !otherOfficeIn(c, h, ws) {
		return ws
	}
	return ""
}

// otherOfficeIn: is ws bound to another office open in this herdr server?
func otherOfficeIn(c *herdr.Client, h *hive.Hive, ws string) bool {
	s := Session(c)
	n := hive.OfficeForWorkspace(s, ws)
	return n != "" && n != h.Name() && hive.IsOpen(s, n, c.ServerID())
}

// OpenWorkspace is the workspace h's office opens in. By default (mode
// own) a clean one: the office's own, when herdr still has it, no other open
// office took it and it holds nothing but this office's tabs and idle
// shells; else a new
// workspace named after it. Never the caller's, so the office is clean and
// several can stay open side by side. With mode ask, close or keep the
// human wants it where they are (caller is its workspace, callerPane its pane): the caller's workspace, unless another open
// office lives there (then it is own).
func OpenWorkspace(c *herdr.Client, h *hive.Hive, caller, mode, callerPane string) (string, error) {
	s, srv := Session(c), c.ServerID()
	taken := func(ws string) bool { return otherOfficeIn(c, h, ws) }
	if mode != TabsOwn && mode != "" {
		if caller != "" && !taken(caller) {
			return caller, nil
		}
		if caller == "" && !slices.ContainsFunc(hive.OpenOffices(s, srv), func(n string) bool { return n != h.Name() }) {
			return "", nil // alone: the hire picks the office's own, or makes one
		}
	}
	list, err := c.Workspaces()
	if err != nil {
		return "", err
	}
	if own := h.Office().Workspace; own != "" && slices.Contains(list, own) && !taken(own) {
		// Idle shells do not make it unclean: the workspace's first tab, and
		// the agent panes herdr brings back as plain shells after a restart.
		// Leaving for a new workspace then would split the office, since its
		// agents resume where their panes were.
		if stray, err := StrayTabs(c, own, callerPane, h); err == nil && BusyCount(stray) == 0 {
			return own, nil
		}
	}
	cwd := h.Office().Project
	if st, err := os.Stat(cwd); cwd == "" || err != nil || !st.IsDir() {
		cwd = h.Root
	}
	return c.WorkspaceCreate(cwd, h.Name())
}

// GoPath is the one-shot start token for name's supervisor. sb writes it
// right before it opens (or wakes) the pane; a supervisor that starts
// without it was brought back by herdr's session restore and waits for
// the human instead of launching its CLI.
func GoPath(h *hive.Hive, name string) string {
	return filepath.Join(launchDir(h), name+".go")
}

// WriteGo lets name's supervisor start its CLI (in this herdr server only).
func WriteGo(c *herdr.Client, h *hive.Hive, name string) error {
	if err := os.MkdirAll(launchDir(h), 0o755); err != nil {
		return err
	}
	return hive.WriteAtomic(GoPath(h, name), []byte(c.ServerID()+"\n"))
}

// TakeGo consumes name's start token; true if it was written for this
// herdr server (a token left from an earlier server does not count).
func TakeGo(c *herdr.Client, h *hive.Hive, name string) bool {
	b, err := os.ReadFile(GoPath(h, name))
	if err != nil {
		return false
	}
	_ = os.Remove(GoPath(h, name))
	id := c.ServerID()
	return id != "" && strings.TrimSpace(string(b)) == id
}

// SupervisorPane is the pane the running supervisor of name reported, or "".
func SupervisorPane(h *hive.Hive, name string) string {
	b, err := os.ReadFile(PidPath(h, name))
	if err != nil {
		return ""
	}
	if f := strings.Fields(string(b)); len(f) > 1 && f[1] != "-" && f[1] != SupervisorMarker {
		return f[1]
	}
	return ""
}

// AgentCwd is the folder an agent starts in. The orchestrator works in its
// own hive folder (like the original app's office folder): never $HOME,
// where Claude asks to trust the folder on every start. A worker works in
// the folder asked for, else the office's project; $HOME is never used
// (the project, else the agent's own hive folder).
func AgentCwd(h *hive.Hive, o HireOpts) string {
	own := h.AgentDir(o.Name)
	if o.Orchestrator {
		return own
	}
	home, _ := os.UserHomeDir()
	isHome := func(p string) bool {
		if p == "" || home == "" {
			return p == ""
		}
		a, _ := filepath.Abs(p)
		return filepath.Clean(a) == filepath.Clean(home)
	}
	if !isHome(o.Cwd) {
		return o.Cwd
	}
	if p := h.Office().Project; !isHome(p) {
		return p
	}
	return own
}

// legacyCwd is the folder an agent hired before launch specs worked in.
func legacyCwd(h *hive.Hive, name string) string {
	if r, err := h.Role(name); err == nil {
		return r.Cwd
	}
	return ""
}

// claudeConfigPath is the Claude Code config an agent started from here
// reads: $CLAUDE_CONFIG_DIR/.claude.json, else ~/.claude.json.
func claudeConfigPath() string {
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		return filepath.Join(d, ".claude.json")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".claude.json")
}

// TrustClaudeFolder accepts Claude Code's "do you trust this folder"
// dialog for dir the way Claude stores it
// (projects[<dir>].hasTrustDialogAccepted), atomically. Only folders sb
// owns (inside the hive) are ever marked: the human's own projects and
// $HOME are theirs to accept. No config yet (Claude never ran): nothing to do.
func TrustClaudeFolder(h *hive.Hive, dir string) error {
	dir = filepath.Clean(dir)
	root := filepath.Clean(h.Root)
	if !strings.HasPrefix(dir, root+string(filepath.Separator)) {
		return fmt.Errorf("%s is not a folder sb owns", dir)
	}
	p := claudeConfigPath()
	if r, err := filepath.EvalSymlinks(p); err == nil {
		p = r // a linked config is updated where it lives, the link kept
	}
	// Claude rewrites this file often: re-read and retry when it changed
	// while we were editing it, so no write of its is lost.
	for try := 0; try < 5; try++ {
		done, err := trustOnce(p, dir)
		if done || err != nil {
			return err
		}
		time.Sleep(time.Duration(50*(try+1)) * time.Millisecond)
	}
	return fmt.Errorf("%s keeps changing; trust not recorded", p)
}

// trustOnce: one read-modify-write; false, nil when the file changed
// under it (nothing written).
func trustOnce(p, dir string) (bool, error) {
	st, err := os.Stat(p)
	if err != nil {
		return true, nil
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return false, err
	}
	var cfg map[string]any
	if err := json.Unmarshal(b, &cfg); err != nil {
		return false, fmt.Errorf("%s: %w", p, err)
	}
	projects, _ := cfg["projects"].(map[string]any)
	if projects == nil {
		projects = map[string]any{}
	}
	entry, _ := projects[dir].(map[string]any)
	if entry == nil {
		entry = map[string]any{"allowedTools": []any{}}
	}
	if v, _ := entry["hasTrustDialogAccepted"].(bool); v {
		return true, nil
	}
	entry["hasTrustDialogAccepted"] = true
	projects[dir] = entry
	cfg["projects"] = projects
	out, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return false, err
	}
	tmp := fmt.Sprintf("%s.sb-tmp-%d", p, os.Getpid())
	if err := os.WriteFile(tmp, append(out, '\n'), st.Mode().Perm()); err != nil {
		return false, err
	}
	// Changed since we read it (Claude wrote it meanwhile): start over.
	if now, err := os.Stat(p); err != nil || !now.ModTime().Equal(st.ModTime()) || now.Size() != st.Size() {
		os.Remove(tmp)
		return false, nil
	}
	if err := os.Rename(tmp, p); err != nil {
		os.Remove(tmp)
		return false, err
	}
	return true, nil
}

// CloseOffice stops every agent of h's office (folders, mail and memory
// stay) and marks it closed: nothing of it runs until it is opened again.
// Other open offices keep running. Supervisors waiting on restored panes
// are closed too.
func CloseOffice(c *herdr.Client, h *hive.Hive) ([]string, error) {
	stopped, err := StopAll(c, h)
	if err != nil {
		return nil, err
	}
	panes, _ := c.Panes("")
	for _, n := range h.Members() {
		MarkStopped(h, n)
		_ = os.Remove(GoPath(h, n))
		want := SupervisorPane(h, n)
		if want == "" {
			if s, err := LoadSpec(h, n); err == nil {
				want = s.Pane
			}
		}
		for _, p := range panes {
			// Only a pane that is still this agent's (its label), never a
			// pane id herdr gave to something else after a restart.
			if p.PaneID == want && p.Label == n {
				_ = c.PaneClose(p.PaneID)
			}
		}
	}
	_ = hive.ClearActive(Session(c), h.Name())
	h.Log(map[string]any{"kind": "office-close", "office": h.Name(), "agents": stopped})
	ReportOfficeMeta(c, h) // clients see it closed
	return stopped, nil
}

// LiveOffices are the offices that have an agent running in this herdr
// server, in ListOffices order. It finds offices whose agents were
// started before offices were tracked as open.
func LiveOffices(c *herdr.Client) []string {
	agents, err := c.Agents()
	if err != nil {
		return nil
	}
	var out []string
	for _, off := range hive.ListOffices(Session(c)) {
		h := &hive.Hive{Root: off.Root}
		for _, a := range agents {
			if a.Name != "" && Ours(h, a) {
				out = append(out, off.Name)
				break
			}
		}
	}
	return out
}

// LiveOffice is the first office with an agent running in this herdr
// server, or "".
func LiveOffice(c *herdr.Client) string {
	if l := LiveOffices(c); len(l) > 0 {
		return l[0]
	}
	return ""
}

// RunningOffices are the offices open or with agents running in this
// herdr server, open ones first.
func RunningOffices(c *herdr.Client) []string {
	out := hive.OpenOffices(Session(c), c.ServerID())
	for _, n := range LiveOffices(c) {
		if !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return out
}

// ErrOtherOffice: a herdr agent with this name runs, but it belongs to
// another office (herdr agent names are global to the server).
var ErrOtherOffice = errors.New("an agent with this name runs in another office")

// HerdrName is the herdr agent name of h's agent name (hive.HerdrName):
// "<office>_<name>" outside the default office.
func HerdrName(h *hive.Hive, name string) string { return hive.HerdrName(h.Name(), name) }

// AgentName is the agent of h that a live herdr agent name stands for (its
// HerdrName, or its bare name when it started before offices ran side by
// side), or "". The pane is not checked: Ours does that.
func AgentName(h *hive.Hive, herdrName string) string {
	return hive.AgentFromHerdr(h.Name(), herdrName, func(n string) bool { _, err := h.Role(n); return err == nil }, h.Members)
}

// Ours: is the live herdr agent a this office's agent? Its pane must be
// the one this hive started it in (launch spec or running supervisor).
// An agent with no launch spec (hired before supervision) counts as ours.
func Ours(h *hive.Hive, a herdr.Agent) bool {
	_, ok := Local(h, a)
	return ok
}

// Local is the live herdr agent as h's agent: Name is its name in the
// office (not its herdr name). false when it is not h's.
func Local(h *hive.Hive, a herdr.Agent) (herdr.Agent, bool) {
	n := AgentName(h, a.Name)
	if n == "" {
		return a, false
	}
	a.Name = n
	s, err := LoadSpec(h, n)
	if err != nil {
		return a, true
	}
	return a, a.PaneID != "" && (a.PaneID == s.Pane || a.PaneID == SupervisorPane(h, n))
}

// LiveAgents is this office's running agents by name.
func LiveAgents(c *herdr.Client, h *hive.Hive) (map[string]herdr.Agent, error) {
	as, err := c.Agents()
	if err != nil {
		return nil, err
	}
	return localAgents(h, as), nil
}

// localAgents keeps h's agents of a herdr list, by their office names.
func localAgents(h *hive.Hive, as []herdr.Agent) map[string]herdr.Agent {
	out := map[string]herdr.Agent{}
	for _, a := range as {
		if l, ok := Local(h, a); ok {
			out[l.Name] = l
		}
	}
	return out
}

// LiveAgent is this office's agent name if it runs (Name is its office
// name); ErrOtherOffice when its herdr name runs for another office;
// nil, nil when it does not run. An agent started under its bare name
// before offices ran side by side is found too.
func LiveAgent(c *herdr.Client, h *hive.Hive, name string) (*herdr.Agent, error) {
	hn := HerdrName(h, name)
	a, err := c.AgentGet(hn)
	if err == nil && a != nil && a.Name == hn {
		if l, ok := Local(h, *a); ok && l.Name == name {
			return &l, nil
		}
		if hn != name {
			if l := legacyAgent(c, h, name); l != nil {
				return l, nil
			}
		}
		return nil, fmt.Errorf("%s: %w", name, ErrOtherOffice)
	}
	if hn != name {
		return legacyAgent(c, h, name), nil
	}
	return nil, nil
}

// legacyAgent: h's agent running under its bare herdr name, or nil.
func legacyAgent(c *herdr.Client, h *hive.Hive, name string) *herdr.Agent {
	a, err := c.AgentGet(name)
	if err != nil || a == nil || a.Name != name {
		return nil
	}
	if l, ok := Local(h, *a); ok && l.Name == name {
		return &l
	}
	return nil
}

// AddProject adds a project folder to the office (hive.Office.Projects);
// with no main project yet it becomes the main one.
func AddProject(h *hive.Hive, dir string) error {
	dir = filepath.Clean(dir)
	err := h.UpdateOffice(func(o *hive.Office) {
		switch {
		case slices.Contains(o.ProjectDirs(), dir):
		case o.Project == "":
			o.Project = dir
		default:
			o.Projects = append(o.Projects, dir)
		}
	})
	if err == nil {
		h.Log(map[string]any{"kind": "project-added", "dir": dir})
	}
	return err
}

// RemoveProject removes one of the office's other project folders; the
// main one is changed, not removed (Setup, sb office open --project).
func RemoveProject(h *hive.Hive, dir string) error {
	dir = filepath.Clean(dir)
	o := h.Office()
	if o.Project != "" && filepath.Clean(o.Project) == dir {
		return fmt.Errorf("%s is the main project folder: change it in Setup (or sb office open %s --project DIR)", dir, h.Name())
	}
	if !slices.Contains(o.ProjectDirs(), dir) {
		return fmt.Errorf("%s is not a project folder of this office", dir)
	}
	err := h.UpdateOffice(func(o *hive.Office) {
		o.Projects = slices.DeleteFunc(o.Projects, func(p string) bool { return filepath.Clean(p) == dir })
	})
	if err == nil {
		h.Log(map[string]any{"kind": "project-removed", "dir": dir})
	}
	return err
}
