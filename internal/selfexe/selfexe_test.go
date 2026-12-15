package selfexe

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// The same inode/mtime logic on Linux and macOS: no /proc needed.
func TestChanged(t *testing.T) {
	p := filepath.Join(t.TempDir(), "sb")
	_ = os.WriteFile(p, []byte("old"), 0o755)
	s := At(p)
	if s.Changed() {
		t.Fatal("unchanged file seen as changed")
	}
	// An install over it in place (cp): same inode, newer mtime.
	later := time.Now().Add(2 * time.Second)
	_ = os.WriteFile(p, []byte("new build"), 0o755)
	_ = os.Chtimes(p, later, later)
	if !s.Changed() {
		t.Fatal("rewritten binary not noticed")
	}
	// An install by rename: another inode.
	s = At(p)
	n := p + ".new"
	_ = os.WriteFile(n, []byte("newer"), 0o755)
	_ = os.Rename(n, p)
	if !s.Changed() {
		t.Fatal("renamed-over binary not noticed")
	}
	// Half written / not executable: never run.
	s = At(p)
	_ = os.WriteFile(p, nil, 0o755)
	later = later.Add(time.Second)
	_ = os.Chtimes(p, later, later)
	if s.Changed() {
		t.Fatal("an empty file must not be run")
	}
	if (&Self{}).Changed() {
		t.Fatal("unknown path")
	}
}

func TestNewIsThisBinary(t *testing.T) {
	s := New()
	if s.Path == "" || s.Changed() {
		t.Fatalf("%+v", s)
	}
}
