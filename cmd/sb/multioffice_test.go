package main

import (
	"strings"
	"testing"

	"scranton-branch-herdr/internal/hive"
)

// Opening an office while another runs asks first, three ways: keep it
// running (Enter, the default), close it (c), or cancel (Esc, back to the
// list). With nothing else running it opens at once.
func TestOpenAnotherOfficeAsksKeepOrClose(t *testing.T) {
	setup := func() *tuiModel {
		m := liveTUI(t)
		m.solo = false
		m.showOffices("")
		m.Update(officesMsg{list: []hive.OfficeInfo{{Name: "acme"}, {Name: "beta"}}, running: []string{"acme"}, active: "acme"})
		return m
	}
	m := setup()
	if m.switchFrom("acme") != "" || m.switchFrom("beta") != "acme" {
		t.Fatalf("switch from: %q", m.switchFrom("beta"))
	}
	m.askOpenOffice("beta", "", true)
	if m.modal == nil || m.modal.tag != "switch-office" {
		t.Fatalf("no question: %+v", m.modal)
	}
	out := wantFrame(t, "switch office", m)
	for _, s := range []string{"Keep acme running and open beta", "Close acme and open beta", "Cancel"} {
		if !strings.Contains(out, s) {
			t.Fatalf("%q missing:\n%s", s, out)
		}
	}
	zoneAt(t, m, "m:sw:keep")
	zoneAt(t, m, "m:sw:close")

	pressAll(m, "esc")
	if m.modal == nil || m.modal.tag != "offices" || strings.HasPrefix(m.status, "opening") {
		t.Fatalf("Esc: back to the list, nothing opened (status %q)", m.status)
	}

	m = setup()
	m.askOpenOffice("beta", "", true)
	if pressAll(m, "enter") == nil || m.modal != nil || !strings.HasPrefix(m.status, "opening beta") {
		t.Fatalf("Enter keeps acme and opens beta: status %q", m.status)
	}

	m = setup()
	m.askOpenOffice("beta", "", true)
	if pressAll(m, "c") == nil || m.modal != nil || !strings.HasPrefix(m.status, "closing acme, opening beta") {
		t.Fatalf("c closes acme first: status %q", m.status)
	}

	m = setup()
	x, y := 0, 0
	m.askOpenOffice("beta", "", true)
	_ = m.View()
	x, y = zoneAt(t, m, "m:sw:close")
	m.Update(click(x, y))
	if m.modal != nil || !strings.HasPrefix(m.status, "closing acme, opening beta") {
		t.Fatalf("a click on Close: status %q", m.status)
	}

	// Nothing else runs: no question.
	m = setup()
	m.off.running = nil
	m.askOpenOffice("beta", "", true)
	if m.modal != nil || !strings.HasPrefix(m.status, "opening beta") {
		t.Fatalf("no other office: opened at once (status %q, modal %v)", m.status, m.modal != nil)
	}
}

// The list marks every running office and c closes the selected one.
func TestOfficesListShowsRunning(t *testing.T) {
	m := liveTUI(t)
	m.solo = false
	m.showOffices("")
	m.Update(officesMsg{list: []hive.OfficeInfo{{Name: "acme"}, {Name: "beta"}, {Name: "gamma"}}, running: []string{"acme", "beta"}, active: "beta"})
	out := wantFrame(t, "offices", m)
	if strings.Count(out, "● running") != 2 {
		t.Fatalf("want two running offices:\n%s", out)
	}
	m.off.sel = 2
	pressAll(m, "c")
	if m.modal == nil || m.modal.tag != "offices" {
		t.Fatal("c on a closed office asks nothing")
	}
	m.off.sel = 0
	pressAll(m, "c")
	if m.modal == nil || !strings.HasPrefix(m.modal.title, "Close acme") {
		t.Fatalf("c on a running office asks to close it: %+v", m.modal)
	}
}
