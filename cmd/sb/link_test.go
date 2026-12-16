package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"scranton-branch-herdr/internal/hive"
)

func TestParseLink(t *testing.T) {
	for raw, want := range map[string]parsedLink{
		"http://sb.localhost/acme/research/2026-01-31-x/report.md":     {Office: "acme", Rel: filepath.Join("research", "2026-01-31-x", "report.md")},
		"https://SB.localhost:8080/default/agents/w01/site/index.html": {Office: "default", Rel: filepath.Join("agents", "w01", "site", "index.html")},
		"<http://sb.localhost/acme/research/a%20b.md>.":                {Office: "acme", Rel: filepath.Join("research", "a b.md")},
		"[the report](http://sb.localhost/acme/research/r.md)":         {Office: "acme", Rel: filepath.Join("research", "r.md")},
		"http://sb.localhost/acme/../../../etc/passwd":                 {Office: "acme", Rel: filepath.Join("etc", "passwd")}, // never above the hive
		"sb://acme/research/r.md":                                      {Office: "acme", Rel: filepath.Join("research", "r.md")},
		"file:///tmp/x%20y/r.md":                                       {Path: "/tmp/x y/r.md"},
		"file://laptop/tmp/r.md":                                       {Path: "/tmp/r.md"},
		"`/abs/path/report.md`":                                        {Path: "/abs/path/report.md"},
		"research/r.md:12":                                             {Path: "research/r.md:12"},
		"https://github.com/o/r/pull/1":                                {URL: "https://github.com/o/r/pull/1"},
	} {
		got, err := parseLink(raw)
		if err != nil || got != want {
			t.Errorf("%q: %+v %v, want %+v", raw, got, err, want)
		}
	}
	for _, bad := range []string{"", "  ", "http://sb.localhost/", "http://sb.localhost/Bad Name/x", "http://sb.localhost/acme", "http://sb.localhost/acme/", "javascript://x", "ftp://h/x"} {
		if got, err := parseLink(bad); err == nil {
			t.Errorf("%q accepted: %+v", bad, got)
		}
	}
}

func TestHiveRootOf(t *testing.T) {
	base := filepath.Join("/st", "scranton-branch-herdr")
	for p, want := range map[string][2]string{
		filepath.Join(base, "default", "hive", "research", "r.md"):                        {filepath.Join(base, "default", "hive"), filepath.Join("research", "r.md")},
		filepath.Join(base, "work", "offices", "acme", "hive", "agents", "w01", "a.html"): {filepath.Join(base, "work", "offices", "acme", "hive"), filepath.Join("agents", "w01", "a.html")},
	} {
		root, rel, ok := hiveRootOf(base, p)
		if !ok || root != want[0] || rel != want[1] {
			t.Errorf("%s: %q %q %v", p, root, rel, ok)
		}
	}
	for _, p := range []string{"/elsewhere/hive/research/r.md", filepath.Join(base, "default", "hive"), filepath.Join(base, "default", "notes.md"), filepath.Join(base, "s", "offices", "Bad!", "hive", "x"), filepath.Join(base, "s", "offices", "acme", "x", "y")} {
		if root, rel, ok := hiveRootOf(base, p); ok {
			t.Errorf("%s: matched %q %q", p, root, rel)
		}
	}
}

