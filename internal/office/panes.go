package office

// Where an agent's pane is, and the workspace the office lives in.
//
// The human may move an agent's pane to another workspace (herdr pane
// move): herdr gives the pane a new id, while the process, its name and its
// terminal id stay. sb records the terminal of each supervised pane, so it
// follows the move instead of showing a running agent as offline.

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
)

// paneRec is hive/.launch/<name>.pane: the terminal of name's supervised
// pane and the pane's id now. It holds while the supervisor that ran when it
// was written runs: terminal ids start over with a new herdr server.
type paneRec struct {
	Pid      int    `json:"pid"`
	Pane     string `json:"pane"`
	Terminal string `json:"terminal"`
}

func paneRecPath(h *hive.Hive, name string) string {
	return filepath.Join(launchDir(h), name+".pane")
}

// supervisorPid is the pid in name's pid file, or 0.
func supervisorPid(h *hive.Hive, name string) int {
	b, _ := os.ReadFile(PidPath(h, name))
	f := strings.Fields(string(b))
	if len(f) == 0 {
		return 0
	}
	pid, _ := strconv.Atoi(f[0])
	return pid
}

// loadPaneRec is name's record, if it is its running supervisor's.
func loadPaneRec(h *hive.Hive, name string) (paneRec, bool) {
	var r paneRec
	b, err := os.ReadFile(paneRecPath(h, name))
	if err != nil || json.Unmarshal(b, &r) != nil || r.Pane == "" || r.Terminal == "" || r.Pid <= 1 {
		return paneRec{}, false
	}
	return r, r.Pid == supervisorPid(h, name) && SupervisorAlive(h, name)
}

// trackPanes records the terminal of each running agent and follows the
// panes the human moved. Run by Claim, with herdr's agent list.
func trackPanes(c *herdr.Client, h *hive.Hive, agents []herdr.Agent) {
	moved := false
	for _, n := range h.Members() {
		s, err := LoadSpec(h, n)
		if err != nil || !SupervisorAlive(h, n) {
			continue
		}
		old, known := loadPaneRec(h, n)
		pane := s.Pane
		if known {
			pane = old.Pane
		}
		i := slices.IndexFunc(agents, func(a herdr.Agent) bool {
			if a.PaneID == "" || a.TerminalID == "" {
				return false
			}
			if known {
				return a.TerminalID == old.Terminal
			}
			return a.PaneID == pane
		})
		if i < 0 && known {
			// Another terminal in its pane (a herdr that made a new one).
			i = slices.IndexFunc(agents, func(a herdr.Agent) bool { return a.TerminalID != "" && a.PaneID == pane && AgentName(h, a.Name) == n })
		}
		if i < 0 {
			continue
		}
		a := agents[i]
		now := paneRec{Pid: supervisorPid(h, n), Pane: a.PaneID, Terminal: a.TerminalID}
		if known && now == old {
			continue
		}
		if hive.WriteJSONAtomic(paneRecPath(h, n), now) != nil {
			continue
		}
		if a.PaneID != pane {
			moved = true
			s.Pane = a.PaneID
			_ = SaveSpec(h, s)
			h.Log(map[string]any{"kind": "pane-moved", "agent": n, "old": pane, "new": a.PaneID, "workspace": a.WorkspaceID})
		}
	}
	if !moved {
		return
	}
	// The human moved the last of them out of the office's workspace: the
	// office went with them.
	cur := h.Office().Workspace
	to := ""
	for _, a := range localAgents(h, agents) {
		if a.WorkspaceID == "" || a.WorkspaceID == cur || to != "" && a.WorkspaceID != to {
			return
		}
		to = a.WorkspaceID
	}
	if to != "" && !otherOfficeIn(c, h, to) {
		bindLogged(c, h, to, "rebind", "its agents were moved there", "pane move")
	}
}

// Why officeWorkspace chose a workspace.
const (
	wsAsked  = "asked for"
	wsOwn    = "the office's own"
	wsAgents = "its agents run there"
)

// listWorkspaces is herdr's list; one failed call is tried again, since
// "herdr did not answer" must not read as "the workspace is gone".
func listWorkspaces(c *herdr.Client) ([]string, error) {
	var err error
	for i := range 3 {
		if i > 0 {
			time.Sleep(200 * time.Millisecond)
		}
		var list []string
		if list, err = c.Workspaces(); err == nil {
			return list, nil
		}
	}
	return nil, fmt.Errorf("herdr did not list its workspaces: %w", err)
}

// officeWorkspace picks the workspace a new agent pane opens in: the one
// asked for, else the office's own (if herdr still has it and no other open
// office took it), else the one its running agents are in (the
// orchestrator's first). "" when there is none: the hire then creates one
// named after the office. It never falls back to the caller's workspace or
// to "the first one": agents land in the caller's workspace only when the
// human asked for that (open_tabs ask|close|keep passes it as want).
func officeWorkspace(c *herdr.Client, h *hive.Hive, want string) (ws, why string, err error) {
	// A workspace remembered from before a herdr restart may be gone: only
	// trust it while herdr still lists it.
	list, err := listWorkspaces(c)
	if err != nil {
		return "", "", err
	}
	if want != "" && slices.Contains(list, want) {
		return want, wsAsked, nil
	}
	free := func(ws string) bool { return ws != "" && slices.Contains(list, ws) && !otherOfficeIn(c, h, ws) }
	if ws := h.Office().Workspace; free(ws) {
		return ws, wsOwn, nil
	}
	live, err := LiveAgents(c, h)
	if err != nil {
		return "", "", err
	}
	if ws := live[h.Office().Orchestrator].WorkspaceID; free(ws) {
		return ws, wsAgents, nil
	}
	count, best := map[string]int{}, ""
	for _, n := range Order(h) { // in order: a tie always goes the same way
		if ws := live[n].WorkspaceID; free(ws) {
			if count[ws]++; best == "" || count[ws] > count[best] {
				best = ws
			}
		}
	}
	if best != "" {
		return best, wsAgents, nil
	}
	return "", "", nil
}

