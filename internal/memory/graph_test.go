package memory

// The concept graph, on the same notes as Scranton Branch's
// test/memory-graph.test.cjs (fixtures copied to testdata/graph).

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"scranton-branch-herdr/internal/hive"
)

func graphDocs(t *testing.T) []Doc {
	t.Helper()
	fx := func(f string) string {
		b, err := os.ReadFile(filepath.Join("testdata", "graph", f))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	return []Doc{
		{ID: "agent:god", Kind: DocAgent, Label: "Michael", Agent: "god", Text: fx("god.md")},
		{ID: "agent:lexi", Kind: DocAgent, Label: "Lexi", Agent: "lexi", Text: fx("lexi.md")},
		{ID: "doc:research/w40k-paletas.md", Kind: DocFile, Label: "w40k-paletas.md", Text: fx("paletas.md")},
	}
}

func conceptLabels(g Graph) []string {
	var out []string
	for _, c := range g.Concepts {
		out = append(out, c.Label)
	}
	return out
}

func foundKeys(note string) []string {
	var out []string
	for _, f := range ConceptsIn(note) {
		out = append(out, f.Key)
	}
	return out
}

func TestGraphConceptsRecurNotNoise(t *testing.T) {
	g := BuildGraph(graphDocs(t), GraphOpts{})
	labels := conceptLabels(g)
	for _, want := range []string{"Abaddon Black", "Black Legion", "Imperial Knights", "w40k-facciones.md"} {
		if !slices.Contains(labels, want) {
			t.Errorf("%s not in %s", want, strings.Join(labels, ", "))
		}
	}
	for _, noise := range []string{"C39E81", "231F", "10ª", "Memory", "Append", "Azul", "Negro"} {
		if slices.Contains(labels, noise) {
			t.Errorf("%s should not be a concept", noise)
		}
	}
	for i := 1; i < len(g.Concepts); i++ {
		if g.Concepts[i].Count > g.Concepts[i-1].Count {
			t.Fatalf("concepts not by count: %v", g.Concepts)
		}
	}
}

func TestGraphLinksAndMentions(t *testing.T) {
	g := BuildGraph(graphDocs(t), GraphOpts{})
	linked := slices.ContainsFunc(g.Edges, func(e ConceptEdge) bool {
		return (e.A == "abaddon black" && e.B == "black legion") || (e.B == "abaddon black" && e.A == "black legion")
	})
	if !linked {
		t.Error("abaddon black and black legion not linked")
	}
	if !slices.Contains(g.Mentions["doc:research/w40k-paletas.md"], "abaddon black") {
		t.Error("the palettes doc does not mention abaddon black")
	}
	if !slices.Contains(g.Mentions["agent:god"], "w40k-facciones.md") {
		t.Error("god does not mention w40k-facciones.md")
	}
	if len(g.Notes["abaddon black"]) == 0 {
		t.Error("no notes for abaddon black")
	}
	if rel := g.Related("abaddon black"); len(rel) == 0 || rel[0].Other("abaddon black") == "abaddon black" {
		t.Errorf("related: %v", rel)
	}
}

func TestGraphSentenceInitialCapital(t *testing.T) {
	var labels []string
	for _, f := range ConceptsIn("Entregable listo para Dwight.") {
		labels = append(labels, f.Label)
	}
	if !slices.Equal(labels, []string{"Dwight"}) {
		t.Errorf("got %v", labels)
	}
	if slices.Contains(foundKeys("Meta: nothing new"), "meta") {
		t.Error("Meta is grammar")
	}
	if !slices.Contains(foundKeys("Meta 2025: Death Guard e Imperial Knights co-líderes"), "death guard") {
		t.Error("death guard missing")
	}
}

func TestGraphSplitNotes(t *testing.T) {
	notes := SplitNotes("# Title\n- one thing\n- another\n\n| Faction | Color |\n|---|---|\n| Orks | Green |")
	if !slices.Contains(notes, "one thing") || !slices.Contains(notes, "another") {
		t.Errorf("bullets: %q", notes)
	}
	if !slices.ContainsFunc(notes, func(n string) bool { return strings.Contains(n, "Orks; Green") }) {
		t.Errorf("table row: %q", notes)
	}
}

func TestGraphMarkupIsNotANote(t *testing.T) {
	doc := strings.Join([]string{
		"**Purpose**: cache invoices for Acme Billing.",
		"",
		"```http",
		"Cache-Control: private, max-age=3600",
		"```",
		"",
		"| Header | Effect |",
		"|---|:---:|",
		"| ETag | Validation |",
	}, "\n")
	want := []string{"Purpose: cache invoices for Acme Billing.", "Cache-Control: private, max-age=3600", "Header; Effect", "ETag; Validation"}
	if got := SplitNotes(doc); !slices.Equal(got, want) {
		t.Errorf("notes %q, want %q", got, want)
	}
	g := BuildGraph([]Doc{{ID: "d", Kind: DocFile, Label: "d", Text: doc}}, GraphOpts{})
	var ids []string
	for _, c := range g.Concepts {
		ids = append(ids, c.ID)
	}
	if slices.Contains(ids, "purpose") || slices.Contains(ids, "effect") {
		t.Errorf("labels leaked into concepts: %v", ids)
	}
	if !slices.Contains(ids, "acme billing") {
		t.Errorf("real names stay: %v", ids)
	}
}

func TestGraphMeasurements(t *testing.T) {
	keys := foundKeys("Sidebar icons: 1.5px stroke, round caps, 16px box, 5px gap; builds in 30ms on Node 22 with OAuth2.")
	for _, k := range []string{"16px", "5px", "30ms"} {
		if slices.Contains(keys, k) {
			t.Errorf("%s should not be a concept", k)
		}
	}
	if !slices.Contains(keys, "oauth2") {
		t.Error("OAuth2 is still a concept")
	}
}

// Pinned notes lead; the rest rank by the concepts they tie together.
func TestTopNotes(t *testing.T) {
	docs := []Doc{
		AgentDoc("a", "# Memory\n\n## 📌 Pinned\n- always ask before paying\n\n## 2026-12-01\n- Acme Billing moved to Stripe Connect.\n- the weather was nice\n"),
		AgentDoc("b", "- Talked to Acme Billing about Stripe Connect again.\n- Acme Billing wants invoices.\n"),
	}
	g := BuildGraph(docs, GraphOpts{})
	top := TopNotes(docs, g, 10)
	if _, ok := g.ConceptByID("pinned"); ok {
		t.Error("a section heading became a concept")
	}
	if len(top) < 3 || !top[0].Pinned || !strings.Contains(top[0].Text, "always ask") {
		t.Fatalf("top: %+v", top)
	}
	if top[1].Score < top[len(top)-1].Score || len(top[1].Concepts) < 2 {
		t.Fatalf("not ranked: %+v", top)
	}
	for _, n := range top {
		if strings.Contains(n.Text, "weather") {
			t.Fatalf("a note with no concept ranked: %+v", n)
		}
	}
}

func TestLoadCorpus(t *testing.T) {
	h, err := hive.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	_ = os.MkdirAll(h.AgentDir("lexi"), 0o755)
	_ = os.WriteFile(filepath.Join(h.AgentDir("lexi"), "memory.md"), []byte("- Talked to Acme Billing.\n"), 0o644)
	_ = os.WriteFile(filepath.Join(h.AgentDir("lexi"), "role.json"), []byte(`{"name":"lexi"}`), 0o644)
	_ = os.MkdirAll(filepath.Join(h.Root, "research"), 0o755)
	_ = os.WriteFile(filepath.Join(h.Root, "research", "acme.md"), []byte("Notes on Acme Billing, then Stripe Connect.\n"), 0o644)
	db, err := Open(Path(h.Root))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Remember("lexi", "Stripe Connect needs a webhook for Acme Billing.", ""); err != nil {
		t.Fatal(err)
	}
	db.Close()
	docs := LoadCorpus(h)
	var ids []string
	for _, d := range docs {
		ids = append(ids, d.ID)
	}
	if !slices.Contains(ids, "agent:lexi") || !slices.Contains(ids, "doc:research/acme.md") {
		t.Fatalf("docs %v", ids)
	}
	for _, d := range docs {
		if d.ID == "agent:lexi" && !strings.Contains(d.Text, "webhook") {
			t.Fatalf("remembered item not in the agent's notes: %q", d.Text)
		}
	}
	g := BuildGraph(docs, GraphOpts{})
	if c, ok := g.ConceptByID("acme billing"); !ok || c.Count != 3 {
		t.Fatalf("acme billing: %+v %v", c, ok)
	}
}
