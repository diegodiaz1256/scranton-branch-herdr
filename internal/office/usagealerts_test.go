package office

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"scranton-branch-herdr/internal/cost"
	"scranton-branch-herdr/internal/hive"
)

// One toast per level per window; a reset starts the levels over.
func TestUsageAlerts(t *testing.T) {
	now := time.Date(2030, 1, 1, 10, 0, 0, 0, time.UTC)
	reset := now.Add(2 * time.Hour)
	rl := func(pct float64, reset time.Time) []cost.RateLimits {
		return []cost.RateLimits{{Provider: "claude", Agent: "god",
			FiveHour: &cost.Window{Pct: pct, ResetsAt: reset, Minutes: 300},
			Week:     &cost.Window{Pct: 10, ResetsAt: now.Add(72 * time.Hour), Minutes: 7 * 24 * 60}}}
	}
	levels := []int{80, 95}
	var st usageAlertState
	steps := []struct {
		pct   float64
		reset time.Time
		want  string
	}{
		{50, reset, ""},
		{81, reset, "5-hour window at 81%"},
		{85, reset, ""},
		{97, reset.Add(10 * time.Second), "5-hour window at 97%"}, // jitter: same window
		{99, reset, ""},
		{20, reset.Add(5 * time.Hour), ""}, // a new window
		{96, reset.Add(5 * time.Hour), "5-hour window at 96%"},
	}
	for i, s := range steps {
		var got [][2]string
		got, st = usageAlerts(st, rl(s.pct, s.reset), levels, now)
		if s.want == "" && len(got) != 0 || s.want != "" && (len(got) != 1 || !strings.Contains(got[0][0], s.want) || !strings.Contains(got[0][1], "god")) {
			t.Fatalf("step %d (%v%%): %v", i, s.pct, got)
		}
	}
	// A window whose reset passed reads 0 (Current): no alert from old data.
	st = usageAlertState{}
	if got, _ := usageAlerts(st, rl(99, now.Add(-time.Minute)), levels, now); len(got) != 0 {
		t.Fatalf("stale window: %v", got)
	}
	// Both levels crossed at once: one toast at the higher one.
	if got, _ := usageAlerts(usageAlertState{}, rl(96, reset), levels, now); len(got) != 1 || !strings.Contains(got[0][0], "96%") {
		t.Fatalf("jump: %v", got)
	}
}

func TestUsageAlertLevels(t *testing.T) {
	for in, want := range map[string]string{"": "[80 95]", "90, 70%": "[70 90]", "off": "[]", "bogus": "[80 95]"} {
		got, _ := json.Marshal(hive.Office{UsageAlerts: in}.UsageAlertLevels())
		if w := want; string(got) != strings.ReplaceAll(w, " ", ",") && !(want == "[]" && string(got) == "null") {
			t.Fatalf("%q: %s", in, got)
		}
	}
	if _, err := hive.ParseUsageAlerts("150"); err == nil {
		t.Fatal("150% accepted")
	}
}

// The router's check is throttled and keeps its state in .cost.
func TestUsageAlertsState(t *testing.T) {
	h, _ := testHive(t)
	now := time.Now()
	_ = cost.SaveRateLimits(h, &cost.RateLimits{Provider: "claude", At: now, FiveHour: &cost.Window{Pct: 90, ResetsAt: now.Add(time.Hour), Minutes: 300}})
	UsageAlerts(nil, h, now)
	b, err := os.ReadFile(usageAlertPath(h))
	if err != nil {
		t.Fatal(err)
	}
	var st usageAlertState
	_ = json.Unmarshal(b, &st)
	if st.Seen["claude/5h"].Level != 80 {
		t.Fatalf("state: %s", b)
	}
	if lb, _ := os.ReadFile(h.LogPath()); !strings.Contains(string(lb), `"usage-alert"`) {
		t.Fatal("not logged")
	}
}
