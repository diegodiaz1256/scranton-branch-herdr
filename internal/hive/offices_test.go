package hive

import (
	"os"
	"path/filepath"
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
