package memory

// What the office remembers, as a graph of concepts: a port of Scranton
// Branch's src/shared/memoryGraph.ts.
//
// Built from agents' memory.md files, what they remembered in memory.db
// and the deliverables in research/: each paragraph, bullet or table row
// is a note; the names that recur across notes (factions, products, files,
// people…) are the concepts; two concepts that appear in the same note are
// linked. Agents and documents hang off the concepts they mention. Pure and
// language-agnostic enough for English and Spanish notes; no model needed.

import (
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"scranton-branch-herdr/internal/hive"
)

// Doc kinds.
const (
	DocAgent = "agent"
	DocFile  = "doc"
)

// Doc is one source of notes.
type Doc struct {
	ID    string `json:"id"`   // stable: "agent:god", "doc:research/w40k-paletas.md"
	Kind  string `json:"kind"` // DocAgent | DocFile
	Label string `json:"label"`
	Agent string `json:"agent,omitempty"`
	Text  string `json:"text"`
	// Pinned: the notes of an agent's pinned section (AgentDoc fills it).
	Pinned []string `json:"pinned,omitempty"`
}

// AgentDoc is an agent's memory.md as a document: sb's section headings
// (pinned, condensed, recent) are markup, not knowledge, so they go; the
// pinned notes are kept apart for TopNotes.
func AgentDoc(agent, text string) Doc {
	d := Doc{ID: "agent:" + agent, Kind: DocAgent, Label: agent, Agent: agent}
	if p := parseMemory(text).pinned; p != nil {
		d.Pinned = SplitNotes(*p)
	}
	var keep []string
	for _, l := range strings.Split(text, "\n") {
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, "## 📌") || strings.HasPrefix(t, "## 🗜") || t == recentHeading {
			continue
		}
		keep = append(keep, l)
	}
	d.Text = strings.Join(keep, "\n")
	return d
}

// Concept is a name that recurs; Count is how many notes have it.
type Concept struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Count int    `json:"count"`
}

// ConceptEdge links two concepts seen in the same notes Weight times.
type ConceptEdge struct {
	A      string `json:"a"`
	B      string `json:"b"`
	Weight int    `json:"weight"`
}

// GraphNote is one note and where it came from.
type GraphNote struct {
	DocID string `json:"doc_id"`
	Text  string `json:"text"`
}

// Graph is the office's knowledge as concepts.
type Graph struct {
	Concepts []Concept     `json:"concepts"` // most notes first
	Edges    []ConceptEdge `json:"edges"`
	// Mentions: doc id → the concept ids it mentions (agents and documents).
	Mentions map[string][]string `json:"mentions"`
	// Notes: concept id → the notes it appears in (capped).
	Notes map[string][]GraphNote `json:"notes"`
}

// Found is one candidate concept in a note: its key (lower case) and the
// label as written.
type Found struct{ Key, Label string }

// stopWords start sentences or headings and say nothing on their own.
var stopWords = func() map[string]bool {
	s := map[string]bool{}
	for _, w := range strings.Fields(
		"the this that these those there here what when where which who why how and or but for with from into onto " +
			"a an of to in on at by is are was were be been it its as if then than also only not no yes all any each " +
			"memory log rules notes note task tasks todo done wrote use used using see append durable facts decisions context below " +
			"human worker workers agent agents god hive office floor board inbox outbox research deliverable deliverables " +
			"el la los las un una unos unas de del al y o u e en con por para sin sobre que como cuando donde quien " +
			"es son fue era ser está están tarea tareas entregable entregables notas nota fuentes fuente metodología " +
			"alternativas resumen ver usar usa más menos muy cada todo todos toda todas otro otra otros otras " +
			"eje ejes tabla puntuación justificación facción facciones raza razas color colores paleta paletas") {
		s[w] = true
	}
	return s
}()

