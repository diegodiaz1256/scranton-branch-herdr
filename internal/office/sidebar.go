package office

// The herdr sidebar view sb sets up ("Office"): its agents in the order of
// their Alt numbers (the default, the same order as herdr's compact
// sidebar), or the ones with the most unread mail first.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"scranton-branch-herdr/internal/hive"
)

// SidebarSorts are the orders the human can pick.
var SidebarSorts = []string{"number", "inbox"}

func sidebarPath() string { return filepath.Join(hive.StateBase(), "sidebar.json") }

// SidebarSort is the human's choice, "number" when none.
func SidebarSort() string {
	var v struct {
		Sort string `json:"sort"`
	}
	if b, err := os.ReadFile(sidebarPath()); err == nil && json.Unmarshal(b, &v) == nil && v.Sort == "inbox" {
		return "inbox"
	}
	return "number"
}

// SetSidebarSort keeps the human's choice.
func SetSidebarSort(s string) error {
	if s != "number" && s != "inbox" {
		return fmt.Errorf("sort is number or inbox, not %q", s)
	}
	_ = os.MkdirAll(filepath.Dir(sidebarPath()), 0o755)
	b, _ := json.Marshal(map[string]string{"sort": s})
	return os.WriteFile(sidebarPath(), b, 0o644)
}

// SidebarView is herdr's agent.view.set for the "Office" view. The tokens
// are zero-padded so herdr's text order is the numbers' order.
func SidebarView(sort string) map[string]any {
	field := map[string]any{"field": map[string]any{"token": "sb_order"}, "order": "asc"}
	if sort == "inbox" {
		field = map[string]any{"field": map[string]any{"token": "sb_unread"}, "order": "desc"}
	}
	return map[string]any{"source": "plugin:scranton-branch", "label": "Office", "sort": []any{field}}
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
