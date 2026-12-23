package memory

// One way in for every reader (sb mcp, `sb memory`, the Office TUI):
// semantic when the palace can answer, keywords otherwise, and always the
// mode it used.

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"scranton-branch-herdr/internal/hive"
)

// Modes.
const (
	ModeSemantic = "semantic"
	ModeKeyword  = "keyword"
)

// Labels shown to the human and the agents.
const (
	LabelSemantic = "semantic (mempalace)"
	LabelNoCLI    = "keyword search (install mempalace for semantic)"
	LabelNoModel  = "keyword search (mempalace installed; run `sb memory download-model` once for semantic)"
	LabelNoPalace = "keyword search (the semantic palace is being built; first mine pending)"
)

// Status is the memory's state.
type Status struct {
	Mode         string    `json:"mode"`
	Label        string    `json:"label"`
	Bin          string    `json:"bin,omitempty"`
	Palace       string    `json:"palace"`
	PalaceExists bool      `json:"palace_exists"`
	Model        string    `json:"model"`
	ModelReady   bool      `json:"model_ready"`
	Items        int       `json:"items"`
	LastMine     time.Time `json:"last_mine,omitzero"`
	NextMine     time.Time `json:"next_mine,omitzero"`
	LastError    string    `json:"last_error,omitempty"`
	LastIndexed  time.Time `json:"last_indexed,omitzero"`
	FailingSince time.Time `json:"failing_since,omitzero"`
	Waiting      int       `json:"waiting"`             // notes not indexed yet
	Truncated    []string  `json:"truncated,omitempty"` // folders with more notes than sb indexes
}

// Failing: indexing fails, pass after pass.
func (s Status) Failing() bool { return s.Bin != "" && !s.FailingSince.IsZero() }

// IndexLine is the index's state in one line; "" without MemPalace.
func (s Status) IndexLine() string {
	if s.Bin == "" || !s.ModelReady {
		return ""
	}
	at := func(t time.Time) string { return t.Local().Format("2006-01-02 15:04") }
	l := "last indexed "
	switch {
	case !s.LastIndexed.IsZero():
		l += at(s.LastIndexed)
	case s.LastMine.IsZero():
		l += "never"
	default:
		l += "unknown"
	}
	if s.Waiting > 0 {
		l += fmt.Sprintf(", %d note(s) waiting", s.Waiting)
	}
	if s.Failing() {
		l += ", failing since " + at(s.FailingSince) + ": " + hive.Clean(s.LastError, 200)
	}
	if len(s.Truncated) > 0 {
		l += fmt.Sprintf(", only the first %d notes of %s", stageMaxFiles, hive.Clean(strings.Join(s.Truncated, ", "), 100))
	}
	return l
}

// FailingLine says since when the index of the hive at root fails, "" when
// it does not: one small file read, for a view that refreshes.
func FailingLine(root string) string {
	s := LoadState(root)
	if s.FailingSince.IsZero() {
		return ""
	}
	l := "memory: last indexed "
	if s.LastIndexed.IsZero() {
		l += "never"
	} else {
		l += s.LastIndexed.Local().Format("2006-01-02 15:04")
	}
	l += ", failing since " + s.FailingSince.Local().Format("2006-01-02 15:04")
	if s.LastError != "" {
		l += ": " + s.LastError
	}
	return l
}

// GetStatus reports the mode the next search would use, and why.
func GetStatus(root string) Status {
	p := OpenPalace(root)
	st := Status{Bin: p.Bin, Palace: p.Path, Model: p.Model}
	if fi, err := os.Stat(p.Path); err == nil && fi.IsDir() {
		st.PalaceExists = true
	}
	if p.Installed() {
		st.ModelReady = p.ModelReady()
	}
	if db, err := OpenRead(Path(root)); err == nil {
		st.Items = db.Count()
		db.Close()
	}
	ms := LoadState(root)
	st.LastMine, st.NextMine, st.LastError = ms.LastMine, ms.NextAt, ms.LastError
	st.LastIndexed, st.FailingSince, st.Waiting, st.Truncated = ms.LastIndexed, ms.FailingSince, ms.Waiting, ms.Truncated
	st.Mode, st.Label = mode(p, st.PalaceExists)
	return st
}

func mode(p *Palace, palaceExists bool) (string, string) {
	switch {
	case !p.Installed():
		return ModeKeyword, LabelNoCLI
	case !p.ModelReady():
		return ModeKeyword, LabelNoModel
	case !palaceExists:
		return ModeKeyword, LabelNoPalace
	}
	return ModeSemantic, LabelSemantic
}

// Answer is a search's result.
type Answer struct {
	Items []Item `json:"items"`
	Mode  string `json:"mode"`
	Label string `json:"label"`
	Note  string `json:"note,omitempty"` // why semantic fell back, if it did
	Total int    `json:"total"`          // remembered items in memory.db
}

