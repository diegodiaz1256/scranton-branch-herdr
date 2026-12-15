package cost

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"scranton-branch-herdr/internal/hive"
)

func TestParseClaudeRateLimits(t *testing.T) {
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	var raw any
	_ = json.Unmarshal([]byte(`{"five_hour":{"used_percentage":42,"resets_at":"2026-12-15T12:05:00Z"},
		"seven_day":{"used_percentage":130,"resets_at":1797328800},
		"seven_day_opus":{"used_percentage":-3},"seven_day_sonnet":{"resets_at":1}}`), &raw)
	r := ParseClaudeRateLimits(raw, now)
	if r == nil || r.FiveHour == nil || r.Week == nil || r.Opus == nil || r.Sonnet != nil {
		t.Fatalf("windows: %+v", r)
	}
	if r.FiveHour.Pct != 42 || r.Week.Pct != 100 || r.Opus.Pct != 0 {
		t.Fatalf("pct not clamped: %+v %+v %+v", r.FiveHour, r.Week, r.Opus)
	}
	if !r.Week.ResetsAt.Equal(time.Unix(1797328800, 0)) || !r.Opus.ResetsAt.IsZero() {
		t.Fatalf("reset: %v %v", r.Week.ResetsAt, r.Opus.ResetsAt)
	}
	if got := UntilReset(r.FiveHour.ResetsAt, now); got != "2h 05m" {
		t.Fatalf("until: %q", got)
	}
	for _, bad := range []string{`null`, `{}`, `{"five_hour":{"resets_at":"x"}}`, `"x"`} {
		var v any
		_ = json.Unmarshal([]byte(bad), &v)
		if ParseClaudeRateLimits(v, now) != nil {
			t.Fatalf("%s: windows from nothing", bad)
		}
	}
}

func TestUntilReset(t *testing.T) {
	now := time.Now()
	for d, want := range map[time.Duration]string{-time.Minute: "now", 12 * time.Minute: "12m",
		125 * time.Minute: "2h 05m", (3*24 + 4) * time.Hour: "3d 4h"} {
		if got := UntilReset(now.Add(d), now); got != want {
			t.Fatalf("%v: %q, want %q", d, got, want)
		}
	}
	w, reset := Window{Pct: 90, ResetsAt: now.Add(-time.Second), Minutes: 300}.Current(now)
	if !reset || w.Pct != 0 || w.Minutes != 300 {
		t.Fatalf("passed reset kept: %+v", w)
	}
}

func TestSaveLoadRateLimits(t *testing.T) {
	h, err := hive.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if LoadRateLimits(h) != nil {
		t.Fatal("limits from nothing")
	}
	now := time.Now().Truncate(time.Second)
	r := &RateLimits{Provider: "claude", At: now, Agent: "jim", FiveHour: &Window{Pct: 10}}
	if err := SaveRateLimits(h, r); err != nil {
		t.Fatal(err)
	}
	// The same reading soon after: not written again.
	r2 := *r
	r2.At = now.Add(5 * time.Second)
	_ = SaveRateLimits(h, &r2)
	if got := LoadRateLimits(h); got == nil || !got.At.Equal(now) || got.FiveHour.Pct != 10 {
		t.Fatalf("got %+v", got)
	}
	// A change is.
	r2.FiveHour = &Window{Pct: 11}
	_ = SaveRateLimits(h, &r2)
	if got := LoadRateLimits(h); got == nil || got.FiveHour.Pct != 11 {
		t.Fatalf("got %+v", got)
	}
}

func TestCodexRateLimits(t *testing.T) {
	f, err := os.Open(filepath.Join("testdata", "codex-ratelimits.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	r := ParseCodexRateLimits(f)
	if r == nil || r.FiveHour == nil || r.Week == nil {
		t.Fatalf("windows: %+v", r)
	}
	at := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	if r.FiveHour.Pct != 42.5 || r.Week.Pct != 61 || !r.At.Equal(at) || r.Model != "gpt-5.5-codex" {
		t.Fatalf("newest not taken: %+v %+v %+v", r, r.FiveHour, r.Week)
	}
	if !r.FiveHour.ResetsAt.Equal(time.Unix(1797328800, 0)) || !r.Week.ResetsAt.Equal(at.Add(2*time.Hour)) {
		t.Fatalf("resets: %v %v", r.FiveHour.ResetsAt, r.Week.ResetsAt)
	}

	// From an agent's CODEX_HOME, newest rollout first.
	h, err := hive.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join("testdata", "codex-ratelimits.jsonl"))
	dir := filepath.Join(h.AgentDir("jim"), ".codex", "sessions", "2026", "12", "15")
	put(t, filepath.Join(dir, "rollout-new.jsonl"), `{"timestamp":"2026-12-15T11:00:00Z","type":"session_meta","payload":{"id":"b"}}`)
	put(t, filepath.Join(dir, "rollout-old.jsonl"), string(b))
	old := time.Now().Add(-time.Hour)
	_ = os.Chtimes(filepath.Join(dir, "rollout-old.jsonl"), old, old)
	got := CodexRateLimits(h, []string{"jim", "../x"})
	if got == nil || got.Agent != "jim" || got.FiveHour.Pct != 42.5 {
		t.Fatalf("got %+v", got)
	}
	if CodexRateLimits(h, []string{"pam"}) != nil {
		t.Fatal("windows for an agent without codex")
	}
}
