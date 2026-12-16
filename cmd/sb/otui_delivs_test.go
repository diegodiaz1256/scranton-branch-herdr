package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"scranton-branch-herdr/internal/hive"
)

// delivsModel: an office with god and jim, and files to read.
func delivsModel(t *testing.T, files map[string]string) (*tuiModel, *hive.Hive, map[string]string) {
	t.Helper()
	t.Setenv("SB_HOME", t.TempDir())
	h, err := hive.Open(filepath.Join(t.TempDir(), "hive"))
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range []string{"god", "jim"} {
		_ = h.EnsureAgent(hive.Role{Name: a, Kind: "claude", Orchestrator: a == "god", Cwd: t.TempDir()})
	}
	dir := t.TempDir()
	paths := map[string]string{}
	m := newTUIModel(nil, h, pluginCtx{}, true)
	m.w, m.ht = 160, 40
	m.d.Rows = []manageRow{{Name: "god", God: true}, {Name: "jim"}}
	now := time.Now()
	i := 0
	for rel, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		paths[rel] = p
		i++
		m.d.Delivs = append(m.d.Delivs, deliverable{Rel: rel, Path: p, ModTime: now.Add(-time.Duration(i) * time.Minute), Size: int64(len(body))})
	}
	m.setNav(navDelivs)
	return m, h, paths
}

func typeText(m *tuiModel, s string) {
	for _, r := range s {
		m.Update(tkey(string(r)))
	}
}

// Feature 1: comments on the preview, one message to the author, with the
// file, the lines and the quoted text.
func TestDelivLineComments(t *testing.T) {
	m, h, ps := delivsModel(t, map[string]string{"jim/notes.txt": "alpha\nbeta\ngamma\ndelta\n"})
	checkFits(t, m, "list")
	m.Update(tkey("right"))
	checkFits(t, m, "preview")
	if !m.dv.ok {
		t.Fatal("a text file is not commentable")
	}
	m.Update(tkey("down")) // beta
	m.Update(tkey("space"))
	m.Update(tkey("down")) // gamma: beta..gamma
	out := checkFits(t, m, "range")
	if !strings.Contains(out, "▌") {
		t.Fatalf("no range mark:\n%s", out)
	}
	m.Update(tkey("c"))
	if m.modal == nil {
		t.Fatal("c: no comment form")
	}
	m.modal.fields[0].area.SetValue("merge these two")
	runCmd(m, m.submitModal())
	cs := m.dv.comments[ps["jim/notes.txt"]]
	if len(cs) != 1 || cs[0].Src0 != 2 || cs[0].Src1 != 3 {
		t.Fatalf("comments %+v", cs)
	}
	if out := checkFits(t, m, "marked"); !strings.Contains(out, "✎") {
		t.Fatalf("no comment mark:\n%s", out)
	}
	m.Update(tkey("R"))
	if m.modal == nil {
		t.Fatal("R: no confirm")
	}
	runCmd(m, m.submitModal())
	got := h.Pending("jim")
	if len(got) != 1 {
		t.Fatalf("mail %+v", got)
	}
	b := got[0].Body
	for _, want := range []string{ps["jim/notes.txt"], "source lines 2-3", "> beta", "> gamma", "merge these two"} {
		if !strings.Contains(b, want) {
			t.Fatalf("body lacks %q:\n%s", want, b)
		}
	}
	if len(m.dv.comments[ps["jim/notes.txt"]]) != 0 {
		t.Fatal("sent comments still waiting")
	}
}

// A research file goes to the orchestrator; a rendered Markdown file maps
// preview lines to source lines and says the quote is matched.
func TestDelivCommentMarkdownToGod(t *testing.T) {
	src := "# Title\n\nIntro text here.\n\n- first point\n- second point\n"
	m, h, ps := delivsModel(t, map[string]string{"report.md": src})
	checkFits(t, m, "list")
	m.Update(tkey("right"))
	checkFits(t, m, "preview")
	idx := -1
	for i, l := range m.dv.lines {
		if strings.Contains(l, "second point") {
			idx = i
		}
	}
	if idx < 0 || m.dv.src[idx] != 6 {
		t.Fatalf("map %v lines %q", m.dv.src, m.dv.lines)
	}
	m.Update(tkey("down"))
	m.dv.cur = idx
	m.Update(tkey("c"))
	m.modal.fields[0].area.SetValue("expand")
	runCmd(m, m.submitModal())
	m.Update(tkey("R"))
	runCmd(m, m.submitModal())
	got := h.Pending("god")
	if len(got) != 1 || !strings.Contains(got[0].Body, "source line 6") || !strings.Contains(got[0].Body, "> - second point") || !strings.Contains(got[0].Body, "rendered preview") || !strings.Contains(got[0].Body, ps["report.md"]) {
		t.Fatalf("mail %+v", got)
	}
}

func TestPreviewSourceMapUnknown(t *testing.T) {
	got := previewSourceMap([]string{"hello world", "zzzzzz nowhere", "ab"}, "x\nHello **world**\nother")
	if got[0] != 0 && got[0] != 2 { // "helloworld" is not in "hello**world**" only if marks stay
		t.Fatalf("%v", got)
	}
	if got[1] != 0 || got[2] != 0 {
		t.Fatalf("%v", got)
	}
}

