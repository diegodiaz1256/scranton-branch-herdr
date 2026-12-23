package memory

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"scranton-branch-herdr/internal/hive"
)

// fakeMempalace installs testdata/fake-mempalace as the CLI (SB_MEMPALACE)
// and returns its call log.
func fakeMempalace(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("testdata/fake-mempalace")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "mempalace")
	if err := os.WriteFile(bin, []byte(strings.ReplaceAll(string(b), "\r\n", "\n")), 0o755); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(dir, "calls.log")
	t.Setenv("SB_MEMPALACE", bin)
	t.Setenv("FAKE_MEMPALACE_LOG", log)
	t.Setenv("FAKE_MEMPALACE_FAIL", "")
	return log
}

// isolatedHome: a HOME of its own; withModel puts the minilm model "on disk".
func isolatedHome(t *testing.T, withModel bool) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("SB_MEMPALACE_MODEL", "")
	t.Setenv("HF_HOME", "")
	t.Setenv("HF_HUB_CACHE", "")
	if withModel {
		d := filepath.Join(home, ".cache", "chroma", "onnx_models", "all-MiniLM-L6-v2")
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		_ = os.WriteFile(filepath.Join(d, "model.onnx"), []byte("x"), 0o644)
	}
	return home
}

func newHive(t *testing.T, agents ...string) *hive.Hive {
	t.Helper()
	h := &hive.Hive{Root: t.TempDir()}
	for _, a := range agents {
		if err := h.EnsureAgent(hive.Role{Name: a, Kind: "codex"}); err != nil {
			t.Fatal(err)
		}
	}
	return h
}

func TestParseSearch(t *testing.T) {
	out := "\n  Results for: \"auth\"\n  ====\n\n  [1] jim / decisions\n      Source: /h/palace-stage/jim/memory.md\n      Match:  cosine=0.734\n\n      The API signs JWTs with RS256.\n      Keys rotate monthly.\n\n  ────────────────\n\n  [2] research / general\n      Source: auth.md\n      Match: cosine_sim=0.51\n\n      OAuth notes\n"
	hits := ParseSearch(out)
	if len(hits) != 2 {
		t.Fatalf("%+v", hits)
	}
	if h := hits[0]; h.Wing != "jim" || h.Room != "decisions" || h.Source != "/h/palace-stage/jim/memory.md" || h.Score != 0.734 || h.Text != "The API signs JWTs with RS256.\nKeys rotate monthly." {
		t.Fatalf("%+v", h)
	}
	if h := hits[1]; h.Wing != "research" || h.Score != 0.51 || h.Text != "OAuth notes" {
		t.Fatalf("%+v", h)
	}
	if len(ParseSearch("  No results found.\n")) != 0 {
		t.Fatal("no hits")
	}
}

func TestFindBin(t *testing.T) {
	home := isolatedHome(t, false)
	t.Setenv("PATH", t.TempDir()) // nothing there
	t.Setenv("SB_MEMPALACE", "")
	if b := FindBin(); b != "" && !strings.HasPrefix(b, "/opt/homebrew") && !strings.HasPrefix(b, "/usr/local") {
		t.Fatalf("found %q with an empty PATH and HOME", b)
	}
	// pipx / uv put it in ~/.local/bin, which a plugin's PATH often lacks.
	p := filepath.Join(home, ".local", "bin", "mempalace")
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	_ = os.WriteFile(p, []byte("#!/bin/sh\n"), 0o755)
	if b := FindBin(); b != p {
		t.Fatalf("home candidate: %q", b)
	}
	// uv's own tool venv.
	os.Remove(p)
	uv := filepath.Join(home, ".local", "share", "uv", "tools", "mempalace", "bin", "mempalace")
	_ = os.MkdirAll(filepath.Dir(uv), 0o755)
	_ = os.WriteFile(uv, []byte("#!/bin/sh\n"), 0o755)
	if b := FindBin(); b != uv {
		t.Fatalf("uv candidate: %q", b)
	}
	// PATH wins over the candidates.
	pathDir := t.TempDir()
	onPath := filepath.Join(pathDir, "mempalace")
	_ = os.WriteFile(onPath, []byte("#!/bin/sh\n"), 0o755)
	t.Setenv("PATH", pathDir)
	if b := FindBin(); b != onPath {
		t.Fatalf("PATH: %q", b)
	}
	// SB_MEMPALACE=off disables it; a non-executable override is ignored.
	t.Setenv("SB_MEMPALACE", "off")
	if b := FindBin(); b != "" {
		t.Fatal("off", b)
	}
	noexec := filepath.Join(t.TempDir(), "mempalace")
	_ = os.WriteFile(noexec, []byte("x"), 0o644)
	t.Setenv("SB_MEMPALACE", noexec)
	if b := FindBin(); b != "" {
		t.Fatal("non-executable", b)
	}
}

