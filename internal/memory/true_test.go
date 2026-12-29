package memory

import (
	"os/exec"
	"testing"
)

// trueBin is the program that does nothing: /bin/true on Linux,
// /usr/bin/true on macOS.
func trueBin(t *testing.T) string {
	t.Helper()
	p, err := exec.LookPath("true")
	if err != nil {
		t.Skip(err)
	}
	return p
}
