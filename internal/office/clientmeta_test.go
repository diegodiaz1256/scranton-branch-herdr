package office

import (
	"strings"
	"testing"
	"time"

	"scranton-branch-herdr/internal/avatar"
	"scranton-branch-herdr/internal/herdr"
)

// The compact portrait decodes back to the same pixels: a palette, then
// one key per pixel ('.' transparent).
func TestAvatarCompact(t *testing.T) {
	a := avatar.Of("jim", "qa tester", "claude", avatar.Nerd)
	parts := strings.SplitN(a.Compact(), ";", 3)
	if len(parts) != 3 || parts[0] != "14x14" || len(parts[2]) != 14*14 {
		t.Fatalf("compact %q", a.Compact())
	}
	pal := strings.Split(parts[1], ",")
	const keys = "0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ"
	want := a.Pixels()
	for i, k := range parts[2] {
		got := ""
		if k != '.' {
			got = pal[strings.IndexRune(keys, k)]
		}
		if got != want[i/14][i%14] {
			t.Fatalf("pixel %d: %q, want %q", i, got, want[i/14][i%14])
		}
	}
}

// A live agent's tokens carry its sb name, engine, state and portrait;
// a waiting permission request makes its state "approval".
func TestAgentTokens(t *testing.T) {
	h, _ := testHive(t)
	now := time.Now()
	tok := agentTokens(h, "god", herdr.Agent{Status: "idle"}, 0, now)
	if tok["sb_name"] != "god" || tok["sb_state"] != "idle" || tok["sb_asking"] != "0" || tok["sb_avatar_color"] != "#ffd700" {
		t.Fatalf("tokens %v", tok)
	}
	if !strings.HasPrefix(tok["sb_avatar"].(string), "14x14;#") {
		t.Fatalf("avatar %v", tok["sb_avatar"])
	}
	if s := agentState(h, "god", "working", 2, now); s != "approval" {
		t.Fatalf("asking: %s", s)
	}
	if s := agentState(h, "god", "unknown", 0, now); s != "starting" {
		t.Fatalf("unknown: %s", s)
	}
	if len(tok) > 16 {
		t.Fatalf("%d tokens: herdr takes 16 per report", len(tok))
	}
}
