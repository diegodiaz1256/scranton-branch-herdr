package office

// What the human did with the office's deliverables: which ones they
// pinned, the status they gave each, and what each one said the last time
// they opened it (so "what changed" can be shown). It is kept beside the
// office's connectors, out of every agent's sandbox: a deliverable's text can
// be above an agent's clearance.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"scranton-branch-herdr/internal/hive"
)

// A deliverable's statuses.
const (
	DocDraft    = "draft"
	DocReview   = "needs review"
	DocApproved = "approved"
	DocOutdated = "outdated"
)

// DocStatuses, in the order a document goes through them.
var DocStatuses = []string{DocDraft, DocReview, DocApproved, DocOutdated}

// ParseDocStatus reads a status as an agent may write it ("" for none).
func ParseDocStatus(s string) string {
	switch strings.ToLower(strings.Trim(strings.TrimSpace(s), `"'`)) {
	case "draft", "wip":
		return DocDraft
	case "needs review", "needs-review", "needs_review", "review", "in review", "ready":
		return DocReview
	case "approved", "accepted", "final":
		return DocApproved
	case "outdated", "obsolete", "superseded", "deprecated":
		return DocOutdated
	}
	return ""
}

// docTextMax: a larger file is not kept, so its changes cannot be shown.
const docTextMax = 512 << 10

// Doc is what is known of one deliverable.
type Doc struct {
	Pin bool `json:"pin,omitempty"`
	// Status the human gave it, and the version they gave it to.
	Status   string    `json:"status,omitempty"`
	StatusOf time.Time `json:"status_of,omitempty"`
	// The version last opened, and the one opened before it changed. Text
	// and PrevText name the copies kept.
	Mod      time.Time `json:"mod,omitempty"`
	Size     int64     `json:"size,omitempty"`
	Seen     time.Time `json:"seen,omitempty"`
	Text     string    `json:"text,omitempty"`
	PrevSeen time.Time `json:"prev_seen,omitempty"`
	PrevText string    `json:"prev_text,omitempty"`
}

// Docs is every deliverable the human touched, by its path from the hive.
type Docs struct {
	Since  time.Time      `json:"since"` // older files the human never opened are not news
	Docs   map[string]Doc `json:"docs"`
	Folded []string       `json:"folded,omitempty"` // topics shown closed
}

func docsDir(h *hive.Hive) string { return filepath.Join(SecretsDir(h), "documents") }

// DocsPath is the state's file (its time says when it changed).
func DocsPath(h *hive.Hive) string { return filepath.Join(docsDir(h), "state.json") }

// DocKey is a deliverable's name in Docs.
func DocKey(h *hive.Hive, p string) string {
	if r, err := filepath.Rel(h.Root, p); err == nil {
		return filepath.ToSlash(r)
	}
	return p
}

// LoadDocs reads the state. The first time, everything there is counts as
// known.
func LoadDocs(h *hive.Hive) *Docs {
	d := &Docs{}
	if b, err := os.ReadFile(DocsPath(h)); err == nil {
		_ = json.Unmarshal(b, d)
	}
	if d.Docs == nil {
		d.Docs = map[string]Doc{}
	}
	if d.Since.IsZero() {
		d.Since = time.Now()
	}
	return d
}

// UpdateDocs changes the state as it is on disk now (several panes may have
// it open).
func UpdateDocs(h *hive.Hive, fn func(d *Docs)) (*Docs, error) {
	if err := os.MkdirAll(docsDir(h), 0o700); err != nil {
		return LoadDocs(h), err
	}
	defer h.Lock("docs")()
	d := LoadDocs(h)
	fn(d)
	for k, v := range d.Docs {
		if v == (Doc{}) {
			delete(d.Docs, k)
		}
	}
	err := hive.WriteJSONAtomic(DocsPath(h), d)
	return d, err
}

// News says what a deliverable is to the human: "new", "changed" since they
// last opened it, or "".
func (d *Docs) News(key string, mod time.Time, size int64) string {
	e := d.Docs[key]
	switch {
	case e.Seen.IsZero() && mod.After(d.Since):
		return "new"
	case !e.Seen.IsZero() && (!e.Mod.Equal(mod) || e.Size != size):
		return "changed"
	}
	return ""
}

// StatusOfDoc is the human's status for this version. stale: they approved
// an older one, or called an older one outdated.
func (d *Docs) StatusOfDoc(key string, mod time.Time) (status string, stale bool) {
	e := d.Docs[key]
	return e.Status, (e.Status == DocApproved || e.Status == DocOutdated) && !e.StatusOf.Equal(mod)
}

// OpenedDoc notes that the human opened a file: it is news no more, and its
// text is kept to tell what changes next.
func OpenedDoc(h *hive.Hive, p string) (*Docs, error) {
	f, err := os.Open(p)
	if err != nil {
		return LoadDocs(h), err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return LoadDocs(h), err
	}
	text := ""
	if st.Size() <= docTextMax {
		b, err := io.ReadAll(io.LimitReader(f, docTextMax))
		if err == nil && !slices.Contains(b[:min(len(b), 4096)], 0) {
			sum := sha256.Sum256(b)
			text = hex.EncodeToString(sum[:12])
			t := docTextPath(h, text)
			if _, err := os.Stat(t); err != nil {
				if err := os.MkdirAll(filepath.Dir(t), 0o700); err != nil {
					return LoadDocs(h), err
				}
				if err := os.WriteFile(t, b, 0o600); err != nil {
					return LoadDocs(h), err
				}
			}
		}
	}
	return UpdateDocs(h, func(d *Docs) {
		k := DocKey(h, p)
		e := d.Docs[k]
		if e.Text != "" && text != "" && e.Text != text {
			e.PrevText, e.PrevSeen = e.Text, e.Seen
		}
		e.Mod, e.Size, e.Seen, e.Text = st.ModTime(), st.Size(), time.Now(), text
		d.Docs[k] = e
		dropDocTexts(h, d)
	})
}

func docTextPath(h *hive.Hive, sum string) string {
	return filepath.Join(docsDir(h), "text", filepath.Base(sum))
}

// dropDocTexts removes the copies no deliverable names any more, and what is
// known of files that are gone.
func dropDocTexts(h *hive.Hive, d *Docs) {
	keep := map[string]bool{}
	for k, e := range d.Docs {
		if _, err := os.Stat(filepath.Join(h.Root, filepath.FromSlash(k))); os.IsNotExist(err) {
			delete(d.Docs, k)
			continue
		}
		keep[e.Text], keep[e.PrevText] = true, true
	}
	ents, _ := os.ReadDir(filepath.Join(docsDir(h), "text"))
	for _, e := range ents {
		if info, err := e.Info(); err == nil && !keep[e.Name()] && time.Since(info.ModTime()) > time.Minute {
			_ = os.Remove(docTextPath(h, e.Name()))
		}
	}
}

// DocBefore is the copy to compare a deliverable with: the version last
// opened when it changed since, else the one before it. "": none is kept.
func (d *Docs) DocBefore(h *hive.Hive, key string, mod time.Time, size int64) (path string, seen time.Time) {
	e := d.Docs[key]
	if e.Text != "" && d.News(key, mod, size) == "changed" {
		return docTextPath(h, e.Text), e.Seen
	}
	if e.PrevText != "" {
		return docTextPath(h, e.PrevText), e.PrevSeen
	}
	return "", time.Time{}
}
