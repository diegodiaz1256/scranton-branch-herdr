package skills

// Skill marketplaces (skills.ts catalog + skillMarketplaces.ts): where to
// browse skills, and installing one from them. Sources:
//   - "catalog": abubakarsiddik31/claude-skills-collection, markdown tables
//     with a GitHub link per row (the original's public catalog);
//   - "anthropics": github.com/anthropics/skills, the official publisher;
//   - the human's own: any https://github.com/owner/repo[/tree/ref/path],
//     kept in hive/skills/marketplaces.json.
//
// The network is touched only by an explicit command (browse --refresh,
// browse with no cached listing, install); listings are cached in
// hive/skills/cache/ and a failed refresh falls back to the cache.

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"

	"scranton-branch-herdr/internal/hive"
)

// CatalogURL is the public catalog's README.
const CatalogURL = "https://raw.githubusercontent.com/abubakarsiddik31/claude-skills-collection/main/README.md"

// OfficialOwner is the publisher whose skills count as official.
const OfficialOwner = "anthropics"

const (
	cacheTTL      = 24 * time.Hour
	maxMarketSkls = 200
)

// Market is one source of skills.
type Market struct {
	ID    string `json:"id"`
	URL   string `json:"url"`
	Label string `json:"label"`
	Kind  string `json:"kind"` // catalog | github
	Own   bool   `json:"own,omitempty"`
}

// CatalogSkill is one browsable skill.
type CatalogSkill struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	URL         string `json:"url"`
	Category    string `json:"category"`
	Owner       string `json:"owner"`
	Market      string `json:"market"`
}

// Listing is a cached listing of one market.
type Listing struct {
	Market    string         `json:"market"`
	Skills    []CatalogSkill `json:"skills"`
	FetchedAt int64          `json:"fetchedAt"`
	Stale     bool           `json:"-"`
	Error     string         `json:"-"`
}

var builtinMarkets = []Market{
	{ID: "catalog", URL: CatalogURL, Label: "Claude skills collection (community catalog)", Kind: "catalog"},
	{ID: "anthropics", URL: "https://github.com/anthropics/skills", Label: "Anthropic's skills (official)", Kind: "github"},
}

func marketsPath(h *hive.Hive) string { return filepath.Join(Root(h), "marketplaces.json") }

// MarketProblem: why a marketplace URL is refused ("" = fine).
func MarketProblem(u string) string {
	if !strings.HasPrefix(strings.TrimSpace(u), "https://github.com/") {
		return "use a GitHub address: https://github.com/owner/repo (or a folder in it)"
	}
	if _, ok := ParseGitHub(u); !ok {
		return "that is not a GitHub repository or folder address"
	}
	return ""
}

func marketID(u string) string {
	g, _ := ParseGitHub(u)
	id := strings.ToLower(g.Owner + "-" + g.Repo)
	if g.Path != "" {
		id += "-" + strings.ToLower(strings.ReplaceAll(g.Path, "/", "-"))
	}
	return SafeDirName(id)
}

// Markets lists the built-in sources and the human's own.
func Markets(h *hive.Hive) []Market {
	out := append([]Market{}, builtinMarkets...)
	var own []Market
	if b, err := hive.ReadNoFollow(h.Root, marketsPath(h)); err == nil {
		_ = json.Unmarshal(b, &own)
	}
	seen := map[string]bool{"catalog": true, "anthropics": true}
	for _, m := range own {
		if MarketProblem(m.URL) != "" {
			continue
		}
		m.ID, m.Kind, m.Own = marketID(m.URL), "github", true
		if m.ID == "" || seen[m.ID] {
			continue
		}
		seen[m.ID] = true
		if m.Label == "" {
			m.Label = strings.TrimPrefix(m.URL, "https://github.com/")
		}
		out = append(out, m)
	}
	return out
}

