package office

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// The sidebar name is cut by characters and carries no control bytes.
func TestDisplayNameCleanAndUTF8(t *testing.T) {
	d := displayName("jim", strings.Repeat("é", 100)+"\x1b]0;x\x07", false)
	if !utf8.ValidString(d) || strings.ContainsAny(d, "\x1b\x07") {
		t.Fatalf("%q", d)
	}
}
