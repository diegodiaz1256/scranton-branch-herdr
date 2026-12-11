// Package avatar gives every agent a stable face: an icon (a Nerd Font
// glyph, or an ASCII letter), a color, an engine badge and a portrait (a
// half-block pixel bust, or an ASCII face), derived from its name, role
// and engine (a hash keeps it the same across runs). The orchestrator
// gets a crown.
//
// The icon set is the office's "icons" setting (office.json: nerd, ascii
// or none), overridden by SB_ICONS; the default is nerd. A terminal font
// without Nerd Font glyphs shows boxes: switch to ascii.
package avatar

import (
	"hash/fnv"
	"os"
	"strings"
)

// Mode is the icon set.
type Mode string

const (
	Nerd  Mode = "nerd"
	ASCII Mode = "ascii"
	None  Mode = "none"
)

// ParseMode reads a setting; anything unknown is "" (not set).
func ParseMode(s string) Mode {
	switch Mode(strings.ToLower(strings.TrimSpace(s))) {
	case Nerd:
		return Nerd
	case ASCII:
		return ASCII
	case None, "off":
		return None
	}
	return ""
}

// Resolve: SB_ICONS, else the office's setting, else nerd.
func Resolve(office string) Mode {
	if m := ParseMode(os.Getenv("SB_ICONS")); m != "" {
		return m
	}
	if m := ParseMode(office); m != "" {
		return m
	}
	return Nerd
}

// kind is a role family: its glyph and its ASCII letter.
type kind struct {
	words       []string
	nerd, ascii string
}

// kinds, matched in order against the role (then the name).
var kinds = []kind{
	{[]string{"test", "qa", "quality", "e2e", "bug"}, "\uf0c3", "T"},                            // flask
	{[]string{"front", "web", "ui", "ux", "css", "react", "html"}, "\uf0ac", "W"},               // globe
	{[]string{"design", "art", "brand", "visual"}, "\uf1fc", "A"},                               // paint brush
	{[]string{"doc", "writ", "content", "copy", "blog", "seo"}, "\uf02d", "D"},                  // book
	{[]string{"research", "analy", "investig", "scout", "explor"}, "\uf002", "R"},               // search
	{[]string{"devops", "ops", "infra", "deploy", "ci", "release", "sre"}, "\uf085", "O"},       // cogs
	{[]string{"data", "db", "sql", "ml", "etl"}, "\uf1c0", "S"},                                 // database
	{[]string{"secur", "audit", "guard", "pentest"}, "\uf132", "!"},                             // shield
	{[]string{"back", "api", "server", "service", "impl", "dev", "eng", "code"}, "\uf233", "B"}, // server
}

const (
	godNerd    = "\U000f01a5" // crown
	godASCII   = "*"
	agentNerd  = "\U000f05b5" // hard hat
	agentASCII = "@"
	humanNerd  = "\uf007" // user
	humanASCII = "&"
	sysNerd    = "\uf013" // gear
	sysASCII   = "#"
)

// engines: badge per CLI.
var engines = map[string][2]string{
	"claude":   {"\U000f06a9", "c"}, // robot
	"codex":    {"\uf120", "x"},     // terminal
	"gemini":   {"\uf219", "g"},     // diamond
	"opencode": {"\uf121", "o"},     // code
	"pi":       {"\uf1b2", "p"},     // cube
}

// palette: 256-color foregrounds readable on dark and light backgrounds.
var palette = []int{39, 41, 45, 75, 81, 99, 105, 135, 141, 166, 172, 178, 197, 203, 208, 214}

// Avatar is one agent's face.
type Avatar struct {
	Icon  string // "" in mode none
	Badge string // the engine's, "" in mode none
	Color int    // 256-color index
	Seed  uint32
	God   bool
	Mode  Mode
	Role  string // role and name, lowercase: picks the portrait's prop
}

func hash(s string) uint32 {
	f := fnv.New32a()
	_, _ = f.Write([]byte(s))
	return f.Sum32()
}

