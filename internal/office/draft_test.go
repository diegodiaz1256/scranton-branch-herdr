package office

import "testing"

func TestPromptDraft(t *testing.T) {
	rule := "\x1b[38;5;244m" + "────────────────────────────────────────" + "\x1b[0m"
	cases := []struct {
		name, screen, want string
	}{
		{"claude empty with placeholder", "● Done.\r\n\r\n" + rule + "\r\n> \x1b[2mTry \"fix lint errors\"\x1b[0m\r\n" + rule + "\r\n  ? for shortcuts\r\n", ""},
		{"claude empty, no-break space", "● Done.\r\n" + rule + "\r\n❯\u00a0\r\n" + rule + "\r\n  ? for shortcuts\r\n", ""},
		{"claude bare nbsp line", rule + "\r\n❯\u00a0\r\n" + rule + "\r\n", ""},
		{"claude draft after nbsp", rule + "\r\n❯\u00a0hola\r\n" + rule + "\r\n", "hola"},
		{"claude cursor only", rule + "\r\n> \x1b[7m \x1b[27m\r\n" + rule + "\r\n", ""},
		{"claude draft", rule + "\r\n> half typed draft\x1b[7m \x1b[27m\r\n" + rule + "\r\n  ? for shortcuts\r\n", "half typed draft"},
		{"claude boxed draft", "╭──────────────────────────╮\r\n│ > hola que tal         │\r\n╰──────────────────────────╯\r\n", "hola que tal"},
		{"two-line draft", rule + "\r\n> first line\r\n  second line\r\n" + rule + "\r\n", "first linesecond line"},
		{"codex placeholder grey truecolor", "› \x1b[38;2;128;128;128mAsk Codex to do anything\x1b[39m\r\n\r\n  ⏎ send\r\n", ""},
		{"codex draft", "› fix the tests\r\n\r\n  ⏎ send\r\n", "fix the tests"},
		{"gemini placeholder 90", "\x1b[90m>\x1b[0m   \x1b[90mType your message or @path/to/file\x1b[0m\r\n", ""},
		{"pi editor box empty", "assistant text\r\n" + rule + "\r\n\r\n" + rule + "\r\n model · 12k\r\n", ""},
		{"pi editor box draft", "assistant text\r\n" + rule + "\r\nwrite the docs\r\n" + rule + "\r\n model · 12k\r\n", "write the docs"},
		{"coloured draft text is a draft", "> \x1b[38;2;230;200;120mreal words\x1b[0m\r\n", "real words"},
		{"codex placeholder in a plain theme", "› Ask Codex to do anything\r\n\r\n  gpt-5 default\r\n", ""},
		{"no prompt on screen", "Working… (esc to interrupt)\r\n", ""},
		{"old prompt above, empty one below", "> sent before\r\nreply text\r\n" + rule + "\r\n> \r\n" + rule + "\r\n", ""},
	}
	for _, c := range cases {
		if got := PromptDraft(c.screen); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}
