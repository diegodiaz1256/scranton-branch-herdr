package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"scranton-branch-herdr/internal/hive"
)

// linksModel: an office whose research/ has the files given, listed as
// deliverables, the first one selected.
func linksModel(t *testing.T, files ...[2]string) (*tuiModel, *hive.Hive) {
	t.Helper()
	t.Setenv("SB_HOME", t.TempDir())
	h, err := hive.Open(filepath.Join(t.TempDir(), "hive"))
	if err != nil {
		t.Fatal(err)
	}
	m := newTUIModel(nil, h, pluginCtx{}, true)
	m.w, m.ht = 160, 40
	now := time.Now()
	for i, f := range files {
		p := filepath.Join(h.Root, filepath.FromSlash(f[0]))
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(f[1]), 0o644); err != nil {
			t.Fatal(err)
		}
		rel, _ := filepath.Rel(filepath.Join(h.Root, "research"), p)
		m.d.Delivs = append(m.d.Delivs, deliverable{Rel: rel, Path: p, ModTime: now.Add(-time.Duration(i) * time.Minute), Size: int64(len(f[1]))})
	}
	m.setNav(navDelivs)
	return m, h
}

func TestMdLinkerTargets(t *testing.T) {
	_, h := linksModel(t,
		[2]string{"research/sprint/plan.md", "x"},
		[2]string{"research/sprint/review.md", "x"},
		[2]string{"research/deferred.md", "x"},
		[2]string{"research/other/notes v2.md", "x"})
	lk := &mdLinker{dir: filepath.Join(h.Root, "research", "sprint"), root: h.Root, office: h.Name(), url: h.DeliverableURL}
	u := func(rel string) string { return h.DeliverableURL(rel) }
	for _, c := range []struct {
		raw  string
		code bool
		want string
	}{
		{"./review.md", false, u("research/sprint/review.md")},
		{"review.md#findings", false, u("research/sprint/review.md")},
		{"../deferred.md", false, u("research/deferred.md")},
		{"research/deferred.md", false, u("research/deferred.md")},
		{"../other/notes%20v2.md", false, u("research/other/notes v2.md")},
		{"<../other/notes v2.md>", false, u("research/other/notes v2.md")},
		{"./review.md \"the review\"", false, u("research/sprint/review.md")},
		{filepath.Join(h.Root, "research", "deferred.md"), false, u("research/deferred.md")},
		{"file://" + filepath.ToSlash(filepath.Join(h.Root, "research", "deferred.md")), false, u("research/deferred.md")},
		{u("research/deferred.md"), false, u("research/deferred.md")},
		{"http://sb.localhost/other-office/research/x.md", false, "http://sb.localhost/other-office/research/x.md"},
		{"https://example.com/a?b=c", false, "https://example.com/a?b=c"},
		{"https://example.com/\x1b]8;;evil", false, ""},
		{"deferred.md", true, u("research/deferred.md")},    // a bare name: research/
		{"review.md", true, u("research/sprint/review.md")}, // next to the file
		{"research/sprint/plan.md", true, u("research/sprint/plan.md")},
		{"missing.md", false, ""},
		{"missing.md", true, ""},
		{"go test ./...", true, ""},
		{"plan", true, ""},
		{"../../../etc/passwd", false, ""},
		{"../", false, ""},
		{"#section", false, ""},
		{"javascript:alert(1)", false, ""},
	} {
		if got := lk.target(c.raw, c.code); got != c.want {
			t.Errorf("target(%q, %v) = %q, want %q", c.raw, c.code, got, c.want)
		}
	}
	var nl *mdLinker
	if nl.target("./review.md", false) != "" {
		t.Fatal("a nil linker made a link")
	}
}

// Links render as OSC 8 hyperlinks; a file of the office loses its
// address in brackets, a web page keeps it; mdLines (no linker) is as
// before.
func TestMdDocHyperlinks(t *testing.T) {
	_, h := linksModel(t, [2]string{"research/a.md", "x"}, [2]string{"research/review.md", "x"})
	lk := &mdLinker{dir: filepath.Join(h.Root, "research"), root: h.Root, office: h.Name(), url: h.DeliverableURL}
	src := "See [the full review](./review.md), `review.md`, `go test` and [docs](https://example.com/d).\n\n| file | note |\n|---|---|\n| [r](review.md) | ok |\n"
	out := strings.Join(mdDoc(src, 120, lk), "\n")
	ru := h.DeliverableURL("research/review.md")
	if strings.Count(out, "\x1b]8;;"+ru+"\x1b\\") < 3 {
		t.Fatalf("review.md links missing:\n%q", out)
	}
	if !strings.Contains(out, "\x1b]8;;https://example.com/d\x1b\\") || !strings.Contains(ansiStrip(out), "(https://example.com/d)") {
		t.Fatalf("web link:\n%q", out)
	}
	plain := ansiStrip(out)
	if strings.Contains(plain, "(./review.md)") || !strings.Contains(plain, "the full review") {
		t.Fatalf("plain text:\n%s", plain)
	}
	runs := lineLinks(mdDoc("See [the full review](./review.md) now", 120, lk)[0])
	if len(runs) != 1 || runs[0].x0 != 4 || runs[0].x1 != 19 || runs[0].url != ru {
		t.Fatalf("runs %+v", runs)
	}
	if old := strings.Join(mdLines(src, 120), "\n"); strings.Contains(old, "\x1b]8;") || !strings.Contains(ansiStrip(old), "(./review.md)") {
		t.Fatalf("mdLines changed:\n%q", old)
	}
	// Wrapped across lines, every piece is still the link.
	for _, l := range mdDoc("x [a very long link text that wraps](./review.md)", 12, lk) {
		if !strings.Contains(l, ru) {
			t.Fatalf("a piece is no link: %q", l)
		}
	}
}

