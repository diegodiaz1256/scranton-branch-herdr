package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSelfBinChanged(t *testing.T) {
	p := filepath.Join(t.TempDir(), "sb")
	os.WriteFile(p, []byte("old"), 0o755)
	s := newSelfBinAt(p)
	if s.changed() {
		t.Fatal("unchanged file seen as changed")
	}
	// build.sh --install: a new file renamed over the old one.
	n := p + ".new"
	os.WriteFile(n, []byte("new build"), 0o755)
	os.Chtimes(n, time.Now().Add(time.Second), time.Now().Add(time.Second))
	os.Rename(n, p)
	if !s.changed() {
		t.Fatal("replaced binary not noticed")
	}
	os.Chmod(p, 0o644)
	if s.changed() {
		t.Fatal("a non-executable file must not be run")
	}
}