func saveOwn(h *hive.Hive, ms []Market) error {
	var own []Market
	for _, m := range ms {
		if m.Own {
			own = append(own, Market{URL: m.URL, Label: m.Label})
		}
	}
	b, _ := json.MarshalIndent(own, "", "  ")
	return hive.WriteNoFollow(h.Root, marketsPath(h), append(b, '\n'), 0o644)
}

// AddMarket keeps one of the human's marketplaces.
func AddMarket(h *hive.Hive, u, label string) (Market, error) {
	u = strings.TrimRight(strings.TrimSpace(u), "/")
	if p := MarketProblem(u); p != "" {
		return Market{}, errors.New(p)
	}
	ms := Markets(h)
	id := marketID(u)
	for _, m := range ms {
		if m.ID == id || m.URL == u {
			return Market{}, fmt.Errorf("%s is already a marketplace (%s)", u, m.ID)
		}
	}
	m := Market{ID: id, URL: u, Label: hive.Clean(orStr(label, strings.TrimPrefix(u, "https://github.com/")), 60), Kind: "github", Own: true}
	return m, saveOwn(h, append(ms, m))
}

// RemoveMarket drops one of the human's marketplaces.
func RemoveMarket(h *hive.Hive, id string) error {
	ms := Markets(h)
	var keep []Market
	found := false
	for _, m := range ms {
		if m.ID == id || m.URL == id {
			if !m.Own {
				return fmt.Errorf("%s is built in", m.ID)
			}
			found = true
			continue
		}
		keep = append(keep, m)
	}
	if !found {
		return fmt.Errorf("no marketplace %s", id)
	}
	return saveOwn(h, keep)
}

func findMarket(h *hive.Hive, id string) (Market, bool) {
	for _, m := range Markets(h) {
		if m.ID == id {
			return m, true
		}
	}
	return Market{}, false
}

func cachePath(h *hive.Hive, m Market) string {
	s := sha1.Sum([]byte(m.URL))
	return filepath.Join(Root(h), "cache", hex.EncodeToString(s[:8])+".json")
}

// Cached is a market's cached listing (nil: none). No network.
func Cached(h *hive.Hive, m Market) *Listing {
	b, err := hive.ReadNoFollow(h.Root, cachePath(h, m))
	if err != nil {
		return nil
	}
	var l Listing
	if json.Unmarshal(b, &l) != nil {
		return nil
	}
	l.Stale = time.Since(time.Unix(l.FetchedAt, 0)) > cacheTTL
	return &l
}

// Fetcher reads a URL (tests swap it; the default uses the network).
var Fetcher = func(u string, limit int64) ([]byte, error) { return getText(u, limit) }

// Browse is a market's listing: the cache when fresh (or when refresh is
// false and a cache exists), else the network; a failed fetch keeps the cache.
func Browse(h *hive.Hive, id string, refresh bool) (*Listing, error) {
	m, ok := findMarket(h, id)
	if !ok {
		return nil, fmt.Errorf("no marketplace %q (sb skills market list)", id)
	}
	cached := Cached(h, m)
	if cached != nil && !refresh && !cached.Stale {
		return cached, nil
	}
	skills, err := fetchMarket(m)
	if err == nil && len(skills) == 0 && cached != nil {
		err = errors.New("the listing came back empty (format changed?)")
	}
	if err != nil {
		if cached != nil {
			cached.Stale, cached.Error = true, err.Error()
			return cached, nil
		}
		return nil, err
	}
	l := &Listing{Market: m.ID, Skills: skills, FetchedAt: time.Now().Unix()}
	if b, err := json.Marshal(l); err == nil {
		_ = hive.WriteNoFollow(h.Root, cachePath(h, m), b, 0o644)
	}
	return l, nil
}

