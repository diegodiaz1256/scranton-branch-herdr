// Package skills: the office's agent skills (folders holding a SKILL.md),
// ported from Scranton Branch (src/main/skills.ts, skillArchive.ts,
// skillMarketplaces.ts, shared/skillRequests.ts).
//
//	hive/skills/office.json        the office skills and who gets them
//	hive/skills/store/<dir>/       one installed copy of each
//	hive/skills/marketplaces.json  the human's own marketplaces
//	hive/skills/cache/             catalog and marketplace listings
//	hive/.skills/<agent>/          what one agent gets (sync.go): a Claude
//	                               Code plugin folder (skills/<dir>/SKILL.md)
//
// The bundled office skills ship inside the binary (bundled/, adapted from
// the original app's resources/skills to what sb's agents have) and reach
// every agent. None of these
// folders is writable by an agent: the hive root is outside every sandbox's
// writable set, so a skill an agent loads is one sb (or the human) put there.
//
// A skill is instructions that run with the agent's tools, so every source
// is handled as hostile: safe names only, no links followed or created,
// sizes capped before anything is written, staged then moved into place.
package skills

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"scranton-branch-herdr/internal/hive"
)

//go:embed bundled
var bundledFS embed.FS

// Limits bound one skill (skills.ts SKILL_LIMITS) and its download.
type Limits struct {
	MaxBytes int64
	MaxFiles int
}

// DefaultLimits: skills that ship data and scripts run to a few MB; 50 MB
// leaves room without letting a "skill" be a dataset.
var DefaultLimits = Limits{MaxBytes: 50 << 20, MaxFiles: 5000}

const (
	maxArchiveBytes = 200 << 20 // the compressed download a skill is taken from
	maxFolderDepth  = 16
)

// Info is one skill as the list and the TUI show it.
type Info struct {
	Name        string   `json:"name"`
	Dir         string   `json:"dir"`
	Description string   `json:"description"`
	Scope       string   `json:"scope"` // bundled | office
	Agents      []string `json:"agents"`
	Source      string   `json:"source,omitempty"`
	Path        string   `json:"path,omitempty"` // the SKILL.md (office skills)
}

// Entry is one office skill in office.json.
type Entry struct {
	Name    string   `json:"name"`
	Source  string   `json:"source"`
	Owner   string   `json:"owner,omitempty"`
	Dir     string   `json:"dir"`
	Agents  []string `json:"agents"` // agent ids, or ["*"] for every agent
	AddedAt string   `json:"addedAt"`
}

// Office is hive/skills/office.json.
type Office struct {
	Skills map[string]Entry `json:"skills"` // keyed by Dir
}

func Root(h *hive.Hive) string       { return filepath.Join(h.Root, "skills") }
func StoreDir(h *hive.Hive) string   { return filepath.Join(Root(h), "store") }
func officePath(h *hive.Hive) string { return filepath.Join(Root(h), "office.json") }

// Load reads office.json (missing: empty).
func Load(h *hive.Hive) (Office, error) {
	o := Office{Skills: map[string]Entry{}}
	b, err := hive.ReadNoFollow(h.Root, officePath(h))
	if errors.Is(err, os.ErrNotExist) {
		return o, nil
	}
	if err != nil {
		return o, err
	}
	var raw Office
	if err := json.Unmarshal(b, &raw); err != nil {
		return o, fmt.Errorf("%s: %w", officePath(h), err)
	}
	for k, e := range raw.Skills {
		if SafeDirName(k) != k || e.Dir != k {
			continue // hand-edited into something unsafe: ignored
		}
		var ag []string
		for _, a := range e.Agents {
			if a == "*" || hive.NameRe.MatchString(a) {
				ag = append(ag, a)
			}
		}
		e.Agents = ag
		o.Skills[k] = e
	}
	return o, nil
}

// Save writes office.json.
func Save(h *hive.Hive, o Office) error {
	b, err := json.MarshalIndent(o, "", "  ")
	if err != nil {
		return err
	}
	return hive.WriteNoFollow(h.Root, officePath(h), append(b, '\n'), 0o644)
}

// Reaches: does this office skill go to this agent?
func (e Entry) Reaches(agent string) bool {
	for _, a := range e.Agents {
		if a == "*" || a == agent {
			return true
		}
	}
	return false
}

var (
	fmRe     = regexp.MustCompile(`(?s)^---\r?\n(.*?)\r?\n---`)
	nameRe   = regexp.MustCompile(`(?m)^name:\s*(.+)$`)
	blockRe  = regexp.MustCompile(`(?m)^description:\s*[|>]-?[ \t]*\r?\n((?:[ \t]+.*(?:\r?\n|$))+)`)
	inlineRe = regexp.MustCompile(`(?m)^description:\s*(.+)$`)
)

