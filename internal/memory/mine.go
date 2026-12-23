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
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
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
	stageMaxFiles = 3000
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
	Files          map[string]map[string]string `json:"files,omitempty"`    // wing → staged rel → hash, once mined
	Bad            map[string]badFile           `json:"bad,omitempty"`      // wing/rel that could not be mined alone
	Manifest       map[string]map[string]string `json:"manifest,omitempty"` // wing → staged rel → hive rel
	Batch          int                          `json:"batch,omitempty"`    // files per mine, lowered by failures
	LastMine       time.Time                    `json:"last_mine,omitzero"`
	LastIndexed    time.Time                    `json:"last_indexed,omitzero"`  // when notes last went in (or none were waiting)
	FailingSince   time.Time                    `json:"failing_since,omitzero"` // the first of the failed passes in a row
	Waiting        int                          `json:"waiting,omitempty"`      // notes not indexed yet
	Truncated      []string                     `json:"truncated,omitempty"`    // wings with more notes than sb reads
	NextAt         time.Time                    `json:"next_at,omitzero"`
	DelaySec       int                          `json:"delay_s,omitempty"`
	LastQuarantine time.Time                    `json:"last_quarantine,omitzero"`
	LastError      string                       `json:"last_error,omitempty"`
}

type badFile struct {
	Hash    string    `json:"hash"`
	At      time.Time `json:"at"`
	Timeout bool      `json:"timeout,omitempty"`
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

// note is one file of a wing.
type note struct {
	b     []byte
	hash  string
	from  string // the hive file it is a copy of, or memory.db
	mtime time.Time
}

// staged is one wing ready to mine.
type staged struct {
	wing      string
	dir       string
	manifest  map[string]string
	notes     map[string]note
	truncated bool
}

// collectWing reads a wing's notes: the regular text files below src (no
// link followed, ignore rules applied) and extra in-memory files.
func collectWing(root, wing, src string, extra map[string]note) *staged {
	st := &staged{wing: wing, dir: filepath.Join(stageRoot(root), wing), manifest: map[string]string{}, notes: map[string]note{}}
	if src != "" {
		walkNotes(root, src, "", 0, func(rel string, b []byte) bool {
			if len(st.notes) >= stageMaxFiles {
				st.truncated = true
				return false
			}
			n := note{b: b}
			full := filepath.Join(src, filepath.FromSlash(rel))
			if r, err := filepath.Rel(root, full); err == nil {
				n.from = filepath.ToSlash(r)
			}
			if fi, err := os.Lstat(full); err == nil {
				n.mtime = fi.ModTime()
			}
			st.notes[rel] = n
			return true
		})
	}
	for rel, n := range extra {
		st.notes[rel] = n
	}
	for rel, n := range st.notes {
		sum := sha256.Sum256(n.b)
		n.hash = hex.EncodeToString(sum[:16])
		st.notes[rel] = n
		st.manifest[rel] = n.from
	}
	return st
}

// stage makes hive/palace-stage/<wing>/ hold exactly the notes keep picks.
// MemPalace skips a file whose modification time it has seen, so a copy that
// is already right is left alone: rewriting it would index it all again.
func (st *staged) stage(root string, keep func(rel string) bool) error {
	if fi, err := os.Lstat(st.dir); err == nil && !fi.IsDir() {
		if err := os.Remove(st.dir); err != nil { // a planted link: drop the link itself
			return err
		}
	}
	there := map[string]bool{}
	err := filepath.WalkDir(st.dir, func(p string, d os.DirEntry, err error) error { // enters no link
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if d.IsDir() {
			return nil
		}
		r, _ := filepath.Rel(st.dir, p)
		r = filepath.ToSlash(r)
		n, ok := st.notes[r]
		if ok && keep(r) && d.Type().IsRegular() {
			if b, err := hive.ReadNoFollow(root, p); err == nil && bytes.Equal(b, n.b) {
				there[r] = true
				return nil
			}
		}
		return os.Remove(p)
	})
	if err != nil {
		return err
	}
	for r, n := range st.notes {
		if there[r] || !keep(r) {
			continue
		}
		p := filepath.Join(st.dir, filepath.FromSlash(r))
		if fi, err := os.Lstat(p); err == nil && fi.IsDir() { // a note took the place of an old folder
			if err := os.RemoveAll(p); err != nil {
				return err
			}
		}
		if err := hive.WriteNoFollow(root, p, n.b, 0o644); err != nil {
			return err
		}
		if !n.mtime.IsZero() {
			_ = os.Chtimes(p, n.mtime, n.mtime) // the note's own date; the same copy later is no change
		}
	}
	return nil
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

// MinePass mines the notes that changed since the last pass, a small batch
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
	if p.Busy() {
		return rep, ErrBusy
	}
	st := LoadState(h.Root)
	if st.Manifest == nil {
		st.Manifest = map[string]map[string]string{}
	}
	if st.Bad == nil {
		st.Bad = map[string]badFile{}
	}
	// Seed the quarantine stamp before mining, so a palace that arrives
	// with a backlog does not read as "just quarantined".
	newest, n := Reap(p.Path, time.Now())
	rep.Reaped += n
	if newest.After(st.LastQuarantine) {
		st.LastQuarantine = newest
	}
	before := st.LastQuarantine

	wings := loadWings(h)
	m := &miner{h: h, p: p, st: &st, rep: &rep, end: time.Now().Add(MineBudget)}
	cannot := p.writable()
	busy := false
	st.Waiting, st.Truncated = 0, nil
	files := map[string]map[string]string{}
	for _, w := range wings {
		files[w.wing] = map[string]string{}
		for rel := range w.notes { // a note that is gone, or changed, is not mined
			if st.Files[w.wing][rel] == w.notes[rel].hash {
				files[w.wing][rel] = w.notes[rel].hash
			}
		}
		if w.truncated {
			st.Truncated = append(st.Truncated, wingLabel(w.wing))
		}
	}
	st.Files = files
	for _, w := range wings {
		if !busy && cannot == nil {
			busy = m.wing(w)
		}
		st.Waiting += len(w.notes) - len(st.Files[w.wing])
	}
	lastErr := m.lastErr
	if cannot != nil { // also when there was nothing new to mine
		lastErr = cannot.Error()
		rep.Errors["palace"] = lastErr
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
	switch {
	case busy:
		// Nothing failed: its writer finishes first. LastError stays.
	case lastErr != "":
		if st.FailingSince.IsZero() {
			st.FailingSince = st.LastMine
		}
		st.LastError = lastErr
	default:
		st.FailingSince, st.LastError = time.Time{}, ""
		if st.Waiting == 0 {
			st.LastIndexed = st.LastMine
		}
		if m.more {
			st.NextAt = st.LastMine.Add(time.Minute) // went well, ran out of time: go on soon
		}
	}
	rep.Next = st.NextAt
	if len(rep.Errors) == 0 {
		rep.Errors = nil
	}
	if rep.Reaped > 0 || len(rep.Mined) > 0 || lastErr != "" {
		h.Log(map[string]any{"kind": "palace-mine", "mined": rep.Mined, "reaped": rep.Reaped, "error": lastErr})
	}
	if err := saveState(h.Root, st); err != nil {
		return rep, err
	}
	if busy {
		return rep, ErrBusy
	}
	return rep, nil
}

// loadWings reads every wing, by name.
func loadWings(h *hive.Hive) []*staged {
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
	names := map[string]bool{}
	for w := range sources {
		names[w] = true
	}
	for w := range remembered {
		names[w] = true
	}
	var out []*staged
	for _, w := range slices.Sorted(maps.Keys(names)) {
		var extra map[string]note
		if its := remembered[w]; len(its) > 0 {
			n := note{b: []byte(renderRemembered(wingLabel(w), its)), from: "memory.db"}
			n.mtime, _ = time.Parse(time.RFC3339, its[0].Created) // the newest
			extra = map[string]note{rememberedFile: n}
		}
		out = append(out, collectWing(h.Root, w, sources[w], extra))
	}
	return out
}

// Batches: a mine of a few notes ends well inside MineTimeout, and what it
// filed stays filed. A failed one is tried again in halves, down to the note
// that fails, which then does not hold up the others.
const (
	mineBatch      = 16
	mineBatchBytes = 256 << 10
	badRetry       = 24 * time.Hour // a note that timed out alone
	badInARow      = 3              // notes failing alone, one after another: it is not the notes
)

// MineBudget bounds one pass: no new batch starts after it.
var MineBudget = 25 * time.Minute

type miner struct {
	h       *hive.Hive
	p       *Palace
	st      *State
	rep     *MineReport
	end     time.Time
	lastErr string
	bad     int
	more    bool // stopped with notes left
}

// wing mines what is new or changed in w, batch by batch, saving the state
// after each. busy: another process writes the palace.
func (m *miner) wing(w *staged) (busy bool) {
	done, now := m.st.Files[w.wing], time.Now()
	var todo, again []string
	for _, r := range slices.Sorted(maps.Keys(w.notes)) {
		n, key := w.notes[r], w.wing+"/"+r
		if done[r] == n.hash {
			continue
		}
		b, failed := m.st.Bad[key]
		switch {
		case failed && b.Hash == n.hash && b.Timeout && now.Sub(b.At) < badRetry:
			m.fail(w.wing, r+": MemPalace timed out on this note; tried again a day later")
		case failed && b.Hash == n.hash:
			again = append(again, r)
		default:
			todo = append(todo, r)
		}
	}
	todo = append(todo, again...) // the ones that failed go last
	if len(todo) == 0 {
		if m.rep.Errors[w.wing] == "" {
			m.rep.Unchanged = append(m.rep.Unchanged, w.wing)
		}
		return false
	}
	mined := false
	for len(todo) > 0 {
		if m.bad >= badInARow {
			return false
		}
		if time.Now().After(m.end) {
			m.more = true
			return false
		}
		size := m.st.Batch
		if size <= 0 || size > mineBatch {
			size = mineBatch
		}
		n, bytes := 0, 0
		for n < len(todo) && n < size && (n == 0 || bytes+len(w.notes[todo[n]].b) <= mineBatchBytes) {
			bytes += len(w.notes[todo[n]].b)
			n++
		}
		batch := todo[:n]
		err := w.stage(m.h.Root, func(r string) bool { return done[r] != "" || slices.Contains(batch, r) })
		if err == nil {
			_ = os.Chtimes(filepath.Join(m.h.Root, "palace.lock"), time.Now(), time.Now()) // alive (lockAlive)
			err = m.p.Mine(w.dir, w.wing)
		}
		switch {
		case err == nil:
			if m.st.Manifest[w.wing] == nil {
				m.st.Manifest[w.wing] = map[string]string{}
			}
			for _, r := range batch {
				done[r] = w.notes[r].hash
				m.st.Manifest[w.wing][r] = w.manifest[r]
				delete(m.st.Bad, w.wing+"/"+r)
			}
			todo = todo[n:]
			m.st.Batch, m.bad = min(size*2, mineBatch), 0
			m.st.LastIndexed = time.Now().UTC()
			if !mined {
				mined = true
				m.rep.Mined = append(m.rep.Mined, w.wing)
			}
		case errors.Is(err, ErrBusy):
			return true
		case n > 1:
			m.st.Batch = n / 2
		default:
			r := batch[0]
			m.st.Bad[w.wing+"/"+r] = badFile{Hash: w.notes[r].hash, At: time.Now().UTC(), Timeout: errors.Is(err, errTimedOut)}
			m.fail(w.wing, r+": "+err.Error())
			m.bad++
			todo = todo[1:]
		}
		_ = saveState(m.h.Root, *m.st)
	}
	return false
}

func (m *miner) fail(wing, msg string) {
	m.rep.Errors[wing] = msg
	m.lastErr = wing + ": " + msg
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
	if now.Before(st.NextAt) || lockAlive(filepath.Join(h.Root, "palace.lock")) || p.Busy() {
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
