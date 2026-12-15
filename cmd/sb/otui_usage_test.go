package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"scranton-branch-herdr/internal/cost"
)

func TestUsageWindowsRender(t *testing.T) {
	for _, sz := range [][2]int{{200, 50}, {100, 24}} {
		m := fakeTUI(sz[0], sz[1])
		now := m.usageNow()
		m.d.Usage = []cost.RateLimits{
			{Provider: "claude", At: now.Add(-2 * time.Minute), Model: "Opus 4.5",
				FiveHour: &cost.Window{Pct: 42, ResetsAt: now.Add(125 * time.Minute), Minutes: 300},
				Week:     &cost.Window{Pct: 61, ResetsAt: now.Add(76 * time.Hour), Minutes: 10080},
				Opus:     &cost.Window{Pct: 96, ResetsAt: now.Add(76 * time.Hour), Minutes: 10080}},
			{Provider: "codex", At: now.Add(-3 * time.Hour),
				FiveHour: &cost.Window{Pct: 90, ResetsAt: now.Add(-time.Minute), Minutes: 300}},
		}
		m.setNav(navCost)
		out := ansi.Strip(m.View())
		want := []string{"Usage windows", "Claude", "Codex", "42%", "61%", "2h 05m", "3d 4h", "seen 2m ago", "seen 3h ago", "$1.25"}
		if sz[1] >= 30 {
			want = append(want, "opus wk", "96%", "resets in 2h 05m", "reset since", "Opus 4.5")
		}
		for _, w := range want {
			if !strings.Contains(out, w) {
				t.Fatalf("%v: missing %q in\n%s", sz, w, out)
			}
		}
		if os.Getenv("SB_TUI_DUMP") != "" {
			t.Log("\n" + out)
		}
		if sz[0] >= 200 && !strings.Contains(strings.SplitN(out, "\n", 2)[0], "5h 42% · wk 61%") {
			t.Fatalf("no header badge:\n%s", strings.SplitN(out, "\n", 2)[0])
		}
		for i, l := range strings.Split(m.View(), "\n") {
			if w := ansi.StringWidth(l); w != sz[0] {
				t.Fatalf("%v line %d: %d cells", sz, i, w)
			}
		}
	}
	m := fakeTUI(100, 30)
	m.setNav(navCost)
	if out := ansi.Strip(m.View()); !strings.Contains(out, "None seen yet") {
		t.Fatalf("no empty state:\n%s", out)
	}
}

func TestStatusLineSavesWindows(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	in := `{"model":{"id":"claude-opus","display_name":"Opus"},"rate_limits":{"five_hour":{"used_percentage":42.4,"resets_at":"2026-12-15T12:00:00Z"},"seven_day":{"used_percentage":61}}}`
	if got := statusLine(strings.NewReader(in), root, "jim", now); got != "Opus · 5h 42% · week 61%" {
		t.Fatalf("line %q", got)
	}
	b, err := os.ReadFile(filepath.Join(root, ".cost", "ratelimits.json"))
	if err != nil || !strings.Contains(string(b), `"agent": "jim"`) {
		t.Fatalf("not saved: %v %s", err, b)
	}
	// No windows (an API key), no office, garbage: a line, nothing saved.
	if got := statusLine(strings.NewReader(`{"model":{"display_name":"Sonnet"}}`), "", "", now); got != "Sonnet" {
		t.Fatalf("line %q", got)
	}
	if got := statusLine(strings.NewReader(`not json`), filepath.Join(root, "nope"), "", now); got != "sb" {
		t.Fatalf("line %q", got)
	}
	if _, err := os.Stat(filepath.Join(root, "nope")); err == nil {
		t.Fatal("created an office")
	}
}
