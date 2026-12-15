package policy

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"

	"scranton-branch-herdr/internal/hive"
)

// expandHome turns a leading ~ into the user's home.
func expandHome(s string) string {
	if s == "~" || strings.HasPrefix(s, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, s[1:])
		}
	}
	return s
}

func slash(s string) string { return strings.ReplaceAll(s, "\\", "/") }

// globRe compiles a path glob: ** crosses folders, * and ? stay inside one.
// A glob with no wildcard names a folder and everything under it, and so
// does one ending in /**.
func globRe(glob string) (*regexp.Regexp, error) {
	g := slash(expandHome(glob))
	var b strings.Builder
	b.WriteString("^")
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		b.WriteString("(?i)")
	}
	rs := []rune(g)
	wild := false
	for i := 0; i < len(rs); i++ {
		switch r := rs[i]; r {
		case '*':
			wild = true
			if i+1 < len(rs) && rs[i+1] == '*' {
				i++
				b.WriteString(".*")
			} else {
				b.WriteString("[^/]*")
			}
		case '?':
			wild = true
			b.WriteString("[^/]")
		default:
			b.WriteString(regexp.QuoteMeta(string(r)))
		}
	}
	s := b.String()
	if !wild {
		s = strings.TrimRight(s, "/") + "(?:/.*)?"
	} else if strings.HasSuffix(g, "/**") {
		// "dir/**" is the folder itself too.
		s = strings.TrimSuffix(s, "/.*") + "(?:/.*)?"
	}
	return regexp.Compile(s + "$")
}

// pathForms: the path as given and with links resolved: a label on the real
// folder holds for a link to it.
func pathForms(path string) []string {
	p := filepath.Clean(expandHome(path))
	out := []string{slash(p)}
	if r, err := filepath.EvalSymlinks(p); err == nil && slash(r) != out[0] {
		out = append(out, slash(r))
	}
	return out
}

// LevelOfPath is the highest level any matching label gives path, or the
// default label.
func (p *Policy) LevelOfPath(path string) string {
	best := ""
	forms := pathForms(path)
	for _, l := range p.Labels.Paths {
		re, err := globRe(l.Glob)
		if err != nil {
			continue
		}
		for _, f := range forms {
			if re.MatchString(f) && (best == "" || p.Rank(l.Level) > p.Rank(best)) {
				best = l.Level
			}
		}
	}
	if best == "" {
		return p.DefaultLab()
	}
	return best
}

// globBase is the folder a label's glob starts at (without wildcards): what
// to hide, or "" when the glob has no fixed start.
func globBase(glob string) string {
	g := slash(expandHome(glob))
	for _, suf := range []string{"/**", "/*"} {
		g = strings.TrimSuffix(g, suf)
	}
	return g
}

// HiddenPaths lists the existing files and folders labelled above level:
// what the sandbox hides and the guard denies for an agent cleared at level.
// Globs with wildcards are expanded against the disk (** as *).
func (p *Policy) HiddenPaths(level string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(s string) {
		s = filepath.FromSlash(s)
		if seen[s] {
			return
		}
		if _, err := os.Lstat(s); err == nil {
			seen[s] = true
			out = append(out, s)
		}
	}
	for _, l := range p.Labels.Paths {
		if !p.Above(l.Level, level) {
			continue
		}
		base := globBase(l.Glob)
		if strings.ContainsAny(base, "*?") {
			ms, _ := filepath.Glob(filepath.FromSlash(strings.ReplaceAll(base, "**", "*")))
			for _, m := range ms {
				add(m)
			}
			continue
		}
		add(base)
		// A link to it is hidden too, but the target is what matters: the
		// real path as well.
		if r, err := filepath.EvalSymlinks(filepath.FromSlash(base)); err == nil {
			add(slash(r))
		}
	}
	sort.Strings(out)
	return out
}

// ---- deliverables ----

func deliverablesPath(h *hive.Hive) string { return filepath.Join(Dir(h), "deliverables.json") }

// DeliverableLevel is the level of research/<topic>: a recorded label (the
// writer's clearance), else a policy glob, else the default label.
func (p *Policy) DeliverableLevel(h *hive.Hive, topic string) string {
	best := ""
	pick := func(lv string) {
		if p.Rank(lv) >= 0 && (best == "" || p.Rank(lv) > p.Rank(best)) {
			best = lv
		}
	}
	if m := loadDeliverables(h); m != nil {
		pick(m[topic])
	}
	for _, l := range p.Labels.Deliverables {
		if re, err := globRe("/" + strings.TrimPrefix(slash(l.Glob), "/")); err == nil && re.MatchString("/"+topic) {
			pick(l.Level)
		}
	}
	if best == "" {
		return p.DefaultLab()
	}
	return best
}

func loadDeliverables(h *hive.Hive) map[string]string {
	m := map[string]string{}
	if b, err := os.ReadFile(deliverablesPath(h)); err == nil {
		_ = jsonUnmarshal(b, &m)
	}
	return m
}

// topicOf: "research/<topic>/…" under the hive → topic ("" otherwise).
func topicOf(h *hive.Hive, path string) string {
	rel, err := filepath.Rel(filepath.Join(h.Root, "research"), path)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return ""
	}
	return strings.Split(filepath.ToSlash(rel), "/")[0]
}

// RecordDeliverable labels the deliverable folder a write touched with the
// writer's clearance (never lowering a label). Called by the write hook.
func RecordDeliverable(h *hive.Hive, agent, path string) {
	p, err := Load(h)
	if err != nil || p == nil {
		return
	}
	topic := topicOf(h, path)
	if topic == "" {
		return
	}
	defer h.Lock("policy-deliv")()
	m := loadDeliverables(h)
	lv := ClearanceOf(h, p, agent)
	if cur := m[topic]; cur != "" && !p.Above(lv, cur) {
		return
	}
	m[topic] = lv
	_ = writeJSON(deliverablesPath(h), m)
	WriteView(h)
}

// LabelDeliverable sets a deliverable folder's level by hand (the human).
func LabelDeliverable(h *hive.Hive, p *Policy, topic, level string) error {
	if p.Rank(level) < 0 {
		return fmt.Errorf("unknown level %q", level)
	}
	topic = strings.Trim(topic, "/")
	if topic == "" || strings.ContainsAny(topic, `/\`) {
		return fmt.Errorf("a deliverable is a folder directly under research/")
	}
	defer h.Lock("policy-deliv")()
	m := loadDeliverables(h)
	m[topic] = level
	err := writeJSON(deliverablesPath(h), m)
	WriteView(h)
	return err
}

// HiddenDeliverables lists the research folders above level.
func (p *Policy) HiddenDeliverables(h *hive.Hive, level string) []string {
	ents, _ := os.ReadDir(filepath.Join(h.Root, "research"))
	var out []string
	for _, e := range ents {
		if p.Above(p.DeliverableLevel(h, e.Name()), level) {
			out = append(out, filepath.Join(h.Root, "research", e.Name()))
		}
	}
	return out
}

// DeniedFor is everything hidden from agent right now: labelled paths and
// deliverables above its clearance. nil when the office has no policy.
func DeniedFor(h *hive.Hive, agent string) []string {
	p, err := Load(h)
	if err != nil || p == nil {
		return nil
	}
	lv := ClearanceOf(h, p, agent)
	return append(p.HiddenPaths(lv), p.HiddenDeliverables(h, lv)...)
}
