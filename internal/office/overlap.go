package office

// Overlap between agents' branches: which files two agents both changed
// and which of them would conflict if both were merged. Cheap enough for a
// tick: each pair is computed again only when one of the branches (or its
// base) moved, from a cache beside the worktrees. A new conflict is mailed
// to the orchestrator once, with a suggested merge order.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"scranton-branch-herdr/internal/hive"
)

// Overlap is two agents' branches touching the same files.
type Overlap struct {
	A         string   `json:"a"`
	B         string   `json:"b"`
	Files     []string `json:"files"`               // both changed them
	Conflicts []string `json:"conflicts,omitempty"` // and these would conflict
}

// With is the other agent of the pair.
func (o Overlap) With(agent string) string {
	if o.A == agent {
		return o.B
	}
	return o.A
}

type branchFiles struct {
	Key   string   `json:"key"` // head and base commits
	Repo  string   `json:"repo"`
	Head  string   `json:"head"`
	Files []string `json:"files"`
}

type pairCache struct {
	Key       string   `json:"key"`
	Files     []string `json:"files"`
	Conflicts []string `json:"conflicts,omitempty"`
}

type overlapCache struct {
	Branches map[string]branchFiles `json:"branches"`
	Pairs    map[string]pairCache   `json:"pairs"`
	Told     map[string]bool        `json:"told"` // conflicts god already heard of
}

func overlapCachePath(h *hive.Hive) string { return filepath.Join(WorktreeRoot(h), ".overlaps.json") }

func loadOverlapCache(h *hive.Hive) *overlapCache {
	c := &overlapCache{}
	if b, err := os.ReadFile(overlapCachePath(h)); err == nil {
		_ = json.Unmarshal(b, c)
	}
	if c.Branches == nil {
		c.Branches = map[string]branchFiles{}
	}
	if c.Pairs == nil {
		c.Pairs = map[string]pairCache{}
	}
	if c.Told == nil {
		c.Told = map[string]bool{}
	}
	return c
}

// changedFiles: what the agent's branch committed since it left its base.
func changedFiles(h *hive.Hive, name string, c *overlapCache) (branchFiles, bool) {
	m, err := ReadWorktreeMeta(h, name)
	if err != nil || Worktree(h, name) == "" {
		return branchFiles{}, false
	}
	head, err := git(m.Repo, "rev-parse", "--verify", "refs/heads/"+m.Branch)
	if err != nil {
		return branchFiles{}, false
	}
	base, err := git(m.Repo, "rev-parse", "--verify", baseRef(m, "")+"^{commit}")
	if err != nil {
		return branchFiles{}, false
	}
	key := head + " " + base
	if old, ok := c.Branches[name]; ok && old.Key == key && old.Repo == m.Repo {
		return old, true
	}
	bf := branchFiles{Key: key, Repo: m.Repo, Head: head}
	if mb, err := git(m.Repo, "merge-base", base, head); err == nil {
		if out, err := gitOut(m.Repo, nil, "diff", "--name-only", "-z", "--no-renames", mb, head); err == nil {
			for _, f := range strings.Split(out, "\x00") {
				if f != "" {
					bf.Files = append(bf.Files, f)
				}
			}
		}
	}
	sort.Strings(bf.Files)
	c.Branches[name] = bf
	return bf, true
}

// Overlaps computes every pair of agent branches (of one repository) that
// changed the same files, and their conflicts; the cache is kept.
func Overlaps(h *hive.Hive) []Overlap {
	c := loadOverlapCache(h)
	out := overlaps(h, c)
	saveOverlapCache(h, c)
	return out
}

func saveOverlapCache(h *hive.Hive, c *overlapCache) {
	if _, err := os.Stat(WorktreeRoot(h)); err == nil {
		_ = hive.WriteJSONAtomic(overlapCachePath(h), c)
	}
}

