package memory

// Mining: what goes into the palace, and when. Ported from memory.ts
// (mineNow, ensureMineIgnore) with one change for sb's threat model: the
// original pointed `mempalace mine` at each agent's folder and relied on a
// .gitignore there. sb mines outside every sandbox, and an agent can plant
// a link in its own folder, so nothing is mined in place: each wing is
// first STAGED into hive/palace-stage/<wing>/ by sb itself, through the
// hive's no-follow helpers (no link is ever followed, hard links and
// special files are skipped, only text notes pass the ignore rules), and
// mempalace only ever sees the staged copy.
//
// Wings: one per agent (its folder, plus what it saved with
// memory_remember), "research" (the shared deliverables) and "lists" (the
// human's lists), like the original. An agent that is itself named research
// or lists gets a wing of its own (wingOf).

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"scranton-branch-herdr/internal/hive"
)

// MineIgnore: never mined (memory.ts MINE_IGNORE_LINES, plus the files sb
// writes into an agent's folder). A trailing "/" names a folder. Every
// dot-file and dot-folder is skipped as well (.codex/, .claude/, .gemini/…).
var MineIgnore = []string{
	"settings.json", "cursor.json", "inbox/", "outbox/", ".codex/",
	"mcp.json", "guard.json", "role.json", "identity.md", "sandbox.sb",
	"hires/", "memory-outbox/", "node_modules/", "worktrees/",
}

// mineExt: only notes are mined.
var mineExt = map[string]bool{".md": true, ".markdown": true, ".txt": true, ".rst": true, ".org": true}

// Staging bounds: a runaway folder must not make a pass endless.
const (
	stageMaxDepth = 6
	stageMaxFiles = 400
	stageMaxFile  = 1 << 20
)

// Ignored reports whether rel (slash-separated, below a wing's source)
// is skipped by MineIgnore.
func Ignored(rel string, isDir bool) bool {
	parts := strings.Split(filepath.ToSlash(rel), "/")
	for i, part := range parts {
		if strings.HasPrefix(part, ".") {
			return true
		}
		dir := i < len(parts)-1 || isDir
		for _, ig := range MineIgnore {
			if strings.HasSuffix(ig, "/") {
				if dir && part == strings.TrimSuffix(ig, "/") {
					return true
				}
			} else if !dir && part == ig {
				return true
			}
		}
	}
	return false
}

// MineInterval is the gap between passes (memory.ts: 10 min; a memory is
// searchable within it), MineBackoffMax its ceiling while quarantining.
var (
	MineInterval   = 10 * time.Minute
	MineBackoffMax = 30 * time.Minute
)

// State is hive/palace-state.json: what was mined, and when to mine next.
type State struct {
	Hashes         map[string]string            `json:"hashes,omitempty"`
	Manifest       map[string]map[string]string `json:"manifest,omitempty"` // wing → staged rel → hive rel
	LastMine       time.Time                    `json:"last_mine,omitzero"`
	NextAt         time.Time                    `json:"next_at,omitzero"`
	DelaySec       int                          `json:"delay_s,omitempty"`
	LastQuarantine time.Time                    `json:"last_quarantine,omitzero"`
	LastError      string                       `json:"last_error,omitempty"`
}

func statePath(root string) string { return filepath.Join(root, "palace-state.json") }
func stageRoot(root string) string { return filepath.Join(root, "palace-stage") }

// LoadState reads the mine state (empty when missing).
func LoadState(root string) State {
	var s State
	if b, err := hive.ReadNoFollow(root, statePath(root)); err == nil {
		_ = json.Unmarshal(b, &s)
	}
	return s
}

func saveState(root string, s State) error { return hive.WriteJSONAtomic(statePath(root), s) }

// staged is one wing ready to mine.
type staged struct {
	wing     string
	dir      string
	hash     string
	manifest map[string]string
	files    int
}

// stageWing copies a wing's notes into hive/palace-stage/<wing>/: the
// regular text files below src (no link followed, ignore rules applied)
// and extra in-memory files (rel → content).
func stageWing(root, wing, src string, extra map[string]string) (*staged, error) {
	dst := filepath.Join(stageRoot(root), wing)
	if err := os.RemoveAll(dst); err != nil { // RemoveAll never follows a link
		return nil, err
	}
	st := &staged{wing: wing, dir: dst, manifest: map[string]string{}}
	files := map[string][]byte{}
	srcRel := map[string]string{}
	if src != "" {
		walkNotes(root, src, "", 0, func(rel string, b []byte) bool {
			files[rel] = b
			if r, err := filepath.Rel(root, filepath.Join(src, rel)); err == nil {
				srcRel[rel] = filepath.ToSlash(r)
			}
			return len(files) < stageMaxFiles
		})
	}
	for rel, s := range extra {
		files[rel] = []byte(s)
		srcRel[rel] = "memory.db"
	}
	if len(files) == 0 {
		return st, nil
	}
	rels := make([]string, 0, len(files))
	for r := range files {
		rels = append(rels, r)
	}
	sort.Strings(rels)
	h := sha256.New()
	for _, r := range rels {
		fmt.Fprintf(h, "%s\x00%d\x00", r, len(files[r]))
		h.Write(files[r])
		if err := hive.WriteNoFollow(root, filepath.Join(dst, filepath.FromSlash(r)), files[r], 0o644); err != nil {
			return nil, err
		}
		st.manifest[r] = srcRel[r]
	}
	st.hash = hex.EncodeToString(h.Sum(nil))
	st.files = len(files)
	return st, nil
}