var (
	phraseRe    = regexp.MustCompile(`(?:\p{Lu}[\p{L}\p{N}'’-]*|\d+[\p{L}]+)(?:\s+(?:of|de|del|la|the|y|and)?\s*(?:\p{Lu}[\p{L}\p{N}'’-]*|\d+[\p{L}]+)){0,3}`)
	fileRe      = regexp.MustCompile(`\b[\w-]+\.(?:md|json|ts|tsx|py|txt)\b`)
	fenceRe     = regexp.MustCompile("^(```|~~~)")
	tableRuleRe = regexp.MustCompile(`^\|?\s*:?-{3,}:?\s*(\|\s*:?-{3,}:?\s*)*\|?$`)
	itemRe      = regexp.MustCompile(`^([-*+]\s|\d+[.)]\s?|#{1,6}\s?|\|)`)
	itemMarkRe  = regexp.MustCompile(`^([-*+]\s|\d+[.)]|#{1,6})\s*`)
	cellSepRe   = regexp.MustCompile(`\s*\|\s*`)
	cellEndRe   = regexp.MustCompile(`^;\s*|;\s*$`)
	boldRe      = regexp.MustCompile(`\*\*|__`)
	possRe      = regexp.MustCompile(`[’']s$`)
	trailRe     = regexp.MustCompile(`[-’']+$`)
	digitsRe    = regexp.MustCompile(`^\d+$`)
	hexRe       = regexp.MustCompile(`(?i)^#?[0-9a-f]{3,8}$`)
	digitRe     = regexp.MustCompile(`\d`)
	ordinalRe   = regexp.MustCompile(`^\d+[ªº°]$`)
	measureRe   = regexp.MustCompile(`^\d+(?:px|pt|em|rem|vh|vw|ms|s|m|h|d|k|kb|mb|gb|tb|x)$`)
	sentEndRe   = regexp.MustCompile(`[.!?:;—–(]$`)
)

// SplitNotes splits a document into notes: paragraphs, bullets, table rows,
// headings.
func SplitNotes(text string) []string {
	var out, buf []string
	// Bold markers go: they are not words, and they hid where a sentence
	// starts ("**Purpose**: …" made Purpose a concept).
	flush := func() {
		t := strings.TrimSpace(boldRe.ReplaceAllString(strings.Join(buf, " "), ""))
		if utf8.RuneCountInString(t) > 3 {
			out = append(out, t)
		}
		buf = buf[:0]
	}
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			flush()
			continue
		}
		// Code fences and table rules are markup: the code inside a fence
		// stays a note of its own.
		if fenceRe.MatchString(line) {
			flush()
			continue
		}
		if tableRuleRe.MatchString(line) {
			continue
		}
		if itemRe.MatchString(line) {
			flush()
			l := itemMarkRe.ReplaceAllString(line, "")
			l = cellSepRe.ReplaceAllString(l, "; ")
			buf = append(buf, cellEndRe.ReplaceAllString(l, ""))
			flush()
			continue
		}
		buf = append(buf, line)
	}
	flush()
	return out
}

// ConceptsIn lists the candidate concepts in one note, in the order they
// appear. Single capitalised words count only when they are not the first
// word of the note or of a sentence (where capitals are grammar, not
// names).
func ConceptsIn(note string) []Found {
	var found []Found
	seen := map[string]bool{}
	add := func(label string) {
		clean := strings.TrimSpace(trailRe.ReplaceAllString(possRe.ReplaceAllString(label, ""), ""))
		key := strings.ToLower(clean)
		if utf8.RuneCountInString(key) < 3 || stopWords[key] || digitsRe.MatchString(key) {
			return
		}
		// Colour codes (C39E81, 231F) and ordinals (10ª) are not concepts.
		if hexRe.MatchString(key) && digitRe.MatchString(key) {
			return
		}
		if ordinalRe.MatchString(key) {
			return
		}
		// Nor are measurements (5px, 16px, 30ms, 500mb, 2x).
		if measureRe.MatchString(key) {
			return
		}
		if !seen[key] {
			seen[key] = true
			found = append(found, Found{key, clean})
		}
	}
	for _, loc := range phraseRe.FindAllStringIndex(note, -1) {
		label := strings.TrimSpace(note[loc[0]:loc[1]])
		words := strings.Fields(label)
		before := strings.TrimRight(note[:loc[0]], " \t\r\n")
		sentenceStart := before == "" || sentEndRe.MatchString(before)
		if len(words) == 1 {
			if sentenceStart && !digitRe.MatchString(label) {
				continue
			}
			add(label)
			continue
		}
		// Drop a sentence-initial stop word ("The Death Guard" → "Death Guard").
		ws := words
		if sentenceStart && stopWords[strings.ToLower(ws[0])] {
			ws = ws[1:]
		}
		for len(ws) > 0 && stopWords[strings.ToLower(ws[len(ws)-1])] {
			ws = ws[:len(ws)-1]
		}
		if len(ws) > 0 {
			add(strings.Join(ws, " "))
		}
	}
	for _, f := range fileRe.FindAllString(note, -1) {
		add(f)
	}
	return found
}