func TestDevicePinsCPUOnMacOnly(t *testing.T) {
	if device("darwin", "") != "cpu" || device("linux", "") != "" || device("darwin", "coreml") != "" {
		t.Fatal("device")
	}
}

func TestModelReady(t *testing.T) {
	isolatedHome(t, false)
	p := &Palace{Bin: "/x", Model: "minilm"}
	if p.ModelReady() || p.Semantic() {
		t.Fatal("no model yet")
	}
	isolatedHome(t, true)
	if !p.ModelReady() || !p.Semantic() {
		t.Fatal("model on disk")
	}
	hf := t.TempDir()
	t.Setenv("HF_HUB_CACHE", hf)
	g := &Palace{Bin: "/x", Model: "embeddinggemma"}
	if g.ModelReady() {
		t.Fatal("gemma missing")
	}
	d := filepath.Join(hf, "models--onnx-community--embeddinggemma-300m-ONNX", "snapshots", "abc")
	_ = os.MkdirAll(d, 0o755)
	if !g.ModelReady() {
		t.Fatal("gemma via HF_HUB_CACHE")
	}
}

func TestReapRules(t *testing.T) {
	if _, ok := QuarantineStamp("abc.drift-20260101-120000"); !ok {
		t.Fatal("drift")
	}
	for _, n := range []string{"abc", "abc.corrupt-2026", "abc.drift-20261340-120000", "abc.drift-20260101-120000.bak", "x.corrupted-20260101-120000"} {
		if _, ok := QuarantineStamp(n); ok {
			t.Fatal("not a quarantine:", n)
		}
	}
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.Local)
	names := []string{"live-uuid", "a.drift-20260601-115500", "b.corrupt-20260601-110000", "c.drift-20260601-100000", "d.drift-20260601-090000"}
	got := DirsToReap(names, now)
	// newest two kept (a, b); c and d are old enough.
	if strings.Join(got, ",") != "c.drift-20260601-100000,d.drift-20260601-090000" {
		t.Fatal(got)
	}
	// Too young to touch even beyond the kept two.
	young := []string{"a.drift-20260601-115900", "b.drift-20260601-115800", "c.drift-20260601-115700"}
	if got := DirsToReap(young, now); len(got) != 0 {
		t.Fatal(got)
	}
	if NextMineDelay(10*time.Minute, 10*time.Minute, 30*time.Minute, true) != 20*time.Minute ||
		NextMineDelay(20*time.Minute, 10*time.Minute, 30*time.Minute, true) != 30*time.Minute ||
		NextMineDelay(30*time.Minute, 10*time.Minute, 30*time.Minute, false) != 10*time.Minute {
		t.Fatal("backoff")
	}
	pal := t.TempDir()
	old := time.Now().Add(-2 * time.Hour)
	for i, n := range []string{"live", "q1", "q2", "q3"} {
		name := n
		if i > 0 {
			name = n + ".drift-" + old.Add(time.Duration(i)*time.Minute).Format("20060102-150405")
		}
		_ = os.MkdirAll(filepath.Join(pal, name, "seg"), 0o755)
	}
	newest, removed := Reap(pal, time.Now())
	if removed != 1 || newest.IsZero() {
		t.Fatal(removed, newest)
	}
	if _, err := os.Stat(filepath.Join(pal, "live")); err != nil {
		t.Fatal("live segment touched")
	}
}

