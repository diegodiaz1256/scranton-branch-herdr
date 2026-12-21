package avatar

// Pixel portraits: a 14x14 bust drawn from hand-made layers (head, hair,
// eyes, mouth, suit, role prop), then printed with half blocks, two
// pixels per cell, so 14 cells x 7 lines. Original art, SNES-style: a
// dark ink outline, light from the top left, the office's maroon and gold.
//
// Layer rows are 14 runes. '.' keeps what is under it, '_' clears the
// pixel (transparent), any other letter is a palette key (see paint).

import (
	"strconv"
	"strings"
)

const px = 14 // the bust is px x px pixels

type rgb struct{ r, g, b uint8 }

func hex(s string) rgb {
	v, _ := strconv.ParseUint(strings.TrimPrefix(s, "#"), 16, 32)
	return rgb{uint8(v >> 16), uint8(v >> 8), uint8(v)}
}

func (c rgb) scale(f float64) rgb {
	m := func(v uint8) uint8 { return uint8(min(255, float64(v)*f)) }
	return rgb{m(c.r), m(c.g), m(c.b)}
}

type layer [px]string

// base: the bald head, the neck and a suit with a white collar and a tie.
var base = layer{
	"..............",
	"....kkkkkk....",
	"...ksssssSk...",
	"..ksssssssSk..",
	"..ksssssssSk..",
	".ksssssssssSk.",
	".ksssssssssSk.",
	"..ksssssssSk..",
	"..kssssssSSk..",
	"...kSssssSk...",
	"....kksSkk....",
	"..kcoottooCk..",
	".kcccotTocCCk.",
	"kcccccotTccCCk",
}

// hairs: [back, front]. The back layer goes under the head (long hair
// falling past the shoulders), the front one over it.
type hairStyle struct {
	name        string
	back, front layer
}

var hairs = []hairStyle{
	{name: "short", front: layer{
		"....kkkkkk....",
		"...khhdhHHk...",
		"..khhhdhhhHk..",
		"..khhhhdhhhk..",
		".khhs.hhh.hhk.",
		".kh........hk.",
		"..............",
		"..............",
		"..............",
		"..............",
		"..............",
		"..............",
		"..............",
		"..............",
	}},
	{name: "long", back: layer{
		"..............",
		"..............",
		"..............",
		"..............",
		".khk......khk.",
		"khhk......khhk",
		"khhk......khhk",
		"khhk......khhk",
		"khhk......khhk",
		"khhhk....khhhk",
		"kdhhk....khhdk",
		".kdk......kdk.",
		"..............",
		"..............",
	}, front: layer{
		"....kkkkkk....",
		"...khhhhHHk...",
		"..khhhhhhhHk..",
		".khhhhhhhhhhk.",
		".khhh.....hhk.",
		".khh......hhk.",
		".khh......hhk.",
		".khh......hhk.",
		".kdh......hdk.",
		"..............",
		"..............",
		"..............",
		"..............",
		"..............",
	}},
	{name: "bun", front: layer{
		"....kkkkkk....",
		"...khHHhhhk...",
		"...kkaaaakk...",
		"..khhhhhhHHk..",
		"..khhhhhhhhk..",
		".khh......hhk.",
		".kh........hk.",
		"..............",
		"..............",
		"..............",
		"..............",
		"..............",
		"..............",
		"..............",
	}},
	{name: "curly", front: layer{
		"...kk.kk.kk...",
		"..khhkhhkHHk..",
		".khhhhhhhhHHk.",
		"khhdhhhdhhhhhk",
		"khhhh.h..hdhhk",
		"khd.......hdk.",
		".kh........hk.",
		".kh........hk.",
		"..k........k..",
		"..............",
		"..............",
		"..............",
		"..............",
		"..............",
	}},
	{name: "bald", front: layer{
		"..............",
		"..............",
		"....LL........",
		"..............",
		"..............",
		".kh........hk.",
		".kh........hk.",
		"..............",
		"..............",
		"..............",
		"..............",
		"..............",
		"..............",
		"..............",
	}},
	{name: "cap", front: layer{
		"....kkkkkk....",
		"...kaaaaAAk...",
		"..kaaaaaaaAk..",
		"..kaaaaaaaAk..",
		"..kkkkkkkkkkkk",
		"..khhs....AAAk",
		".kh.......kkk.",
		"..............",
		"..............",
		"..............",
		"..............",
		"..............",
		"..............",
		"..............",
	}},
}

// eyes (rows 5-6).
var eyeStyles = []layer{
	{5: ".....e..e.....", 6: ".....e..e....."},
	{5: "....we..ew...."},
	{5: "....e....e....", 6: ".............."},
	{5: ".....w..w.....", 6: ".....e..e....."},
	{5: "....kk..kk...."},
}