// Query searches the office memory. An empty query lists the newest
// remembered items. Semantic hits come first; remembered items that match
// by keyword fill up to limit (a memory saved minutes ago is not mined yet).
func Query(root, q string, limit int) (Answer, error) {
	if limit <= 0 || limit > 50 {
		limit = 10
	}
	p := OpenPalace(root)
	palaceExists := false
	if fi, err := os.Stat(p.Path); err == nil && fi.IsDir() {
		palaceExists = true
	}
	var a Answer
	a.Mode, a.Label = mode(p, palaceExists)
	db, err := OpenRead(Path(root))
	if err != nil {
		return a, err
	}
	defer db.Close()
	a.Total = db.Count()
	q = strings.TrimSpace(q)
	if q == "" {
		a.Items, err = db.Recent(limit)
		markRemembered(a.Items)
		return a, err
	}
	if a.Mode == ModeSemantic {
		var hits []Hit
		sp, serr := searchPath(root, p.Path)
		if serr == nil {
			hits, serr = (&Palace{Bin: p.Bin, Path: sp, Model: p.Model}).Search(q, limit, "")
		}
		if serr != nil {
			a.Mode, a.Label = ModeKeyword, "keyword search (semantic search failed)"
			a.Note = serr.Error()
		} else {
			a.Items = hitsToItems(root, hits)
		}
	}
	kw, err := db.Search(q, limit)
	if err != nil {
		return a, err
	}
	markRemembered(kw)
	for _, it := range kw {
		if len(a.Items) >= limit {
			break
		}
		if !coveredBy(a.Items, it) {
			a.Items = append(a.Items, it)
		}
	}
	return a, nil
}

func markRemembered(items []Item) {
	for i := range items {
		items[i].Source = "memory.db"
	}
}

// coveredBy: a semantic hit already shows this remembered item.
func coveredBy(items []Item, it Item) bool {
	for _, x := range items {
		if x.ID != 0 && x.ID == it.ID {
			return true
		}
		if strings.Contains(x.Text, strings.TrimSpace(it.Text)) {
			return true
		}
	}
	return false
}

var rememberedHead = regexp.MustCompile(`## #(\d+) · (\d{4}-\d{2}-\d{2})`)

// hitsToItems maps palace hits back to the hive: the staged file to the
// file it was copied from (its date), a remembered note to its id and day.
func hitsToItems(root string, hits []Hit) []Item {
	ms := LoadState(root)
	stage := stageRoot(root)
	var out []Item
	for _, h := range hits {
		it := Item{Agent: h.Wing, Text: h.Text, Score: h.Score, Source: h.Source}
		rel := ""
		src := filepath.Clean(h.Source)
		if r, err := filepath.Rel(filepath.Join(stage, h.Wing), src); err == nil && filepath.IsAbs(src) && !strings.HasPrefix(r, "..") {
			rel = filepath.ToSlash(r)
		} else if man := ms.Manifest[h.Wing]; man != nil {
			if _, ok := man[filepath.ToSlash(h.Source)]; ok {
				rel = filepath.ToSlash(h.Source)
			} else {
				for k := range man {
					if filepath.Base(k) == filepath.Base(h.Source) {
						rel = k
						break
					}
				}
			}
		}
		if rel != "" {
			if orig, ok := ms.Manifest[h.Wing][rel]; ok {
				it.Source = orig
				if orig != "memory.db" {
					if fi, err := os.Lstat(filepath.Join(root, filepath.FromSlash(orig))); err == nil {
						it.Created = fi.ModTime().UTC().Format(time.RFC3339)
					}
				}
			}
		}
		if loc := rememberedHead.FindStringSubmatchIndex(h.Text); loc != nil {
			m := rememberedHead.FindStringSubmatch(h.Text)
			it.ID, _ = strconv.ParseInt(m[1], 10, 64)
			it.Created = m[2]
			it.Source = "memory.db"
			// The note itself, without the "# Remembered by" / "## #id · day" headings.
			body := h.Text[loc[1]:]
			if _, rest, ok := strings.Cut(body, "\n"); ok {
				body = rest
			} else {
				body = strings.TrimLeft(body, " ·")
			}
			if b := strings.TrimSpace(body); b != "" {
				it.Text = b
			}
		}
		it.Agent = hive.Clean(wingLabel(it.Agent), 32)
		out = append(out, it)
	}
	return out
}

// MaxDigest bounds a digest (mempalace's is about 600 to 900 tokens).
const MaxDigest = 8 << 10

// digestItems is how many remembered items stand in for a digest.
const digestItems = 10

// Digest is what matters in the office memory at the start of a task.
type Digest struct {
	Text  string // mempalace's own, "" when it cannot give one
	Items []Item // instead: the newest remembered items
	Label string
	Note  string // why mempalace's failed, if it did
}

// WakeUp gives the digest of the whole office memory, or of one agent's (or
// research, lists). Without a palace: the newest remembered items.
func WakeUp(root, wing string) (Digest, error) {
	p := OpenPalace(root)
	fi, err := os.Stat(p.Path)
	var m string
	d := Digest{}
	if m, d.Label = mode(p, err == nil && fi.IsDir()); m == ModeSemantic {
		sp, err := searchPath(root, p.Path)
		if err == nil {
			w := wing
			if w != "" && hive.NameRe.MatchString(w) {
				if _, err := os.Stat((&hive.Hive{Root: root}).AgentDir(w)); err == nil {
					w = wingOf(w)
				}
			}
			d.Text, err = (&Palace{Bin: p.Bin, Path: sp, Model: p.Model}).WakeUp(w)
		}
		if err == nil && d.Text != "" {
			if len(d.Text) > MaxDigest {
				d.Text = strings.ToValidUTF8(d.Text[:MaxDigest], "") + "\n[cut]"
			}
			d.Text = strings.ReplaceAll(d.Text, privateWing, "")
			return d, nil
		}
		d.Text, d.Label = "", "newest remembered items (mempalace wake-up gave nothing)"
		if err != nil {
			d.Note = err.Error()
		}
	}
	db, err := OpenRead(Path(root))
	if err != nil {
		return d, err
	}
	defer db.Close()
	items, err := db.Recent(50)
	for _, it := range items {
		if (wing == "" || it.Agent == wing) && len(d.Items) < digestItems {
			d.Items = append(d.Items, it)
		}
	}
	return d, err
}