func fetchMarket(m Market) ([]CatalogSkill, error) {
	if m.Kind == "catalog" {
		b, err := Fetcher(m.URL, 8<<20)
		if err != nil {
			return nil, err
		}
		out := ParseCatalog(string(b))
		for i := range out {
			out[i].Market = m.ID
		}
		return out, nil
	}
	gh, ok := ParseGitHub(m.URL)
	if !ok {
		return nil, errors.New("not a GitHub address")
	}
	ref := gh.Ref
	if ref == "" {
		b, err := Fetcher("https://api.github.com/repos/"+gh.Owner+"/"+gh.Repo, 1<<20)
		if err != nil {
			return nil, err
		}
		var repo struct {
			DefaultBranch string `json:"default_branch"`
		}
		_ = json.Unmarshal(b, &repo)
		ref = orStr(repo.DefaultBranch, "main")
		if !ghName.MatchString(ref) {
			ref = "main"
		}
	}
	b, err := Fetcher("https://api.github.com/repos/"+gh.Owner+"/"+gh.Repo+"/git/trees/"+ref+"?recursive=1", 16<<20)
	if err != nil {
		return nil, err
	}
	var tree struct {
		Tree []struct{ Path, Type string } `json:"tree"`
	}
	if err := json.Unmarshal(b, &tree); err != nil {
		return nil, err
	}
	var paths []string
	for _, t := range tree.Tree {
		if t.Type == "blob" {
			paths = append(paths, t.Path)
		}
	}
	var out []CatalogSkill
	for _, d := range SkillDirsFromTree(paths, gh.Path) {
		md := "https://raw.githubusercontent.com/" + gh.Owner + "/" + gh.Repo + "/" + ref + "/"
		if d != "" {
			md += d + "/"
		}
		name, desc := "", ""
		if body, err := Fetcher(md+"SKILL.md", 1<<20); err == nil {
			name, desc = Frontmatter(string(body))
		}
		if name == "" {
			name = d[strings.LastIndex(d, "/")+1:]
			if name == "" {
				name = gh.Repo
			}
		}
		u := "https://github.com/" + gh.Owner + "/" + gh.Repo
		if d != "" {
			u += "/tree/" + ref + "/" + d
		}
		out = append(out, CatalogSkill{Name: hive.Clean(name, 64), Description: hive.Clean(desc, 400), URL: u, Category: m.Label, Owner: strings.ToLower(gh.Owner), Market: m.ID})
	}
	return out, nil
}

// SkillDirsFromTree: the skill folders (holding SKILL.md) under base.
func SkillDirsFromTree(paths []string, base string) []string {
	base = strings.TrimRight(base, "/")
	var out []string
	for _, p := range paths {
		var d string
		switch {
		case p == "SKILL.md":
			d = ""
		case strings.HasSuffix(p, "/SKILL.md"):
			d = strings.TrimSuffix(p, "/SKILL.md")
		default:
			continue
		}
		if base != "" && d != base && !strings.HasPrefix(d, base+"/") {
			continue
		}
		out = append(out, d)
		if len(out) == maxMarketSkls {
			break
		}
	}
	return out
}

var (
	headRe   = regexp.MustCompile(`^#{2,3}\s+(.+?)\s*$`)
	mdLinkRe = regexp.MustCompile(`\[([^\]]+)\]\([^)]*\)`)
	parenURL = regexp.MustCompile(`\((https?://[^)]+)\)`)
	bareURL  = regexp.MustCompile(`(https?://\S+)`)
	ruleRe   = regexp.MustCompile(`^-{3,}$`)
	ghOwner  = regexp.MustCompile(`(?i)^https://github\.com/([^/]+)`)
)