// mouths (rows 7-9): nose, cheeks, lips.
var mouths = []layer{
	{7: "...p...S..p...", 8: ".....mmmm....."},
	{7: ".......S......", 8: "......mm......"},
	{7: "...p...S..p...", 8: ".....mmm......"},
	{7: ".......S......", 8: "......mmm....."},
	{7: "...p...S..p...", 8: "......mm......"},
}

// props: role accessories, drawn last.
var props = map[string]layer{
	"glasses": {
		4: "...kkkk.kkkk..",
		5: "..kklekkelkk..",
		6: "...kkkk.kkkk..",
	},
	"shades": {
		4: "..kkkkkkkkkk..",
		5: "...kKKkkKKk...",
		6: "....kk..kk....",
	},
	"headset": {
		0: "....rrrrrr....",
		1: "...r......r...",
		2: "..r........r..",
		3: ".r..........r.",
		4: "kRk........kRk",
		5: "kRk........kRk",
		6: "kRk........kRk",
		7: ".kRk..........",
		8: "...RRRRa......",
	},
	"hardhat": {
		0: "....kkkkkk....",
		1: "...kyyyYyyk...",
		2: "..kyyyyYyyYk..",
		3: "..kyyyyYyyYk..",
		4: "kkYYYYYYYYYYkk",
		5: ".k..........k.",
	},
	"beret": {
		0: "......kk......",
		1: "...kkkqqkkk...",
		2: "..kqqqqqqqQkk.",
		3: ".kqqqqqqqqQQQk",
		4: "..kkQQQQQQkkk.",
	},
	"crown": {
		0: "..k..kk..k....",
		1: "..kgkkgkkgk...",
		2: "..kgggagggGk..",
		3: "..kGGGGGGGGk..",
	},
	"laptop": {
		10: "..kkkkkkkkkk..",
		11: "..kvvvvvvvVk..",
		12: "..kvvvaavvVk..",
		13: "..kvvvaavvVk..",
	},
	"magnifier": {
		8:  "..........rrr.",
		9:  ".........rlwlr",
		10: ".........rllwr",
		11: ".........rlllr",
		12: ".........nrrr.",
		13: "........nn....",
	},
	"wrench": {
		9:  "...........k.k",
		10: "...........rkr",
		11: "..........krr.",
		12: ".........krk..",
		13: "........krk...",
	},
}

// palette keys that never change.
var fixedInk = map[byte]rgb{
	'k': hex("#3A2A44"), // ink outline (shows on a dark terminal too)
	'e': hex("#241828"), // pupils
	'w': hex("#FFFDF5"), // eye white
	'o': hex("#F2EEE4"), // shirt
	'm': hex("#8E2A3B"), // mouth
	'M': hex("#4A0E18"), // open mouth
	'l': hex("#BFE3EA"), // glass
	'K': hex("#3D2E4A"), // dark lens
	'r': hex("#8C8494"), // metal
	'R': hex("#4A4452"), // dark metal
	'y': hex("#F4D35E"), // hard hat
	'Y': hex("#C9A13A"),
	'q': hex("#B8233A"), // beret
	'Q': hex("#7E1426"),
	'g': hex("#F4D35E"), // gold
	'G': hex("#B8922E"),
	'v': hex("#C8C3CC"), // laptop
	'V': hex("#8C8494"),
	'n': hex("#7A4E2C"), // wood handle
}

var skins = [][2]string{
	{"#F7D7B5", "#DDAA84"},
	{"#EDBA8C", "#C98D62"},
	{"#D29A68", "#A86F45"},
	{"#A86B43", "#7C4A2C"},
	{"#7A4A2E", "#55311D"},
}

var hairColors = [][2]string{
	{"#2E2430", "#4E4258"}, // black
	{"#5A3A24", "#80573A"}, // brown
	{"#8E3B22", "#BE5A33"}, // auburn
	{"#D9AE52", "#F4D98A"}, // blonde
	{"#8F8A96", "#C8C3CC"}, // gray
	{"#3B2518", "#5E3D28"}, // dark brown
}

// suits: Dunder-Mifflin office wear.
var suits = [][2]string{
	{"#2E3A5C", "#1F2740"}, // navy
	{"#4A4652", "#2F2C36"}, // charcoal
	{"#6B4A33", "#4B3322"}, // brown
	{"#5B6338", "#3F4527"}, // olive
	{"#2F6B6B", "#204A4A"}, // teal cardigan
	{"#8A6420", "#5F4515"}, // mustard
}

// blend is a + (b-a)*f.
func blend(a, b rgb, f float64) rgb {
	m := func(x, y uint8) uint8 { return uint8(float64(x) + (float64(y)-float64(x))*f) }
	return rgb{m(a.r, b.r), m(a.g, b.g), m(a.b, b.b)}
}

