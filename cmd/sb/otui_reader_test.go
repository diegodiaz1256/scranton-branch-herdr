package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

const planMD = "# Plan\n\nintro words here\n\n## Budget\n\nthe **budget** is 10\n\n## Risks\n\n```\n# not a heading\n```\n\nrisk text one\n\n## Next\n\nlast budget line\n"

func hit(m *tuiModel, keys ...string) {
	for _, k := range keys {
		m.Update(tkey(k))
	}
}

// The reader: the same preview alone, its search, source and contents.
func TestReader(t *testing.T) {
	m, h := linksModel(t,
		[2]string{"research/plan/plan.md", planMD},
		[2]string{"research/plan/other.md", "see [plan](./plan.md)\n"})
	p := filepath.Join(h.Root, "research", "plan", "plan.md")
	if !m.showDeliv(p) {
		t.Fatal(m.status)
	}
	checkFits(t, m, "preview")
	hit(m, "z")
	out := checkFits(t, m, "reader")
	if !m.rd.on || strings.Contains(out, "Deliverables ·") || !strings.Contains(out, "▌ Budget") {
		t.Fatalf("not alone, or not formatted:\n%s", out)
	}
	// An office key does nothing here.
	hit(m, "x", "3")
	if m.modal != nil || m.nav != navDelivs {
		t.Fatal("the reader let an office key through")
	}
	// Search: the first match, then the next one, round again.
	hit(m, "/")
	typeText(m, "budget")
	hit(m, "enter")
	at := func() string { return strings.TrimSpace(m.dv.lines[m.dv.cur]) }
	if at() != "▌ Budget" {
		t.Fatalf("found %q", at())
	}
	hit(m, "n")
	if at() != "the budget is 10" {
		t.Fatalf("next %q", at())
	}
	hit(m, "N", "N")
	if at() != "last budget line" {
		t.Fatalf("previous %q", at())
	}
	// Source and back: the same line.
	hit(m, "r")
	if out := checkFits(t, m, "source"); at() != "last budget line" || !strings.Contains(out, "the **budget** is 10") || !strings.Contains(out, "· source") {
		t.Fatalf("source at %q:\n%s", at(), out)
	}
	hit(m, "up", "up")
	if at() != "## Next" {
		t.Fatalf("source %q", at())
	}
	hit(m, "r")
	if checkFits(t, m, "formatted"); at() != "▌ Next" {
		t.Fatalf("back at %q", at())
	}
	// Contents: the headings, not the code.
	hit(m, "T")
	if m.modal == nil || len(m.modal.items) != 4 || strings.TrimSpace(m.modal.items[2].title) != "Risks" {
		t.Fatalf("contents %+v", m.modal)
	}
	m.modal.items[2].run(m)
	m.modal = nil
	if checkFits(t, m, "risks"); at() != "▌ Risks" {
		t.Fatalf("contents went to %q", at())
	}
	// Comments work as in the preview; closing keeps the file and place.
	hit(m, "c")
	if m.modal == nil {
		t.Fatal("no comment form")
	}
	hit(m, "esc", "esc", "q")
	if d := m.delivSelected(); m.rd.on || d == nil || d.Path != p || !m.prevOpen {
		t.Fatalf("closed on %+v", d)
	}
	checkFits(t, m, "closed")
}

// A pane of its own (sb view): links work, unsent comments are not lost
// without a word.
func TestReaderAlone(t *testing.T) {
	m, h := linksModel(t,
		[2]string{"research/a/a.md", "go [there](../b/deep/x/y/z.md)\n"},
		[2]string{"research/b/deep/x/y/z.md", "deep down\n"})
	p := filepath.Join(h.Root, "research", "a", "a.md")
	m.start("read", p)
	out := checkFits(t, m, "alone")
	if !strings.Contains(out, "there") || len(m.dv.links) != 1 {
		t.Fatalf("%v\n%s", m.dv.links, out)
	}
	m.followLink(m.dv.links[0]) // not in the list: too deep
	if out := checkFits(t, m, "deep"); !strings.Contains(out, "deep down") {
		t.Fatalf("%s\n%s", m.status, out)
	}
	hit(m, "backspace")
	if out := checkFits(t, m, "back"); !strings.Contains(out, "there") {
		t.Fatal(out)
	}
	m.dv.comments = map[string][]delivComment{p: {{Path: p, From: 1, To: 1, Text: "x"}}}
	hit(m, "q")
	if m.modal == nil || !strings.Contains(m.modal.text[0], "1 comment") {
		t.Fatal("closed over unsent comments")
	}
	m.modal = nil
	_ = os.Remove(p)
	checkFits(t, m, "gone")
}

