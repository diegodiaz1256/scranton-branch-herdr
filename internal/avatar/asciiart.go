package avatar

// ASCII portraits: the fallback when the terminal has no color (NO_COLOR)
// or the icon set is ascii. Hand-made 11x6 faces from parts picked like
// the pixel ones: the same seed gives the same hair, eyes and mouth, and
// the role the same prop.
//
//	  .-----.
//	 /|||||||\
//	(| o   o |)
//	 |   >   |
//	 |  \_/  |
//	 \_______/

const (
	asciiW = 11
	asciiH = 6
)

// asciiHair: the two lines above the eyes, the ears on the eye line, the
// face's edges on the nose and mouth lines, and the chin.
var asciiHair = []struct {
	top, brow, ears, sides, chin string
}{
	{"  .-----.  ", " /|||||||\\ ", "()", " |", " \\_______/ "}, // short
	{"  .-----.  ", " /;;;;;;;\\ ", "||", "||", "||\\_____/||"}, // long
	{"    (@)    ", " .-'''''-. ", "()", " |", " \\_______/ "},  // bun
	{"  @@@@@@@  ", " @@@@@@@@@ ", "@@", "@|", " \\_______/ "},  // curly
	{"   _____   ", " /       \\ ", "()", " |", " \\_______/ "}, // bald
	{"  .-----.  ", " |_______|_", "()", " |", " \\_______/ "},  // cap
}

var asciiEyes = []string{" o   o ", " O   O ", " -   - ", " O   o ", " ^   ^ "}

var asciiMouths = [][2]string{
	{"   >   ", "  \\_/  "},
	{"   >   ", "  '-'  "},
	{"   L   ", "  ---  "},
	{"   >   ", "  `-'  "},
	{"   ,   ", "  \\_/  "},
}

// asciiProps: per role, lines that replace the face's own ("" keeps it):
// the hair top, the brow, the whole eye line, the mouth line's right edge
// and the chin.
var asciiProps = map[string]struct{ top, brow, eyes, mouthR, chin string }{
	"crown":     {top: "  _/\\/\\/\\_ ", brow: " |_*_*_*_| "},
	"hardhat":   {top: "   _____   ", brow: "_|_______|_"},
	"beret":     {top: "      ,    ", brow: " (_______) "},
	"glasses":   {eyes: "(-(o)-(o)-)"},
	"shades":    {eyes: "(=[#]=[#]=)"},
	"headset":   {top: "  .-----.  ", brow: " /.-----.\\ ", eyes: "[| o   o |]"},
	"magnifier": {mouthR: "|Q"},
	"laptop":    {chin: " [=======] "},
}

// mirror swaps a left edge for its right one: "(|" -> "|)".
func mirror(s string) string {
	b := []byte(s)
	for i, j := 0, len(b)-1; i < j; i, j = i+1, j-1 {
		b[i], b[j] = b[j], b[i]
	}
	for i, c := range b {
		switch c {
		case '(':
			b[i] = ')'
		case ')':
			b[i] = '('
		case '[':
			b[i] = ']'
		case ']':
			b[i] = '['
		case '/':
			b[i] = '\\'
		case '\\':
			b[i] = '/'
		}
	}
	return string(b)
}

func (a Avatar) asciiPortrait() []string {
	l := a.look()
	h := asciiHair[l.hair%len(asciiHair)]
	mo := asciiMouths[l.mouth%len(asciiMouths)]
	top, brow, chin := h.top, h.brow, h.chin
	eyes := h.ears[:1] + "|" + asciiEyes[l.eyes%len(asciiEyes)] + "|" + h.ears[1:]
	mouthR := mirror(h.sides)
	if p, ok := asciiProps[l.prop]; ok {
		for _, r := range []struct {
			dst *string
			src string
		}{{&top, p.top}, {&brow, p.brow}, {&eyes, p.eyes}, {&mouthR, p.mouthR}, {&chin, p.chin}} {
			if r.src != "" {
				*r.dst = r.src
			}
		}
	}
	return []string{top, brow, eyes, h.sides + mo[0] + mirror(h.sides), h.sides + mo[1] + mouthR, chin}
}