// rgb256 is the 256-color index's color.
func rgb256(i int) rgb {
	if i >= 232 {
		v := uint8(8 + (i-232)*10)
		return rgb{v, v, v}
	}
	if i < 16 {
		return hex("#808080")
	}
	i -= 16
	lv := [6]uint8{0, 95, 135, 175, 215, 255}
	return rgb{lv[i/36], lv[i/6%6], lv[i%6]}
}

// to256 is the nearest color in the 6x6x6 cube or the gray ramp (never
// 0-15, whose colors are the terminal theme's).
func to256(c rgb) int {
	best, bd := 16, 1<<30
	for i := 16; i < 256; i++ {
		p := rgb256(i)
		dr, dg, db := int(p.r)-int(c.r), int(p.g)-int(c.g), int(p.b)-int(c.b)
		if d := 2*dr*dr + 4*dg*dg + 3*db*db; d < bd {
			best, bd = i, d
		}
	}
	return best
}

// mix is a splitmix step: the k-th independent pick from the seed.
func mix(seed uint32, k uint32) uint32 {
	x := seed + k*0x9e3779b9
	x ^= x >> 16
	x *= 0x7feb352d
	x ^= x >> 15
	x *= 0x846ca68b
	x ^= x >> 16
	return x
}

// look is what the seed and the role pick.
type look struct {
	hair, hairColor, skin, eyes, mouth, suit int
	prop                                     string
}

// propFor is the role's accessory.
func propFor(role string, god bool) string {
	if god {
		return "crown"
	}
	r := strings.ToLower(role)
	for _, p := range []struct {
		prop  string
		words []string
	}{
		{"magnifier", []string{"test", "qa", "quality", "e2e", "bug"}},
		{"headset", []string{"support", "help", "customer", "sales", "recept"}},
		{"hardhat", []string{"devops", "ops", "infra", "deploy", "ci", "release", "sre", "build"}},
		{"beret", []string{"design", "art", "brand", "visual", "ux"}},
		{"shades", []string{"secur", "audit", "guard", "pentest"}},
		{"glasses", []string{"research", "analy", "investig", "scout", "explor", "doc", "writ", "content", "copy", "blog", "seo", "account"}},
		{"laptop", []string{"front", "web", "ui", "css", "react", "html", "back", "api", "server", "service", "impl", "dev", "eng", "code", "data", "db", "sql", "ml"}},
	} {
		if matchAny(r, p.words) {
			return p.prop
		}
	}
	return ""
}

func (a Avatar) look() look {
	s := a.Seed
	l := look{
		hair:      int(mix(s, 1) % uint32(len(hairs))),
		hairColor: int(mix(s, 2) % uint32(len(hairColors))),
		skin:      int(mix(s, 3) % uint32(len(skins))),
		eyes:      int(mix(s, 4) % uint32(len(eyeStyles))),
		mouth:     int(mix(s, 5) % uint32(len(mouths))),
		suit:      int(mix(s, 6) % uint32(len(suits))),
		prop:      propFor(a.Role, a.God),
	}
	// Hats and crowns sit on the hair: a cap under them would poke out.
	if hairs[l.hair].name == "cap" && (l.prop == "hardhat" || l.prop == "beret" || l.prop == "crown" || l.prop == "headset") {
		l.hair = 0
	}
	if hairs[l.hair].name == "bald" && hairColors[l.hairColor][0] == "#D9AE52" {
		l.hairColor = 4
	}
	return l
}

// pixels is the portrait as colors; a nil entry is transparent.
func (a Avatar) pixels() [px][px]*rgb {
	l := a.look()
	pal := map[byte]rgb{}
	for k, v := range fixedInk {
		pal[k] = v
	}
	pal['s'], pal['S'] = hex(skins[l.skin][0]), hex(skins[l.skin][1])
	pal['L'] = pal['s'].scale(1.12)
	pal['p'] = blend(pal['s'], hex("#F08C8C"), 0.35)
	pal['h'], pal['H'] = hex(hairColors[l.hairColor][0]), hex(hairColors[l.hairColor][1])
	pal['d'] = pal['h'].scale(0.7)
	pal['c'], pal['C'] = hex(suits[l.suit][0]), hex(suits[l.suit][1])
	acc := rgb256(a.Color)
	pal['a'], pal['A'] = acc, acc.scale(0.7)
	pal['t'], pal['T'] = acc, acc.scale(0.7)
	if a.God {
		pal['c'], pal['C'] = hex("#6E1423"), hex("#4E0E19")
		pal['t'], pal['T'] = hex("#F4D35E"), hex("#B8922E")
		pal['a'] = hex("#D96A62")
	}
	var g [px][px]byte
	draw := func(ly layer) {
		for y, row := range ly {
			for x := 0; x < len(row) && x < px; x++ {
				switch c := row[x]; c {
				case '.':
				case '_':
					g[y][x] = 0
				default:
					g[y][x] = c
				}
			}
		}
	}
	h := hairs[l.hair]
	draw(h.back)
	draw(base)
	draw(eyeStyles[l.eyes])
	draw(mouths[l.mouth])
	draw(h.front)
	if l.prop != "" {
		draw(props[l.prop])
	}
	var out [px][px]*rgb
	for y := range g {
		for x, c := range g[y] {
			if c == 0 {
				continue
			}
			v, ok := pal[c]
			if !ok {
				v = pal['k']
			}
			out[y][x] = &v
		}
	}
	return out
}

