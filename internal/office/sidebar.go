package office

// The herdr sidebar view sb sets up ("Office"): the agents of every open
// office, grouped by office; in each, the order of their Alt numbers (the
// default), or the ones with the most unread mail first.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
)

// SidebarPref is the human's choice.
type SidebarPref struct {
	Sort    string `json:"sort"`              // "number" (default) or "inbox"
	Current bool   `json:"current,omitempty"` // only the agents of the focused workspace
}

func sidebarPath() string { return filepath.Join(hive.StateBase(), "sidebar.json") }

// LoadSidebar is the saved choice.
func LoadSidebar() SidebarPref {
	var v SidebarPref
	if b, err := os.ReadFile(sidebarPath()); err == nil {
		_ = json.Unmarshal(b, &v)
	}
	if v.Sort != "inbox" {
		v.Sort = "number"
	}
	return v
}

// SetSidebar changes one part of the choice and keeps it: an order (number,
// inbox) or whose agents (all, current).
func SetSidebar(s string) (SidebarPref, error) {
	v := LoadSidebar()
	switch s {
	case "number", "inbox":
		v.Sort = s
	case "all", "current":
		v.Current = s == "current"
	default:
		return v, fmt.Errorf("sidebar: number, inbox, all or current, not %q", s)
	}
	_ = os.MkdirAll(filepath.Dir(sidebarPath()), 0o755)
	b, _ := json.Marshal(v)
	return v, os.WriteFile(sidebarPath(), b, 0o644)
}

func (v SidebarPref) String() string {
	return v.Sort + ", " + map[bool]string{true: "current workspace only", false: "all offices"}[v.Current]
}

// View is herdr's agent.view.set for the "Office" view. It covers the whole
// herdr server, and the numbers start over in each office: the office comes
// first. By its token, not its workspace: an office may have agents in
// several. herdr puts agents without the token (not of an office) last. The
// tokens are zero-padded so herdr's text order is the numbers' order.
func (v SidebarPref) View() map[string]any {
	by := func(token, order string) any {
		return map[string]any{"field": map[string]any{"token": token}, "order": order}
	}
	sort := []any{by("sb_office", "asc")}
	if v.Sort == "inbox" {
		sort = append(sort, by("sb_unread", "desc"))
	}
	view := map[string]any{"source": "plugin:scranton-branch", "label": "Office", "sort": append(sort, by("sb_order", "asc"))}
	if v.Current {
		view["filter"] = map[string]any{"op": "eq", "field": "workspace_id", "value": map[string]any{"context": "current_workspace_id"}}
	}
	return view
}

// severalOpen: is another office than h open in this herdr server?
func severalOpen(c *herdr.Client, h *hive.Hive) bool {
	for _, n := range hive.OpenOffices(Session(c), c.ServerID()) {
		if n != h.Name() {
			return true
		}
	}
	return false
}

// displayAgent is an agent's name in herdr's sidebar: its Alt number,
// avatar and name (god starred), and its office while several are open.
func displayAgent(h *hive.Hive, name string, several bool) string {
	god := false
	if r, err := h.Role(name); err == nil {
		god = r.Orchestrator
	}
	s := KeyPrefix(h, name) + AvatarOf(h, name).Prefix() + SidebarName(DisplayName(h, name), god)
	if several {
		s += " · " + h.Name()
	}
	return s
}

// relabelOffices writes the names of every open office's agents again:
// another one opened or closed, so they show their office or no longer do.
func relabelOffices(c *herdr.Client) {
	agents, err := c.Agents()
	if err != nil {
		return
	}
	for _, n := range hive.OpenOffices(Session(c), c.ServerID()) {
		h := &hive.Hive{Root: hive.OfficeRoot(Session(c), n)}
		several := severalOpen(c, h)
		for name, a := range localAgents(h, agents) {
			_ = c.ReportMetadata(a.PaneID, map[string]any{"display_agent": displayAgent(h, name, several), "tokens": map[string]any{"sb_office": n, "sb_order": orderToken(h, name)}})
		}
	}
}

// orderToken is an agent's place for the sidebar: its Alt number, "99"
// past the list.
func orderToken(h *hive.Hive, name string) string {
	for i, n := range Order(h) {
		if n == name {
			return fmt.Sprintf("%02d", i+1)
		}
	}
	return "99"
}
