package main

import (
	"fmt"
	"os"
	"strings"

	"golang.org/x/term"

	"scranton-branch-herdr/internal/avatar"
)

func init() {
	register("avatars", "print agent portraits for review: avatars [--ascii|--256|--truecolor|--json] [name[:role]...]", cmdAvatars)
}

// cmdAvatars prints a grid of portraits, a name (and its role prop) under
// each: the office's look at a glance, and a way to check the art.
func cmdAvatars(args []string) error {
	mode := avatar.Resolve("")
	if mode == avatar.None {
		mode = avatar.Nerd
	}
	var names []string
	asJSON := false
	for _, a := range args {
		switch a {
		case "--json":
			asJSON = true
		case "--ascii":
			mode = avatar.ASCII
		case "--256":
			os.Setenv("COLORTERM", "")
		case "--truecolor":
			os.Setenv("COLORTERM", "truecolor")
		default:
			if strings.HasPrefix(a, "-") {
				return fmt.Errorf("unknown flag %s", a)
			}
			names = append(names, a)
		}
	}
	if len(names) == 0 {
		names = []string{"god", "jim", "pam", "dwight", "angela", "kevin", "oscar", "webdev", "qa", "devops", "ryan:designer", "erin:support", "toby:security", "meredith:researcher"}
	}
	if asJSON {
		return printJSON(avatarsJSON(names, mode))
	}
	color := os.Getenv("NO_COLOR") == "" && os.Getenv("TERM") != "dumb"
	pw, ph := avatar.PortraitSize(mode)
	cell := max(pw, 12) + 2
	width := 80
	if w, _, err := term.GetSize(1); err == nil && w > 0 {
		width = w
	}
	perRow := max(1, width/cell)
	center := func(s string) string {
		s = cutWidth(s, cell-1)
		l := (cell - strWidth(s)) / 2
		return strings.Repeat(" ", l) + pad(s, cell-l)
	}
	for i := 0; i < len(names); i += perRow {
		row := names[i:min(i+perRow, len(names))]
		var avs []avatar.Avatar
		var labels [][2]string
		for _, n := range row {
			name, role, _ := strings.Cut(n, ":")
			a := avatar.Of(name, role, "", mode)
			avs = append(avs, a)
			sub := role // the role, else the prop it brings
			if p := a.Prop(); p != "" && (role == "" || strWidth(role)+strWidth(p)+3 < cell) {
				sub = strings.TrimSpace(role + " (" + p + ")")
			}
			labels = append(labels, [2]string{name, sub})
		}
		for y := 0; y < ph; y++ {
			var b strings.Builder
			for _, a := range avs {
				l := (cell - pw) / 2
				face := a.Tinted()[y]
				b.WriteString(strings.Repeat(" ", l) + face + strings.Repeat(" ", cell-pw-l))
			}
			fmt.Println(strings.TrimRight(b.String(), " "))
		}
		for k := 0; k < 2; k++ {
			var b strings.Builder
			for j, a := range avs {
				s := center(labels[j][k])
				if color && k == 0 {
					s = a.Fg() + s + "\x1b[0m"
				}
				b.WriteString(s)
			}
			fmt.Println(strings.TrimRight(b.String(), " "))
		}
		fmt.Println()
	}
	return nil
}
