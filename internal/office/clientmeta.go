package office

// Tokens for clients of herdr's socket (a Stream Deck plugin, a status
// bar): the office's state as herdr metadata, so a client reads it with
// workspace.get / agent.list and hears of changes through the
// workspace.metadata_updated and pane.updated events, with no sb process
// and no polling. The router refreshes them on every pass (each agent
// state change) and on office open and close. Their names and formats are
// kept: tokens may be added, never renamed (docs/herdr-ui.md, "Tokens for
// clients").

import (
	"encoding/json"
	"slices"
	"strconv"
	"time"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
)

// agentState is the dashboard's state without the cost reads: crashed,
// approval (a permission request waits), HALTED (by the human, unless it
// works on a message from them), paused, else herdr's (unknown: starting).
func agentState(h *hive.Hive, name, status string, asking int, now time.Time) string {
	if status == "" || status == "unknown" {
		status = "starting"
	}
	_, crashed := Crashed(h, name)
	switch {
	case crashed:
		return "crashed"
	case asking > 0:
		return "approval"
	case HumanHalted(h, name) && status != "working" && status != "starting":
		return "HALTED"
	case Paused(h, name, now):
		return "paused"
	}
	return status
}

// agentTokens are a live agent's tokens for clients.
func agentTokens(h *hive.Hive, name string, a herdr.Agent, asking int, now time.Time) map[string]any {
	engine := ""
	if r, err := h.Role(name); err == nil {
		engine = orDefault(r.Kind, "claude")
	}
	av := AvatarOf(h, name)
	return map[string]any{
		"sb_name":         name,
		"sb_engine":       engine,
		"sb_state":        agentState(h, name, a.Status, asking, now),
		"sb_asking":       strconv.Itoa(asking),
		"sb_icon":         av.Icon,
		"sb_avatar":       av.Compact(),
		"sb_avatar_color": av.ColorHex(),
	}
}

type officeToken struct {
	Name      string `json:"name"`
	Open      bool   `json:"open"`
	Workspace string `json:"workspace"`
	Agents    int    `json:"agents"`
}

// officesToken is every office of the session as JSON (sb_offices).
func officesToken(c *herdr.Client) string {
	running := RunningOffices(c)
	list := []officeToken{}
	for _, o := range hive.ListOffices(Session(c)) {
		list = append(list, officeToken{Name: o.Name, Open: slices.Contains(running, o.Name),
			Workspace: (&hive.Hive{Root: o.Root}).Office().Workspace, Agents: o.Agents})
	}
	b, _ := json.Marshal(list)
	return string(b)
}

// officeState: closed (not open in this herdr server), closing (a closing
// time waits for ACKs), paused, else open.
func officeState(c *herdr.Client, h *hive.Hive) string {
	switch {
	case !hive.IsOpen(Session(c), h.Name(), c.ServerID()):
		return "closed"
	case LoadClosing(h) != nil:
		return "closing"
	case h.OfficePaused():
		return "paused"
	}
	return "open"
}

// workspaceTokens are the office's tokens on its workspace.
func workspaceTokens(c *herdr.Client, h *hive.Hive, live map[string]herdr.Agent, nAsks int) map[string]any {
	hires := len(PendingHires(h))
	working, blocked := 0, 0
	for _, a := range live {
		switch a.Status {
		case "working":
			working++
		case "blocked":
			blocked++
		}
	}
	return map[string]any{
		"sb_office":       h.Name(),
		"sb_office_state": officeState(c, h),
		"sb_asks":         strconv.Itoa(nAsks),
		"sb_hires":        strconv.Itoa(hires),
		"sb_approvals":    strconv.Itoa(nAsks + hires),
		"sb_agents":       strconv.Itoa(len(h.Members())),
		"sb_live":         strconv.Itoa(len(live)),
		"sb_working":      strconv.Itoa(working),
		"sb_blocked":      strconv.Itoa(blocked),
		"sb_human_unread": strconv.Itoa(len(h.Pending("human"))),
		"sb_offices":      officesToken(c),
	}
}

// ReportClientMeta writes the clients' tokens: on each live agent's pane
// and on the office's workspace (when herdr still has it).
func ReportClientMeta(c *herdr.Client, h *hive.Hive, live map[string]herdr.Agent, asks map[string]int) {
	now := time.Now()
	nAsks := 0
	for _, n := range asks {
		nAsks += n
	}
	for name, a := range live {
		if a.PaneID != "" {
			_ = c.ReportMetadata(a.PaneID, map[string]any{"tokens": agentTokens(h, name, a, asks[name], now)})
		}
	}
	if ws := h.Office().Workspace; ws != "" {
		_ = c.ReportWorkspaceMetadata(ws, workspaceTokens(c, h, live, nAsks))
	}
}

// ReportOfficeMeta refreshes the office's workspace tokens outside a
// router pass (office open, close, pause).
func ReportOfficeMeta(c *herdr.Client, h *hive.Hive) {
	live, err := LiveAgents(c, h)
	if err != nil {
		return
	}
	ReportClientMeta(c, h, live, AsksBy(WaitingAsks(h)))
	relabelOffices(c) // one more or one less open: whose agent is whose
}