func TestIgnored(t *testing.T) {
	for rel, want := range map[string]bool{
		"memory.md": false, "notes/plan.md": false, "settings.json": true, "inbox/x.md": true,
		"outbox/.sent/y.md": true, ".codex/a.md": true, ".claude/x.md": true, "memory-outbox/1.json": true,
		"identity.md": true, "deep/inbox/x.md": true, "inbox.md": false, "hires/n.json": true,
	} {
		if got := Ignored(rel, false); got != want {
			t.Errorf("%s: %v", rel, got)
		}
	}
}

func TestStageNeverFollowsLinks(t *testing.T) {
	h := newHive(t, "jim")
	dir := h.AgentDir("jim")
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret.md")
	_ = os.WriteFile(secret, []byte("TOP SECRET key"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "memory.md"), []byte("# Memory\nJWT uses RS256\n"), 0o644)
	_ = os.MkdirAll(filepath.Join(dir, "notes"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "notes", "plan.md"), []byte("deploy plan"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "notes", "blob.bin"), []byte("x"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "inbox", "m.md"), []byte("mail"), 0o644)
	_ = os.Symlink(secret, filepath.Join(dir, "leak.md"))
	_ = os.Symlink(outside, filepath.Join(dir, "linkdir"))
	_ = os.Link(secret, filepath.Join(dir, "hard.md"))
	_ = os.MkdirAll(filepath.Join(dir, ".codex"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, ".codex", "s.md"), []byte("codex"), 0o644)
	all := func(string) bool { return true }
	extra := map[string]note{rememberedFile: {b: []byte("remembered"), from: "memory.db"}}
	st := collectWing(h.Root, "jim", dir, extra)
	if err := st.stage(h.Root, all); err != nil {
		t.Fatal(err)
	}
	var got []string
	_ = filepath.Walk(st.dir, func(p string, fi os.FileInfo, err error) error {
		if err == nil && !fi.IsDir() {
			r, _ := filepath.Rel(st.dir, p)
			got = append(got, filepath.ToSlash(r))
			if b, _ := os.ReadFile(p); strings.Contains(string(b), "SECRET") {
				t.Errorf("secret staged via %s", r)
			}
		}
		return nil
	})
	if strings.Join(got, ",") != "memory.md,notes/plan.md,sb-remembered.md" {
		t.Fatal(got)
	}
	if st.manifest["memory.md"] != "agents/jim/memory.md" || st.manifest[rememberedFile] != "memory.db" {
		t.Fatal(st.manifest)
	}
	// Same content, same hash.
	if st2 := collectWing(h.Root, "jim", dir, extra); st2.notes["memory.md"].hash != st.notes["memory.md"].hash {
		t.Fatal("hash not stable")
	}
	// A link planted in place of the stage folder is replaced, not followed.
	_ = os.RemoveAll(filepath.Join(stageRoot(h.Root), "jim"))
	_ = os.Symlink(outside, filepath.Join(stageRoot(h.Root), "jim"))
	if err := collectWing(h.Root, "jim", dir, nil).stage(h.Root, all); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(outside, "memory.md")); err == nil {
		t.Fatal("staged through a link")
	}
}

