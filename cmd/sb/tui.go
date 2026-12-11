package main

// Terminal helpers shared by the popups and the manage view: display
// width (East Asian wide characters and emoji take two cells), cutting and
// padding by cells, splitting a raw read into keys, a raw-mode line editor
// for the cooked popups (so Esc cancels at once), path expansion for typed
// folders, and plain output when stdout is not a terminal.

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/term"
)

// ttyIn and ttyOut are set in main: stdin and stdout are terminals.
var ttyIn, ttyOut bool

// wideRanges: East Asian Wide and Fullwidth blocks plus emoji shown in
// emoji presentation (a compact table; enough for names, roles and tasks).
var wideRanges = [][2]rune{
	{0x1100, 0x115F}, {0x231A, 0x231B}, {0x2329, 0x232A}, {0x23E9, 0x23EC}, {0x23F0, 0x23F0}, {0x23F3, 0x23F3},
	{0x25FD, 0x25FE}, {0x2614, 0x2615}, {0x2648, 0x2653}, {0x267F, 0x267F}, {0x2693, 0x2693}, {0x26A1, 0x26A1},
	{0x26AA, 0x26AB}, {0x26BD, 0x26BE}, {0x26C4, 0x26C5}, {0x26CE, 0x26CE}, {0x26D4, 0x26D4}, {0x26EA, 0x26EA},
	{0x26F2, 0x26F3}, {0x26F5, 0x26F5}, {0x26FA, 0x26FA}, {0x26FD, 0x26FD}, {0x2705, 0x2705}, {0x270A, 0x270B},
	{0x2728, 0x2728}, {0x274C, 0x274C}, {0x274E, 0x274E}, {0x2753, 0x2755}, {0x2757, 0x2757}, {0x2795, 0x2797},
	{0x27B0, 0x27B0}, {0x27BF, 0x27BF}, {0x2B1B, 0x2B1C}, {0x2B50, 0x2B50}, {0x2B55, 0x2B55}, {0x2E80, 0x303E},
	{0x3041, 0x33FF}, {0x3400, 0x4DBF}, {0x4E00, 0x9FFF}, {0xA000, 0xA4CF}, {0xA960, 0xA97F}, {0xAC00, 0xD7A3},
	{0xF900, 0xFAFF}, {0xFE10, 0xFE19}, {0xFE30, 0xFE6F}, {0xFF00, 0xFF60}, {0xFFE0, 0xFFE6}, {0x16FE0, 0x16FE4},
	{0x17000, 0x18AFF}, {0x1B000, 0x1B2FF}, {0x1F004, 0x1F004}, {0x1F0CF, 0x1F0CF}, {0x1F18E, 0x1F18E},
	{0x1F191, 0x1F19A}, {0x1F200, 0x1F2FF}, {0x1F300, 0x1F64F}, {0x1F680, 0x1F6FF}, {0x1F7E0, 0x1F7EB},
	{0x1F900, 0x1F9FF}, {0x1FA70, 0x1FAFF}, {0x20000, 0x3FFFD},
}

// runeWidth is the number of terminal cells r takes: 0, 1 or 2.
func runeWidth(r rune) int {
	switch {
	case r < 0x20 || (r >= 0x7f && r < 0xa0):
		return 0
	case r == 0x200b || r == 0x200c || r == 0x200d || r == 0x2060 || r == 0xfeff:
		return 0
	case unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Me, r):
		return 0
	case r < 0x1100:
		return 1
	}
	for _, w := range wideRanges {
		if r < w[0] {
			break
		}
		if r <= w[1] {
			return 2
		}
	}
	return 1
}

// strWidth is the display width of s (no escape sequences in s).
func strWidth(s string) int {
	n := 0
	for _, r := range s {
		n += runeWidth(r)
	}
	return n
}

// pad cuts or pads s to exactly n display cells; a cut ends in "…".
func pad(s string, n int) string {
	if n <= 0 {
		return ""
	}
	w := strWidth(s)
	if w <= n {
		return s + strings.Repeat(" ", n-w)
	}
	var b strings.Builder
	used := 0
	for _, r := range s {
		rw := runeWidth(r)
		if used+rw > n-1 {
			break
		}
		b.WriteRune(r)
		used += rw
	}
	b.WriteString("…")
	used++
	return b.String() + strings.Repeat(" ", n-used)
}

// cutWidth cuts s to at most n cells, with no padding.
func cutWidth(s string, n int) string {
	if strWidth(s) <= n {
		return s
	}
	return strings.TrimRight(pad(s, n), " ")
}