func TestLongDocumentShowsContents(t *testing.T) {
	var b strings.Builder
	for i := 0; i < 8; i++ {
		b.WriteString("## Section " + itoa(i) + "\n\n" + strings.Repeat("words\n\n", 20))
	}
	m, h := linksModel(t, [2]string{"research/a/a.md", b.String()})
	m.w, m.ht = 160, 40
	m.start("read", filepath.Join(h.Root, "research", "a", "a.md"))
	checkFits(t, m, "first") // counts the lines
	if out := checkFits(t, m, "contents"); !strings.Contains(out, "Contents") || !strings.Contains(out, "Section 7") {
		t.Fatal(out)
	}
	x, y := zoneAt(t, m, "toc:5")
	m.Update(click(x, y))
	checkFits(t, m, "clicked")
	if !strings.Contains(m.dv.lines[m.dv.cur], "Section 5") {
		t.Fatal(m.dv.lines[m.dv.cur])
	}
}

func TestOpenWithRemembers(t *testing.T) {
	m, h := linksModel(t, [2]string{"research/a/a.md", "x\n"}, [2]string{"research/a/b.html", "<h1>x</h1>"})
	p := filepath.Join(h.Root, "research", "a", "a.md")
	m.showDeliv(p)
	hit(m, "w")
	checkModalFits := checkFits(t, m, "open with")
	if m.modal == nil || !strings.Contains(checkModalFits, "Split, below") || !strings.Contains(checkModalFits, "Always for .md") {
		t.Fatal(checkModalFits)
	}
	hit(m, "a", "z") // always, full screen
	if openPref("x.MD") != howFull || openPref("x.html") != "" || !m.rd.on {
		t.Fatalf("pref %v, reader %v", loadOpenWith(), m.rd.on)
	}
	hit(m, "q")
	hit(m, "enter") // the choice, without the menu
	if !m.rd.on {
		t.Fatal("Enter did not use the choice")
	}
	hit(m, "q", "w", "x")
	if openPref(p) != "" {
		t.Fatal("not forgotten")
	}
	if err := setOpenPref(".md", "nope"); err == nil {
		t.Fatal("bad choice kept")
	}
	_ = os.WriteFile(openWithPath(), []byte(`{".md":"rm -rf","`+".pdf"+`":"browser"}`), 0o600)
	if got := loadOpenWith(); len(got) != 1 || got[".pdf"] != howBrowser {
		t.Fatalf("%v", got)
	}
}

func TestDelivTopics(t *testing.T) {
	m, h := linksModel(t,
		[2]string{"research/ABC-12/notes.md", "n\n"},
		[2]string{"research/ABC-12/report.md", "---\nstatus: needs review\nauthor: jim\n---\n# R\nhttps://git.example.com/a/b/-/merge_requests/7\n"},
		[2]string{"research/ABC-12/run.log", "l\n"},
		[2]string{"research/solo/one.md", "o\n"})
	m.d.Tasks = []taskCard{{ID: "T-9", Title: "do it", Status: "doing", Assignee: "jim", Deliverable: "research/ABC-12/"}}
	out := checkFits(t, m, "topics")
	rows := m.delivRows()
	if len(rows) != 4 || !strings.Contains(out, "1 hidden") || strings.Contains(out, "run.log") {
		t.Fatalf("%+v\n%s", rows, out)
	}
	at := 0
	for i, r := range rows {
		if r.head {
			at = i
		}
	}
	if r := rows[at+1]; filepath.Base(r.d.Path) != "report.md" {
		t.Fatalf("main document %s", r.d.Rel)
	}
	m.sel[navDelivs] = at
	out = checkFits(t, m, "head") // its main document, with what is known of it
	for _, w := range []string{"needs review", "by jim", "task T-9", "ABC-12", "MR !7"} {
		if !strings.Contains(out, w) {
			t.Fatalf("no %q:\n%s", w, out)
		}
	}
	hit(m, "enter") // closed
	if n := len(m.delivRows()); n != 2 {
		t.Fatalf("closed: %d rows", n)
	}
	if !m.showDeliv(filepath.Join(h.Root, "research", "ABC-12", "notes.md")) || len(m.delivRows()) != 4 {
		t.Fatal("a link into a closed folder")
	}
	m.prevOpen = false
	hit(m, "*")
	if r := m.delivRows()[0]; r.topic != pinnedTopic || m.delivRow().d.Rel != m.delivRows()[1].d.Rel {
		t.Fatalf("pinned %+v", m.delivRows())
	}
	checkFits(t, m, "pinned")
	hit(m, ".")
	if out := checkFits(t, m, "all"); !strings.Contains(out, "run.log") {
		t.Fatal(out)
	}
}

