package hive

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// fullFloor scans the current file from scratch (no cache).
func fullFloor(t *testing.T, h *Hive) Floor {
	t.Helper()
	fh, err := os.Open(h.LogPath())
	if err != nil {
		t.Fatal(err)
	}
	defer fh.Close()
	s := newFloorState()
	s.feed(fh)
	return s.floor()
}

func sameFloor(a, b Floor) bool {
	if len(a.Open) != len(b.Open) || len(a.LastSent) != len(b.LastSent) || !a.LastActivity.Equal(b.LastActivity) {
		return false
	}
	for i := range a.Open {
		x, y := a.Open[i], b.Open[i]
		if x.ID != y.ID || x.Owner != y.Owner || x.From != y.From || x.Subject != y.Subject || !x.At.Equal(y.At) {
			return false
		}
	}
	for k, v := range a.LastSent {
		w := b.LastSent[k]
		if v.ID != w.ID || v.Subject != w.Subject || !v.At.Equal(w.At) {
			return false
		}
	}
	return true
}

// The cached floor read in steps equals a fresh scan, after appends, a
// partial last line, a rewrite of the file and a rotation.
func TestReadFloorIncremental(t *testing.T) {
	h := newHive(t, "god", "alice", "bob")
	r1 := h.Send(map[string]any{"to": "alice", "act": "request", "subject": "one"}, "god", nil)
	f := h.ReadFloor()
	if len(f.Open) != 1 || f.Open[0].ID != r1.ID {
		t.Fatalf("first: %+v", f.Open)
	}
	r2 := h.Send(map[string]any{"to": "bob", "act": "request", "subject": "two"}, "god", nil)
	h.Log(map[string]any{"kind": "wake", "agent": "bob"})
	if f = h.ReadFloor(); !sameFloor(f, fullFloor(t, h)) || len(f.Open) != 2 || f.Open[1].ID != r2.ID {
		t.Fatalf("appended: %+v", f.Open)
	}
	// A half-written line is not consumed until its newline arrives.
	fh, _ := os.OpenFile(h.LogPath(), os.O_APPEND|os.O_WRONLY, 0)
	line := fmt.Sprintf(`{"kind":"msg","id":"x1","from":"alice","to":"god","act":"done","subject":"one done","in_reply_to":%q,"ts":"2030-01-01T00:00:00Z"}`, r1.ID)
	_, _ = fh.WriteString(line[:20])
	if f = h.ReadFloor(); len(f.Open) != 2 {
		t.Fatalf("partial: %+v", f.Open)
	}
	_, _ = fh.WriteString(line[20:] + "\n")
	fh.Close()
	if f = h.ReadFloor(); len(f.Open) != 1 || f.Open[0].ID != r2.ID || f.LastSent["alice"].Subject != "one done" {
		t.Fatalf("completed line: %+v", f)
	}
	// The file rewritten in place (same inode, longer, its end changed):
	// the cache notices. (Only rotation replaces the file in practice; an
	// edit far before the read offset is not detected.)
	b, _ := os.ReadFile(h.LogPath())
	b = bytes.Replace(b, []byte(`"subject":"two"`), []byte(`"subject":"TWO"`), 1)
	b = bytes.Replace(b, []byte(`2030-01-01T00:00:00Z`), []byte(`2030-01-03T00:00:00Z`), 1)
	b = append(b, []byte(`{"kind":"hire","ts":"2030-01-02T00:00:00Z"}`+"\n")...)
	if err := os.WriteFile(h.LogPath(), b, 0o644); err != nil {
		t.Fatal(err)
	}
	if f = h.ReadFloor(); len(f.Open) != 1 || f.Open[0].Subject != "TWO" || !sameFloor(f, fullFloor(t, h)) {
		t.Fatalf("rewritten: %+v", f.Open)
	}
}

