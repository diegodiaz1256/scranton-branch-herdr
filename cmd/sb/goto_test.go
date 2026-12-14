package main

import (
	"path/filepath"
	"strings"
	"testing"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

// Alt+N counts as the Agents view lists them, running or not.
func TestAgentNumbers(t *testing.T) {
	h := memHive(t)
	c := &herdr.Client{Socket: filepath.Join(t.TempDir(), "none")}
	for _, n := range []string{"zed", "god", "amy"} {
		if err := h.EnsureAgent(hive.Role{Name: n, Kind: "claude"}); err != nil {
			t.Fatal(err)
		}
	}
	_ = h.UpdateOffice(func(o *hive.Office) { o.Orchestrator = "god" })
	order := office.Order(h)
	if order[0] != "god" || order[1] != "amy" || office.KeyPrefix(h, "amy") != "2 " || office.KeyPrefix(h, "nobody") != "" {
		t.Fatal(order)
	}
	for i, r := range manageRows(c, h) {
		if r.Name != order[i] {
			t.Fatalf("row %d is %s, Alt+%d goes to %s", i+1, r.Name, i+1, order[i])
		}
	}
	if err := goToAgent(c, h, 9); err == nil || !strings.Contains(err.Error(), "no agent 9") {
		t.Fatal(err)
	}
}