// For is an agent's avatar. kind is its engine (claude, codex...), maybe
// with "/model".
func For(name, role, engine string, god bool, m Mode) Avatar {
	seed := hash(name)
	a := Avatar{Seed: seed, God: god, Mode: m, Color: palette[seed%uint32(len(palette))], Role: strings.ToLower(role + " " + name)}
	if god {
		a.Color = 220 // gold
	}
	if m == None {
		return a
	}
	pick := func(nerd, ascii string) string {
		if m == ASCII {
			return ascii
		}
		return nerd
	}
	switch {
	case god:
		a.Icon = pick(godNerd, godASCII)
	case name == "human":
		a.Icon = pick(humanNerd, humanASCII)
	case name == "system":
		a.Icon = pick(sysNerd, sysASCII)
	default:
		a.Icon = pick(agentNerd, agentASCII)
		r := strings.ToLower(role + " " + name)
		for _, k := range kinds {
			if matchAny(r, k.words) {
				a.Icon = pick(k.nerd, k.ascii)
				break
			}
		}
	}
	eng := strings.ToLower(engine)
	if i := strings.IndexByte(eng, '/'); i >= 0 {
		eng = eng[:i]
	}
	if b, ok := engines[eng]; ok {
		a.Badge = pick(b[0], b[1])
	}
	return a
}

// matchAny: a word of the role starts with one of the keys.
func matchAny(role string, keys []string) bool {
	for _, w := range strings.FieldsFunc(role, func(r rune) bool { return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9') }) {
		for _, k := range keys {
			if strings.HasPrefix(w, k) {
				return true
			}
		}
	}
	return false
}

// Prefix is "<icon> " (plain), or "" in mode none.
func (a Avatar) Prefix() string {
	if a.Icon == "" {
		return ""
	}
	return a.Icon + " "
}

// Fg is the ANSI foreground of the avatar's color.
func (a Avatar) Fg() string { return "\x1b[38;5;" + itoa(a.Color) + "m" }

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

// PortraitWidth is the widest portrait, in cells (see PortraitSize).
const PortraitWidth = px

// Style is how portraits print: "pixel" (half blocks, 256 colors),
// "truecolor" (half blocks, 24-bit), "ascii" (plain text) or "" (none).
func Style(m Mode) string {
	switch {
	case m == None:
		return ""
	case m == ASCII || os.Getenv("NO_COLOR") != "" || os.Getenv("TERM") == "dumb":
		return "ascii"
	}
	switch strings.ToLower(os.Getenv("COLORTERM")) {
	case "truecolor", "24bit":
		return "truecolor"
	}
	return "pixel"
}

// PortraitSize is the portrait's width and height in cells for the mode
// (0, 0 in mode none), so layouts can make room or skip it.
func PortraitSize(m Mode) (w, h int) {
	switch Style(m) {
	case "":
		return 0, 0
	case "ascii":
		return asciiW, asciiH
	}
	return px, px / 2
}

// Portrait is the avatar's face, ready to print: a half-block pixel bust
// with its own colors, or a plain ASCII face (no escape codes) when the
// icon set is ascii or the terminal has no color; none in mode none.
// Every line is exactly PortraitSize cells wide.
func (a Avatar) Portrait() []string {
	switch Style(a.Mode) {
	case "":
		return nil
	case "ascii":
		return a.asciiPortrait()
	case "truecolor":
		return halfBlocks(a.pixels(), true)
	}
	return halfBlocks(a.pixels(), false)
}

// Tinted is Portrait with an ASCII face in the avatar's color, unless the
// terminal has no color (pixel portraits carry their own colors).
func (a Avatar) Tinted() []string {
	p := a.Portrait()
	if Style(a.Mode) != "ascii" || os.Getenv("NO_COLOR") != "" || os.Getenv("TERM") == "dumb" {
		return p
	}
	for i, l := range p {
		p[i] = a.Fg() + l + "\x1b[0m"
	}
	return p
}

// isGod: the orchestrator (named god, or its role says so).
func isGod(name, role string) bool {
	return name == "god" || strings.Contains(strings.ToLower(role), "orchestrator")
}

// Of is the avatar of an agent known only by name, role and engine (the
// orchestrator by its name or role).
func Of(name, role, engine string, m Mode) Avatar {
	return For(name, role, engine, isGod(name, role), m)
}

// Glyph is the agent's icon ("" in mode none).
func Glyph(role, engine, name string, m Mode) string { return Of(name, role, engine, m).Icon }

// Color is the agent's 256-color index (stable per name; gold for god).
func Color(name string) int { return For(name, "", "", name == "god", Nerd).Color }

// Portrait is the agent's face (see Avatar.Portrait).
func Portrait(name, role, engine string, m Mode) []string {
	return Of(name, role, engine, m).Portrait()
}
