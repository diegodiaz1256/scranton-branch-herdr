package main

// Markdown for the terminal, enough for what agents write: headings,
// lists (nested, numbered, check boxes), quotes, fenced code, tables,
// rules, and bold, emphasis, code and links inside a line. The text is
// cleaned before it is styled, so no escape sequence of a file reaches the
// terminal; what it does not know it shows as it is.

import (
	"regexp"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"scranton-branch-herdr/internal/hive"
)

var (
	reMdHead  = regexp.MustCompile(`^(#{1,6})\s+(.*?)\s*#*$`)
	reMdItem  = regexp.MustCompile(`^(\s*)([-*+]|\d{1,3}[.)])\s+(.*)$`)
	reMdRule  = regexp.MustCompile(`^\s*([-*_])(\s*[-*_]){2,}\s*$`)
	reMdSep   = regexp.MustCompile(`^\s*\|?\s*:?-{2,}:?\s*(\|\s*:?-{2,}:?\s*)*\|?\s*$`)
	reMdFence = regexp.MustCompile("^\\s*(```+|~~~+)\\s*([\\w+#.-]*)")
)

// span is a run of text in one style; link, when set, is where it goes
// (an OSC 8 hyperlink).
type span struct {
	s    string
	st   lipgloss.Style
	link string
}

// mdSpans splits a line into styled spans. base is the line's own style.
func mdSpans(s string, base lipgloss.Style) []span { return mdSpansL(s, base, nil) }

// mdSpansL is mdSpans with the links lk resolves (nil: none).
func mdSpansL(s string, base lipgloss.Style, lk *mdLinker) []span {
	var out []span
	var cur strings.Builder
	bold, em, strike := false, false, false
	style := func() lipgloss.Style {
		st := base
		if bold {
			st = st.Bold(true).Foreground(colCream)
		}
		if em {
			st = st.Italic(true).Foreground(colPeach)
		}
		if strike {
			st = st.Strikethrough(true)
		}
		return st
	}
	flush := func() {
		if cur.Len() > 0 {
			out = append(out, span{cur.String(), style(), ""})
			cur.Reset()
		}
	}
	rs := []rune(s)
	at := func(i int) rune {
		if i < 0 || i >= len(rs) {
			return ' '
		}
		return rs[i]
	}
	word := func(r rune) bool { return r != ' ' && r != '\t' && !strings.ContainsRune(".,;:!?()[]{}\"'`*_~", r) }
	for i := 0; i < len(rs); i++ {
		r := rs[i]
		rest := string(rs[i:])
		switch {
		case r == '\\' && strings.ContainsRune("\\`*_{}[]()#+-.!|~", at(i+1)) && at(i+1) != ' ':
			cur.WriteRune(at(i + 1))
			i++
		case r == '`':
			n := 1
			for at(i+n) == '`' {
				n++
			}
			tick := strings.Repeat("`", n)
			if j := strings.Index(rest[n:], tick); j > 0 {
				flush()
				code := strings.TrimSpace(rest[n : n+j])
				st := lipgloss.NewStyle().Background(colField).Foreground(colGold)
				link := lk.target(code, true) // `deferred.md`, when it is there
				if link != "" {
					st = st.Underline(true)
				}
				out = append(out, span{code, st, link})
				i += len([]rune(rest[:n+j+n])) - 1
				continue
			}
			cur.WriteString(tick)
			i += n - 1
		case strings.HasPrefix(rest, "~~"):
			flush()
			strike = !strike
			i++
		case strings.HasPrefix(rest, "**") || strings.HasPrefix(rest, "__"):
			// Opens before a word, closes after one; snake__case stays.
			open := !bold && at(i+2) != ' ' && strings.Contains(string(rs[i+2:]), string(rs[i:i+2])) && (r == '*' || !word(at(i-1)))
			if open || (bold && at(i-1) != ' ') {
				flush()
				bold = !bold
			} else {
				cur.WriteString(rest[:2])
			}
			i++
		case r == '*' || r == '_':
			open := !em && at(i+1) != ' ' && !word(at(i-1)) && strings.ContainsRune(string(rs[min(i+1, len(rs)):]), r)
			closes := em && at(i-1) != ' ' && !word(at(i+1))
			if open || closes {
				flush()
				em = !em
			} else {
				cur.WriteRune(r)
			}
		case r == '[' || (r == '!' && at(i+1) == '['):
			k := 0
			if r == '!' {
				k = 1
			}
			e := strings.Index(rest, "](")
			if e > k {
				if c := strings.IndexByte(rest[e:], ')'); c > 0 {
					text, url := rest[k+1:e], rest[e+2:e+c]
					if !strings.Contains(text, "[") {
						flush()
						if k == 1 {
							text = "image: " + text
						}
						link := lk.target(url, false)
						out = append(out, span{text, lipgloss.NewStyle().Foreground(colThinking).Underline(true), link})
						// A file of the office that is a link needs no address
						// after it; a web address still shows where it goes.
						if url != text && !strings.HasPrefix(url, "#") && (link == "" || isWebURL(url)) {
							out = append(out, span{" (" + url + ")", stFaint, link})
						}
						i += len([]rune(rest[:e+c+1])) - 1
						continue
					}
				}
			}
			cur.WriteRune(r)
		default:
			cur.WriteRune(r)
		}
	}
	flush()
	return out
}

