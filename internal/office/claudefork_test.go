package office

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestFollowClaudeForks(t *testing.T) {
	p := t.TempDir()
	d := filepath.Join(p, "-home-u-proj")
	os.MkdirAll(d, 0o755)
	w := func(id, from string, age time.Duration) {
		body := `{"type":"summary"}` + "\n"
		if from != "" {
			body += `{"type":"user","forkedFrom":{"sessionId":"` + from + `"}}` + "\n"
		}
		f := filepath.Join(d, id+".jsonl")
		os.WriteFile(f, []byte(body), 0o644)
		ts := time.Now().Add(-age)
		os.Chtimes(f, ts, ts)
	}
	w("old", "", 3*time.Hour)
	w("copy1", "old", 2*time.Hour)
	w("copy2", "old", time.Hour) // a sister copy, newer
	w("copy2b", "copy2", time.Minute)
	w("other", "", 0)
	if got := FollowClaudeForks(p, "old"); got != "copy2b" {
		t.Fatalf("got %s, want the newest copy of the newest copy", got)
	}
	if got := FollowClaudeForks(p, "other"); got != "other" {
		t.Fatal(got)
	}
	if got := FollowClaudeForks(p, "missing"); got != "missing" {
		t.Fatal(got)
	}
}

func TestSupervisorStale(t *testing.T) {
	h := limitsHive(t)
	os.MkdirAll(filepath.Dir(PidPath(h, "jim")), 0o755)
	os.WriteFile(PidPath(h, "jim"), []byte(fmt.Sprintf("%d w1:p2 %s\n", os.Getpid(), SupervisorMarker)), 0o644)
	if SupervisorStale(h, "jim") != StaleNo {
		t.Fatal("a running binary on disk is not stale")
	}
	if SupervisorPane(h, "jim") != "w1:p2" {
		t.Fatal("pane")
	}
	os.WriteFile(PidPath(h, "jim"), []byte(fmt.Sprintf("%d - %s\n", os.Getpid(), SupervisorMarker)), 0o644)
	if SupervisorPane(h, "jim") != "" {
		t.Fatal("no pane")
	}
}
