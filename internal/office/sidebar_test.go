package office

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The sidebar sorts by the Alt numbers unless the human picks the inbox,
// and the tokens sort as text in the numbers' order.
func TestSidebarOrder(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", "")
	if SidebarSort() != "number" {
		t.Fatal("default:", SidebarSort())
	}
	b, _ := json.Marshal(SidebarView(SidebarSort()))
	if !strings.Contains(string(b), `"sb_order"`) || !strings.Contains(string(b), `"asc"`) {
		t.Fatal("number view:", string(b))
	}
	if err := SetSidebarSort("inbox"); err != nil || SidebarSort() != "inbox" {
		t.Fatal("inbox:", err, SidebarSort())
	}
	b, _ = json.Marshal(SidebarView("inbox"))
	if !strings.Contains(string(b), `"sb_unread"`) || !strings.Contains(string(b), `"desc"`) {
		t.Fatal("inbox view:", string(b))
	}
	if SetSidebarSort("name") == nil {
		t.Fatal("a bad sort is refused")
	}
	h, _ := testHive(t)
	for _, n := range []string{"jim", "pam"} {
		_ = os.MkdirAll(filepath.Join(h.Root, "agents", n), 0o755)
		_ = os.WriteFile(filepath.Join(h.Root, "agents", n, "role.json"), []byte("{}"), 0o644)
	}
	order := Order(h)
	if len(order) != 2 {
		t.Fatal("members:", order)
	}
	if orderToken(h, order[0]) != "01" || orderToken(h, "nobody") != "99" {
		t.Fatal("tokens:", orderToken(h, order[0]), orderToken(h, "nobody"))
	}
	if !(orderToken(h, order[0]) < orderToken(h, order[1])) {
		t.Fatal("tokens sort as the numbers")
	}
}