// ParseCatalog reads the catalog README's tables (skills.ts
// parseCatalogMarkdown): rows need three cells and a link; the rest is dropped.
func ParseCatalog(md string) []CatalogSkill {
	var out []CatalogSkill
	cat := "Skills"
	seen := map[string]bool{}
	for _, raw := range strings.Split(md, "\n") {
		line := strings.TrimSpace(raw)
		if m := headRe.FindStringSubmatch(line); m != nil {
			c := mdLinkRe.ReplaceAllString(m[1], "$1")
			c = strings.NewReplacer("*", "", "_", "", "`", "").Replace(c)
			c = strings.TrimLeftFunc(c, func(r rune) bool { return unicode.IsSpace(r) || unicode.Is(unicode.So, r) || r == '️' })
			if c = strings.TrimSpace(c); c != "" {
				cat = c
			}
			continue
		}
		if !strings.HasPrefix(line, "|") {
			continue
		}
		cells := strings.Split(line, "|")
		if len(cells) < 5 {
			continue
		}
		cells = cells[1 : len(cells)-1]
		for i := range cells {
			cells[i] = strings.TrimSpace(cells[i])
		}
		if ruleRe.MatchString(strings.ReplaceAll(cells[0], ":", "")) {
			continue
		}
		strip := strings.NewReplacer("*", "", "`", "")
		name := strings.TrimSpace(strip.Replace(cells[0]))
		desc := strings.TrimSpace(strip.Replace(cells[1]))
		lm := parenURL.FindStringSubmatch(cells[2])
		if lm == nil {
			lm = bareURL.FindStringSubmatch(cells[2])
		}
		if name == "" || lm == nil {
			continue
		}
		u := strings.TrimSpace(lm[1])
		if seen[name+"|"+u] {
			continue
		}
		seen[name+"|"+u] = true
		owner := "other"
		if o := ghOwner.FindStringSubmatch(u); o != nil {
			owner = strings.ToLower(o[1])
		}
		out = append(out, CatalogSkill{Name: name, Description: desc, URL: u, Category: cat, Owner: owner})
	}
	return out
}

// Search: best matches for some words (skillRequests.ts searchCatalog).
func Search(list []CatalogSkill, query string, n int) []CatalogSkill {
	words := strings.Fields(strings.ToLower(query))
	if len(words) == 0 {
		if len(list) > n {
			return list[:n]
		}
		return list
	}
	type scored struct {
		c CatalogSkill
		s int
	}
	var hits []scored
	for _, c := range list {
		name := strings.ToLower(c.Name)
		hay := strings.ToLower(c.Description + " " + c.Category + " " + c.Owner)
		s := 0
		for _, w := range words {
			switch {
			case name == w:
				s += 5
			case strings.Contains(name, w):
				s += 3
			case strings.Contains(hay, w):
				s++
			}
		}
		if s > 0 {
			hits = append(hits, scored{c, s})
		}
	}
	for i := 1; i < len(hits); i++ { // stable insertion sort: few hits
		for j := i; j > 0 && (hits[j].s > hits[j-1].s || hits[j].s == hits[j-1].s && hits[j].c.Name < hits[j-1].c.Name); j-- {
			hits[j], hits[j-1] = hits[j-1], hits[j]
		}
	}
	var out []CatalogSkill
	for i := 0; i < len(hits) && i < n; i++ {
		out = append(out, hits[i].c)
	}
	return out
}

// FindInListings: a skill by name across listings, the official one first.
func FindInListings(ls []*Listing, name string) (CatalogSkill, bool) {
	n := strings.ToLower(strings.TrimSpace(name))
	var first *CatalogSkill
	for _, l := range ls {
		for i := range l.Skills {
			c := l.Skills[i]
			if strings.ToLower(c.Name) != n {
				continue
			}
			if c.Owner == OfficialOwner {
				return c, true
			}
			if first == nil {
				first = &c
			}
		}
	}
	if first != nil {
		return *first, true
	}
	return CatalogSkill{}, false
}

var textClient = &http.Client{Timeout: 30 * time.Second}

// getText GETs an https URL, at most limit bytes.
func getText(u string, limit int64) ([]byte, error) {
	if !strings.HasPrefix(u, "https://") {
		return nil, fmt.Errorf("%s: only https", u)
	}
	req, err := http.NewRequest("GET", u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "sb-skills")
	resp, err := textClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("%s: %s", u, resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("%s: larger than %d MB", u, limit>>20)
	}
	return b, nil
}
