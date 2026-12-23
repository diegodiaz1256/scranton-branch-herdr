package main

import "testing"

// Field report: a file's tab opened in the focused workspace, another
// office's. This pane's comes first (when herdr still has it), then the
// office's.
func TestFirstOpen(t *testing.T) {
	labels := map[string]string{"w1": "pc", "w5": "acme", "w6": ""}
	for _, k := range [][3]string{{"w6", "w5", "w6"}, {"w99", "w5", "w5"}, {"", "w5", "w5"}, {"", "w99", ""}} {
		if got := firstOpen(labels, k[0], k[1]); got != k[2] {
			t.Errorf("%v: %q", k, got)
		}
	}
}