// A deliverable URL, as the agents' instructions build it, leads back to
// the file in the Deliverables list.
func TestDeliverableLinkRoundTrip(t *testing.T) {
	t.Setenv("SB_HOME", t.TempDir())
	root := hive.OfficeRoot("work", "acme")
	h, err := hive.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(root, "research", "2026-01-31 plan", "report.md")
	site := filepath.Join(h.AgentDir("w01"), "site", "index.html")
	for _, p := range []string{f, site} {
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte("# hi\n"), 0o644)
	}
	u := h.DeliverableURL(filepath.Join("research", "2026-01-31 plan", "report.md"))
	if u != "http://sb.localhost/acme/research/2026-01-31%20plan/report.md" {
		t.Fatal(u)
	}
	l := loadDeliverables(h, 300)
	for link, want := range map[string]string{
		u: f,
		"http://sb.localhost/acme/research/2026-01-31%20plan/report.md": f, // the form agents print
		"sb://acme/research/2026-01-31%20plan/report.md/":               f, // as Windows may hand it over
		"file://" + f: f, // a file:// hyperlink into the office
		h.DeliverableURL("agents/w01/site/index.html"): site,
		"research/2026-01-31 plan/report.md":           f, // a selected relative path, in the office's hive
	} {
		pl, err := parseLink(link)
		if err != nil {
			t.Fatal(link, err)
		}
		// An unknown session: the office is found in the only session
		// that has it.
		got, err := resolveLink(pl, "other", t.TempDir(), root)
		if err != nil || got != want {
			t.Fatalf("%s: %q %v", link, got, err)
		}
		r, rel, ok := hiveRootOf(hive.StateBase(), got)
		if !ok || r != root || !isHiveRoot(r) {
			t.Fatalf("%s: root %q %v", got, r, ok)
		}
		if d, ok := findDeliverable(l, filepath.Join(r, rel)); !ok || d.Path != want {
			t.Fatalf("%s not in the deliverables list %+v", got, l)
		}
	}
	if _, err := resolveLink(parsedLink{Office: "acme", Rel: "research/none.md"}, "work", "", ""); err == nil {
		t.Fatal("a missing file resolved")
	}
	if _, err := resolveLink(parsedLink{Office: "nope", Rel: "research/r.md"}, "work", "", ""); err == nil {
		t.Fatal("a missing office resolved")
	}
	// The prompt tells every agent how to print the link.
	if p := h.SystemPrompt(hive.Role{Name: "w01"}, ""); !strings.Contains(p, "http://sb.localhost/acme/research/") {
		t.Fatal(p)
	}
}

// herdr's link handler sends exactly sb's links to open-link: the
// manifest's pattern (Rust regex syntax that Go's RE2 also reads).
func TestLinkHandlerPattern(t *testing.T) {
	b, err := os.ReadFile("../../herdr-plugin.toml")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^pattern = "(.*)"$`).FindStringSubmatch(string(b))
	if m == nil {
		t.Fatal("no link handler pattern")
	}
	re := regexp.MustCompile(strings.ReplaceAll(m[1], `\\`, `\`))
	for _, u := range []string{"http://sb.localhost/acme/research/r.md", "HTTPS://sb.localhost:1/x", "sb://acme/x", "file:///tmp/r.md"} {
		if !re.MatchString(u) {
			t.Errorf("%s not routed to sb", u)
		}
	}
	for _, u := range []string{"https://github.com/o/r", "http://sb.localhost.evil.com/x", "http://evil.com/?sb.localhost/"} {
		if re.MatchString(u) {
			t.Errorf("%s routed to sb", u)
		}
	}
}

// sb open's popup (SB_VIEW=deliverable): Deliverables, the linked file
// selected and its preview open, once the list has it.
func TestTUIOpensOnLinkedDeliverable(t *testing.T) {
	m := fakeTUI(140, 40)
	data := m.d
	m.d.Delivs = nil // not read from disk yet
	want := "/h/agents/w01/site/index.html"
	data.Delivs = append(append([]deliverable(nil), data.Delivs...), deliverable{Rel: "w01/site/index.html", Path: want, ModTime: m.clock.Add(-30 * time.Hour), Size: 10})
	m.start("deliverable", want)
	if m.nav != navDelivs || m.wantDeliv != want {
		t.Fatalf("nav %d want %q", m.nav, m.wantDeliv)
	}
	m.setData(data)
	d := m.delivSelected()
	if d == nil || d.Path != want || !m.prevOpen || m.wantDeliv != "" {
		t.Fatalf("selected %+v, preview %v", d, m.prevOpen)
	}
	checkFits(t, m, "linked deliverable")
}
