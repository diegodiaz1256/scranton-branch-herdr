package office

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"scranton-branch-herdr/internal/hive"
)

func TestOrderAndDisplay(t *testing.T) {
	h := &hive.Hive{Root: t.TempDir()}
	for _, n := range []string{"god", "jim", "pam", "dwight"} {
		if err := h.EnsureAgent(hive.Role{Name: n, Kind: "claude", Orchestrator: n == "god"}); err != nil {
			t.Fatal(err)
		}
	}
	_ = h.UpdateOffice(func(o *hive.Office) { o.Orchestrator = "god" })
	if o := Order(h); o[0] != "god" {
		t.Fatal("god first by default:", o)
	}
	if _, err := MoveAgent(h, "pam", -10); err != nil {
		t.Fatal(err)
	}
	if o := Order(h); o[0] != "pam" || o[1] != "god" {
		t.Fatal("pam moved first:", o)
	}
	if err := h.EnsureAgent(hive.Role{Name: "kevin", Kind: "claude"}); err != nil {
		t.Fatal(err)
	}
	if o := Order(h); o[len(o)-1] != "kevin" || !slices.Contains(o, "dwight") {
		t.Fatal("a new agent goes last:", o)
	}
	if KeyPrefix(h, "pam") != "1 " {
		t.Fatal("Alt number follows")
	}
	if _, err := SetOrder(h, []string{"nobody"}); err == nil {
		t.Fatal("unknown agent")
	}
	if _, _, err := SaveEdit(h, "jim", func() AgentEdit { e, _ := CurrentEdit(h, "jim"); e.Display = "Jimbo"; return e }()); err != nil {
		t.Fatal(err)
	}
	if DisplayName(h, "jim") != "Jimbo" || DisplayName(h, "pam") != "pam" {
		t.Fatal("display", DisplayName(h, "jim"))
	}
}

func TestPiPlaceholders(t *testing.T) {
	home := t.TempDir()
	ts := toolStateFor("pi", home)
	if len(ts.Dirs) != 1 || !strings.HasSuffix(ts.Dirs[0], filepath.Join(".pi", "agent")) {
		t.Fatal("pi's folder is writable:", ts.Dirs)
	}
	_ = os.MkdirAll(ts.Dirs[0], 0o700)
	_ = os.WriteFile(filepath.Join(ts.Dirs[0], "settings.json"), []byte(`{"x":1}`), 0o600)
	makePlaceholders(ts.Placeholders)
	if b, _ := os.ReadFile(filepath.Join(ts.Dirs[0], "settings.json")); string(b) != `{"x":1}` {
		t.Fatal("an existing file is kept:", string(b))
	}
	if b, _ := os.ReadFile(filepath.Join(ts.Dirs[0], "mcp.json")); strings.TrimSpace(string(b)) != "{}" {
		t.Fatal("a missing one is made:", string(b))
	}
	if st, err := os.Stat(filepath.Join(ts.Dirs[0], "extensions")); err != nil || !st.IsDir() {
		t.Fatal("extensions folder made")
	}
	for _, p := range ts.Placeholders {
		if !slices.Contains(ts.Controls, p) {
			t.Fatal("every placeholder is read-only:", p)
		}
	}
}
