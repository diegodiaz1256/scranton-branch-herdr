package main

import (
	"bytes"
	"testing"
)

// clip.exe mangles UTF-8: it gets UTF-16LE with a BOM, accents intact.
func TestUTF16LE(t *testing.T) {
	if got := utf16LE("añ€"); !bytes.Equal(got, []byte{0xff, 0xfe, 'a', 0, 0xf1, 0, 0xac, 0x20}) {
		t.Fatalf("%x", got)
	}
}

// SB_EDITOR comes first; a missing one is said, not a silent no-op.
func TestOpenEditorNone(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	t.Setenv("SB_EDITOR", "")
	if got := openEditor("/x.md"); got == "" || !bytes.Contains([]byte(got), []byte("SB_EDITOR")) {
		t.Fatal(got)
	}
}