// Past the cap the log rotates: the old file is kept, the new one starts
// with a checkpoint that carries the open requests, and at most LogKeep old
// files stay.
func TestLogRotation(t *testing.T) {
	old, oldKeep := LogMaxBytes, LogKeep
	LogMaxBytes, LogKeep = 2048, 2
	t.Cleanup(func() { LogMaxBytes, LogKeep = old, oldKeep })
	h := newHive(t, "god", "alice")
	req := h.Send(map[string]any{"to": "alice", "act": "request", "subject": "long task"}, "god", nil)
	before := h.ReadFloor()
	for i := 0; i < 200; i++ {
		h.Log(map[string]any{"kind": "wake", "agent": "alice", "n": i, "pad": strings.Repeat("x", 40)})
	}
	if st, _ := os.Stat(h.LogPath()); st.Size() > LogMaxBytes+512 {
		t.Fatalf("not rotated: %d bytes", st.Size())
	}
	files := h.LogFiles(true)
	if len(files) != 3 || filepath.Base(files[0]) != "log.2.jsonl" || filepath.Base(files[1]) != "log.1.jsonl" {
		t.Fatalf("files: %v", files)
	}
	if _, err := os.Stat(filepath.Join(h.Root, "log.3.jsonl")); err == nil {
		t.Fatal("kept more than LogKeep old files")
	}
	f := h.ReadFloor()
	if len(f.Open) != 1 || f.Open[0].ID != req.ID || f.LastSent["god"].ID != before.LastSent["god"].ID || !f.LastActivity.After(before.LastActivity) {
		t.Fatalf("floor across rotation: %+v", f)
	}
	if !sameFloor(f, fullFloor(t, h)) {
		t.Fatal("cache and scan differ after rotation")
	}
	// The request answered after rotation closes it.
	h.Send(map[string]any{"to": "god", "act": "done", "subject": "finished", "in_reply_to": req.ID}, "alice", nil)
	if f = h.ReadFloor(); len(f.Open) != 0 {
		t.Fatalf("still open: %+v", f.Open)
	}
	// LogTail reaches into the rotated file for whole lines.
	tail := h.LogTail(int64(LogMaxBytes) * 2)
	for _, l := range bytes.Split(bytes.TrimRight(tail, "\n"), []byte{'\n'}) {
		if len(l) == 0 || l[0] != '{' || l[len(l)-1] != '}' {
			t.Fatalf("broken line in tail: %q", l)
		}
	}
	cur, _ := os.ReadFile(h.LogPath())
	if len(tail) <= len(cur) {
		t.Fatalf("tail did not reach the old file: %d <= %d", len(tail), len(cur))
	}
}

// Concurrent writers across a rotation lose no line.
func TestLogRotationConcurrent(t *testing.T) {
	old := LogMaxBytes
	LogMaxBytes = 4096
	t.Cleanup(func() { LogMaxBytes = old })
	oldKeep := LogKeep
	LogKeep = 50
	t.Cleanup(func() { LogKeep = oldKeep })
	h := newHive(t, "god")
	var wg sync.WaitGroup
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				h.Log(map[string]any{"kind": "probe", "w": w, "i": i})
			}
		}(w)
	}
	wg.Wait()
	seen := map[string]bool{}
	for _, p := range h.LogFiles(true) {
		b, _ := os.ReadFile(p)
		for _, l := range bytes.Split(b, []byte{'\n'}) {
			var e struct {
				Kind string
				W, I int
			}
			if json.Unmarshal(l, &e) == nil && e.Kind == "probe" {
				seen[fmt.Sprint(e.W, "-", e.I)] = true
			}
		}
	}
	if len(seen) != 400 {
		t.Fatalf("lines kept: %d of 400", len(seen))
	}
}

// Concurrent activity appends across rotations keep the newest lines whole.
func TestActivityRotationLocked(t *testing.T) {
	h := newHive(t, "god", "alice")
	var wg sync.WaitGroup
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < 300; i++ {
				_ = h.AppendActivity("alice", Activity{Kind: "tool", Tool: "Bash", Target: fmt.Sprintf("w%d-%d %s", w, i, strings.Repeat("y", 150))})
			}
		}(w)
	}
	wg.Wait()
	b, _ := os.ReadFile(h.ActivityPath("alice"))
	for _, l := range bytes.Split(bytes.TrimRight(b, "\n"), []byte{'\n'}) {
		if len(l) == 0 || l[0] != '{' || l[len(l)-1] != '}' {
			t.Fatalf("broken line: %q", l)
		}
	}
	if st, _ := os.Stat(h.ActivityPath("alice")); st.Size() > ActivityMaxBytes+4096 {
		t.Fatalf("not bounded: %d", st.Size())
	}
}