// Frontmatter pulls name and description out of a SKILL.md (skills.ts
// parseSkillFrontmatter): not a YAML parser, but a `description: |` block
// is read whole, not cut at its first line.
func Frontmatter(md string) (name, desc string) {
	m := fmRe.FindStringSubmatch(md)
	if m == nil {
		return "", ""
	}
	body := m[1]
	unq := func(s string) string { return strings.Trim(strings.TrimSpace(s), `"'`) }
	if n := nameRe.FindStringSubmatch(body); n != nil {
		name = unq(n[1])
	}
	if b := blockRe.FindStringSubmatch(body); b != nil {
		var parts []string
		for _, l := range strings.Split(b[1], "\n") {
			if l = strings.TrimSpace(l); l != "" {
				parts = append(parts, l)
			}
		}
		desc = strings.Join(parts, " ")
	} else if d := inlineRe.FindStringSubmatch(body); d != nil {
		desc = unq(d[1])
	}
	return name, desc
}

var (
	dirNameRe  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	winReserve = regexp.MustCompile(`(?i)^(con|prn|aux|nul|com\d|lpt\d)(\..*)?$`)
	badChars   = regexp.MustCompile(`[<>"|?*\x00-\x1f]`)
)

// SafeDirName: a folder name sb will create, or "" (skills.ts
// safeSkillDirName). Refused, never massaged into safety.
func SafeDirName(raw string) string {
	s := strings.TrimSpace(raw)
	if i := strings.LastIndex(s, "/"); i >= 0 {
		s = s[i+1:]
	}
	if s == "." || s == ".." || !dirNameRe.MatchString(s) || strings.Contains(s, "..") {
		return ""
	}
	return s
}

// SafeRelPath is a relative path from an archive or a folder that sb will
// create, as clean forward-slash segments, or "" (skillArchive.ts
// safeRelPath): no absolute paths, no `..`, no backslashes or drive colons,
// no names Windows cannot hold.
func SafeRelPath(rel string) string {
	if rel == "" || strings.ContainsAny(rel, "\x00\\:") || strings.HasPrefix(rel, "/") {
		return ""
	}
	var segs []string
	for _, s := range strings.Split(rel, "/") {
		if s == "" {
			continue
		}
		if s == "." || s == ".." || winReserve.MatchString(s) || badChars.MatchString(s) ||
			strings.HasSuffix(s, " ") || strings.HasSuffix(s, ".") {
			return ""
		}
		segs = append(segs, s)
	}
	return strings.Join(segs, "/")
}

// Bundled lists the skills that ship with sb.
func Bundled() []Info {
	ents, _ := fs.ReadDir(bundledFS, "bundled")
	var out []Info
	for _, e := range ents {
		if !e.IsDir() {
			continue
		}
		b, err := fs.ReadFile(bundledFS, "bundled/"+e.Name()+"/SKILL.md")
		if err != nil {
			continue
		}
		n, d := Frontmatter(string(b))
		out = append(out, Info{Name: orStr(n, e.Name()), Dir: e.Name(), Description: d, Scope: "bundled", Agents: []string{"*"}})
	}
	return out
}

// BundledSkillMD is a bundled skill's SKILL.md.
func BundledSkillMD(dir string) ([]byte, error) {
	if SafeDirName(dir) != dir {
		return nil, fs.ErrNotExist
	}
	return fs.ReadFile(bundledFS, "bundled/"+dir+"/SKILL.md")
}

