package avatar

import (
	"regexp"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"
)

var sgrRe = regexp.MustCompile("\x1b\\[[0-9;]*m")

var sample = []string{"god", "jim", "pam", "dwight", "angela", "kevin", "oscar", "webdev", "qa", "devops", "w01", "w02", "w03"}

// colorEnv sets the terminal: style is truecolor, pixel or nocolor.
func colorEnv(t *testing.T, style string) {
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("NO_COLOR", "")
	t.Setenv("COLORTERM", "")
	switch style {
	case "truecolor":
		t.Setenv("COLORTERM", "truecolor")
	case "nocolor":
		t.Setenv("NO_COLOR", "1")
	}
}

func TestLayersAreSquare(t *testing.T) {
	check := func(what string, l layer) {
		for y, r := range l {
			if r != "" && len(r) != px {
				t.Fatalf("%s row %d: %d wide", what, y, len(r))
			}
		}
	}
	check("base", base)
	for _, h := range hairs {
		check(h.name+" back", h.back)
		check(h.name+" front", h.front)
	}
	for i, l := range eyeStyles {
		check("eyes "+strconv.Itoa(i), l)
	}
	for i, l := range mouths {
		check("mouth "+strconv.Itoa(i), l)
	}
	for n, l := range props {
		check(n, l)
	}
}

// Every style: PortraitSize lines of PortraitSize cells, stable per name.
func TestPortraitShapeAndStable(t *testing.T) {
	for _, style := range []string{"pixel", "truecolor", "nocolor"} {
		colorEnv(t, style)
		for _, m := range []Mode{Nerd, ASCII} {
			w, h := PortraitSize(m)
			for _, n := range sample {
				p := Portrait(n, "dev", "claude", m)
				if len(p) != h {
					t.Fatalf("%s %s %s: %d lines, want %d", style, m, n, len(p), h)
				}
				for _, l := range p {
					if c := utf8.RuneCountInString(sgrRe.ReplaceAllString(l, "")); c != w {
						t.Fatalf("%s %s %s: %d cells, want %d: %q", style, m, n, c, w, l)
					}
				}
				if strings.Join(p, "\n") != strings.Join(Portrait(n, "dev", "codex/gpt", m), "\n") {
					t.Fatalf("%s %s: not stable", style, n)
				}
			}
		}
	}
	if w, h := PortraitSize(None); w != 0 || h != 0 || Portrait("jim", "", "", None) != nil {
		t.Fatal("none")
	}
}

func TestNoColorHasNoEscapes(t *testing.T) {
	colorEnv(t, "nocolor")
	for _, n := range sample {
		for _, m := range []Mode{Nerd, ASCII} {
			a := Of(n, "qa", "claude", m)
			if s := strings.Join(a.Portrait(), "") + strings.Join(a.Tinted(), ""); strings.ContainsRune(s, 0x1b) {
				t.Fatalf("%s %s: %q", n, m, s)
			}
		}
	}
	colorEnv(t, "pixel")
	if s := strings.Join(Portrait("jim", "", "", ASCII), ""); strings.ContainsRune(s, 0x1b) {
		t.Fatal("ascii portrait has escapes (Tinted adds the color)")
	}
	if !strings.HasPrefix(Of("jim", "", "", ASCII).Tinted()[0], "\x1b[38;5;") {
		t.Fatal("ascii not tinted")
	}
}

// Decoding the truecolor half blocks gives back the pixels.
func TestHalfBlocksRoundTrip(t *testing.T) {
	for _, n := range sample {
		a := Of(n, "", "", Nerd)
		want := a.pixels()
		var got [px][px]*rgb
		for row, line := range halfBlocks(want, true) {
			var fg, bg *rgb
			x := 0
			for len(line) > 0 {
				if loc := sgrRe.FindStringIndex(line); loc != nil && loc[0] == 0 {
					codes := strings.Split(line[2:loc[1]-1], ";")
					for i := 0; i < len(codes); i++ {
						switch codes[i] {
						case "0":
							fg, bg = nil, nil
						case "49":
							bg = nil
						case "38", "48":
							r, _ := strconv.Atoi(codes[i+2])
							g, _ := strconv.Atoi(codes[i+3])
							b, _ := strconv.Atoi(codes[i+4])
							c := &rgb{uint8(r), uint8(g), uint8(b)}
							if codes[i] == "38" {
								fg = c
							} else {
								bg = c
							}
							i += 4
						}
					}
					line = line[loc[1]:]
					continue
				}
				r, size := utf8.DecodeRuneInString(line)
				line = line[size:]
				switch r {
				case '▀':
					got[2*row][x], got[2*row+1][x] = fg, bg
				case '▄':
					got[2*row+1][x] = fg
				case '█':
					got[2*row][x], got[2*row+1][x] = fg, fg
				}
				x++
			}
		}
		for y := range want {
			for x := range want[y] {
				w, g := want[y][x], got[y][x]
				if (w == nil) != (g == nil) || w != nil && *w != *g {
					t.Fatalf("%s: pixel %d,%d: %v want %v", n, x, y, g, w)
				}
			}
		}
	}
}

