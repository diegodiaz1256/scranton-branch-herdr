package office

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"scranton-branch-herdr/internal/hive"
)

// The sidebar sorts by the Alt numbers unless the human picks the inbox,
// and the tokens sort as text in the numbers' order.
func TestSidebarOrder(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", "")
	if v := LoadSidebar(); v != (SidebarPref{Sort: "number"}) {
		t.Fatal("default:", v)
	}
	if v, err := SetSidebar("inbox"); err != nil || v.Sort != "inbox" || LoadSidebar() != v {
		t.Fatal("inbox:", err, v)
	}
	if v, err := SetSidebar("current"); err != nil || !v.Current || v.Sort != "inbox" || LoadSidebar() != v {
		t.Fatal("current keeps the order:", err, v)
	}
	b, _ := json.Marshal(LoadSidebar().View())
	if !strings.Contains(string(b), `"filter":{"field":"workspace_id","op":"eq","value":{"context":"current_workspace_id"}}`) {
		t.Fatal("current view:", string(b))
	}
	if v, _ := SetSidebar("all"); v.Current || v.View()["filter"] != nil {
		t.Fatal("all:", v)
	}
	if _, err := SetSidebar("name"); err == nil {
		t.Fatal("a bad choice is refused")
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

// sortView orders rows of tokens as herdr's agent view does
// (agent_view_eval.rs): by each field in turn, a missing token last.
func sortView(view map[string]any, rows []map[string]string) {
	slices.SortStableFunc(rows, func(a, b map[string]string) int {
		for _, s := range view["sort"].([]any) {
			f := s.(map[string]any)
			k := f["field"].(map[string]any)["token"].(string)
			x, okX := a[k]
			y, okY := b[k]
			switch n := strings.Compare(x, y); {
			case okX != okY:
				if okX {
					return -1
				}
				return 1
			case n != 0 && f["order"] == "desc":
				return -n
			case n != 0:
				return n
			}
		}
		return 0
	})
}

// Two offices whose numbers overlap: two groups, each in its own order,
// whatever the order picked; and each row names its office only while both
// are open.
func TestSidebarGroupsOffices(t *testing.T) {
	c, f, acme := openTestOffice(t)
	beta, err := hive.CreateOffice(Session(c), "beta", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	_ = beta.EnsureAgent(hive.Role{Name: "god", Kind: "claude", Orchestrator: true})
	_ = beta.EnsureAgent(hive.Role{Name: "pam", Kind: "claude"})
	_ = beta.UpdateOffice(func(o *hive.Office) { o.Orchestrator = "god" })
	f.mu.Lock()
	f.status = map[string]string{}
	for _, h := range []*hive.Hive{acme, beta} {
		for _, n := range h.Members() {
			f.status[HerdrName(h, n)] = "working"
		}
	}
	f.mu.Unlock()
	pane := func(h *hive.Hive, n string) string { return "p-" + HerdrName(h, n) }
	meta := func(p string) (string, map[string]string) {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.display[p], maps.Clone(f.tokens[p])
	}

	ReportOfficeMeta(c, acme)
	if d, _ := meta(pane(acme, "god")); strings.Contains(d, "acme") {
		t.Fatalf("one office open, yet named: %q", d)
	}
	Activate(c, beta)
	beta.Send(map[string]any{"to": "pam", "act": "inform", "subject": "hi"}, "human", nil)
	ReportOfficeMeta(c, beta) // opening beta names acme's agents too
	if d, _ := meta(pane(acme, "god")); !strings.HasSuffix(d, "god ★ · acme") {
		t.Fatalf("acme's god: %q", d)
	}
	for _, h := range []*hive.Hive{acme, beta} {
		if _, err := RouteAndWake(c, h); err != nil {
			t.Fatal(err)
		}
	}
	if d, _ := meta(pane(beta, "god")); !strings.HasSuffix(d, "god ★ · beta") {
		t.Fatalf("beta's god after a router pass: %q", d)
	}
	for sort, want := range map[string]string{
		"number": "acme/god acme/jim beta/god beta/pam /mine",
		"inbox":  "acme/god acme/jim beta/pam beta/god /mine",
	} {
		rows := []map[string]string{{"sb_name": "mine"}}
		for _, p := range []string{pane(beta, "pam"), pane(acme, "jim"), pane(beta, "god"), pane(acme, "god")} {
			_, tok := meta(p)
			rows = append(rows, tok)
		}
		sortView(SidebarPref{Sort: sort}.View(), rows)
		var got []string
		for _, r := range rows {
			got = append(got, r["sb_office"]+"/"+r["sb_name"])
		}
		if s := strings.Join(got, " "); s != want {
			t.Errorf("%s: %s, want %s", sort, s, want)
		}
	}
	_ = hive.ClearActive(Session(c), "beta")
	ReportOfficeMeta(c, beta)
	if d, _ := meta(pane(acme, "god")); strings.Contains(d, "acme") {
		t.Fatalf("beta closed, yet named: %q", d)
	}
}
