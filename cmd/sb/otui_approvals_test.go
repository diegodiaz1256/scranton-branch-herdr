package main

import (
	"strings"
	"testing"

	"scranton-branch-herdr/internal/office"
)

// Waiting approvals: a banner on Agents, the Hires badge counts them, the
// Hires view lists them on top with their keys, and every size fits.
func TestTUIApprovals(t *testing.T) {
	for _, sz := range [][2]int{{120, 40}, {80, 24}, {60, 18}} {
		m := fakeTUI(sz[0], sz[1])
		m.d.Asks = []office.PermAskReq{
			{ID: "perm-1", Agent: "w01", Tool: "Bash", Input: map[string]any{"command": "rm -rf build\nnpm test"}, At: m.clock},
			{ID: "perm-2", Agent: "w02", Tool: "Write", Input: map[string]any{"file_path": "/x/y.go"}, At: m.clock}}
		m.d.Rows[1].Asking = 1
		out := checkFits(t, m, "agents")
		if sz[0] >= 80 && !strings.Contains(out, "2 approval(s) waiting") {
			t.Fatalf("no banner:\n%s", out)
		}
		if b, alert := m.navBadge(navHires); b != "3" || !alert {
			t.Fatalf("badge %q %v", b, alert)
		}
		if rowState(m.d.Rows[1]) != "approval" {
			t.Fatalf("state %q", rowState(m.d.Rows[1]))
		}
		m.setNav(navHires)
		out = checkFits(t, m, "hires")
		if !strings.Contains(out, "Approvals · 2") || !strings.Contains(out, "Bash: rm -rf build npm test") || !strings.Contains(out, "Allow once") {
			t.Fatalf("hires view:\n%s", out)
		}
		// d opens the deny form (with a note); v the whole request.
		m.Update(tkey("d"))
		if m.modal == nil || !strings.Contains(m.modal.title, "Deny w01") {
			t.Fatalf("deny form: %+v", m.modal)
		}
		m.modal = nil
	}
	r := manageRow{Name: "x", State: "offline", Crashed: true}
	if rowState(r) != "crashed" {
		t.Fatalf("crashed: %q", rowState(r))
	}
}
