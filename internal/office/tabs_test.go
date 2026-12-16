package office

import (
	"slices"
	"testing"

	"scranton-branch-herdr/internal/herdr"
)

func TestParseTabsMode(t *testing.T) {
	for in, want := range map[string]string{"": "", " Close ": "close", "OWN": "own", "here": "ask", "keep": "keep", "ask": "ask"} {
		if got, err := ParseTabsMode(in); err != nil || got != want {
			t.Errorf("ParseTabsMode(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	if _, err := ParseTabsMode("wipe"); err == nil {
		t.Error("wipe accepted")
	}
}

func TestOpenTabsPref(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("SB_HOME", "")
	if OpenTabsPref() != TabsOwn {
		t.Fatalf("default %q, want own", OpenTabsPref())
	}
	if err := SetOpenTabsPref("close"); err != nil || OpenTabsPref() != "close" {
		t.Fatalf("set close: %v, %q", err, OpenTabsPref())
	}
	if SetOpenTabsPref("") == nil || SetOpenTabsPref("nuke") == nil || OpenTabsPref() != "close" {
		t.Fatal("bad choice accepted")
	}
}

func TestClassifyStray(t *testing.T) {
	tabs := []herdr.Tab{{TabID: "t1", Label: "god"}, {TabID: "t2", Label: "shell"}, {TabID: "t3", Label: "dev"},
		{TabID: "t4", Label: "popup"}, {TabID: "t5", Label: "mine"}, {TabID: "t6", Label: "dash"}}
	panes := []herdr.Pane{{PaneID: "p1", TabID: "t1"}, {PaneID: "p2", TabID: "t2"}, {PaneID: "p3", TabID: "t3"},
		{PaneID: "p4", TabID: "t4"}, {PaneID: "p5", TabID: "t5"}, {PaneID: "p6", TabID: "t6"}}
	procs := map[string][]herdr.PaneProc{
		"p2": {{Name: "bash"}},
		"p3": {{Name: "node", Cmdline: "npm run dev"}},
		"p4": {{Name: "sb", Cmdline: "sb manage"}},
		"p5": {{Name: "-zsh"}},
		"p6": {{Name: "sb.exe"}},
	}
	got := ClassifyStray(tabs, panes, procs, map[string]bool{"p1": true}, "p5")
	ids := []string{}
	for _, s := range got {
		ids = append(ids, s.TabID)
	}
	if !slices.Equal(ids, []string{"t2", "t3"}) {
		t.Fatalf("stray %v, want t2 t3 (agent t1, sb t4/t6 and caller t5 stay)", ids)
	}
	if len(got[0].Busy) != 0 || len(got[1].Busy) != 1 || got[1].Busy[0] != "npm run dev" || BusyCount(got) != 1 {
		t.Fatalf("busy: %+v", got)
	}
	if len(ClassifyStray(tabs, panes, procs, nil, "")) != 4 {
		t.Fatal("without keep and caller only the sb tabs stay")
	}
}