func TestDelivNewsAndStatus(t *testing.T) {
	m, h := linksModel(t, [2]string{"research/a/a.md", "one\ntwo\n"})
	p := filepath.Join(h.Root, "research", "a", "a.md")
	m.d.Delivs = loadDeliverables(h, 10)
	m.updateDocs(func(d *office.Docs) { d.Since = time.Now().Add(-time.Hour) })
	if out := checkFits(t, m, "new"); !strings.Contains(out, "● ") {
		t.Fatal(out)
	}
	hit(m, "right", "left")
	if n := m.docNews(m.d.Delivs[0]); n != "" {
		t.Fatal("still " + n)
	}
	hit(m, "t")
	m.modal.items[2].run(m) // approved
	m.modal = nil
	if s, _ := m.docStatus(m.d.Delivs[0]); s != office.DocApproved {
		t.Fatal(s)
	}
	_ = os.WriteFile(p, []byte("one\nthree\n"), 0o644)
	_ = os.Chtimes(p, time.Now(), time.Now().Add(time.Second))
	m.d.Delivs = loadDeliverables(h, 10)
	out := checkFits(t, m, "changed")
	if s, note := m.docStatus(m.d.Delivs[0]); s != office.DocReview || note == "" || !strings.Contains(out, "D shows it") {
		t.Fatalf("%s %s\n%s", s, note, out)
	}
	_, cmd := m.Update(tkey("D"))
	m.Update(cmd())
	if m.modal == nil {
		t.Fatal(m.status)
	}
	out = checkFits(t, m, "diff")
	if !strings.Contains(out, "- two") || !strings.Contains(out, "+ three") {
		t.Fatal(out)
	}
}

func TestReaderForOfficeFilesOnly(t *testing.T) {
	t.Setenv("SB_HOME", t.TempDir())
	h, err := hive.Open(hive.OfficeRoot("work", "acme"))
	if err != nil {
		t.Fatal(err)
	}
	in := filepath.Join(h.Root, "research", "a.md")
	_ = os.MkdirAll(filepath.Dir(in), 0o755)
	out := filepath.Join(t.TempDir(), "b.md")
	for _, p := range []string{in, out} {
		_ = os.WriteFile(p, []byte("x"), 0o644)
	}
	if r := readerFor(in); r == nil || r.Root != h.Root {
		t.Fatal("not the office's reader")
	}
	t.Setenv("SB_HIVE", h.Root)
	if readerFor(out) != nil || readerFor(h.Root) != nil {
		t.Fatal("a file outside, or a folder, in the reader")
	}
}

// Field report: the arrows and j did not seem to move a document (only its
// cursor went down), and r moved the text by a line each time.
func TestReaderScrolls(t *testing.T) {
	var b strings.Builder
	b.WriteString("# Report\n\n")
	for i := range 120 {
		b.WriteString("Line **" + itoa(i) + "** of it.\n\n")
	}
	m, h := linksModel(t, [2]string{"research/r.md", b.String()})
	if !m.showDeliv(filepath.Join(h.Root, "research", "r.md")) {
		t.Fatal(m.status)
	}
	hit(m, "z")
	checkFits(t, m, "start")
	hit(m, "down", "j", "j")
	if out := checkFits(t, m, "3 down"); m.prevTop != 3 || strings.Contains(out, "Report\n") || !strings.Contains(out, "▸ Line 0 of it.") {
		t.Fatalf("top %d:\n%s", m.prevTop, out)
	}
	hit(m, "pgdown")
	checkFits(t, m, "page")
	if m.prevTop != 3+m.prevRoom-2 {
		t.Fatalf("a page: top %d, %d lines on screen", m.prevTop, m.prevRoom)
	}
	was := viewPos{m.dv.cur, m.prevTop}
	for range 3 {
		hit(m, "r")
		checkFits(t, m, "source")
		hit(m, "r")
		checkFits(t, m, "formatted")
	}
	if now := (viewPos{m.dv.cur, m.prevTop}); now != was {
		t.Fatalf("r and back: %v, was %v", now, was)
	}
	// Every line can be reached, for a comment.
	hit(m, "end")
	checkFits(t, m, "end")
	if m.dv.cur != m.dv.n-1 || m.prevTop != m.prevMax {
		t.Fatalf("end: %d of %d, top %d of %d", m.dv.cur, m.dv.n, m.prevTop, m.prevMax)
	}
	hit(m, "home")
	checkFits(t, m, "home")
	if m.dv.cur != 0 || m.prevTop != 0 {
		t.Fatal(m.dv.cur, m.prevTop)
	}
}