// HasConcept reports whether a note mentions the concept key.
func HasConcept(note, key string) bool {
	for _, f := range ConceptsIn(note) {
		if f.Key == key {
			return true
		}
	}
	return false
}

// GraphOpts bound the graph; zero values take the app's defaults.
type GraphOpts struct{ MaxConcepts, MaxNotesPerConcept int }

func clipRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

// BuildGraph turns documents into concepts, links and mentions.
func BuildGraph(docs []Doc, o GraphOpts) Graph {
	maxConcepts := orInt(o.MaxConcepts, 45)
	maxNotes := orInt(o.MaxNotesPerConcept, 12)
	noteCount := map[string]int{}
	type labelCount struct {
		label string
		n     int
	}
	labels := map[string][]labelCount{} // in first-seen order, like a JS Map
	type perNote struct {
		docID, text string
		keys        []string
	}
	var notes []perNote
	for _, d := range docs {
		for _, n := range SplitNotes(d.Text) {
			found := ConceptsIn(n)
			keys := make([]string, 0, len(found))
			for _, f := range found {
				keys = append(keys, f.Key)
				noteCount[f.Key]++
				ls := labels[f.Key]
				i := slices.IndexFunc(ls, func(l labelCount) bool { return l.label == f.Label })
				if i < 0 {
					ls = append(ls, labelCount{f.Label, 0})
					i = len(ls) - 1
				}
				ls[i].n++
				labels[f.Key] = ls
			}
			notes = append(notes, perNote{d.ID, n, keys})
		}
	}
	minCount := 1
	if len(noteCount) > maxConcepts {
		minCount = 2
	}
	var kept []Concept
	for k, c := range noteCount {
		if c >= minCount {
			kept = append(kept, Concept{ID: k, Count: c})
		}
	}
	sort.Slice(kept, func(i, j int) bool {
		if kept[i].Count != kept[j].Count {
			return kept[i].Count > kept[j].Count
		}
		return kept[i].ID < kept[j].ID
	})
	if len(kept) > maxConcepts {
		kept = kept[:maxConcepts]
	}
	keep := map[string]bool{}
	for i := range kept {
		keep[kept[i].ID] = true
		ls := slices.Clone(labels[kept[i].ID])
		sort.SliceStable(ls, func(a, b int) bool { return ls[a].n > ls[b].n })
		kept[i].Label = kept[i].ID
		if len(ls) > 0 {
			kept[i].Label = ls[0].label
		}
	}

	g := Graph{Concepts: kept, Mentions: map[string][]string{}, Notes: map[string][]GraphNote{}}
	pair := map[[2]string]int{}
	var order [][2]string
	for _, n := range notes {
		var ks []string
		for _, k := range n.keys {
			if keep[k] {
				ks = append(ks, k)
			}
		}
		for _, k := range ks {
			if !slices.Contains(g.Mentions[n.docID], k) {
				g.Mentions[n.docID] = append(g.Mentions[n.docID], k)
			}
			if len(g.Notes[k]) < maxNotes {
				g.Notes[k] = append(g.Notes[k], GraphNote{n.docID, clipRunes(n.text, 400)})
			}
		}
		for i := 0; i < len(ks); i++ {
			for j := i + 1; j < len(ks); j++ {
				p := [2]string{ks[i], ks[j]}
				if p[1] < p[0] {
					p = [2]string{ks[j], ks[i]}
				}
				if _, ok := pair[p]; !ok {
					order = append(order, p)
				}
				pair[p]++
			}
		}
	}
	// Each concept keeps its strongest few links, so the picture stays readable.
	all := make([]ConceptEdge, 0, len(order))
	for _, p := range order {
		all = append(all, ConceptEdge{p[0], p[1], pair[p]})
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].Weight > all[j].Weight })
	degree := map[string]int{}
	for _, e := range all {
		if degree[e.A] >= 4 && degree[e.B] >= 4 {
			continue
		}
		g.Edges = append(g.Edges, e)
		degree[e.A]++
		degree[e.B]++
	}
	return g
}

func orInt(v, d int) int {
	if v > 0 {
		return v
	}
	return d
}

