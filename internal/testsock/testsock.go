// Package testsock gives tests a short folder for unix sockets: macOS
// allows 104 bytes in a socket path, and its t.TempDir() (under
// /var/folders/..., plus the test's name) can pass that.
package testsock

import (
	"os"
	"path/filepath"
	"testing"
)

// Dir is a new empty folder under /tmp (links resolved), removed when the
// test ends.
func Dir(t testing.TB) string {
	t.Helper()
	d, err := os.MkdirTemp("/tmp", "sb")
	if err != nil {
		d, err = os.MkdirTemp("", "sb")
		if err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	if r, err := filepath.EvalSymlinks(d); err == nil {
		return r
	}
	return d
}

// Path is a socket path in a new short folder.
func Path(t testing.TB, name string) string {
	t.Helper()
	return filepath.Join(Dir(t), name)
}
