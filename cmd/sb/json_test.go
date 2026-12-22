package main

import (
	"encoding/json"
	"regexp"
	"slices"
	"testing"

	"scranton-branch-herdr/internal/avatar"
	"scranton-branch-herdr/internal/hive"
)

// --json is taken out wherever it is, and the rest is kept in order.
func TestHasJSON(t *testing.T) {
	args := []string{"list", "--json", "x"}
	rest, ok := hasJSON(args)
	if !ok || !slices.Equal(rest, []string{"list", "x"}) || !slices.Equal(args, []string{"list", "--json", "x"}) {
		t.Fatalf("%v %v (args %v)", rest, ok, args)
	}
	if rest, ok := hasJSON([]string{"list"}); ok || !slices.Equal(rest, []string{"list"}) {
		t.Fatal("no flag")
	}
}

// A portrait in JSON: 14x14 colors as #rrggbb or "" (transparent), the
// same art and color as the text portraits, under the names clients read.
func TestAvatarsJSON(t *testing.T) {
	out := avatarsJSON([]string{"god", "jim:qa tester"}, avatar.Nerd)
	if len(out) != 2 || out[0].Name != "god" || out[0].Color != 220 || out[0].ColorHex != "#ffd700" || out[0].Prop != "crown" {
		t.Fatalf("god: %+v", out[0])
	}
	if out[1].Role != "qa tester" || out[1].Icon != avatar.Of("jim", "qa tester", "", avatar.Nerd).Icon {
		t.Fatalf("jim: %+v", out[1])
	}
	hexRe := regexp.MustCompile(`^(#[0-9a-f]{6})?$`)
	filled := 0
	for _, a := range out {
		if len(a.Pixels) != 14 {
			t.Fatalf("%s: %d rows", a.Name, len(a.Pixels))
		}
		for _, row := range a.Pixels {
			if len(row) != 14 {
				t.Fatalf("%s: row of %d", a.Name, len(row))
			}
			for _, p := range row {
				if !hexRe.MatchString(p) {
					t.Fatalf("%s: pixel %q", a.Name, p)
				}
				if p != "" {
					filled++
				}
			}
		}
	}
	if filled == 0 {
		t.Fatal("empty portraits")
	}
	b, _ := json.Marshal(out[0])
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	for _, k := range []string{"name", "role", "color", "color_hex", "icon", "prop", "pixels"} {
		if _, ok := m[k]; !ok {
			t.Fatalf("no %q in %s", k, b)
		}
	}
}

// With nothing waiting, the client actions say so instead of guessing.
func TestPickNothingWaiting(t *testing.T) {
	h := &hive.Hive{Root: t.TempDir()}
	if _, err := pickAsk(h, "god"); err == nil {
		t.Fatal("pickAsk with no request")
	}
	if _, err := pickHire(h, ""); err == nil {
		t.Fatal("pickHire with no request")
	}
}
