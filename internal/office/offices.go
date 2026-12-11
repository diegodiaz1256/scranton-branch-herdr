package office

// Offices in the herdr server: which office is open (hive/offices.go keeps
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
// and records when it was last used.
func Activate(c *herdr.Client, h *hive.Hive) {
	_ = hive.SetActive(Session(c), h.Name(), c.ServerID())
	_ = h.UpdateOffice(func(o *hive.Office) {
		o.Name = h.Name()
		o.LastUsed = time.Now().UTC().Format(time.RFC3339)
	})
}

// IsActive: was h's office opened in this herdr server?
func IsActive(c *herdr.Client, h *hive.Hive) bool {
	return hive.ActiveOffice(Session(c), c.ServerID()) == h.Name()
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
// asked for, else the office's own (if herdr still has it), else the
// caller's, else the first one. "" when herdr has none.
func officeWorkspace(c *herdr.Client, h *hive.Hive, want string) string {
	list, err := c.Workspaces()
	// A workspace remembered from before a herdr restart may be gone: only
	// trust it while herdr still lists it.
	if want != "" && (err != nil || slices.Contains(list, want)) {
		return want
	}
	if ws := h.Office().Workspace; ws != "" && slices.Contains(list, ws) {
		return ws
	}
	if ws := os.Getenv("HERDR_WORKSPACE_ID"); ws != "" && slices.Contains(list, ws) {
		return ws
	}
	if len(list) > 0 {
		return list[0]
	}
	return ""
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
	if f := strings.Fields(string(b)); len(f) > 1 {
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
// stay) and forgets that it is open: nothing of it runs until it is opened
// again. Supervisors waiting on restored panes are closed too.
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
	return stopped, nil
}

// LiveOffice is the office that has an agent running in this herdr
// server (one runs at a time), or "". It adopts an office whose agents
// were started before offices existed.
func LiveOffice(c *herdr.Client) string {
	agents, err := c.Agents()
	if err != nil {
		return ""
	}
	byPane := map[string]string{}
	for _, a := range agents {
		if a.Name != "" {
			byPane[a.PaneID] = a.Name
		}
	}
	for _, off := range hive.ListOffices(Session(c)) {
		h := &hive.Hive{Root: off.Root}
		for _, n := range h.Members() {
			if s, err := LoadSpec(h, n); err == nil && s.Pane != "" && byPane[s.Pane] == n {
				return off.Name
			}
		}
	}
	return ""
}

// ErrOtherOffice: a herdr agent with this name runs, but it belongs to
// another office (herdr agent names are global to the server).
var ErrOtherOffice = errors.New("an agent with this name runs in another office")

// Ours: is the live herdr agent a this office's agent? Its pane must be
// the one this hive started it in (launch spec or running supervisor).
// An agent with no launch spec (hired before supervision) counts as ours.
func Ours(h *hive.Hive, a herdr.Agent) bool {
	if a.Name == "" || !hive.NameRe.MatchString(a.Name) {
		return false
	}
	if _, err := h.Role(a.Name); err != nil {
		return false
	}
	s, err := LoadSpec(h, a.Name)
	if err != nil {
		return true
	}
	return a.PaneID != "" && (a.PaneID == s.Pane || a.PaneID == SupervisorPane(h, a.Name))
}

// LiveAgents is this office's running agents by name.
func LiveAgents(c *herdr.Client, h *hive.Hive) (map[string]herdr.Agent, error) {
	as, err := c.Agents()
	if err != nil {
		return nil, err
	}
	out := map[string]herdr.Agent{}
	for _, a := range as {
		if Ours(h, a) {
			out[a.Name] = a
		}
	}
	return out, nil
}

// LiveAgent is this office's agent name if it runs; ErrOtherOffice when
// the name runs for another office; nil, nil when it does not run.
func LiveAgent(c *herdr.Client, h *hive.Hive, name string) (*herdr.Agent, error) {
	a, err := c.AgentGet(name)
	if err != nil || a == nil || a.Name != name {
		return nil, nil
	}
	if !Ours(h, *a) {
		return nil, fmt.Errorf("%s: %w", name, ErrOtherOffice)
	}
	return a, nil
}
