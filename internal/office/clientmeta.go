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

// herdr cuts a token's value at tokenMax characters, without an error. It
// takes 16 tokens per report and keeps 32 per pane or workspace.
const (
	tokenMax     = 80
	avatarParts  = 6  // a portrait is up to about 350 characters
	officesParts = 12 // about a dozen offices
)

// splitToken gives a long value as several tokens, name, name_2, name_3…,
// for the client to join in order; the parts not used are cleared, so none
// is left of a longer value. All go in one report: they change together.
// The value is ASCII without spaces (herdr trims them).
func splitToken(name, v string, parts int) map[string]any {
	out := map[string]any{}
	for i := range parts {
		k := name
		if i > 0 {
			k += "_" + strconv.Itoa(i+1)
		}
		out[k] = nil
		if n := min(len(v), tokenMax); n > 0 {
			out[k], v = v[:n], v[n:]
		}
	}
	return out
}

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
	var reason any // unset when there is none
	if s := StateReason(h, name, a.Status, now); s != "" {
		reason = s
	}
	return map[string]any{
		"sb_name":         name,
		"sb_engine":       engine,
		"sb_state":        agentState(h, name, a.Status, asking, now),
		"sb_asking":       strconv.Itoa(asking),
		"sb_reason":       reason,
		"sb_icon":         av.Icon,
		"sb_avatar_color": av.ColorHex(),
	}
}

type officeToken struct {
	Name      string `json:"name"`
	Open      bool   `json:"open"`
	Workspace string `json:"workspace"`
	Agents    int    `json:"agents"`
}

// officesToken is the session's offices as JSON (sb_offices), the running
// ones first, then by last use. What does not fit in the token's parts is
// left out whole, from the end: the JSON is always valid.
func officesToken(c *herdr.Client) string {
	running := RunningOffices(c)
	list := []officeToken{}
	for _, o := range hive.ListOffices(Session(c)) {
		list = append(list, officeToken{Name: o.Name, Open: slices.Contains(running, o.Name),
			Workspace: (&hive.Hive{Root: o.Root}).Office().Workspace, Agents: o.Agents})
	}
	slices.SortStableFunc(list, func(a, b officeToken) int {
		switch {
		case a.Open == b.Open:
			return 0
		case a.Open:
			return -1
		}
		return 1
	})
	for {
		b, _ := json.Marshal(list)
		if len(b) <= tokenMax*officesParts || len(list) == 0 {
			return string(b)
		}
		list = list[:len(list)-1]
	}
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
		"sb_waiting":      waitToken(WaitLine(WaitingAll(c), time.Now())), // every office's (attend.go)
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
			_ = c.ReportMetadata(a.PaneID, map[string]any{"tokens": splitToken("sb_avatar", AvatarOf(h, name).Compact(), avatarParts)})
		}
	}
	if ws := h.Office().Workspace; ws != "" {
		_ = c.ReportWorkspaceMetadata(ws, workspaceTokens(c, h, live, nAsks))
		_ = c.ReportWorkspaceMetadata(ws, splitToken("sb_offices", officesToken(c), officesParts))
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