// placeAgent is the workspace a starting agent's pane opens in, created
// when the office has none. The office is bound to it; every change is
// logged with its reason. One at a time per office: agents starting
// together must not each create one.
func placeAgent(c *herdr.Client, h *hive.Hive, want, cwd, trigger string) (string, error) {
	defer h.Lock("workspace")()
	ws, why, err := officeWorkspace(c, h, want)
	if err != nil {
		return "", err
	}
	old := h.Office().Workspace
	if ws == "" {
		if ws, err = c.WorkspaceCreate(cwd, h.Name()); err != nil {
			return "", err
		}
		if ws == "" {
			return "", errors.New("herdr created a workspace but gave no id")
		}
		why := "the office had none"
		if old != "" {
			why = "its workspace is gone or another office's, and no agent of it runs"
		}
		bindLogged(c, h, ws, "create", why, trigger)
		return ws, nil
	}
	if old == ws {
		return ws, nil
	}
	if why == wsAsked {
		// Asked for one agent only: the office stays where it is, unless
		// its workspace is gone.
		if list, err := listWorkspaces(c); err != nil || slices.Contains(list, old) {
			return ws, nil
		}
		why = "its old workspace is gone"
	}
	bindLogged(c, h, ws, "rebind", why, trigger)
	return ws, nil
}

func bindLogged(c *herdr.Client, h *hive.Hive, ws, action, why, trigger string) {
	h.Log(map[string]any{"kind": "workspace", "action": action, "old": h.Office().Workspace, "new": ws, "reason": why, "trigger": trigger})
	BindOffice(c, h, ws)
}

// MovePane moves a running agent's pane to workspace ws (a tab of its own
// there; ws "": a new workspace). Nothing restarts: the process, its session and its mail go on.
func MovePane(c *herdr.Client, h *hive.Hive, name, ws string) error {
	live, err := LiveAgents(c, h)
	if err != nil {
		return err
	}
	a, ok := live[name]
	if !ok {
		return fmt.Errorf("%s does not run", name)
	}
	if a.WorkspaceID == ws {
		return nil
	}
	pane, ws, err := c.PaneMoveToTab(a.PaneID, ws, DisplayName(h, name))
	if err != nil {
		return err
	}
	h.Log(map[string]any{"kind": "pane-moved", "agent": name, "old": a.PaneID, "new": pane, "workspace": ws, "by": "sb"})
	if r, ok := loadPaneRec(h, name); ok { // as trackPanes, but the office stays where it is
		r.Pane = pane
		_ = hive.WriteJSONAtomic(paneRecPath(h, name), r)
	}
	if s, err := LoadSpec(h, name); err == nil {
		s.Pane = pane
		_ = SaveSpec(h, s)
	}
	return nil
}

// Strays are the live agents outside the office's workspace, and that
// workspace ("" when herdr no longer has it).
func Strays(c *herdr.Client, h *hive.Hive) (names []string, ws string, err error) {
	live, err := LiveAgents(c, h)
	if err != nil {
		return nil, "", err
	}
	ws, _, err = officeWorkspace(c, h, "")
	if err != nil || ws == "" {
		return nil, ws, err
	}
	for _, n := range Order(h) {
		if a, ok := live[n]; ok && a.WorkspaceID != "" && a.WorkspaceID != ws {
			names = append(names, n)
		}
	}
	return names, ws, nil
}

// Gather brings them back. failed: name: why.
func Gather(c *herdr.Client, h *hive.Hive) (moved []string, failed map[string]error, err error) {
	names, ws, err := Strays(c, h)
	if err != nil {
		return nil, nil, err
	}
	failed = map[string]error{}
	for _, n := range names {
		if err := MovePane(c, h, n, ws); err != nil {
			failed[n] = err
			continue
		}
		moved = append(moved, n)
	}
	if len(moved) > 0 && ws != h.Office().Workspace {
		bindLogged(c, h, ws, "rebind", wsAgents, "gather")
	}
	return moved, failed, nil
}

// AdoptWorkspace binds the office to ws (where the human is) only when it
// has no workspace of its own: opening the orchestrator from elsewhere must
// not send the agents that start later away from the running ones.
func AdoptWorkspace(c *herdr.Client, h *hive.Hive, ws string) error {
	defer h.Lock("workspace")()
	cur, why, err := officeWorkspace(c, h, "")
	if err != nil {
		return err
	}
	if cur == "" {
		cur, why = ws, "opened from there"
	}
	if cur != "" && cur != h.Office().Workspace {
		bindLogged(c, h, cur, "rebind", why, "orchestrator")
	}
	return nil
}

// TriggerEnv tells `sb restart` what started it (startForMail), for the log.
const TriggerEnv = "SB_START_TRIGGER"
