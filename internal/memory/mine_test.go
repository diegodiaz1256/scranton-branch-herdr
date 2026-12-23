package memory

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// scriptedMempalace is a mempalace that logs the names of the files in the
// folder it mines, then runs body ($dir is that folder).
func scriptedMempalace(t *testing.T, body string) (log string) {
	t.Helper()
	isolatedHome(t, true)
	dir := t.TempDir()
	log = filepath.Join(dir, "log")
	bin := filepath.Join(dir, "mempalace")
	script := "#!/bin/bash\ndir=$2\nmkdir -p \"$MEMPALACE_PALACE_PATH\"\necho $(cd \"$dir\" && find . -type f | sort) >> " + log + "\n" + body + "\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SB_MEMPALACE", bin)
	return log
}

func lines(t *testing.T, p string) []string {
	t.Helper()
	b, _ := os.ReadFile(p)
	_ = os.Remove(p)
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

// Field report: one changed note copied the whole folder again, with new
// dates, so MemPalace indexed all of it again and timed out for days.
func TestMineKeepsTheCopiesItMined(t *testing.T) {
	log := scriptedMempalace(t, "")
	h := newHive(t)
	res := filepath.Join(h.Root, "research")
	_ = os.MkdirAll(res, 0o755)
	old := time.Now().Add(-48 * time.Hour)
	for i := range 40 {
		p := filepath.Join(res, fmt.Sprintf("n%02d.md", i))
		_ = os.WriteFile(p, []byte(fmt.Sprintf("note %d", i)), 0o644)
		_ = os.Chtimes(p, old, old)
	}
	if rep, err := MinePass(h, OpenPalace(h.Root)); err != nil || len(rep.Mined) != 1 {
		t.Fatalf("%v %+v", err, rep)
	}
	if got := lines(t, log); len(got) != 3 || len(strings.Fields(got[0])) != 16 || len(strings.Fields(got[2])) != 40 {
		t.Fatalf("40 notes go in batches of 16: %d runs", len(got))
	}
	staged := filepath.Join(stageRoot(h.Root), "research", "n00.md")
	before, err := os.Stat(staged)
	if err != nil || !before.ModTime().Equal(old.Truncate(0)) && before.ModTime().Sub(old).Abs() > time.Second {
		t.Fatalf("the copy keeps the note's date: %v %v", before, err)
	}
	_ = os.WriteFile(filepath.Join(res, "n39.md"), []byte("changed"), 0o644)
	_ = os.Remove(filepath.Join(res, "n01.md"))
	_, _ = MinePass(h, OpenPalace(h.Root))
	if got := lines(t, log); len(got) != 1 || strings.Contains(got[0], "n01.md") {
		t.Fatalf("one batch for one change: %v", got)
	}
	after, _ := os.Stat(staged)
	if !os.SameFile(before, after) || !after.ModTime().Equal(before.ModTime()) {
		t.Fatal("an unchanged copy was rewritten")
	}
	st := GetStatus(h.Root)
	if st.Waiting != 0 || st.Failing() || !strings.HasPrefix(st.IndexLine(), "last indexed 2") {
		t.Fatalf("%+v %s", st, st.IndexLine())
	}
}

// A note that fails is found by halving; the others go in, and the status
// says so. One that timed out alone is left for a day.
func TestMineGoesOnWithoutTheNoteThatFails(t *testing.T) {
	old := MineTimeout
	t.Cleanup(func() { MineTimeout = old })
	MineTimeout = 700 * time.Millisecond
	log := scriptedMempalace(t, `if [ -f "$dir/n2.md" ]; then exec sleep 20; fi`)
	h := newHive(t)
	res := filepath.Join(h.Root, "research")
	_ = os.MkdirAll(res, 0o755)
	for i := range 4 {
		_ = os.WriteFile(filepath.Join(res, fmt.Sprintf("n%d.md", i)), []byte("x"), 0o644)
	}
	rep, err := MinePass(h, OpenPalace(h.Root))
	if err != nil || !strings.Contains(rep.Errors["research"], "n2.md: mempalace mine timed out") {
		t.Fatalf("%v %+v", err, rep)
	}
	st := GetStatus(h.Root)
	if st.Waiting != 1 || !st.Failing() || st.LastIndexed.IsZero() || !strings.Contains(st.IndexLine(), "1 note(s) waiting, failing since") {
		t.Fatalf("%s", st.IndexLine())
	}
	lines(t, log)
	since := st.FailingSince
	if _, err := MinePass(h, OpenPalace(h.Root)); err != nil {
		t.Fatal(err)
	}
	if got := lines(t, log); got[0] != "" {
		t.Fatalf("the note was tried again at once: %v", got)
	}
	if st := GetStatus(h.Root); !st.Failing() || !st.FailingSince.Equal(since) {
		t.Fatalf("%+v", st)
	}
	_ = os.WriteFile(filepath.Join(res, "n2.md"), nil, 0o644) // fixed: empty, not a note
	_, _ = MinePass(h, OpenPalace(h.Root))
	if st := GetStatus(h.Root); st.Failing() || st.Waiting != 0 {
		t.Fatalf("%s", st.IndexLine())
	}
}

// No mine starts while another process writes the palace.
func TestMineWaitsForThePalaceLock(t *testing.T) {
	log := scriptedMempalace(t, "")
	h := newHive(t, "jim")
	_ = os.WriteFile(filepath.Join(h.AgentDir("jim"), "memory.md"), []byte("x"), 0o644)
	f, err := os.Create(filepath.Join(h.Root, ".palace.mempalace.lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	if _, err := MinePass(h, OpenPalace(h.Root)); !errors.Is(err, ErrBusy) {
		t.Fatalf("%v", err)
	}
	if MaybeMine(h, "/bin/true") {
		t.Fatal("started a pass")
	}
	if got := lines(t, log); got[0] != "" || GetStatus(h.Root).Failing() {
		t.Fatal("mined, or counted as a failure")
	}
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	if rep, err := MinePass(h, OpenPalace(h.Root)); err != nil || len(rep.Mined) != 1 {
		t.Fatalf("%v %+v", err, rep)
	}
}

// Field report: a palace it had no permission to write read as mined.
func TestMineSaysThePalaceIsReadOnly(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes anywhere")
	}
	scriptedMempalace(t, "")
	h := newHive(t)
	res := filepath.Join(h.Root, "research")
	_ = os.MkdirAll(res, 0o755)
	_ = os.WriteFile(filepath.Join(res, "a.md"), []byte("one"), 0o644)
	p := OpenPalace(h.Root)
	if rep, err := MinePass(h, p); err != nil || len(rep.Mined) != 1 {
		t.Fatalf("%v %+v", err, rep)
	}
	if err := os.Chmod(p.Path, 0o555); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(p.Path, 0o755)
	_ = os.WriteFile(filepath.Join(res, "a.md"), []byte("two"), 0o644)
	rep, err := MinePass(h, p)
	st := LoadState(h.Root)
	if err != nil || len(rep.Mined) != 0 || !strings.Contains(rep.Errors["palace"], "cannot be written") || st.FailingSince.IsZero() || st.Waiting != 1 {
		t.Fatalf("%v %+v %+v", err, rep, st)
	}
	_ = os.Chmod(p.Path, 0o755)
	if rep, err := MinePass(h, p); err != nil || len(rep.Mined) != 1 || !LoadState(h.Root).FailingSince.IsZero() {
		t.Fatalf("%v %+v", err, rep)
	}
}