func TestMinePassAndSemanticQuery(t *testing.T) {
	isolatedHome(t, true)
	log := fakeMempalace(t)
	h := newHive(t, "jim", "pam")
	_ = os.WriteFile(filepath.Join(h.AgentDir("jim"), "memory.md"), []byte("# Memory of jim\nThe API signs JWT tokens with RS256.\n"), 0o644)
	_ = os.MkdirAll(filepath.Join(h.Root, "research", "auth"), 0o755)
	_ = os.WriteFile(filepath.Join(h.Root, "research", "auth", "report.md"), []byte("OAuth report: refresh tokens last 30 days"), 0o644)
	db, _ := Open(Path(h.Root))
	_, _ = db.Remember("pam", "Deploys go through staging first", "deploy")
	db.Close()

	if st := GetStatus(h.Root); st.Mode != ModeKeyword || st.Label != LabelNoPalace {
		t.Fatalf("before the first mine: %+v", st)
	}
	rep, err := MinePass(h, OpenPalace(h.Root))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(rep.Mined, ",") != "jim,pam,research" {
		t.Fatalf("%+v", rep)
	}
	calls, _ := os.ReadFile(log)
	if !strings.Contains(string(calls), "mine offline=1 model=minilm palace="+PalacePath(h.Root)) {
		t.Fatalf("mine runs offline on the office palace:\n%s", calls)
	}
	if strings.Contains(string(calls), h.AgentDir("jim")+" ") {
		t.Fatal("mined the agent folder in place instead of the staged copy")
	}
	// Nothing changed: nothing mined again (no model load).
	rep, _ = MinePass(h, OpenPalace(h.Root))
	if len(rep.Mined) != 0 {
		t.Fatalf("re-mined unchanged wings: %+v", rep)
	}
	if st := LoadState(h.Root); st.NextAt.Sub(st.LastMine) != MineInterval {
		t.Fatal("next pass not scheduled", st)
	}

	st := GetStatus(h.Root)
	if st.Mode != ModeSemantic || st.Label != LabelSemantic || st.Items != 1 {
		t.Fatalf("%+v", st)
	}
	a, err := Query(h.Root, "jwt", 5)
	if err != nil || a.Mode != ModeSemantic || len(a.Items) == 0 {
		t.Fatalf("%v %+v", err, a)
	}
	if it := a.Items[0]; it.Agent != "jim" || it.Source != "agents/jim/memory.md" || it.Score == 0 || it.Created == "" {
		t.Fatalf("hit mapped back to the hive file: %+v", it)
	}
	a, _ = Query(h.Root, "staging", 5)
	if len(a.Items) != 1 || a.Items[0].Agent != "pam" || a.Items[0].Source != "memory.db" || a.Items[0].ID != 1 {
		t.Fatalf("remembered item found by meaning, deduped against its keyword hit: %+v", a.Items)
	}
	a, _ = Query(h.Root, "refresh", 5)
	if len(a.Items) != 1 || a.Items[0].Source != "research/auth/report.md" {
		t.Fatalf("research: %+v", a.Items)
	}
	// Saved after the mine: found by keyword until the next pass.
	db, _ = Open(Path(h.Root))
	_, _ = db.Remember("jim", "Kubernetes ingress uses nginx", "")
	db.Close()
	a, _ = Query(h.Root, "nginx", 5)
	if a.Mode != ModeSemantic || len(a.Items) != 1 || a.Items[0].Source != "memory.db" {
		t.Fatalf("fresh memory: %+v", a)
	}

	// The search fails: keywords, and the reason.
	t.Setenv("FAKE_MEMPALACE_FAIL", "search")
	a, err = Query(h.Root, "nginx", 5)
	if err != nil || a.Mode != ModeKeyword || !strings.Contains(a.Note, "fake failure") || len(a.Items) != 1 {
		t.Fatalf("%v %+v", err, a)
	}
	// A failed mine keeps the wing's old hash, so it is retried.
	t.Setenv("FAKE_MEMPALACE_FAIL", "mine")
	_ = os.WriteFile(filepath.Join(h.AgentDir("jim"), "memory.md"), []byte("changed"), 0o644)
	rep, _ = MinePass(h, OpenPalace(h.Root))
	if rep.Errors["jim"] == "" || LoadState(h.Root).LastError == "" {
		t.Fatalf("%+v", rep)
	}
	t.Setenv("FAKE_MEMPALACE_FAIL", "")
	if rep, _ = MinePass(h, OpenPalace(h.Root)); strings.Join(rep.Mined, ",") != "jim" {
		t.Fatalf("retry: %+v", rep)
	}
}

