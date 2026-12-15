package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/memory"
)

// knowingHive is an office that knows things: two agents' memory.md, a
// remembered item and a research note.
func knowingHive(t *testing.T) *hive.Hive {
	t.Helper()
	h, err := hive.Open(filepath.Join(t.TempDir(), "hive"))
	if err != nil {
		t.Fatal(err)
	}
	write := func(p, s string) {
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for name, mem := range map[string]string{
		"lexi": "# Memory\n\n## 📌 Pinned\n- Never deploy Acme Billing on a Friday.\n\n## 2026-12-01\n" +
			"- Acme Billing moved to Stripe Connect.\n- The Stripe Connect webhook lives in billing.ts.\n- Talked to Dwight about Acme Billing.\n",
		"dwight": "- Stripe Connect payouts need Acme Billing approval.\n- Asked Lexi about Stripe Connect and Acme Billing.\n- Dwight Schrute owns Beet Farm.\n- The Beet Farm invoices go through Acme Billing.\n",
	} {
		write(filepath.Join(h.AgentDir(name), "role.json"), `{"name":"`+name+`"}`)
		write(filepath.Join(h.AgentDir(name), "memory.md"), mem)
	}
	write(filepath.Join(h.Root, "research", "billing.md"), "# Billing\n\nWe compared Stripe Connect with Paddle for Acme Billing.\n\n- Paddle is simpler; Stripe Connect is cheaper.\n")
	db, err := memory.Open(memory.Path(h.Root))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Remember("human", "Beet Farm pays through Stripe Connect from January.", ""); err != nil {
		t.Fatal(err)
	}
	db.Close()
	return h
}

func memTUI(t *testing.T, w, ht int) *tuiModel {
	t.Helper()
	h := knowingHive(t)
	m := newTUIModel(nil, h, pluginCtx{}, true)
	m.w, m.ht = w, ht
	m.setNav(navMemory) // its loads run here, not in a goroutine
	m.Update(memCmd(h, "")())
	m.Update(memGraphCmd(h)())
	return m
}

func hasBraille(s string) bool {
	for _, r := range s {
		if r > 0x2800 && r <= 0x28FF {
			return true
		}
	}
	return false
}

// With an empty search box the view is the top: concepts by how much
// the office knows about them, and the notes that tie them together.
func TestTUIMemoryTopAndMap(t *testing.T) {
	m := memTUI(t, 140, 40)
	out := ansi.Strip(m.View())
	for _, want := range []string{"KNOWS MOST ABOUT", "MOST IMPORTANT MEMORIES", "Acme Billing", "Stripe Connect", "Never deploy", "top of what the office knows"} {
		if !strings.Contains(out, want) {
			t.Fatalf("top view: missing %q in:\n%s", want, out)
		}
	}
	if m.mg.graph.Concepts[0].ID != "acme billing" {
		t.Fatalf("most noted concept: %+v", m.mg.graph.Concepts[0])
	}
	// Enter on the first concept: its notes and its related concepts.
	m.Update(tkey("enter"))
	if m.modal == nil || !strings.Contains(m.modal.title, "Acme Billing") {
		t.Fatalf("concept modal: %+v", m.modal)
	}
	got := ansi.Strip(m.View())
	if !strings.Contains(got, "Related") || !strings.Contains(got, "Stripe Connect") || !strings.Contains(got, "Notes") {
		t.Fatalf("concept modal content:\n%s", got)
	}
	m.Update(tkey("esc"))

	// v: the map. Links in braille, the picked concept marked and named.
	m.Update(tkey("v"))
	if m.memEffView() != memMap {
		t.Fatalf("v did not open the map (view %d)", m.memEffView())
	}
	out = m.View()
	plain := ansi.Strip(out)
	if !hasBraille(plain) || !strings.Contains(plain, "◉") || !strings.Contains(plain, "◆") {
		t.Fatalf("map: no links, picked concept or agent marks:\n%s", plain)
	}
	if !strings.Contains(plain, "RELATED") || !strings.Contains(plain, "KNOWN BY") {
		t.Fatalf("map card missing:\n%s", plain)
	}
	// The arrows move to another concept; a click on one picks it, a
	// second click opens it.
	before := m.sel[navMemory]
	moved := false
	for _, k := range []string{"right", "left", "down", "up"} {
		m.Update(tkey(k))
		if m.sel[navMemory] != before {
			moved = true
			break
		}
	}
	if !moved {
		t.Fatal("no arrow moved the pick on the map")
	}
	m.View()
	x, y := zoneAt(t, m, "memc:0")
	m.Update(click(x, y))
	if m.sel[navMemory] != 0 || m.modal != nil {
		t.Fatalf("first click: sel %d modal %v", m.sel[navMemory], m.modal != nil)
	}
	m.View()
	x, y = zoneAt(t, m, "memc:0")
	m.Update(click(x, y))
	if m.modal == nil || !strings.Contains(m.modal.title, "Concept") {
		t.Fatal("second click did not open the concept")
	}
	m.Update(tkey("esc"))

	// v again: the newest, as before.
	m.Update(tkey("v"))
	if m.memEffView() != memNewest || !strings.Contains(ansi.Strip(m.View()), "newest 1 of 1") {
		t.Fatalf("newest view:\n%s", ansi.Strip(m.View()))
	}
}

// Top and map fit every size: exactly h lines of w cells.
func TestTUIMemoryViewsFit(t *testing.T) {
	m := memTUI(t, 80, 24)
	for _, sz := range [][2]int{{200, 50}, {100, 30}, {80, 24}, {60, 16}, {40, 10}} {
		for v := 0; v < nMemViews; v++ {
			m.w, m.ht, m.mg.view = sz[0], sz[1], v
			for _, sel := range []int{0, 3, 40} {
				m.sel[navMemory] = sel
				m.clampSel()
				lines := strings.Split(m.View(), "\n")
				if len(lines) != sz[1] {
					t.Fatalf("%v view %d: %d lines", sz, v, len(lines))
				}
				for i, l := range lines {
					if w := ansi.StringWidth(l); w != sz[0] {
						t.Fatalf("%v view %d line %d: %d cells: %q", sz, v, i, w, ansi.Strip(l))
					}
				}
			}
		}
	}
}
