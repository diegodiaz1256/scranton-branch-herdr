package main

import (
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
)

// The environment trick of internal/quietinit works only if it runs before
// the libraries it quiets, and is undone before sb's own code.
func TestQuietInitRunsFirst(t *testing.T) {
	if os.Getenv("SB_TEST_QUIET") == "1" {
		t.Logf("env TERM=%s PATH=%s", os.Getenv("TERM"), os.Getenv("PATH"))
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestQuietInitRunsFirst$", "-test.v")
	cmd.Env = append(os.Environ(), "SB_TEST_QUIET=1", "GODEBUG=inittrace=1", "TERM=xterm-test", "PATH=/usr/bin:/somewhere")
	b, err := cmd.CombinedOutput()
	out := string(b)
	if err != nil {
		t.Fatal(err, out)
	}
	ours := strings.Index(out, "init scranton-branch-herdr/internal/quietinit ")
	if ours < 0 {
		t.Fatal("quietinit has no init in the trace:\n" + out)
	}
	for _, lib := range []string{"github.com/charmbracelet/bubbletea", "github.com/atotto/clipboard", "github.com/muesli/termenv"} {
		if i := strings.Index(out, "init "+lib+" "); i >= 0 && i < ours {
			t.Errorf("%s is initialized before quietinit", lib)
		}
	}
	// The clipboard library has an init only where it looks for a tool on
	// PATH: not on macOS (pbcopy is always there).
	if !strings.Contains(out, "init github.com/charmbracelet/bubbletea ") || runtime.GOOS == "linux" && !strings.Contains(out, "init github.com/atotto/clipboard ") {
		t.Error("the libraries are not in the trace: check their names here")
	}
	if !strings.Contains(out, "env TERM=xterm-test PATH=/usr/bin:/somewhere") {
		t.Error("the environment was not put back:\n" + out)
	}
}