// wrapSpans fills lines of at most w cells, breaking at spaces; first goes
// before the first line and rest before the others (same width).
func wrapSpans(sp []span, w int, first, rest string) []string {
	room := max(w-vw(first), 4)
	var lines []string
	cur, n := "", 0
	emit := func() {
		pre := rest
		if len(lines) == 0 {
			pre = first
		}
		lines = append(lines, pre+cur)
		cur, n = "", 0
	}
	space := false // a space waits for the next word
	var spaceSt lipgloss.Style
	spaceLink := ""
	for _, s := range sp {
		for i, wd := range strings.Split(s.s, " ") {
			if i > 0 {
				space, spaceSt, spaceLink = true, s.st, s.link
			}
			if wd == "" {
				continue
			}
			ww := strWidth(wd)
			gap := 0
			if space && n > 0 {
				gap = 1
			}
			if n+gap+ww > room && n > 0 && (space || ww > room) {
				emit()
				gap = 0
			}
			for ww > room-n && ww > 0 { // longer than a line (or glued to one): cut it
				if room-n <= 1 {
					emit()
					continue
				}
				head := strings.TrimSuffix(cutWidth(wd, room-n), "…")
				if head == "" {
					emit()
					if room < 2 {
						return lines
					}
					continue
				}
				cur += osc8(s.link, s.st.Render(head))
				emit()
				wd = strings.TrimPrefix(wd, head)
				ww = strWidth(wd)
			}
			if gap == 1 {
				sp := spaceSt.Render(" ")
				if spaceLink != "" && spaceLink == s.link {
					sp = osc8(s.link, sp) // a link of several words is one
				}
				cur += sp
				n++
			}
			cur += osc8(s.link, s.st.Render(wd))
			n += ww
			space = false
		}
	}
	if n > 0 || len(lines) == 0 {
		emit()
	}
	return lines
}

// mdLines renders markdown as styled lines of at most w cells.
func mdLines(src string, w int) []string { return mdRender(src, w, false, nil) }

// mdDoc is mdLines for a file of the office: its links, and file names in
// backticks that name a file, become hyperlinks (see mdLinker).
func mdDoc(src string, w int, lk *mdLinker) []string { return mdRender(src, w, false, lk) }

// mdMail is mdLines for something a person or an agent typed: each line
// break stays one.
func mdMail(src string, w int) []string { return mdRender(src, w, true, nil) }