// Feature 2: A opens the chat to the author with the file cited.
func TestDelivAskAbout(t *testing.T) {
	m, _, ps := delivsModel(t, map[string]string{"jim/notes.txt": "alpha\n"})
	m.d.Rows[1].Live = true
	m.Update(tkey("A"))
	if m.modal == nil || !strings.HasPrefix(m.modal.title, "Message jim") {
		t.Fatalf("modal %+v", m.modal)
	}
	if v := m.modal.fields[0].area.Value(); v != "About "+ps["jim/notes.txt"]+": " {
		t.Fatalf("cited %q", v)
	}
	m.modal = nil
	m.d.Rows[1].Live = false // not running: it is mailed
	m.Update(tkey("A"))
	if m.modal == nil || m.modal.title != "New conversation" || !strings.HasPrefix(m.modal.val("Message"), "About "+ps["jim/notes.txt"]) || m.modal.val("To") != "jim" {
		t.Fatalf("compose %+v", m.modal)
	}
}

// Feature 3: @ in a message box picks a deliverable and writes its path.
func TestDelivMention(t *testing.T) {
	m, _, ps := delivsModel(t, map[string]string{"report.md": "x", "jim/plan.txt": "y"})
	m.openMessage("jim", "see ")
	typeText(m, "@pla")
	if !m.modal.men.on {
		t.Fatal("@ did not open the picker")
	}
	if out, its := checkFits(t, m, "picker"), m.mentionItems("@pla"); !strings.Contains(out, "@pla · ↑↓ pick") || len(its) != 1 || its[0].Rel != "jim/plan.txt" {
		t.Fatalf("picker:\n%s", out)
	}
	m.Update(tkey("enter"))
	if v := m.modal.fields[0].area.Value(); v != "see "+ps["jim/plan.txt"]+" " || m.modal.men.on {
		t.Fatalf("value %q", v)
	}
	// Esc closes the picker, leaves the @ and the form.
	typeText(m, "@re")
	m.Update(tkey("esc"))
	if m.modal == nil || m.modal.men.on || !strings.HasSuffix(m.modal.fields[0].area.Value(), "@re") {
		t.Fatalf("esc: %+v", m.modal)
	}
	// An @ in the middle of a word (an address) opens nothing.
	m.modal.fields[0].area.SetValue("")
	typeText(m, "a@b")
	if m.modal.men.on {
		t.Fatal("picker on an address")
	}
}

// Feature 4: the search reads inside text files (not binaries, not past
// the cap), says what matched, and jumps the preview.
func TestDelivContentSearch(t *testing.T) {
	filler := strings.Repeat("filler line\n", 40)
	big := strings.Repeat("x", contentMaxFile) + "\nneedleword\n"
	m, _, _ := delivsModel(t, map[string]string{
		"a.md":        filler + "the quarterly needleword is up\n",
		"b.md":        "nothing here\n",
		"needle.txt":  "path match only\n",
		"bin.dat":     "needleword\x00\x01",
		"huge.txt":    big,
		"pic.png":     "needleword",
		"c/other.txt": "no\n",
	})
	m.vf.delivIn.SetValue("needleword")
	got := map[string]bool{}
	for _, d := range m.delivs() {
		got[d.Rel] = true
	}
	if !got["a.md"] || got["b.md"] || got["bin.dat"] || got["huge.txt"] || got["pic.png"] {
		t.Fatalf("matches %v", got)
	}
	m.vf.delivIn.SetValue("needle")
	got = map[string]bool{}
	for _, d := range m.delivs() {
		got[d.Rel] = true
	}
	if !got["needle.txt"] || !got["a.md"] {
		t.Fatalf("path and text %v", got)
	}
	if len(m.dv.content) == 0 {
		t.Fatal("contents not cached")
	}
	m.vf.delivIn.SetValue("needleword")
	m.sel[navDelivs] = 0
	out := checkFits(t, m, "search")
	if !strings.Contains(out, "¶") || !strings.Contains(out, "match: text · line 41") || !strings.Contains(out, "the quarterly needleword") {
		t.Fatalf("search view:\n%s", out)
	}
	if m.prevTop == 0 {
		t.Fatal("the preview did not jump to the match")
	}
	// A path match is told as one.
	m.vf.delivIn.SetValue("a.md")
	if out := checkFits(t, m, "path"); !strings.Contains(out, "match: path") {
		t.Fatalf("path match:\n%s", out)
	}
	// A changed file is read again.
	d := m.delivs()[0]
	_ = os.WriteFile(d.Path, []byte("fresh zebra\n"), 0o644)
	d.ModTime = d.ModTime.Add(time.Hour)
	if !m.delivContentHas(d, []string{"zebra"}) {
		t.Fatal("stale cache")
	}
}

// y with a range marked copies those lines (the source's); without one,
// the whole file.
func TestDelivCopyMarked(t *testing.T) {
	m, _, ps := delivsModel(t, map[string]string{"jim/notes.txt": "alpha\nbeta\ngamma\ndelta\n"})
	checkFits(t, m, "list")
	d := m.delivSelected()
	if _, ok := m.delivMarkedText(*d); ok {
		t.Fatal("a range with the preview closed")
	}
	m.Update(tkey("right"))
	checkFits(t, m, "preview")
	m.Update(tkey("down"))
	m.Update(tkey("space"))
	m.Update(tkey("down"))
	checkFits(t, m, "range")
	text, ok := m.delivMarkedText(*m.delivSelected())
	if !ok || text != "beta\ngamma\n" {
		t.Fatalf("%q %v (%s)", text, ok, ps["jim/notes.txt"])
	}
	m.Update(tkey("space")) // unmarked
	if _, ok := m.delivMarkedText(*m.delivSelected()); ok {
		t.Fatal("no range, yet a part")
	}
}