// splitKeys splits one raw read into keys: a rune, an escape sequence
// (CSI, SS3, Alt+key), a lone Esc, or a whole bracketed paste.
func splitKeys(s string) []string {
	var keys []string
	for i := 0; i < len(s); {
		if strings.HasPrefix(s[i:], "\x1b[200~") {
			end := strings.Index(s[i:], "\x1b[201~")
			if end < 0 {
				keys = append(keys, s[i:])
				break
			}
			keys = append(keys, s[i:i+end+6])
			i += end + 6
			continue
		}
		if s[i] == 0x1b {
			if i+1 >= len(s) || s[i+1] == 0x1b {
				keys = append(keys, "\x1b")
				i++
				continue
			}
			j := i + 2
			switch s[i+1] {
			case '[':
				for j < len(s) && (s[j] < 0x40 || s[j] > 0x7e) {
					j++
				}
				if j < len(s) {
					j++
				}
			case 'O':
				if j < len(s) {
					j++
				}
			default:
				_, sz := utf8.DecodeRuneInString(s[i+1:])
				j = i + 1 + sz
			}
			keys = append(keys, s[i:j])
			i = j
			continue
		}
		if s[i] == '\r' && i+1 < len(s) && s[i+1] == '\n' {
			keys = append(keys, "\r")
			i += 2
			continue
		}
		_, sz := utf8.DecodeRuneInString(s[i:])
		keys = append(keys, s[i:i+sz])
		i += sz
	}
	return keys
}

// pasteText is the text of a bracketed-paste key, or "" if k is not one.
func pasteText(k string) (string, bool) {
	if !strings.HasPrefix(k, "\x1b[200~") {
		return "", false
	}
	return strings.TrimSuffix(strings.TrimPrefix(k, "\x1b[200~"), "\x1b[201~"), true
}

// keyQueue holds the keys of a read that came in together (autorepeat,
// "jj" typed fast): each one is handled, none is dropped.
var keyQueue []string

func nextKey(timeout time.Duration) string {
	if len(keyQueue) == 0 {
		chunk := readKey(timeout)
		if chunk == "" {
			return ""
		}
		keyQueue = splitKeys(chunk)
	}
	k := keyQueue[0]
	keyQueue = keyQueue[1:]
	return k
}

// readInput reads one line for a popup. On a terminal it edits the line
// in raw mode, so Esc and Ctrl-C cancel at once (no Enter needed);
// otherwise (a pipe, a test) it reads a line and a line holding Esc
// cancels. false: cancelled or EOF; an empty line is ("", true).
func readInput(in *bufio.Reader) (string, bool) {
	if !ttyIn {
		l, err := in.ReadString('\n')
		if err != nil && l == "" {
			return "", false
		}
		if strings.ContainsRune(l, 0x1b) {
			return "", false
		}
		return strings.TrimSpace(l), true
	}
	old, err := term.MakeRaw(0)
	if err != nil {
		ttyIn = false
		return readInput(in)
	}
	defer term.Restore(0, old)
	var r []rune
	for {
		c, _, err := in.ReadRune()
		if err != nil {
			fmt.Print("\r\n")
			return "", false
		}
		switch {
		case c == '\r' || c == '\n':
			fmt.Print("\r\n")
			return strings.TrimSpace(string(r)), true
		case c == 0x03 || (c == 0x04 && len(r) == 0):
			fmt.Print("\r\n")
			return "", false
		case c == 0x1b:
			if in.Buffered() == 0 {
				fmt.Print("\r\n")
				return "", false // a lone Esc: cancel
			}
			// An escape sequence (arrows, a paste marker): skip it.
			n, _, _ := in.ReadRune()
			if n == '[' || n == 'O' {
				for in.Buffered() > 0 {
					f, _, _ := in.ReadRune()
					if n == 'O' || (f >= 0x40 && f <= 0x7e) {
						break
					}
				}
			}
		case c == 0x7f || c == 0x08:
			if len(r) > 0 {
				w := runeWidth(r[len(r)-1])
				r = r[:len(r)-1]
				fmt.Print(strings.Repeat("\b \b", w))
			}
		case c == 0x15:
			fmt.Print(strings.Repeat("\b \b", strWidth(string(r))))
			r = nil
		case c >= 0x20:
			r = append(r, c)
			fmt.Print(string(c))
		}
	}
}

// readLine reads one line; false on EOF, an empty line, Esc or Ctrl-C.
func readLine(in *bufio.Reader) (string, bool) {
	l, ok := readInput(in)
	return l, ok && l != ""
}

// expandPath turns a typed folder into an absolute path: ~ is the home
// folder and a relative path is relative to base (the pane's folder the
// popup was opened from), else to the current folder.
func expandPath(p, base string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			p = filepath.Join(home, p[1:])
		}
	}
	if !filepath.IsAbs(p) && base != "" {
		p = filepath.Join(base, p)
	}
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	return filepath.Clean(p)
}

// csiRe matches the CSI sequences sb itself prints (colors, erase).
var csiRe = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`)

// plain drops sb's own escape sequences when stdout is not a terminal.
func plain(s string) string {
	if ttyOut {
		return s
	}
	return csiRe.ReplaceAllString(s, "")
}

// printf is fmt.Printf for text that may go to a pipe: no ANSI there.
func printf(format string, a ...any) {
	fmt.Print(plain(fmt.Sprintf(format, a...)))
}

// displayState: herdr reports "unknown" until a fresh CLI is ready.
func displayState(s string) string {
	if s == "" || s == "unknown" {
		return "starting"
	}
	return s
}