func TestQueryKeywordFallback(t *testing.T) {
	isolatedHome(t, true)
	t.Setenv("SB_MEMPALACE", "off")
	h := newHive(t)
	db, _ := Open(Path(h.Root))
	_, _ = db.Remember("jim", "The API uses JWT", "")
	db.Close()
	st := GetStatus(h.Root)
	if st.Mode != ModeKeyword || st.Label != LabelNoCLI || st.Items != 1 {
		t.Fatalf("%+v", st)
	}
	a, err := Query(h.Root, "jwt", 5)
	if err != nil || a.Mode != ModeKeyword || a.Label != LabelNoCLI || len(a.Items) != 1 || a.Items[0].Source != "memory.db" {
		t.Fatalf("%v %+v", err, a)
	}
	if a, _ := Query(h.Root, "", 5); len(a.Items) != 1 || a.Total != 1 {
		t.Fatalf("recent: %+v", a)
	}
	// Installed, no model: still keywords, and how to get semantic.
	isolatedHome(t, false)
	fakeMempalace(t)
	if st := GetStatus(h.Root); st.Mode != ModeKeyword || st.Label != LabelNoModel {
		t.Fatalf("%+v", st)
	}
	if _, err := MinePass(h, OpenPalace(h.Root)); err == nil {
		t.Fatal("mined without a model")
	}
}

func TestOutboxIngest(t *testing.T) {
	isolatedHome(t, false)
	h := newHive(t, "jim", "pam")
	if _, err := QueueRemember(h, "jim", "Use pnpm, not npm", "tooling"); err != nil {
		t.Fatal(err)
	}
	// A planted link and a forged author: the link is removed unread, the
	// author is always the folder's owner.
	outside := filepath.Join(t.TempDir(), "victim.json")
	_ = os.WriteFile(outside, []byte(`{"text":"from a link"}`), 0o644)
	_ = os.Symlink(outside, filepath.Join(OutboxDir(h, "jim"), "evil.json"))
	_ = os.MkdirAll(OutboxDir(h, "pam"), 0o755)
	_ = os.WriteFile(filepath.Join(OutboxDir(h, "pam"), "x.json"), []byte(`{"text":"pam fact","agent":"god"}`), 0o644)
	_ = os.WriteFile(filepath.Join(OutboxDir(h, "pam"), "bad.json"), []byte(`not json`), 0o644)
	if n := Ingest(h); n != 2 {
		t.Fatal(n)
	}
	if _, err := os.Stat(outside); err != nil {
		t.Fatal("link target touched")
	}
	for _, a := range []string{"jim", "pam"} {
		if ents, _ := os.ReadDir(OutboxDir(h, a)); len(ents) != 0 {
			t.Fatal("outbox not drained", a, len(ents))
		}
	}
	db, _ := Open(Path(h.Root))
	defer db.Close()
	items, _ := db.Recent(10)
	if len(items) != 2 {
		t.Fatal(items)
	}
	authors := map[string]string{}
	for _, it := range items {
		authors[it.Text] = it.Agent
	}
	if authors["Use pnpm, not npm"] != "jim" || authors["pam fact"] != "pam" {
		t.Fatal(authors)
	}
	if Ingest(h) != 0 {
		t.Fatal("second pass")
	}
}