func mdRender(src string, w int, hard bool, lk *mdLinker) []string {
	w = max(w, 8)
	var out []string
	blank := func() {
		if len(out) > 0 && out[len(out)-1] != "" {
			out = append(out, "")
		}
	}
	clean := func(s string) string { // keeps the indentation, which Clean drops
		s = strings.ReplaceAll(strings.TrimRight(s, "\r"), "\t", "    ")
		body := strings.TrimLeft(s, " ")
		return strings.Repeat(" ", min(len(s)-len(body), 40)) + hive.Clean(body, 4000)
	}
	in := strings.Split(strings.ReplaceAll(src, "\r\n", "\n"), "\n")
	i := 0
	// Front matter: one faint line per field.
	if len(in) > 2 && strings.TrimSpace(in[0]) == "---" {
		for j := 1; j < min(len(in), 40); j++ {
			if strings.TrimSpace(in[j]) == "---" {
				for _, l := range in[1:j] {
					out = append(out, stFaint.Render(clip(clean(l), w)))
				}
				out = append(out, "")
				i = j + 1
				break
			}
		}
	}
	var para []string
	endPara := func() {
		if len(para) > 0 {
			out = append(out, wrapSpans(mdSpansL(strings.Join(para, " "), lipgloss.NewStyle(), lk), w, "", "")...)
			para = nil
		}
	}
	for ; i < len(in); i++ {
		raw := in[i]
		if f := reMdFence.FindStringSubmatch(raw); f != nil {
			endPara()
			st := lipgloss.NewStyle().Background(colField)
			edge := stFaint.Render("▏")
			if f[2] != "" {
				out = append(out, edge+st.Foreground(colInk300).Render(fit(" "+hive.Clean(f[2], 20), w-1)))
			}
			for i++; i < len(in); i++ {
				if t := strings.TrimSpace(in[i]); strings.HasPrefix(t, f[1]) && strings.Trim(t, f[1][:1]) == "" {
					break
				}
				l := clean(strings.ReplaceAll(in[i], "\t", "    "))
				if code := codeLine(in[i]); code != "" {
					l = code
				}
				out = append(out, edge+st.Foreground(colCream).Render(fit(" "+l, w-1)))
			}
			continue
		}
		l := clean(raw)
		t := strings.TrimSpace(l)
		switch {
		case t == "":
			endPara()
			blank()
		case reMdHead.MatchString(t):
			endPara()
			h := reMdHead.FindStringSubmatch(t)
			blank()
			switch len(h[1]) {
			case 1:
				ls := wrapSpans(mdSpansL(h[2], stGold, lk), w, "", "")
				out = append(out, ls...)
				out = append(out, fg(colMaroonHi).Render(strings.Repeat("━", min(max(vw(ls[0]), 8), w))))
			case 2:
				out = append(out, wrapSpans(mdSpansL(h[2], stGold, lk), w, fg(colMaroonHi).Render("▌ "), "  ")...)
			default:
				out = append(out, wrapSpans(mdSpansL(h[2], stCream.Bold(true), lk), w, "", "")...)
			}
		case reMdRule.MatchString(t) && len(para) == 0:
			out = append(out, stFaint.Render(strings.Repeat("─", w)))
		case strings.HasPrefix(t, ">"):
			endPara()
			q := strings.TrimSpace(strings.TrimLeft(t, "> "))
			bar := fg(colLilac).Render("┃ ")
			out = append(out, wrapSpans(mdSpansL(q, stDim, lk), w, bar, bar)...)
		case strings.Contains(t, "|") && i+1 < len(in) && reMdSep.MatchString(in[i+1]):
			endPara()
			rows := [][]string{mdCells(t)}
			for i += 2; i < len(in) && strings.Contains(in[i], "|"); i++ {
				rows = append(rows, mdCells(clean(in[i])))
			}
			i--
			out = append(out, mdTable(rows, w, lk)...)
		case reMdItem.MatchString(l):
			endPara()
			g := reMdItem.FindStringSubmatch(l)
			ind := min(len(g[1])/2*2, w/3)
			mark, text := "•", g[3]
			st := lipgloss.NewStyle()
			if c := g[2][0]; c >= '0' && c <= '9' {
				mark = g[2]
			} else if ind >= 2 {
				mark = "◦"
			}
			switch {
			case strings.HasPrefix(text, "[ ] "):
				mark, text = "☐", text[4:]
			case strings.HasPrefix(text, "[x] "), strings.HasPrefix(text, "[X] "):
				mark, text, st = "☑", text[4:], stDim
			}
			pre := strings.Repeat(" ", ind+1) + stGold.Render(mark) + " "
			// The item's own continuation lines.
			for i+1 < len(in) && strings.HasPrefix(in[i+1], "  ") && strings.TrimSpace(in[i+1]) != "" && !reMdItem.MatchString(in[i+1]) && !reMdFence.MatchString(in[i+1]) {
				i++
				text += " " + strings.TrimSpace(clean(in[i]))
			}
			out = append(out, wrapSpans(mdSpansL(text, st, lk), w, pre, strings.Repeat(" ", vw(pre)))...)
		default:
			para = append(para, t)
			if hard {
				endPara()
			}
			if strings.HasSuffix(raw, "  ") || strings.HasSuffix(raw, "\\") {
				endPara() // a hard break
			}
		}
	}
	endPara()
	for len(out) > 0 && out[len(out)-1] == "" {
		out = out[:len(out)-1]
	}
	return out
}