// halfBlocks prints the pixels, two rows per line. truecolor picks
// 24-bit SGR, else the 256-color cube.
func halfBlocks(p [px][px]*rgb, truecolor bool) []string {
	sgr := func(c rgb, bg bool) string {
		pre := "38"
		if bg {
			pre = "48"
		}
		if truecolor {
			return pre + ";2;" + strconv.Itoa(int(c.r)) + ";" + strconv.Itoa(int(c.g)) + ";" + strconv.Itoa(int(c.b))
		}
		return pre + ";5;" + strconv.Itoa(to256(c))
	}
	var lines []string
	for y := 0; y < px; y += 2 {
		var b strings.Builder
		curFg, curBg := "", ""
		set := func(fg, bg string) {
			var codes []string
			if fg != curFg && fg != "" {
				codes = append(codes, fg)
				curFg = fg
			}
			if bg != curBg {
				if bg == "" {
					codes = append(codes, "49")
				} else {
					codes = append(codes, bg)
				}
				curBg = bg
			}
			if len(codes) > 0 {
				b.WriteString("\x1b[" + strings.Join(codes, ";") + "m")
			}
		}
		for x := 0; x < px; x++ {
			t, u := p[y][x], p[y+1][x]
			switch {
			case t == nil && u == nil:
				set("", "")
				b.WriteByte(' ')
			case t == nil:
				set(sgr(*u, false), "")
				b.WriteString("▄")
			case u == nil:
				set(sgr(*t, false), "")
				b.WriteString("▀")
			case *t == *u:
				set(sgr(*t, false), "")
				b.WriteString("█")
			default:
				set(sgr(*t, false), sgr(*u, true))
				b.WriteString("▀")
			}
		}
		b.WriteString("\x1b[0m")
		lines = append(lines, b.String())
	}
	return lines
}

// Pixels is the portrait as "#rrggbb" colors, row by row, px x px; ""
// is transparent. For clients that draw it themselves (sb avatars --json).
func (a Avatar) Pixels() [][]string {
	p := a.pixels()
	out := make([][]string, px)
	for y := range p {
		out[y] = make([]string, px)
		for x, c := range p[y] {
			if c != nil {
				out[y][x] = c.hex()
			}
		}
	}
	return out
}

// compactKeys index the palette in Compact; '.' is transparent.
const compactKeys = "0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ"

// Compact is the portrait in one short string, for a herdr token:
// "14x14;#rrggbb,#rrggbb,...;" then one key per pixel, row by row, a key
// being the palette index in compactKeys ('.' transparent).
func (a Avatar) Compact() string {
	var pal []string
	idx := map[string]int{}
	var b strings.Builder
	for _, row := range a.Pixels() {
		for _, c := range row {
			if c == "" {
				b.WriteByte('.')
				continue
			}
			i, ok := idx[c]
			if !ok {
				if len(pal) == len(compactKeys) {
					i = len(pal) - 1 // never: a portrait has a few dozen colors
				} else {
					i = len(pal)
					idx[c] = i
					pal = append(pal, c)
				}
			}
			b.WriteByte(compactKeys[i])
		}
	}
	return strconv.Itoa(px) + "x" + strconv.Itoa(px) + ";" + strings.Join(pal, ",") + ";" + b.String()
}

// ColorHex is the avatar's 256-color index as "#rrggbb".
func (a Avatar) ColorHex() string { return rgb256(a.Color).hex() }

func (c rgb) hex() string {
	const d = "0123456789abcdef"
	return string([]byte{'#', d[c.r>>4], d[c.r&15], d[c.g>>4], d[c.g&15], d[c.b>>4], d[c.b&15]})
}

// Prop is the portrait's role accessory ("" for none): crown, laptop,
// glasses, shades, headset, hardhat, beret or magnifier.
func (a Avatar) Prop() string { return a.look().prop }