// Related lists a concept's neighbours, strongest link first.
func (g Graph) Related(id string) []ConceptEdge {
	var out []ConceptEdge
	for _, e := range g.Edges {
		if e.A == id || e.B == id {
			out = append(out, e)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Weight > out[j].Weight })
	return out
}

// Other is the end of e that is not id.
func (e ConceptEdge) Other(id string) string {
	if e.A == id {
		return e.B
	}
	return e.A
}

// ConceptByID finds a concept.
func (g Graph) ConceptByID(id string) (Concept, bool) {
	for _, c := range g.Concepts {
		if c.ID == id {
			return c, true
		}
	}
	return Concept{}, false
}

// TopNote is a note ranked by how much of what the office knows it ties
// together.
type TopNote struct {
	DocID    string   `json:"doc_id"`
	Text     string   `json:"text"`
	Score    int      `json:"score"`
	Pinned   bool     `json:"pinned,omitempty"`
	Concepts []string `json:"concepts"` // the graph's concepts it mentions
}

// TopNotes ranks every note: pinned ones (Doc.Pinned) first,
// then by the summed weight of the graph's concepts they mention (a note
// about what recurs across the office matters more than an aside). Notes
// that mention no concept and are not pinned are left out; a note repeated
// across documents counts once.
func TopNotes(docs []Doc, g Graph, n int) []TopNote {
	weight := map[string]int{}
	for _, c := range g.Concepts {
		weight[c.ID] = c.Count
	}
	seen := map[string]bool{}
	var out []TopNote
	for _, d := range docs {
		pinned := map[string]bool{}
		for _, pn := range d.Pinned {
			pinned[pn] = true
		}
		for _, note := range SplitNotes(d.Text) {
			key := strings.ToLower(note)
			if seen[key] {
				continue
			}
			t := TopNote{DocID: d.ID, Text: clipRunes(note, 400), Pinned: pinned[note]}
			for _, f := range ConceptsIn(note) {
				if w, ok := weight[f.Key]; ok {
					t.Score += w
					t.Concepts = append(t.Concepts, f.Key)
				}
			}
			if t.Score == 0 && !t.Pinned {
				continue
			}
			seen[key] = true
			out = append(out, t)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Pinned != out[j].Pinned {
			return out[i].Pinned
		}
		return out[i].Score > out[j].Score
	})
	if n > 0 && len(out) > n {
		out = out[:n]
	}
	return out
}

// Corpus bounds: a runaway folder must not make the view slow.
const (
	corpusMaxDocs   = 80
	corpusMaxBytes  = 256 << 10
	corpusRemembers = 500
)

// LoadCorpus reads what the office remembers: each agent's memory.md with
// what it saved to memory.db, and the notes in research/. Unreadable parts
// are skipped; a link is never followed.
func LoadCorpus(h *hive.Hive) []Doc {
	byAgent := map[string]*strings.Builder{}
	var agents []string
	text := func(a string) *strings.Builder {
		b := byAgent[a]
		if b == nil {
			b = &strings.Builder{}
			byAgent[a] = b
			agents = append(agents, a)
		}
		return b
	}
	for _, m := range h.Members() {
		b, err := hive.ReadNoFollow(h.Root, filepath.Join(h.AgentDir(m), "memory.md"))
		if err == nil && utf8.Valid(b) && len(b) <= corpusMaxBytes {
			text(m).Write(b)
		}
	}
	if db, err := OpenRead(Path(h.Root)); err == nil {
		items, _ := db.Recent(corpusRemembers)
		db.Close()
		for i := len(items) - 1; i >= 0; i-- { // oldest first, like memory.md
			b := text(items[i].Agent)
			b.WriteString("\n\n")
			b.WriteString(items[i].Text)
			b.WriteString("\n")
		}
	}
	var docs []Doc
	for _, a := range agents {
		if t := byAgent[a].String(); strings.TrimSpace(t) != "" {
			docs = append(docs, AgentDoc(a, t))
		}
	}
	research := filepath.Join(h.Root, "research")
	n := 0
	walkNotes(h.Root, research, "", 0, func(rel string, b []byte) bool {
		if len(b) <= corpusMaxBytes {
			docs = append(docs, Doc{ID: "doc:research/" + rel, Kind: DocFile, Label: filepath.Base(filepath.FromSlash(rel)), Text: string(b)})
			n++
		}
		return n < corpusMaxDocs
	})
	return docs
}
