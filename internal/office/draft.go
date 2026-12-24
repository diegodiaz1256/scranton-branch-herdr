package office

// The human owns an agent's prompt line. sb types text into it (a mail
// nudge, a stall nudge, a queued chat turn) only while it is empty: text
// typed on top of a half-written line is submitted with it, as one garbled
// prompt. The line is read off the screen (herdr pane.read, with colours):
// what is dim or grey there is a CLI's placeholder, not the human's words.

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
)

// DraftStale: a draft left alone this long no longer holds the line (the
// screen may be misread, and mail must not wait forever). The text sb types
// then goes after it; sb never erases what is on the line.
const DraftStale = 30 * time.Minute

// nudgeAgain: how often LineHeld sends Enter to a nudge nothing checks.
const nudgeAgain = time.Minute

// draftPoll is how often a supervisor looks again at a held line.
const draftPoll = 3 * time.Second

func draftWaitPath(h *hive.Hive, name string) string {
	return filepath.Join(launchDir(h), name+".draft")
}

// DraftWaiting: something for name waits for its prompt line to be free.
func DraftWaiting(h *hive.Hive, name string) bool {
	_, err := os.Stat(draftWaitPath(h, name))
	return err == nil
}

// HumanDraft: it waits for the human's own unsent text, and not for a CLI
// that starts, a screen nobody could read yet or sb's own nudge.
func HumanDraft(h *hive.Hive, name string) bool {
	b, err := os.ReadFile(draftWaitPath(h, name))
	f := strings.Fields(string(b))
	return err == nil && len(f) > 0 && f[0] != waitUnread && f[0] != waitNudge
}

// What a wait's note has in place of the draft's hash.
const (
	waitUnread = "?"
	waitNudge  = "nudge"
)

// DraftPoll is the supervisor's interval for DraftWaiting agents.
func DraftPoll() time.Duration { return draftPoll }

// LineHeld: nothing may be typed on the agent's prompt line now: the human
// has unsent text there, its CLI has just started and drew no prompt yet, or
// a nudge of sb's own sits there without its Enter, which it sends. It keeps
// a note (draft hash and since when) so a draft left alone past DraftStale
// stops holding the line; ClearDraftWait drops it once text went in.
func LineHeld(c *herdr.Client, h *hive.Hive, name, pane string) bool {
	p, now := draftWaitPath(h, name), time.Now()
	note := func(key string) {
		_ = os.MkdirAll(launchDir(h), 0o755)
		_ = os.WriteFile(p, []byte(key+" "+strconv.FormatInt(now.Unix(), 10)+"\n"), 0o644)
	}
	since := func(key string) (time.Duration, bool) { // how long the note has said key
		b, _ := os.ReadFile(p)
		f := strings.Fields(string(b))
		if len(f) != 2 || f[0] != key {
			return 0, false
		}
		t, err := strconv.ParseInt(f[1], 10, 64)
		return now.Sub(time.Unix(t, 0)), err == nil
	}
	text, err := c.PaneRead(pane, "visible", "ansi", 60)
	if herdr.IsCode(err, "forbidden") {
		// A pass from inside a sandbox (an agent's hook or tool) cannot
		// see the screen: the agent's supervisor, which can, types it in.
		if _, e := os.Stat(p); e != nil {
			note(waitUnread)
		}
		return true
	}
	if err != nil {
		return false // cannot tell: behave as before
	}
	d, drawn := promptLine(text)
	if d == "" {
		if !drawn && Starting(h, name, now) {
			note(waitUnread) // text typed now could lose its Enter
			return true
		}
		_ = os.Remove(p)
		return false
	}
	if hive.IsNudge(d) {
		// sb's own words. Its check sends the Enter; without one (it gave
		// up, or an older sb dropped it) this does, once a minute.
		if _, checked := readNudgeCheck(h, name); checked {
			if _, ok := since(waitNudge); !ok {
				note(waitNudge)
			}
		} else if ago, ok := since(waitNudge); !ok || ago >= nudgeAgain {
			note(waitNudge)
			sendEnter(c, h, name, pane, 0)
		}
		return true
	}
	sum := sha256.Sum256([]byte(d))
	key := hex.EncodeToString(sum[:8])
	if ago, ok := since(key); ok {
		return ago <= DraftStale
	}
	note(key)
	h.Log(map[string]any{"kind": "line-held", "agent": name})
	return true
}

// ClearDraftWait: what waited went in.
func ClearDraftWait(h *hive.Hive, name string) { _ = os.Remove(draftWaitPath(h, name)) }

var (
	sgrRe = regexp.MustCompile("\x1b\\[([0-9;:]*)m")
	// Other escapes (cursor moves, OSC titles) carry no text.
	escRe = regexp.MustCompile("\x1b\\][^\x07\x1b]*(\x07|\x1b\\\\)|\x1b\\[[0-9;?:]*[A-Za-ln-z@`]|\x1b[()][0-9A-Za-z]|\x1b[=>78]")
	// A prompt line: an optional box edge, then the CLI's prompt mark.
	// \p{Zs}: Claude Code draws its empty prompt as "❯" and a no-break
	// space (U+00A0), which Go's \s does not match.
	promptRe = regexp.MustCompile(`^[\s\p{Zs}]*[│┃|]?[\s\p{Zs}]*(>|❯|›|▶|➜)([\s\p{Zs}]|$)`)
	// A box's rule: the input box's top or bottom edge.
	ruleRe = regexp.MustCompile(`^\s*[╭╰┌└├]?[─━═]{8,}`)
)