// walkNotes visits the minable files below dir/rel. Directory entries come
// from Lstat (readdir), so a link is never entered or read; every folder is
// re-checked by ReadDirNoFollow and every file opened with O_NOFOLLOW.
func walkNotes(root, dir, rel string, depth int, visit func(rel string, b []byte) bool) bool {
	if depth > stageMaxDepth {
		return true
	}
	ents, err := hive.ReadDirNoFollow(root, filepath.Join(dir, filepath.FromSlash(rel)))
	if err != nil {
		return true
	}
	for _, e := range ents {
		r := e.Name()
		if rel != "" {
			r = rel + "/" + e.Name()
		}
		switch {
		case e.Type()&os.ModeSymlink != 0:
			continue
		case e.IsDir():
			if Ignored(r, true) {
				continue
			}
			if !walkNotes(root, dir, r, depth+1, visit) {
				return false
			}
		case e.Type().IsRegular():
			if Ignored(r, false) || !mineExt[strings.ToLower(filepath.Ext(e.Name()))] {
				continue
			}
			if info, err := e.Info(); err != nil || info.Size() > stageMaxFile {
				continue
			}
			b, err := hive.ReadNoFollow(root, filepath.Join(dir, filepath.FromSlash(r)))
			if err != nil || !utf8.Valid(b) || len(strings.TrimSpace(string(b))) == 0 {
				continue
			}
			if !visit(r, b) {
				return false
			}
		}
	}
	return true
}

// rememberedFile is what an author saved with memory_remember, as one
// note the palace can mine.
const rememberedFile = "sb-remembered.md"

func renderRemembered(author string, items []Item) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Remembered by %s\n", author)
	for i := len(items) - 1; i >= 0; i-- { // oldest first: stable as items are added
		it := items[i]
		fmt.Fprintf(&b, "\n## #%d · %s", it.ID, day10(it.Created))
		if it.Tags != "" {
			fmt.Fprintf(&b, " · %s", it.Tags)
		}
		fmt.Fprintf(&b, "\n\n%s\n", it.Text)
	}
	return b.String()
}

func day10(s string) string {
	if len(s) >= 10 {
		return s[:10]
	}
	return s
}

// sharedWings are the hive folders every agent may read, each a wing.
var sharedWings = []string{"research", "lists"}

// privateWing is the wing of an agent named like a shared folder. It is
// longer than any agent name (32), so no agent can have it as its own.
const privateWing = "the-notes-of-the-agent-that-is-named-"

// wingOf is an agent's wing: its name, unless a shared folder has it.
func wingOf(agent string) string {
	if slices.Contains(sharedWings, agent) {
		return privateWing + agent
	}
	return agent
}

// wingLabel is the name shown for a wing (wingOf undone).
func wingLabel(wing string) string { return strings.TrimPrefix(wing, privateWing) }

// wingSources: every wing and the folder it is mined from.
func wingSources(h *hive.Hive) map[string]string {
	out := map[string]string{}
	for _, m := range h.Members() {
		out[wingOf(m)] = h.AgentDir(m)
	}
	for _, shared := range sharedWings {
		p := filepath.Join(h.Root, shared)
		if st, err := os.Lstat(p); err == nil && st.IsDir() {
			out[shared] = p
		}
	}
	return out
}

// MineReport says what one pass did.
type MineReport struct {
	Mined       []string          `json:"mined"`
	Unchanged   []string          `json:"unchanged"`
	Errors      map[string]string `json:"errors,omitempty"`
	Reaped      int               `json:"reaped"`
	Quarantined bool              `json:"quarantined"`
	Next        time.Time         `json:"next"`
}

// ErrBusy: another pass holds the palace (it allows a single writer).
var ErrBusy = errors.New("another mine pass is running")