// codeLine keeps a code line's spaces: Clean folds them, so each run of
// text between them is cleaned on its own.
func codeLine(s string) string {
	s = strings.ReplaceAll(strings.TrimRight(s, "\r"), "\t", "    ")
	parts := strings.Split(s, " ")
	for i := range parts {
		parts[i] = hive.Clean(parts[i], 2000)
	}
	return strings.Join(parts, " ")
}

func mdCells(s string) []string {
	s = strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(s), "|"), "|")
	var out []string
	for _, c := range strings.Split(strings.ReplaceAll(s, `\|`, "\x00"), "|") {
		out = append(out, strings.TrimSpace(strings.ReplaceAll(c, "\x00", "|")))
	}
	return out
}

// mdTable lays a table out in columns; the widest ones give way when it
// does not fit, and their cells wrap.
func mdTable(rows [][]string, w int, lk *mdLinker) []string {
	n := 0
	for _, r := range rows {
		n = max(n, len(r))
	}
	plain := func(s string) string {
		return ansiStrip(strings.Join(wrapSpans(mdSpansL(s, lipgloss.NewStyle(), lk), 1<<15, "", ""), ""))
	}
	ws := make([]int, n)
	for _, r := range rows {
		for i, c := range r {
			ws[i] = max(ws[i], strWidth(plain(c)), 1)
		}
	}
	total := func() int {
		t := 3 * (n - 1)
		for _, x := range ws {
			t += x
		}
		return t
	}
	for total() > w {
		big := 0
		for i := range ws {
			if ws[i] > ws[big] {
				big = i
			}
		}
		if ws[big] <= 5 {
			break
		}
		ws[big]--
	}
	var out []string
	for ri, r := range rows {
		st := lipgloss.NewStyle()
		if ri == 0 {
			st = stGold
		}
		cells, hgt := make([][]string, n), 1
		for i := range cells {
			c := ""
			if i < len(r) {
				c = r[i]
			}
			cells[i] = wrapSpans(mdSpansL(c, st, lk), ws[i], "", "")
			hgt = max(hgt, len(cells[i]))
		}
		for l := 0; l < hgt; l++ {
			var b strings.Builder
			for i := range cells {
				if i > 0 {
					b.WriteString(stFaint.Render(" │ "))
				}
				c := ""
				if l < len(cells[i]) {
					c = cells[i][l]
				}
				b.WriteString(fit(c, ws[i]))
			}
			out = append(out, clip(b.String(), w))
		}
		if ri == 0 {
			var b strings.Builder
			for i, x := range ws {
				if i > 0 {
					b.WriteString("─┼─")
				}
				b.WriteString(strings.Repeat("─", x))
			}
			out = append(out, stFaint.Render(clip(b.String(), w)))
		}
	}
	return out
}