func overlaps(h *hive.Hive, c *overlapCache) []Overlap {
	agents := AgentBranches(h)
	files := map[string]branchFiles{}
	for _, a := range agents {
		if bf, ok := changedFiles(h, a, c); ok {
			files[a] = bf
		}
	}
	for n := range c.Branches { // fired agents
		if _, ok := files[n]; !ok {
			delete(c.Branches, n)
		}
	}
	var out []Overlap
	seen := map[string]bool{}
	for i, a := range agents {
		for _, b := range agents[i+1:] {
			fa, okA := files[a]
			fb, okB := files[b]
			if !okA || !okB || fa.Repo != fb.Repo {
				continue
			}
			pk := a + "|" + b
			seen[pk] = true
			key := fa.Key + " " + fb.Key
			if pc, ok := c.Pairs[pk]; ok && pc.Key == key {
				if len(pc.Files) > 0 {
					out = append(out, Overlap{A: a, B: b, Files: pc.Files, Conflicts: pc.Conflicts})
				}
				continue
			}
			pc := pairCache{Key: key}
			for _, f := range fa.Files {
				if _, found := slices.BinarySearch(fb.Files, f); found {
					pc.Files = append(pc.Files, f)
				}
			}
			if len(pc.Files) > 0 {
				pc.Conflicts, _ = MergeConflicts(fa.Repo, fa.Head, fb.Head)
			}
			c.Pairs[pk] = pc
			if len(pc.Files) > 0 {
				out = append(out, Overlap{A: a, B: b, Files: pc.Files, Conflicts: pc.Conflicts})
			}
		}
	}
	for k := range c.Pairs {
		if !seen[k] {
			delete(c.Pairs, k)
		}
	}
	return out
}

// MergeOrder suggests in which order to merge the agents with conflicts:
// the smallest change first (fewest files), so the others rebase onto less.
func MergeOrder(h *hive.Hive, ov []Overlap) []string { return mergeOrder(loadOverlapCache(h), ov) }

func mergeOrder(c *overlapCache, ov []Overlap) []string {
	size := map[string]int{}
	for _, o := range ov {
		if len(o.Conflicts) == 0 {
			continue
		}
		for _, a := range []string{o.A, o.B} {
			size[a] = len(c.Branches[a].Files)
		}
	}
	order := make([]string, 0, len(size))
	for a := range size {
		order = append(order, a)
	}
	sort.Slice(order, func(i, j int) bool {
		if size[order[i]] != size[order[j]] {
			return size[order[i]] < size[order[j]]
		}
		return order[i] < order[j]
	})
	return order
}

// CheckOverlaps computes the overlaps and mails the orchestrator about
// every conflict it has not heard of (once per pair and set of files).
// It returns the overlaps and how many conflicts were mailed.
func CheckOverlaps(h *hive.Hive) ([]Overlap, int) {
	c := loadOverlapCache(h)
	ov := overlaps(h, c)
	god := h.Office().Orchestrator
	told, live := 0, map[string]bool{}
	var order []string
	for _, o := range ov {
		if len(o.Conflicts) == 0 {
			continue
		}
		key := o.A + "|" + o.B + "|" + strings.Join(o.Conflicts, ",")
		live[key] = true
		if c.Told[key] || god == "" {
			continue
		}
		if order == nil {
			order = mergeOrder(c, ov)
		}
		c.Told[key] = true
		told++
		h.Send(map[string]any{"to": god, "act": "inform", "requires_reply": false,
			"subject": fmt.Sprintf("[conflict] %s and %s: %d file(s)", o.A, o.B, len(o.Conflicts)), "body": conflictMail(o, order)}, "system", nil)
		h.Log(map[string]any{"kind": "branch-conflict", "a": o.A, "b": o.B, "files": o.Conflicts})
	}
	for k := range c.Told { // resolved: a new conflict there is news again
		if !live[k] {
			delete(c.Told, k)
		}
	}
	saveOverlapCache(h, c)
	return ov, told
}

func conflictMail(o Overlap, order []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "The branches of %s and %s would conflict when both are merged, in:\n", o.A, o.B)
	for _, f := range o.Conflicts {
		fmt.Fprintf(&b, "- %s\n", f)
	}
	if len(order) > 1 {
		fmt.Fprintf(&b, "\nSuggested merge order (smallest change first): %s. ", strings.Join(order, ", then "))
		fmt.Fprintf(&b, "After the first is merged, ask the next to merge the base into its branch and resolve these files before you file its merge_request.")
	}
	b.WriteString("\nOr split the work so they stop touching the same files. Read both with branch_diff.")
	return b.String()
}
