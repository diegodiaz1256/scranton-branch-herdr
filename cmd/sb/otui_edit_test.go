package main

import (
	"path/filepath"
	"strings"
	"testing"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/office"
)

func TestTUIEditAgentAndSettings(t *testing.T) {
	m, h := connTUI(t)
	m.setNav(navAgents)
	m.c = &herdr.Client{Socket: filepath.Join(t.TempDir(), "none")}
	m.d.Rows = manageRows(m.c, h)
	if !strings.Contains(m.View(), "Edit") {
		t.Fatal("no Edit button")
	}
	name := m.selRow().Name
	m.Update(tkey("e"))
	if m.modal == nil || !strings.Contains(m.modal.title, "Edit "+name) {
		t.Fatal("e opens nothing")
	}
	m.modal.fields[0].in.SetValue("night watch")
	runConnCmd(m, m.submitModal())
	if e, err := office.CurrentEdit(h, name); err != nil || (e.Role != "night watch" && !strings.Contains(m.status, "sandbox")) {
		t.Fatalf("%+v %v %s", e, err, m.status)
	}
	m.Update(tkey(","))
	if m.modal == nil || !strings.Contains(m.modal.title, "Settings") {
		t.Fatal(", opens nothing")
	}
	m.modal.fields[2].in.SetValue("abc")
	m.submitModal()
	if m.modal == nil || m.modal.err == "" {
		t.Fatal("a bad cap was taken")
	}
	m.modal.fields[2].in.SetValue("2,5")
	m.modal.fields[1].on = true
	runConnCmd(m, m.submitModal())
	if o := h.Office(); o.CostCapUSD != 2.5 || !o.AutoApproveHires {
		t.Fatalf("%+v", o)
	}
}