func TestMaybeMine(t *testing.T) {
	isolatedHome(t, true)
	fakeMempalace(t)
	h := newHive(t, "jim")
	marker := filepath.Join(t.TempDir(), "started")
	sb := filepath.Join(t.TempDir(), "sb")
	_ = os.WriteFile(sb, []byte("#!/bin/sh\necho \"$* $SB_HIVE\" > "+marker+"\n"), 0o755)
	if MaybeMine(h, "") {
		t.Fatal("no sb binary: no pass")
	}
	if !MaybeMine(h, sb) {
		t.Fatal("due: start a pass")
	}
	if MaybeMine(h, sb) {
		t.Fatal("slot claimed: no second pass")
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if b, err := os.ReadFile(marker); err == nil && strings.TrimSpace(string(b)) == "memory mine --quiet "+h.Root {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("background pass not started")
		}
		time.Sleep(20 * time.Millisecond)
	}
	// Due again, but a live pass holds the lock.
	st := LoadState(h.Root)
	st.NextAt = time.Time{}
	_ = saveState(h.Root, st)
	unlock, err := lockPalace(h.Root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lockPalace(h.Root); err != ErrBusy {
		t.Fatal("second lock", err)
	}
	if MaybeMine(h, sb) {
		t.Fatal("locked")
	}
	unlock()
	// A lock left by a dead process is taken over.
	_ = os.WriteFile(filepath.Join(h.Root, "palace.lock"), []byte("999999999\n"), 0o644)
	if u, err := lockPalace(h.Root); err != nil {
		t.Fatal("stale lock", err)
	} else {
		u()
	}
	// No mempalace: never.
	t.Setenv("SB_MEMPALACE", "off")
	if MaybeMine(h, sb) {
		t.Fatal("without mempalace")
	}
}

// A sandboxed reader (hive and files read-only) still sees a memory saved
// a moment ago while a writer is open.
func TestOpenReadSeesFreshMemory(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(Path(dir))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close() // a writer stays open, as `sb mcp` of another agent would
	if _, err := db.Remember("jim", "fresh fact", ""); err != nil {
		t.Fatal(err)
	}
	// Read-only like a bwrap bind: the folder and every file in it.
	for _, f := range []string{"memory.db", "memory.db-wal", "memory.db-shm"} {
		_ = os.Chmod(filepath.Join(dir, f), 0o444)
		defer os.Chmod(filepath.Join(dir, f), 0o644)
	}
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(dir, 0o755)
	ro, err := OpenRead(Path(dir))
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	if items, err := ro.Search("fresh", 5); err != nil || len(items) != 1 {
		t.Fatal(err, items)
	}
}

// Inside the sandbox the palace is read-only and mempalace cannot open it:
// the search runs on a private copy, made once per mine pass.
func TestSandboxedSearchUsesSnapshot(t *testing.T) {
	isolatedHome(t, true)
	log := fakeMempalace(t)
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	h := newHive(t, "jim")
	_ = os.WriteFile(filepath.Join(h.AgentDir("jim"), "memory.md"), []byte("JWT signed with RS256"), 0o644)
	if _, err := MinePass(h, OpenPalace(h.Root)); err != nil {
		t.Fatal(err)
	}
	pal := PalacePath(h.Root)
	_ = os.Symlink("/etc/passwd", filepath.Join(pal, "planted"))
	if err := os.Chmod(pal, 0o555); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(pal, 0o755)
	if writable(pal) {
		t.Skip("running as root")
	}
	for i := 0; i < 2; i++ {
		a, err := Query(h.Root, "jwt", 5)
		if err != nil || a.Mode != ModeSemantic || len(a.Items) != 1 || a.Items[0].Source != "agents/jim/memory.md" {
			t.Fatalf("%v %+v", err, a)
		}
	}
	snaps, _ := filepath.Glob(filepath.Join(tmp, "sb-palace-*"))
	if len(snaps) != 1 {
		t.Fatal("one snapshot per mine pass", snaps)
	}
	if _, err := os.Lstat(filepath.Join(snaps[0], "planted")); err == nil {
		t.Fatal("a link was copied")
	}
	calls, _ := os.ReadFile(log)
	if !strings.Contains(string(calls), "search offline=1 model=minilm palace="+snaps[0]) {
		t.Fatalf("searched the office palace, not the copy:\n%s", calls)
	}
}

// An agent named like a shared folder: its notes and the folder's are two
// wings, and its hits still carry its own name.
func TestAgentNamedLikeSharedFolder(t *testing.T) {
	isolatedHome(t, true)
	fakeMempalace(t)
	h := newHive(t, "research")
	_ = os.WriteFile(filepath.Join(h.AgentDir("research"), "memory.md"), []byte("The private zebra note\n"), 0o644)
	_ = os.MkdirAll(filepath.Join(h.Root, "research"), 0o755)
	_ = os.WriteFile(filepath.Join(h.Root, "research", "report.md"), []byte("The shared giraffe report\n"), 0o644)
	db, _ := Open(Path(h.Root))
	_, _ = db.Remember("research", "Remembered okapi", "")
	db.Close()
	rep, err := MinePass(h, OpenPalace(h.Root))
	if err != nil || strings.Join(rep.Mined, ",") != "research,"+wingOf("research") || len(rep.Errors) > 0 {
		t.Fatalf("%+v %v", rep, err)
	}
	if hive.NameRe.MatchString(wingOf("research")) {
		t.Fatal("another agent could have that wing as its name")
	}
	for q, source := range map[string]string{"zebra": "agents/research/memory.md", "giraffe": "research/report.md", "okapi": "memory.db"} {
		a, err := Query(h.Root, q, 5)
		if err != nil || a.Mode != ModeSemantic || len(a.Items) == 0 || a.Items[0].Agent != "research" || a.Items[0].Source != source {
			t.Errorf("%s: %v %+v", q, err, a)
		}
	}
}

// The digest for the start of a task: mempalace's own when it can give one,
// the newest remembered items when not.
func TestWakeUp(t *testing.T) {
	isolatedHome(t, true)
	log := fakeMempalace(t)
	h := newHive(t, "jim", "lists")
	for _, n := range []string{"jim", "lists"} {
		_ = os.WriteFile(filepath.Join(h.AgentDir(n), "memory.md"), []byte("Notes of "+n+"\n"), 0o644)
	}
	db, _ := Open(Path(h.Root))
	_, _ = db.Remember("jim", "The build needs Go 1.26", "")
	_, _ = db.Remember("pam", "The logo is maroon", "")
	db.Close()
	// No palace yet: the items, all or one agent's.
	if d, err := WakeUp(h.Root, ""); err != nil || d.Text != "" || len(d.Items) != 2 || d.Label != LabelNoPalace {
		t.Fatalf("%+v %v", d, err)
	}
	if d, _ := WakeUp(h.Root, "pam"); len(d.Items) != 1 || d.Items[0].Agent != "pam" {
		t.Fatalf("%+v", d)
	}
	if _, err := MinePass(h, OpenPalace(h.Root)); err != nil {
		t.Fatal(err)
	}
	d, err := WakeUp(h.Root, "")
	if err != nil || d.Label != LabelSemantic || !strings.Contains(d.Text, "[jim] ") || !strings.Contains(d.Text, "[lists] Notes of lists") {
		t.Fatalf("%+v %v", d, err)
	}
	if d, _ := WakeUp(h.Root, "lists"); !strings.Contains(d.Text, "Notes of lists") || strings.Contains(d.Text, "jim") {
		t.Fatalf("one wing: %+v", d)
	}
	if b, _ := os.ReadFile(log); !strings.Contains(string(b), "args=wake-up --wing "+wingOf("lists")+"\n") || !strings.Contains(string(b), "wake-up offline=1") {
		t.Fatalf("calls:\n%s", b)
	}
	t.Setenv("FAKE_MEMPALACE_FAIL", "wake-up")
	if d, err := WakeUp(h.Root, ""); err != nil || d.Note == "" || len(d.Items) != 2 {
		t.Fatalf("%+v %v", d, err)
	}
}