// 256-color output never uses the theme's 16 colors.
func TestNo16Colors(t *testing.T) {
	colorEnv(t, "pixel")
	re := regexp.MustCompile(`[34]8;5;(\d+)`)
	for _, n := range sample {
		for _, m := range re.FindAllStringSubmatch(strings.Join(Portrait(n, "devops", "", Nerd), ""), -1) {
			if v, _ := strconv.Atoi(m[1]); v < 16 {
				t.Fatalf("%s: color %d", n, v)
			}
		}
	}
}

func TestProps(t *testing.T) {
	for role, want := range map[string]string{"": "", "QA tester": "magnifier", "devops": "hardhat", "frontend": "laptop", "backend dev": "laptop",
		"designer": "beret", "docs writer": "glasses", "researcher": "glasses", "support": "headset", "security audit": "shades", "orchestrator": "crown"} {
		if got := Of("zed", role, "", Nerd).Prop(); got != want {
			t.Fatalf("%q: %q want %q", role, got, want)
		}
	}
	if Of("god", "", "", Nerd).Prop() != "crown" || Of("webdev", "", "", Nerd).Prop() != "laptop" {
		t.Fatal("by name")
	}
}

// Golden: the art must not change by accident (update on purpose).
func TestGolden(t *testing.T) {
	colorEnv(t, "nocolor")
	got := strings.Join(Portrait("dwight", "", "", Nerd), "\n")
	if got != goldenDwight {
		t.Fatalf("dwight ascii:\n%s\n%q", got, got)
	}
	colorEnv(t, "pixel")
	got = strings.Join(Portrait("god", "", "", Nerd), "\n")
	if got != goldenGod {
		t.Fatalf("god pixel:\n%q", got)
	}
}

const goldenDwight = "  .-----.  \n |_______|_\n(| ^   ^ |)\n |   >   | \n |  '-'  | \n \\_______/ "

const goldenGod = "  \x1b[38;5;237m█\x1b[38;5;221m▄\x1b[38;5;237m██\x1b[48;5;221m▀\x1b[49m██\x1b[48;5;221m▀\x1b[49m▄   \x1b[0m\n  \x1b[38;5;237m█\x1b[38;5;221;48;5;136m▀▀▀\x1b[38;5;167m▀\x1b[38;5;221m▀▀▀\x1b[38;5;136;49m█\x1b[38;5;237m█  \x1b[0m\n \x1b[38;5;237m█\x1b[38;5;246m█\x1b[48;5;223m▀\x1b[38;5;223;49m█\x1b[48;5;234m▀\x1b[38;5;246;48;5;223m▀▀\x1b[48;5;234m▀\x1b[38;5;223;49m█\x1b[38;5;246;48;5;223m▀\x1b[49m█\x1b[38;5;237m█ \x1b[0m\n \x1b[38;5;237m▀\x1b[38;5;223;48;5;237m▀\x1b[49m██\x1b[38;5;234;48;5;223m▀\x1b[38;5;223;49m█\x1b[48;5;180m▀\x1b[38;5;234;48;5;223m▀\x1b[38;5;223;49m█\x1b[48;5;180m▀\x1b[38;5;180;48;5;237m▀\x1b[38;5;237;49m▀ \x1b[0m\n  \x1b[38;5;237m▀\x1b[38;5;223;48;5;237m▀\x1b[48;5;180m▀\x1b[49m█\x1b[38;5;89;48;5;223m▀▀▀\x1b[38;5;180;49m█\x1b[48;5;237m▀\x1b[38;5;237;49m▀  \x1b[0m\n  \x1b[38;5;237m▄\x1b[38;5;52m▄\x1b[38;5;237;48;5;255m▀▀\x1b[38;5;223;48;5;221m▀\x1b[38;5;180m▀\x1b[38;5;237;48;5;255m▀▀\x1b[38;5;52;49m▄\x1b[38;5;237m▄  \x1b[0m\n\x1b[38;5;237m▄\x1b[48;5;52m▀\x1b[38;5;52;49m███\x1b[38;5;255;48;5;52m▀\x1b[38;5;221;48;5;255m▀\x1b[38;5;136;48;5;221m▀\x1b[38;5;255;48;5;136m▀\x1b[38;5;52;49m█\x1b[48;5;52m▀\x1b[49m█\x1b[38;5;237;48;5;52m▀\x1b[49m▄\x1b[0m"
