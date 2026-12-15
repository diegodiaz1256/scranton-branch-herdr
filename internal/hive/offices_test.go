package hive

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// Offices: the legacy hive is "default", others live under offices/; a
// workspace binding and the open office are per herdr session, and the
// open office only counts in the herdr server that opened it.
func TestOfficesBindingAndActive(t *testing.T) {
	t.Setenv("SB_HOME", t.TempDir())
	t.Setenv("SB_HIVE", "")
	if got := ListOffices("s"); len(got) != 0 {
		t.Fatalf("no offices yet, got %v", got)
	}
	if _, err := Open(DefaultRoot("s")); err != nil {
		t.Fatal(err)
	}
	proj := t.TempDir()
	h, err := CreateOffice("s", "acme", proj)
	if err != nil {
		t.Fatal(err)
	}
	if h.Name() != "acme" || (&Hive{Root: DefaultRoot("s")}).Name() != DefaultOffice {
		t.Fatalf("names: %q", h.Name())
	}
	if h.Office().Project != proj {
		t.Fatal("project not recorded")
	}
	list := ListOffices("s")
	if len(list) != 2 {
		t.Fatalf("want default and acme, got %+v", list)
	}
	if _, err := CreateOffice("s", "../x", proj); err == nil {
		t.Fatal("bad name accepted")
	}
	if OfficeForWorkspace("s", "w1") != "" {
		t.Fatal("unbound workspace has an office")
	}
	_ = BindWorkspace("s", "w1", "acme")
	if OfficeForWorkspace("s", "w1") != "acme" {
		t.Fatal("binding lost")
	}
	_ = SetActive("s", "acme", "srv-1")
	if ActiveOffice("s", "srv-1") != "acme" {
		t.Fatal("active lost")
	}
	if ActiveOffice("s", "srv-2") != "" {
		t.Fatal("a restarted herdr server must not see the office as open")
	}
	_ = ClearActive("s", "default") // not the active one: no change
	if ActiveOffice("s", "srv-1") != "acme" {
		t.Fatal("clearing another office cleared this one")
	}
	_ = ClearActive("s", "acme")
	if ActiveOffice("s", "srv-1") != "" {
		t.Fatal("still active after close")
	}
	// UpdateOffice keeps the other fields.
	_ = h.UpdateOffice(func(o *Office) { o.Model = "haiku" })
	if o := h.Office(); o.Project != proj || o.Model != "haiku" {
		t.Fatalf("update lost fields: %+v", o)
	}
	if _, err := os.Stat(filepath.Join(SessionBase("s"), "offices", "acme", "hive", "agents")); err != nil {
		t.Fatal(err)
	}
}

// A comma too many in a hand-edited office.json turned every cap off,
// forgot the project and the orchestrator's model, and the next write made
// that permanent.
func TestBrokenOfficeJSONKeepsTheLastGoodOne(t *testing.T) {
	h, err := Open(filepath.Join(t.TempDir(), "hive"))
	if err != nil {
		t.Fatal(err)
	}
	_ = h.UpdateOffice(func(o *Office) { o.Project, o.CostCapUSD = "/p", 5 })
	broken := []byte(`{"project": "/p", "cost_cap_usd": 7,}`)
	_ = os.WriteFile(filepath.Join(h.Root, "office.json"), broken, 0o644)
	if o := h.Office(); o.Project != "/p" || o.CostCapUSD != 5 || !h.OfficeBroken() {
		t.Fatalf("%+v", o)
	}
	if err := h.UpdateOffice(func(o *Office) { o.Workspace = "w2" }); err != nil {
		t.Fatal(err)
	}
	if o := h.Office(); o.Project != "/p" || o.CostCapUSD != 5 || o.Workspace != "w2" || h.OfficeBroken() {
		t.Fatalf("after a write: %+v", o)
	}
	if b, _ := os.ReadFile(filepath.Join(h.Root, "office.json.broken")); string(b) != string(broken) {
		t.Fatalf("the human's edit is lost: %s", b)
	}
}

// Every writer keeps the others' changes.
func TestConcurrentOfficeWritesLoseNothing(t *testing.T) {
	t.Setenv("SB_HOME", t.TempDir())
	if _, err := CreateOffice("s", "acme", ""); err != nil {
		t.Fatal(err)
	}
	h := &Hive{Root: OfficeRoot("s", "acme")}
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = BindWorkspace("s", fmt.Sprint("w", i), "acme")
			_ = h.UpdateOffice(func(o *Office) { o.StallSeconds++ })
		}()
	}
	wg.Wait()
	for i := 0; i < 20; i++ {
		if OfficeForWorkspace("s", fmt.Sprint("w", i)) != "acme" {
			t.Fatalf("binding w%d lost", i)
		}
	}
	if n := h.Office().StallSeconds; n != 20 {
		t.Fatalf("%d of 20 updates kept", n)
	}
}

// A new office name (a renamed one too) follows herdr's rule, is not
// "default" and is not taken, even by a leftover folder. Renaming moves
// the bindings, the open list and the active office in offices.json.
func TestNewOfficeNameAndRenameState(t *testing.T) {
	t.Setenv("SB_HOME", t.TempDir())
	if _, err := CreateOffice("s", "acme", ""); err != nil {
		t.Fatal(err)
	}
	_ = os.MkdirAll(filepath.Join(SessionBase("s"), "offices", "left"), 0o755)
	for _, bad := range []string{"", "Acme", "1x", "default", "acme", "left"} {
		if CheckNewOfficeName("s", bad) == nil {
			t.Fatalf("%q accepted", bad)
		}
	}
	if err := CheckNewOfficeName("s", "beta"); err != nil {
		t.Fatal(err)
	}
	_ = BindWorkspace("s", "w2", "acme")
	_ = BindWorkspace("s", "w1", "acme")
	_ = BindWorkspace("s", "w3", "other")
	_ = SetActive("s", "other", "srv")
	_ = SetActive("s", "acme", "srv")
	ws, err := RenameOfficeState("s", "acme", "beta")
	if err != nil || fmt.Sprint(ws) != "[w1 w2]" {
		t.Fatalf("bound %v %v", ws, err)
	}
	st := loadState("s")
	if st.Bindings["w1"] != "beta" || st.Bindings["w2"] != "beta" || st.Bindings["w3"] != "other" || st.Active != "beta" || fmt.Sprint(st.Open) != "[other beta]" {
		t.Fatalf("state %+v", st)
	}
}
