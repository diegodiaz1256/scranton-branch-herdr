package skills

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"scranton-branch-herdr/internal/hive"
)

func testHive(t *testing.T) *hive.Hive {
	t.Helper()
	h, err := hive.Open(filepath.Join(t.TempDir(), "hive"))
	if err != nil {
		t.Fatal(err)
	}
	return h
}

const skillMD = "---\nname: pdf-tools\ndescription: |\n  Read and write PDFs.\n  Second line.\n---\n# PDF\n"

type zf struct {
	name string
	body string
	mode os.FileMode
}

func writeZip(t *testing.T, files []zf) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "skill.zip")
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for _, f := range files {
		hd := &zip.FileHeader{Name: f.name, Method: zip.Deflate}
		if f.mode != 0 {
			hd.SetMode(f.mode)
		} else {
			hd.SetMode(0o644)
		}
		fw, err := w.CreateHeader(hd)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = fw.Write([]byte(f.body))
	}
	_ = w.Close()
	if err := os.WriteFile(p, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

type tf struct {
	name, body, link string
	typ              byte
}

func writeTgz(t *testing.T, files []tf) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "skill.tar.gz")
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, f := range files {
		typ := f.typ
		if typ == 0 {
			typ = tar.TypeReg
		}
		hd := &tar.Header{Name: f.name, Typeflag: typ, Mode: 0o644, Size: int64(len(f.body)), Linkname: f.link}
		if typ != tar.TypeReg {
			hd.Size = 0
		}
		if err := tw.WriteHeader(hd); err != nil {
			t.Fatal(err)
		}
		if typ == tar.TypeReg {
			_, _ = tw.Write([]byte(f.body))
		}
	}
	_ = tw.Close()
	_ = gz.Close()
	if err := os.WriteFile(p, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestSafeRelPath(t *testing.T) {
	ok := map[string]string{"SKILL.md": "SKILL.md", "a//b/c.txt": "a/b/c.txt", "scripts/run.sh": "scripts/run.sh"}
	for in, want := range ok {
		if got := SafeRelPath(in); got != want {
			t.Errorf("SafeRelPath(%q) = %q, want %q", in, got, want)
		}
	}
	for _, bad := range []string{"", "../x", "a/../../x", "/etc/passwd", `a\..\x`, "C:/x", "a/./b", "con", "a/nul.txt", "a/b.", "a/b ", "x\x00y", "a/b|c"} {
		if got := SafeRelPath(bad); got != "" {
			t.Errorf("SafeRelPath(%q) = %q, want refused", bad, got)
		}
	}
	for _, bad := range []string{"..", "a/..", ".hidden", "a b", ""} {
		if SafeDirName(bad) != "" {
			t.Errorf("SafeDirName(%q) accepted", bad)
		}
	}
}

func TestFrontmatterMultiline(t *testing.T) {
	n, d := Frontmatter(skillMD)
	if n != "pdf-tools" || d != "Read and write PDFs. Second line." {
		t.Fatalf("got %q %q", n, d)
	}
}

func storeEmpty(t *testing.T, h *hive.Hive) {
	t.Helper()
	ents, _ := os.ReadDir(StoreDir(h))
	if len(ents) != 0 {
		t.Fatalf("store not empty: %v", ents)
	}
	o, _ := Load(h)
	if len(o.Skills) != 0 {
		t.Fatalf("office.json has %v", o.Skills)
	}
}

func TestZipSlipRefused(t *testing.T) {
	h := testHive(t)
	outside := filepath.Join(filepath.Dir(h.Root), "evil.txt")
	for _, name := range []string{"../evil.txt", "../../evil.txt", "/tmp/evil.txt", `..\evil.txt`, "sub/../../evil.txt"} {
		z := writeZip(t, []zf{{name: "SKILL.md", body: skillMD}, {name: name, body: "pwned"}})
		if _, err := Add(h, z, AddOpts{}); err == nil || !strings.Contains(err.Error(), "unsafe path") {
			t.Fatalf("%s: want an unsafe-path refusal, got %v", name, err)
		}
		if _, err := os.Stat(outside); err == nil {
			t.Fatalf("%s: wrote outside the store", name)
		}
		storeEmpty(t, h)
	}
	tg := writeTgz(t, []tf{{name: "SKILL.md", body: skillMD}, {name: "../evil.txt", body: "pwned"}})
	if _, err := Add(h, tg, AddOpts{}); err == nil {
		t.Fatal("tar slip accepted")
	}
	storeEmpty(t, h)
}

func TestArchiveLinksSkipped(t *testing.T) {
	h := testHive(t)
	tg := writeTgz(t, []tf{
		{name: "repo-abc/", typ: tar.TypeDir},
		{name: "repo-abc/SKILL.md", body: skillMD},
		{name: "repo-abc/ssh", typ: tar.TypeSymlink, link: "/home/me/.ssh/id_rsa"},
		{name: "repo-abc/hard", typ: tar.TypeLink, link: "repo-abc/SKILL.md"},
		{name: "repo-abc/notes.txt", body: "hi"},
	})
	r, err := Add(h, tg, AddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if r.Entry.Dir != "pdf-tools" || r.Files != 2 || len(r.Skipped) != 2 {
		t.Fatalf("result %+v", r)
	}
	dest := filepath.Join(StoreDir(h), "pdf-tools")
	for _, n := range []string{"ssh", "hard"} {
		if _, err := os.Lstat(filepath.Join(dest, n)); err == nil {
			t.Fatalf("%s was created", n)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(dest, "notes.txt")); string(b) != "hi" {
		t.Fatal("notes.txt missing")
	}
	// zip symlink member
	h2 := testHive(t)
	z := writeZip(t, []zf{{name: "SKILL.md", body: skillMD}, {name: "link", body: "/etc/passwd", mode: os.ModeSymlink | 0o777}})
	r, err = Add(h2, z, AddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(StoreDir(h2), r.Entry.Dir, "link")); err == nil || len(r.Skipped) != 1 {
		t.Fatalf("zip symlink created or not reported: %+v", r)
	}
}

func TestFolderSymlinkNotFollowed(t *testing.T) {
	h := testHive(t)
	src := filepath.Join(t.TempDir(), "myskill")
	_ = os.MkdirAll(filepath.Join(src, "scripts"), 0o755)
	_ = os.WriteFile(filepath.Join(src, "SKILL.md"), []byte("---\nname: mine\ndescription: x\n---\n"), 0o644)
	_ = os.WriteFile(filepath.Join(src, "scripts", "go.sh"), []byte("#!/bin/sh\necho hi\n"), 0o755)
	secret := filepath.Join(t.TempDir(), "secret")
	_ = os.WriteFile(secret, []byte("TOKEN"), 0o600)
	_ = os.Symlink(secret, filepath.Join(src, "secret"))
	_ = os.Symlink(filepath.Dir(secret), filepath.Join(src, "dirlink"))
	_ = os.MkdirAll(filepath.Join(src, ".git"), 0o755)
	_ = os.WriteFile(filepath.Join(src, ".git", "config"), []byte("x"), 0o644)
	r, err := Add(h, src, AddOpts{Agents: []string{"jim"}})
	if err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(StoreDir(h), "mine")
	for _, n := range []string{"secret", "dirlink", ".git"} {
		if _, err := os.Lstat(filepath.Join(dest, n)); err == nil {
			t.Fatalf("%s copied", n)
		}
	}
	if st, err := os.Stat(filepath.Join(dest, "scripts", "go.sh")); err != nil || st.Mode()&0o100 == 0 {
		t.Fatalf("script missing or not executable: %v", err)
	}
	if len(r.Skipped) != 2 || r.Entry.Agents[0] != "jim" {
		t.Fatalf("result %+v", r)
	}
	if _, err := Add(h, src, AddOpts{}); err == nil {
		t.Fatal("a second install of the same skill was accepted")
	}
}

func TestSizeLimits(t *testing.T) {
	h := testHive(t)
	z := writeZip(t, []zf{{name: "SKILL.md", body: skillMD}, {name: "big.bin", body: strings.Repeat("x", 4096)}})
	if _, err := Add(h, z, AddOpts{Limits: Limits{MaxBytes: 1024, MaxFiles: 10}}); err == nil || !strings.Contains(err.Error(), "limit") {
		t.Fatalf("want a size refusal, got %v", err)
	}
	if _, err := Add(h, z, AddOpts{Limits: Limits{MaxBytes: 1 << 20, MaxFiles: 1}}); err == nil || !strings.Contains(err.Error(), "files") {
		t.Fatalf("want a file-count refusal, got %v", err)
	}
	storeEmpty(t, h)
}

func TestNoSkillMDAndSeveral(t *testing.T) {
	h := testHive(t)
	z := writeZip(t, []zf{{name: "README.md", body: "x"}})
	if _, err := Add(h, z, AddOpts{}); err == nil {
		t.Fatal("archive without SKILL.md accepted")
	}
	z = writeZip(t, []zf{{name: "r/skills/a/SKILL.md", body: "---\nname: a\n---\n"}, {name: "r/skills/b/SKILL.md", body: "---\nname: b\n---\n"}})
	if _, err := Add(h, z, AddOpts{}); err == nil || !strings.Contains(err.Error(), "several") {
		t.Fatalf("want several-skills error, got %v", err)
	}
	r, err := Add(h, z, AddOpts{Path: "skills/b"})
	if err != nil || r.Entry.Dir != "b" {
		t.Fatalf("--path: %v %+v", err, r)
	}
}

func TestSyncIdempotentAndHashProtect(t *testing.T) {
	h := testHive(t)
	s, err := Sync(h, "jim")
	if err != nil {
		t.Fatal(err)
	}
	md := filepath.Join(s.Dir, "temporal", "SKILL.md")
	b, err := os.ReadFile(md)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "$AGENT_DIR/.claude/skills/") || !strings.Contains(string(b), "$SB_SKILLS_DIR/temporal/when.mjs") {
		t.Fatal("bundled helper path not rewritten")
	}
	if _, err := os.Stat(filepath.Join(s.Root, ".claude-plugin", "plugin.json")); err != nil {
		t.Fatal("plugin manifest missing")
	}
	if s.Wrote == 0 || len(s.Skills) != len(Bundled()) {
		t.Fatalf("first sync %+v", s)
	}
	s2, _ := Sync(h, "jim")
	if s2.Wrote != 0 || s2.Removed != 0 {
		t.Fatalf("second sync not idempotent: %+v", s2)
	}
	// The human edits one skill: kept as is, never overwritten.
	_ = os.WriteFile(md, []byte("my own version"), 0o644)
	other := filepath.Join(s.Dir, "today", "SKILL.md")
	_ = os.Remove(other) // a deleted, unchanged file comes back
	s3, _ := Sync(h, "jim")
	if b, _ := os.ReadFile(md); string(b) != "my own version" {
		t.Fatal("user-modified skill overwritten")
	}
	if len(s3.Kept) != 1 || s3.Kept[0] != "temporal" {
		t.Fatalf("kept %v", s3.Kept)
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatal("missing file not restored")
	}
	s4, _ := Sync(h, "jim")
	if b, _ := os.ReadFile(md); string(b) != "my own version" || len(s4.Kept) != 1 {
		t.Fatal("edit lost on a later sync")
	}
	// A file planted where sb is about to write is not overwritten either.
	planted := filepath.Join(s.Dir, "newskill", "SKILL.md")
	src := filepath.Join(t.TempDir(), "newskill")
	_ = os.MkdirAll(src, 0o755)
	_ = os.WriteFile(filepath.Join(src, "SKILL.md"), []byte("---\nname: newskill\n---\nofficial\n"), 0o644)
	if _, err := Add(h, src, AddOpts{}); err != nil {
		t.Fatal(err)
	}
	_ = os.MkdirAll(filepath.Dir(planted), 0o755)
	_ = os.WriteFile(planted, []byte("human's"), 0o644)
	s5, _ := Sync(h, "jim")
	if b, _ := os.ReadFile(planted); string(b) != "human's" || len(s5.Kept) != 2 {
		t.Fatalf("pre-existing file overwritten (kept %v)", s5.Kept)
	}
}

func TestSyncReachAndRemove(t *testing.T) {
	h := testHive(t)
	src := filepath.Join(t.TempDir(), "only-pam")
	_ = os.MkdirAll(src, 0o755)
	_ = os.WriteFile(filepath.Join(src, "SKILL.md"), []byte("---\nname: only-pam\ndescription: for pam\n---\n"), 0o644)
	if _, err := Add(h, src, AddOpts{Agents: []string{"pam"}}); err != nil {
		t.Fatal(err)
	}
	jim, _ := Sync(h, "jim")
	pam, _ := Sync(h, "pam")
	if _, err := os.Stat(filepath.Join(jim.Dir, "only-pam")); err == nil {
		t.Fatal("jim got pam's skill")
	}
	if _, err := os.Stat(filepath.Join(pam.Dir, "only-pam", "SKILL.md")); err != nil {
		t.Fatal("pam lacks her skill")
	}
	if _, err := Enable(h, "only-pam", []string{"jim"}); err != nil {
		t.Fatal(err)
	}
	jim, _ = Sync(h, "jim")
	if _, err := os.Stat(filepath.Join(jim.Dir, "only-pam", "SKILL.md")); err != nil {
		t.Fatal("enable did not reach jim")
	}
	if _, err := Remove(h, "only-pam"); err != nil {
		t.Fatal(err)
	}
	if _, err := Remove(h, "temporal"); err == nil {
		t.Fatal("removed a bundled skill")
	}
	jim, _ = Sync(h, "jim")
	if _, err := os.Stat(filepath.Join(jim.Dir, "only-pam")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("removed skill still with jim")
	}
	if _, err := os.Stat(filepath.Join(StoreDir(h), "only-pam")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("store copy not deleted")
	}
}

func TestSyncDoesNotFollowLinks(t *testing.T) {
	h := testHive(t)
	victim := t.TempDir()
	_ = os.MkdirAll(filepath.Join(h.Root, ".skills", "jim"), 0o755)
	// skills/ planted as a link to somewhere else: replaced, not followed.
	if err := os.Symlink(victim, filepath.Join(h.Root, ".skills", "jim", "skills")); err != nil {
		t.Fatal(err)
	}
	if _, err := Sync(h, "jim"); err != nil {
		t.Fatal(err)
	}
	if ents, _ := os.ReadDir(victim); len(ents) != 0 {
		t.Fatal("sync wrote through a link")
	}
	if st, err := os.Lstat(filepath.Join(h.Root, ".skills", "jim", "skills")); err != nil || !st.IsDir() {
		t.Fatal("link not replaced by a folder")
	}
}

func TestIndex(t *testing.T) {
	s := &Synced{Dir: "/h/.skills/jim/skills", Skills: []Info{{Name: "a", Dir: "a", Description: "does A"}, {Name: "b", Dir: "b"}}}
	if l := Index(s, true); !strings.Contains(l, "2 office skills") {
		t.Fatal(l)
	}
	if l := Index(s, false); !strings.Contains(l, "a (does A)") || !strings.Contains(l, "/h/.skills/jim/skills") {
		t.Fatal(l)
	}
	if Index(nil, false) != "" {
		t.Fatal("index without skills")
	}
}

func TestCatalogAndMarkets(t *testing.T) {
	md := "# Title\n## 📄 Documents\n| Name | Description | Link |\n|------|------|------|\n| **docx** | Word docs | [Source](https://github.com/anthropics/skills/tree/main/skills/docx) |\n| bad | no link | none |\n## Dev\n| `x` | y | https://github.com/someone/x |\n"
	c := ParseCatalog(md)
	if len(c) != 2 || c[0].Name != "docx" || c[0].Owner != "anthropics" || c[0].Category != "Documents" || c[1].Owner != "someone" {
		t.Fatalf("%+v", c)
	}
	if d := SkillDirsFromTree([]string{"SKILL.md", "skills/a/SKILL.md", "other/b/SKILL.md", "skills/a/x.md"}, "skills"); len(d) != 1 || d[0] != "skills/a" {
		t.Fatalf("%v", d)
	}
	g, ok := ParseGitHub("https://github.com/o/r/tree/main/skills/x/")
	if !ok || g.Ref != "main" || g.Path != "skills/x" {
		t.Fatalf("%+v", g)
	}
	if _, ok := ParseGitHub("https://github.com/orgs/x"); ok {
		t.Fatal("orgs accepted")
	}
	// Browse with a fake fetcher: no network.
	h := testHive(t)
	calls := 0
	old := Fetcher
	Fetcher = func(u string, _ int64) ([]byte, error) {
		calls++
		if u != CatalogURL {
			return nil, errors.New("unexpected " + u)
		}
		return []byte(md), nil
	}
	defer func() { Fetcher = old }()
	l, err := Browse(h, "catalog", false)
	if err != nil || len(l.Skills) != 2 {
		t.Fatalf("%v %+v", err, l)
	}
	if _, err := Browse(h, "catalog", false); err != nil || calls != 1 {
		t.Fatalf("cache not used (%d fetches)", calls)
	}
	Fetcher = func(string, int64) ([]byte, error) { return nil, errors.New("offline") }
	l, err = Browse(h, "catalog", true)
	if err != nil || l.Error == "" || len(l.Skills) != 2 {
		t.Fatalf("offline refresh should keep the cache: %v %+v", err, l)
	}
	if hit, ok := FindInListings([]*Listing{l}, "DOCX"); !ok || hit.Owner != "anthropics" {
		t.Fatal("find")
	}
	if _, err := AddMarket(h, "http://example.com/x", ""); err == nil {
		t.Fatal("non-GitHub marketplace accepted")
	}
	m, err := AddMarket(h, "https://github.com/me/my-skills", "")
	if err != nil || len(Markets(h)) != 3 {
		t.Fatal(err)
	}
	if err := RemoveMarket(h, "catalog"); err == nil {
		t.Fatal("removed a built-in source")
	}
	if err := RemoveMarket(h, m.ID); err != nil || len(Markets(h)) != 2 {
		t.Fatal(err)
	}
	if _, err := Add(h, "http://example.com/a.zip", AddOpts{}); err == nil {
		t.Fatal("plain http accepted")
	}
}