// placeholders are the CLIs' own prompt hints, when a theme draws them in
// a normal colour: never the human's draft.
var placeholders = []string{"Ask Codex to do anything", "Explain this codebase", "Summarize recent commits",
	"Implement {feature}", "Find and fix a bug in @filename", "Write tests for @filename", "Improve documentation in @filename",
	"Type your message or @path/to/file", "Try \"", "Send a message", "Ask anything"}

func isPlaceholder(t string) bool {
	for _, p := range placeholders {
		if strings.HasPrefix(t, p) {
			return true
		}
	}
	return false
}

// PromptDraft is the human's text on a CLI's prompt line in a pane read with
// colours, "" when the line is empty (or only shows a placeholder).
//
// It looks at the bottom of the screen: the last line that starts with a
// prompt mark (> ❯ ›, Claude Code, Codex, Gemini, opencode), or else the
// lines between the last two rules (an editor box without a mark, pi). Dim,
// grey or reverse-video text is a placeholder or the cursor, not a draft.
func PromptDraft(ansiText string) string {
	d, _ := promptLine(ansiText)
	return d
}

// promptLine is PromptDraft, and whether there is a prompt line at all.
func promptLine(ansiText string) (draft string, drawn bool) {
	d, drawn := promptDraft(ansiText)
	if isPlaceholder(d) {
		d = ""
	}
	return d, drawn
}

func promptDraft(ansiText string) (string, bool) {
	lines := strings.Split(strings.ReplaceAll(ansiText, "\r\n", "\n"), "\n")
	for len(lines) > 0 && strings.TrimSpace(plain(lines[len(lines)-1])) == "" {
		lines = lines[:len(lines)-1]
	}
	from := max(0, len(lines)-16)
	tail := lines[from:]
	for i := len(tail) - 1; i >= 0; i-- {
		p := plain(tail[i])
		if loc := promptRe.FindStringSubmatchIndex(p); loc != nil {
			t := strings.TrimSpace(strings.Trim(strings.TrimSpace(solid(tail[i])), "│┃|"))
			t = strings.TrimSpace(strings.TrimLeft(t, ">❯›▶➜"))
			// Lines that follow inside the same box are the draft's
			// next lines.
			for _, l := range tail[i+1:] {
				if ruleRe.MatchString(plain(l)) || strings.TrimSpace(plain(l)) == "" {
					break // the box's edge, or the gap before a CLI's hints
				}
				t += strings.TrimSpace(strings.Trim(strings.TrimSpace(solid(l)), "│┃|"))
			}
			return t, true
		}
	}
	var rules []int
	for i, l := range tail {
		if ruleRe.MatchString(plain(l)) {
			rules = append(rules, i)
		}
	}
	if len(rules) >= 2 {
		a, b := rules[len(rules)-2], rules[len(rules)-1]
		var t string
		for _, l := range tail[a+1 : b] {
			t += strings.TrimSpace(strings.Trim(strings.TrimSpace(solid(l)), "│┃|"))
		}
		return t, true
	}
	return "", false
}

// plain is a line without its escapes.
func plain(s string) string { return sgrRe.ReplaceAllString(escRe.ReplaceAllString(s, ""), "") }

// solid is a line's text drawn in a normal colour: dim, grey and
// reverse-video runs (placeholders, the cursor) are left out.
func solid(s string) string {
	s = escRe.ReplaceAllString(s, "")
	var out strings.Builder
	faint, rev, grey := false, false, false
	last := 0
	for _, m := range sgrRe.FindAllStringSubmatchIndex(s, -1) {
		if !faint && !rev && !grey {
			out.WriteString(s[last:m[0]])
		}
		faint, rev, grey = applySGR(s[m[2]:m[3]], faint, rev, grey)
		last = m[1]
	}
	if !faint && !rev && !grey {
		out.WriteString(s[last:])
	}
	return out.String()
}

func applySGR(params string, faint, rev, grey bool) (bool, bool, bool) {
	if params == "" {
		return false, false, false
	}
	ps := strings.FieldsFunc(params, func(r rune) bool { return r == ';' || r == ':' })
	for i := 0; i < len(ps); i++ {
		n, _ := strconv.Atoi(ps[i])
		switch {
		case n == 0:
			faint, rev, grey = false, false, false
		case n == 2:
			faint = true
		case n == 22:
			faint = false
		case n == 7:
			rev = true
		case n == 27:
			rev = false
		case n == 90 || n == 30:
			grey = true
		case n == 39 || n >= 31 && n <= 37 || n >= 91 && n <= 97:
			grey = false
		case n == 38 && i+2 < len(ps) && ps[i+1] == "5":
			c, _ := strconv.Atoi(ps[i+2])
			grey = c == 8 || c >= 236 && c <= 250
			i += 2
		case n == 38 && i+4 < len(ps) && ps[i+1] == "2":
			r, _ := strconv.Atoi(ps[i+2])
			g, _ := strconv.Atoi(ps[i+3])
			b, _ := strconv.Atoi(ps[i+4])
			grey = isGrey(r, g, b)
			i += 4
		}
	}
	return faint, rev, grey
}

// isGrey: an unsaturated, not bright colour, the placeholders' kind.
func isGrey(r, g, b int) bool {
	hi, lo := max(r, g, b), min(r, g, b)
	return hi-lo <= 24 && hi <= 180
}
