package office

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"scranton-branch-herdr/internal/hive"
)

func TestDocsNewsAndBefore(t *testing.T) {
	t.Setenv("SB_HOME", t.TempDir())
	h, err := hive.Open(filepath.Join(t.TempDir(), "hive"))
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(h.Root, "research", "t", "a.md")
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	at := time.Now().Add(-time.Hour)
	write := func(s string) (time.Time, int64) {
		t.Helper()
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
		at = at.Add(time.Minute)
		_ = os.Chtimes(p, at, at)
		st, _ := os.Stat(p)
		return st.ModTime(), st.Size()
	}
	mod, size := write("one\n")
	k := DocKey(h, p)
	if k != "research/t/a.md" {
		t.Fatal(k)
	}
	// Everything there before the first look is known.
	if n := LoadDocs(h).News(k, mod, size); n != "" {
		t.Fatalf("old file is %q", n)
	}
	d, _ := UpdateDocs(h, func(d *Docs) { d.Since = at.Add(-time.Hour) })
	if n := d.News(k, mod, size); n != "new" {
		t.Fatalf("news %q", n)
	}
	d, err = OpenedDoc(h, p)
	if err != nil || d.News(k, mod, size) != "" {
		t.Fatalf("opened: %v %q", err, d.News(k, mod, size))
	}
	if b, _ := d.DocBefore(h, k, mod, size); b != "" {
		t.Fatalf("something to compare with: %s", b)
	}
	// Approved, then rewritten: changed, and the approval is for the old one.
	d, _ = UpdateDocs(h, func(d *Docs) {
		e := d.Docs[k]
		e.Status, e.StatusOf = DocApproved, mod
		d.Docs[k] = e
	})
	if s, stale := d.StatusOfDoc(k, mod); s != DocApproved || stale {
		t.Fatal(s, stale)
	}
	mod, size = write("two\n")
	if s, stale := d.StatusOfDoc(k, mod); s != DocApproved || !stale || d.News(k, mod, size) != "changed" {
		t.Fatal(s, stale, d.News(k, mod, size))
	}
	is := func(d *Docs, want string) {
		t.Helper()
		b, seen := d.DocBefore(h, k, mod, size)
		got, _ := os.ReadFile(b)
		if string(got) != want || seen.IsZero() {
			t.Fatalf("before = %q, want %q", got, want)
		}
	}
	is(d, "one\n")
	d, _ = OpenedDoc(h, p) // reading it keeps what it was compared with
	is(d, "one\n")
	if d.News(k, mod, size) != "" {
		t.Fatal("still news")
	}
	// Gone: forgotten.
	_ = os.Remove(p)
	q := filepath.Join(h.Root, "research", "b.md")
	_ = os.WriteFile(q, []byte("b"), 0o644)
	if d, _ = OpenedDoc(h, q); len(d.Docs) != 1 {
		t.Fatalf("%+v", d.Docs)
	}
}