// A click on a link opens that file in the same preview; Backspace goes
// back to the file it came from.
func TestPreviewFollowsLinks(t *testing.T) {
	m, h := linksModel(t,
		[2]string{"research/sprint/summary.md", "# Summary\n\nDetails in [the review](./review.md) and `deferred.md`.\n"},
		[2]string{"research/sprint/review.md", "# Review\n\nall good\n"},
		[2]string{"research/deferred.md", "# Deferred\n"})
	m.Update(tkey("right"))
	out := checkFits(t, m, "summary")
	if !strings.Contains(out, "the review") || strings.Contains(out, "(./review.md)") {
		t.Fatalf("preview:\n%s", out)
	}
	if len(m.dv.links) != 2 {
		t.Fatalf("links %v", m.dv.links)
	}
	x, y := zoneAt(t, m, "plink:0")
	m.Update(click(x, y))
	if d := m.delivSelected(); d == nil || d.Path != filepath.Join(h.Root, "research", "sprint", "review.md") || !m.prevOpen {
		t.Fatalf("selected %+v (%s)", d, m.status)
	}
	if out := checkFits(t, m, "review"); !strings.Contains(out, "all good") || !strings.Contains(out, "⌫") && !strings.Contains(m.status, "Backspace") {
		t.Fatalf("review:\n%s", out)
	}
	m.Update(tkey("backspace"))
	if d := m.delivSelected(); d == nil || !strings.HasSuffix(d.Path, "summary.md") || !m.prevOpen {
		t.Fatalf("back: %+v", d)
	}
	checkFits(t, m, "back")
	x, y = zoneAt(t, m, "plink:1") // `deferred.md`
	m.Update(click(x, y))
	if d := m.delivSelected(); d == nil || !strings.HasSuffix(d.Path, "deferred.md") {
		t.Fatalf("backticks: %+v", d)
	}
	// A filtered-out file says so instead.
	m.linkBack()
	m.vf.delivType = "html"
	if m.showDeliv(filepath.Join(h.Root, "research", "deferred.md")) || !strings.Contains(m.status, "filter") {
		t.Fatalf("filtered: %s", m.status)
	}
}

func TestLinksFix(t *testing.T) {
	_, h := linksModel(t,
		[2]string{"research/sprint/summary.md", "x"},
		[2]string{"research/sprint/review.md", "x"},
		[2]string{"research/deferred.md", "x"})
	lk := &mdLinker{dir: filepath.Join(h.Root, "research", "sprint"), root: h.Root, office: h.Name(), url: h.DeliverableURL}
	src := "See `review.md` and `deferred.md`, run `go test ./...`, not `missing.md`.\n" +
		"Already [`review.md`](./review.md).\n```\n`review.md` in a fence\n```\n"
	out, ch := fixLinks(src, lk)
	want := "See [review.md](./review.md) and [deferred.md](../deferred.md), run `go test ./...`, not `missing.md`.\n" +
		"Already [`review.md`](./review.md).\n```\n`review.md` in a fence\n```\n"
	if out != want || len(ch) != 2 || ch[0].line != 1 {
		t.Fatalf("got %q (%+v)", out, ch)
	}
	if again, ch := fixLinks(out, lk); again != out || len(ch) != 0 {
		t.Fatalf("not idempotent: %q", again)
	}
	// The command, on a file of the office.
	p := filepath.Join(h.Root, "research", "sprint", "summary.md")
	if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := linksFix([]string{"--dry-run", p}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p); string(b) != src {
		t.Fatal("--dry-run wrote")
	}
	if err := linksFix([]string{p}); err != nil {
		t.Fatal(err)
	}
	if err := linksFix([]string{filepath.Join(t.TempDir(), "x.md")}); err == nil {
		t.Fatal("a file out of any office was fixed")
	}
	if b, _ := os.ReadFile(p); string(b) != want {
		t.Fatalf("written: %q", b)
	}
}

// Agents are told to cite other files as links inside deliverables.
func TestProtocolCitesAsLinks(t *testing.T) {
	_, h := linksModel(t)
	if p := h.SystemPrompt(hive.Role{Name: "w01"}, ""); !strings.Contains(p, "[review](./review.md)") {
		t.Fatal(p)
	}
}
