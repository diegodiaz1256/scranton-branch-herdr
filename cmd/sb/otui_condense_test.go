package main

import (
	"strings"
	"testing"

	"scranton-branch-herdr/internal/memory"
)

// z in the Memory view: settings and the off switch, saved per office.
func TestTUICondense(t *testing.T) {
	m, h := connTUI(t)
	m.setNav(navMemory)
	if v := m.View(); !strings.Contains(v, "Condense: on") {
		t.Fatalf("no button:\n%s", v)
	}
	m.Update(tkey("z"))
	if m.modal == nil || m.modal.kind != mForm {
		t.Fatal("no form")
	}
	m.modal.fields[4].in.SetValue("60") // keep more than triggers
	m.submitModal()
	if m.modal == nil || !strings.Contains(m.modal.err, "sections") {
		t.Fatal("a looping setting was taken")
	}
	m.modal.fields[4].in.SetValue("8")
	m.modal.fields[0].on = false
	m.submitModal()
	if s := memory.Settings(h); m.modal != nil || s.On || s.Keep != 8 {
		t.Fatalf("%+v", s)
	}
	if !strings.Contains(m.View(), "Condense: off") {
		t.Fatal("the button still says on")
	}
}