// List is every skill of the office: office skills first (they shadow a
// bundled one of the same folder name), then the bundled ones.
func List(h *hive.Hive) ([]Info, error) {
	o, err := Load(h)
	var out []Info
	for _, e := range o.Skills {
		md := filepath.Join(StoreDir(h), e.Dir, "SKILL.md")
		desc := ""
		if b, rerr := hive.ReadNoFollow(h.Root, md); rerr == nil {
			_, desc = Frontmatter(string(b))
		}
		out = append(out, Info{Name: orStr(e.Name, e.Dir), Dir: e.Dir, Description: desc, Scope: "office", Agents: e.Agents, Source: e.Source, Path: md})
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	for _, b := range Bundled() {
		if _, shadow := o.Skills[b.Dir]; !shadow {
			out = append(out, b)
		}
	}
	return out, err
}

// SkillMD is the SKILL.md text of a listed skill (the TUI preview).
func SkillMD(h *hive.Hive, s Info) string {
	var b []byte
	var err error
	if s.Scope == "bundled" {
		b, err = BundledSkillMD(s.Dir)
	} else {
		b, err = hive.ReadNoFollow(h.Root, filepath.Join(StoreDir(h), s.Dir, "SKILL.md"))
	}
	if err != nil {
		return "(" + err.Error() + ")"
	}
	return string(b)
}

// find resolves a name or folder name to an office entry key.
func find(o Office, name string) string {
	n := strings.ToLower(strings.TrimSpace(name))
	for k, e := range o.Skills {
		if strings.ToLower(k) == n || strings.ToLower(e.Name) == n {
			return k
		}
	}
	return ""
}

func isBundled(name string) bool {
	n := strings.ToLower(strings.TrimSpace(name))
	for _, b := range Bundled() {
		if strings.ToLower(b.Dir) == n || strings.ToLower(b.Name) == n {
			return true
		}
	}
	return false
}

// CleanAgents checks agent ids ("*" = everyone, and wins).
func CleanAgents(list []string) ([]string, error) {
	var out []string
	seen := map[string]bool{}
	for _, a := range list {
		a = strings.TrimSpace(a)
		if a == "" || seen[a] {
			continue
		}
		if a == "*" || a == "all" || a == "everyone" {
			return []string{"*"}, nil
		}
		if !hive.NameRe.MatchString(a) {
			return nil, fmt.Errorf("%q is not an agent id", a)
		}
		seen[a] = true
		out = append(out, a)
	}
	return out, nil
}

// Enable gives an office skill to more agents ("*": everyone).
func Enable(h *hive.Hive, name string, agents []string) (Entry, error) {
	ag, err := CleanAgents(agents)
	if err != nil {
		return Entry{}, err
	}
	if len(ag) == 0 {
		return Entry{}, errors.New("name the agents (or * for everyone)")
	}
	o, err := Load(h)
	if err != nil {
		return Entry{}, err
	}
	k := find(o, name)
	if k == "" {
		if isBundled(name) {
			return Entry{}, fmt.Errorf("%s is a bundled skill: every agent has it", name)
		}
		return Entry{}, fmt.Errorf("%s is not an office skill (sb skills list)", name)
	}
	e := o.Skills[k]
	if contains(e.Agents, "*") || contains(ag, "*") {
		e.Agents = []string{"*"}
	} else {
		for _, a := range ag {
			if !contains(e.Agents, a) {
				e.Agents = append(e.Agents, a)
			}
		}
	}
	o.Skills[k] = e
	return e, Save(h, o)
}

// Disable takes an office skill away from agents (none named, or "*":
// from everyone). It stays installed; Remove deletes it.
func Disable(h *hive.Hive, name string, agents []string) (Entry, error) {
	ag, err := CleanAgents(agents)
	if err != nil {
		return Entry{}, err
	}
	o, err := Load(h)
	if err != nil {
		return Entry{}, err
	}
	k := find(o, name)
	if k == "" {
		return Entry{}, fmt.Errorf("%s is not an office skill", name)
	}
	e := o.Skills[k]
	switch {
	case len(ag) == 0 || contains(ag, "*"):
		e.Agents = []string{}
	case contains(e.Agents, "*"):
		return Entry{}, fmt.Errorf("%s reaches everyone: disable it for * first, then enable the agents that keep it", k)
	default:
		var left []string
		for _, a := range e.Agents {
			if !contains(ag, a) {
				left = append(left, a)
			}
		}
		e.Agents = left
	}
	o.Skills[k] = e
	return e, Save(h, o)
}

// SetAgents replaces who gets an office skill (the TUI's enable form).
func SetAgents(h *hive.Hive, name string, agents []string) (Entry, error) {
	ag, err := CleanAgents(agents)
	if err != nil {
		return Entry{}, err
	}
	o, err := Load(h)
	if err != nil {
		return Entry{}, err
	}
	k := find(o, name)
	if k == "" {
		return Entry{}, fmt.Errorf("%s is not an office skill", name)
	}
	e := o.Skills[k]
	e.Agents = append([]string{}, ag...)
	o.Skills[k] = e
	return e, Save(h, o)
}

// Remove deletes an office skill: its entry and its stored copy. Agents
// lose it at their next start (a copy the human changed is kept). A
// bundled skill cannot be removed. It refuses anything it cannot prove is
// a skill folder inside the store (skills.ts uninstallSkill).
func Remove(h *hive.Hive, name string) (Entry, error) {
	o, err := Load(h)
	if err != nil {
		return Entry{}, err
	}
	k := find(o, name)
	if k == "" {
		if isBundled(name) {
			return Entry{}, fmt.Errorf("%s ships with sb and cannot be removed", name)
		}
		return Entry{}, fmt.Errorf("%s is not an office skill", name)
	}
	e := o.Skills[k]
	target := filepath.Join(StoreDir(h), k)
	if err := hive.SafeDir(h.Root, StoreDir(h), false); err == nil {
		if st, err := os.Lstat(target); err == nil {
			if !st.IsDir() {
				return Entry{}, fmt.Errorf("%s is not a folder: refusing to delete it", target)
			}
			if st, err := os.Lstat(filepath.Join(target, "SKILL.md")); err != nil || !st.Mode().IsRegular() {
				return Entry{}, fmt.Errorf("%s has no SKILL.md: refusing to delete it", target)
			}
			if err := os.RemoveAll(target); err != nil {
				return Entry{}, err
			}
		}
	}
	delete(o.Skills, k)
	return e, Save(h, o)
}

func contains(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

func orStr(s, d string) string {
	if strings.TrimSpace(s) == "" {
		return d
	}
	return s
}

func now() string { return time.Now().UTC().Format(time.RFC3339) }