// MinePass mines every wing whose notes changed since the last pass, one
// at a time (the palace allows a single writer), then sweeps quarantined
// copies and schedules the next pass.
func MinePass(h *hive.Hive, p *Palace) (MineReport, error) {
	rep := MineReport{Errors: map[string]string{}}
	if !p.Installed() {
		return rep, errors.New("mempalace is not installed")
	}
	if !p.ModelReady() {
		return rep, errors.New("the embedding model is not downloaded: run `sb memory download-model` once")
	}
	unlock, err := lockPalace(h.Root)
	if err != nil {
		return rep, err
	}
	defer unlock()
	st := LoadState(h.Root)
	if st.Hashes == nil {
		st.Hashes = map[string]string{}
	}
	if st.Manifest == nil {
		st.Manifest = map[string]map[string]string{}
	}
	// Seed the quarantine stamp before mining, so a palace that arrives
	// with a backlog does not read as "just quarantined".
	newest, n := Reap(p.Path, time.Now())
	rep.Reaped += n
	if newest.After(st.LastQuarantine) {
		st.LastQuarantine = newest
	}
	before := st.LastQuarantine

	remembered := map[string][]Item{}
	if db, err := Open(Path(h.Root)); err == nil {
		if items, err := db.Recent(5000); err == nil {
			for _, it := range items {
				if hive.NameRe.MatchString(it.Agent) || it.Agent == "human" {
					w := wingOf(it.Agent)
					remembered[w] = append(remembered[w], it)
				}
			}
		}
		db.Close()
	}
	sources := wingSources(h)
	wings := map[string]bool{}
	for w := range sources {
		wings[w] = true
	}
	for w := range remembered {
		wings[w] = true
	}
	names := make([]string, 0, len(wings))
	for w := range wings {
		names = append(names, w)
	}
	sort.Strings(names)
	var lastErr string
	for _, w := range names {
		var extra map[string]string
		if its := remembered[w]; len(its) > 0 {
			extra = map[string]string{rememberedFile: renderRemembered(wingLabel(w), its)}
		}
		sw, err := stageWing(h.Root, w, sources[w], extra)
		if err != nil {
			rep.Errors[w] = err.Error()
			continue
		}
		if sw.files == 0 || st.Hashes[w] == sw.hash {
			rep.Unchanged = append(rep.Unchanged, w)
			continue
		}
		if err := p.Mine(sw.dir, w); err != nil {
			rep.Errors[w] = err.Error()
			lastErr = w + ": " + err.Error()
			continue // retried next pass (its hash is not stored)
		}
		st.Hashes[w] = sw.hash
		st.Manifest[w] = sw.manifest
		rep.Mined = append(rep.Mined, w)
	}
	newest, n = Reap(p.Path, time.Now())
	rep.Reaped += n
	rep.Quarantined = !before.IsZero() && newest.After(before)
	if newest.After(st.LastQuarantine) {
		st.LastQuarantine = newest
	}
	cur := time.Duration(st.DelaySec) * time.Second
	delay := NextMineDelay(cur, MineInterval, MineBackoffMax, rep.Quarantined)
	st.DelaySec = int(delay / time.Second)
	st.LastMine = time.Now().UTC()
	st.NextAt = st.LastMine.Add(delay)
	st.LastError = lastErr
	rep.Next = st.NextAt
	if len(rep.Errors) == 0 {
		rep.Errors = nil
	}
	if rep.Reaped > 0 || len(rep.Mined) > 0 || lastErr != "" {
		h.Log(map[string]any{"kind": "palace-mine", "mined": rep.Mined, "reaped": rep.Reaped, "error": lastErr})
	}
	return rep, saveState(h.Root, st)
}

// lockPalace takes hive/palace.lock (pid, created exclusively). A lock
// whose process is gone, or older than a mine could ever take, is stale.
func lockPalace(root string) (func(), error) {
	p := filepath.Join(root, "palace.lock")
	for i := 0; i < 2; i++ {
		f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o644)
		if err == nil {
			fmt.Fprintf(f, "%d\n", os.Getpid())
			f.Close()
			return func() { os.Remove(p) }, nil
		}
		if !errors.Is(err, os.ErrExist) || lockAlive(p) {
			return nil, ErrBusy
		}
		os.Remove(p) // stale: take it over
	}
	return nil, ErrBusy
}

func lockAlive(p string) bool {
	st, err := os.Lstat(p)
	if err != nil {
		return false
	}
	if !st.Mode().IsRegular() || time.Since(st.ModTime()) > MineTimeout*3 {
		return false
	}
	b, _ := os.ReadFile(p)
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || pid <= 0 {
		return time.Since(st.ModTime()) < time.Minute // being written right now
	}
	return syscall.Kill(pid, 0) == nil || errors.Is(syscall.Kill(pid, 0), syscall.EPERM)
}

// MaybeMine starts a background `sb memory mine` when a pass is due: the
// router calls it on every pass (outside the sandbox). Nothing happens
// without mempalace and its model, before the next due time, or while a
// pass runs. It returns whether it started one.
func MaybeMine(h *hive.Hive, sbBin string) bool {
	if sbBin == "" {
		return false
	}
	p := OpenPalace(h.Root)
	if !p.Semantic() {
		return false
	}
	st := LoadState(h.Root)
	now := time.Now()
	if now.Before(st.NextAt) || lockAlive(filepath.Join(h.Root, "palace.lock")) {
		return false
	}
	// Claim the slot before starting, so a burst of router passes starts one.
	st.NextAt = now.Add(MineInterval).UTC()
	if saveState(h.Root, st) != nil {
		return false
	}
	cmd := exec.Command(sbBin, "memory", "mine", "--quiet")
	cmd.Env = append(os.Environ(), "SB_HIVE="+h.Root)
	// nil stdio is /dev/null; its own session, so it outlives this process.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return false
	}
	_ = cmd.Process.Release()
	return true
}
