package hive

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// macOS: sun_path is 104 bytes. Whatever the home folder, the sockets sb
// makes in RunDir must fit.
func TestRunDirFitsSockPath(t *testing.T) {
	for _, n := range []int{5, 30, 60, 90} {
		home := "/Users/" + strings.Repeat("h", n)
		primary := filepath.Join(home, ".local", "state", "scranton-branch-herdr", "run")
		got := pickRunDir(primary, func() (string, error) { return home, nil }, os.Getuid())
		if len(filepath.Join(got, "0123456789abcdef.sock")) > MaxSockPath {
			t.Fatalf("home of %d: %s is %d bytes", n, got, len(got))
		}
		if n <= 30 && got != primary {
			t.Fatalf("a normal home keeps the state folder: %s", got)
		}
	}
}

func TestRunDirLongHomeUsesShortFolder(t *testing.T) {
	home := "/Users/" + strings.Repeat("h", 70)
	primary := filepath.Join(home, ".local", "state", "scranton-branch-herdr", "run")
	got := pickRunDir(primary, func() (string, error) { return home, nil }, os.Getuid())
	if got == primary || strings.HasPrefix(got, home) {
		t.Fatalf("still long: %s", got)
	}
	if st, err := os.Stat(filepath.Dir(got)); err != nil || st.Mode().Perm()&0o077 != 0 {
		t.Fatalf("the short folder must be private: %v %v", st, err)
	}
	// Clean up the folder this made.
	_ = os.Remove(filepath.Dir(got))
}

func TestRunDirDefault(t *testing.T) {
	t.Setenv("SB_HOME", "/s")
	if got := RunDir(); got != "/s/run" {
		t.Fatal(got)
	}
}
