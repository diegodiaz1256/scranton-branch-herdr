package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/skills"
)

// runCmd runs a tea.Cmd chain far enough to deliver its message.
func runCmd(m *tuiModel, cmd tea.Cmd) {
	for i := 0; cmd != nil && i < 4; i++ {
		msg := cmd()
		if msg == nil {
			return
		}
		if _, ok := msg.(statusMsg); !ok {
			return
		}
		_, cmd = m.Update(msg)
		cmd = nil // a reload would need herdr
	}
}

// Skills view: keys and clicks do the same things (list, preview,
// add form, agents form, remove), on a real hive, no network.
func TestTUISkillsView(t *testing.T) {
	h, err := hive.Open(filepath.Join(t.TempDir(), "hive"))
	if err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(t.TempDir(), "mine")
	_ = os.MkdirAll(src, 0o755)
	_ = os.WriteFile(filepath.Join(src, "SKILL.md"), []byte("---\nname: aaa-mine\ndescription: my skill\n---\nBODY-LINE\n"), 0o644)
	if _, err := skills.Add(h, src, skills.AddOpts{}); err != nil {
		t.Fatal(err)
	}
	m := newTUIModel(nil, h, pluginCtx{}, true)
	m.w, m.ht = 120, 40
	m.Update(tkey("0"))
	if m.nav != navSkills {
		t.Fatalf("0 did not open Skills (nav %d)", m.nav)
	}
	out := ansiStrip(m.View())
	if !strings.Contains(out, "aaa-mine") || !strings.Contains(out, "temporal") || !strings.Contains(out, "BODY-LINE") {
		t.Fatalf("list or preview missing:\n%s", out)
	}
	if got := m.selSkill(); got == nil || got.Dir != "aaa-mine" {
		t.Fatalf("selection %+v", got)
	}
	// Enter and a click on the selected row both open the SKILL.md.
	m.Update(tkey("enter"))
	if m.modal == nil || !strings.Contains(strings.Join(m.modal.text, "\n"), "BODY-LINE") {
		t.Fatal("Enter did not open the SKILL.md")
	}
	m.modal = nil
	m.View()
	x, y := zoneAt(t, m, "skill:0")
	m.Update(click(x, y))
	if m.modal == nil {
		t.Fatal("click on the selected row did not open it")
	}
	m.modal = nil
	// Add: key and button open the same form.
	m.Update(tkey("n"))
	if m.modal == nil || len(m.modal.fields) != 3 {
		t.Fatal("n did not open the add form")
	}
	m.modal = nil
	m.View()
	x, y = zoneAt(t, m, "skbtn:n")
	m.Update(click(x, y))
	if m.modal == nil || len(m.modal.fields) != 3 {
		t.Fatal("Add button did not open the add form")
	}
	m.modal = nil
	// Agents form for an office skill.
	m.View()
	x, y = zoneAt(t, m, "skbtn:e")
	m.Update(click(x, y))
	if m.modal == nil || m.modal.fields[0].value() != "*" {
		t.Fatal("Agents button did not open the agents form")
	}
	m.modal = nil
	// Remove: confirm, then the skill is gone.
	m.Update(tkey("d"))
	if m.modal == nil {
		t.Fatal("d did not ask to confirm")
	}
	runCmd(m, m.submitModal())
	if l, _ := skills.List(h); len(l) != len(skills.Bundled()) {
		t.Fatalf("skill not removed: %d", len(l))
	}
	m.loadSkills()
	// A bundled skill cannot be removed.
	m.Update(tkey("d"))
	if m.modal != nil || !strings.Contains(m.status, "cannot be removed") {
		t.Fatalf("bundled remove: modal %v status %q", m.modal, m.status)
	}
}
