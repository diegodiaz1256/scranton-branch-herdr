package hive

import (
	"fmt"
	"os"
	"testing"
)

// The feed is bounded: past ActivityMaxBytes only the newest lines stay.
func TestActivityRotates(t *testing.T) {
	h, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	_ = h.EnsureAgent(Role{Name: "jim", Kind: "claude", Cwd: "/tmp"})
	for i := 0; i < 1500; i++ {
		if err := h.AppendActivity("jim", Activity{Kind: "tool", Tool: "Bash", Target: fmt.Sprintf("echo %d %0100d", i, 0)}); err != nil {
			t.Fatal(err)
		}
	}
	st, _ := os.Stat(h.ActivityPath("jim"))
	if st.Size() > ActivityMaxBytes+1024 {
		t.Fatalf("not rotated: %d bytes", st.Size())
	}
	evs := h.ReadActivity("jim", 5)
	if len(evs) != 5 || evs[4].Target[:9] != "echo 1499" {
		t.Fatalf("tail %+v", evs)
	}
	if h.AppendActivity("../x", Activity{Kind: "tool"}) == nil {
		t.Fatal("bad name accepted")
	}
}
