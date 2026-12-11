package avatar

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestStableAndRoles(t *testing.T) {
	a, b := Of("jim", "backend dev", "claude/opus", Nerd), Of("jim", "backend dev", "claude", Nerd)
	if a.Icon != b.Icon || a.Color != b.Color || strings.Join(a.Portrait(), "|") != strings.Join(b.Portrait(), "|") {
		t.Fatal("not stable")
	}
	for role, want := range map[string]string{"QA tester": "T", "frontend": "W", "docs writer": "D", "researcher": "R", "devops": "O",
		"data engineer": "S", "backend dev": "B", "": "@", "designer": "A", "security audit": "!"} {
		if got := Glyph(role, "claude", "zed", ASCII); got != want {
			t.Fatalf("%q: %q want %q", role, got, want)
		}
	}
	if Glyph("orchestrator", "claude", "boss", ASCII) != "*" || Glyph("", "", "god", Nerd) != godNerd || Color("god") != 220 {
		t.Fatal("god")
	}
	if Of("jim", "", "codex", ASCII).Badge != "x" || Of("jim", "", "weird", Nerd).Badge != "" {
		t.Fatal("badge")
	}
	if Glyph("qa", "claude", "jim", None) != "" || Portrait("jim", "", "", None) != nil || Of("jim", "", "", None).Prefix() != "" {
		t.Fatal("none")
	}
}

// Portraits: 4 lines, ASCII, PortraitWidth cells; glyphs one rune each
// (Nerd Font glyphs are single-cell private-use code points).
func TestPortraitAndGlyphShape(t *testing.T) {
	for _, n := range []string{"god", "jim", "pam", "dwight", "kevin", "w01", "w02", "w03"} {
		p := Portrait(n, "dev", "claude", ASCII)
		if len(p) != 4 {
			t.Fatalf("%s: %d lines", n, len(p))
		}
		for _, l := range p {
			if len(l) != PortraitWidth || utf8.RuneCountInString(l) != PortraitWidth {
				t.Fatalf("%s: %q", n, l)
			}
		}
		for _, m := range []Mode{Nerd, ASCII} {
			if g := Glyph("dev", "claude", n, m); utf8.RuneCountInString(g) != 1 {
				t.Fatalf("%s %s: %q", n, m, g)
			}
		}
	}
}

func TestResolve(t *testing.T) {
	t.Setenv("SB_ICONS", "")
	if Resolve("") != Nerd || Resolve("ASCII") != ASCII || Resolve("off") != None || Resolve("bogus") != Nerd {
		t.Fatal("office setting")
	}
	t.Setenv("SB_ICONS", "ascii")
	if Resolve("nerd") != ASCII {
		t.Fatal("env wins")
	}
}
