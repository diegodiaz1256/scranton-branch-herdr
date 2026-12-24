package office

// The branches of a repository as a tree: what each was cut from, and which
// agents have it checked out. Git does not record a branch's parent; it is
// worked out from what is known, best first: the branch whose tip its own
// history runs through, the one its sb worktree was cut from, its merge
// request's target, what its reflog says it was created from. Without any of
// them it hangs from the main branch. Read only.

import (
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"scranton-branch-herdr/internal/hive"
)

const (
	maxTree      = 40   // branches of a repository in the tree besides its rows
	maxTreeGraph = 5000 // commits read that are not in the main branch
)

// BranchNode is a branch in the tree; its row, plus where it hangs.
type BranchNode struct {
	BranchStatus
	Guide   string    `json:"guide"`            // "│  ├─ ", "" for a root
	Parent  string    `json:"parent,omitempty"` // the branch it was cut from
	Own     int       `json:"own"`              // commits Parent lacks
	At      time.Time `json:"at,omitzero"`      // its last commit
	Subject string    `json:"subject,omitempty"`
	Shares  string    `json:"shares,omitempty"` // a branch it has commits in common with that main lacks, when neither is known to come from the other
	SharesN int       `json:"shares_n,omitempty"`
}

// BranchTree is a repository's, in the order it is drawn.
type BranchTree struct {
	Group      string       `json:"group"` // the RepoGroup's Key
	Nodes      []BranchNode `json:"nodes"`
	Merged     []string     `json:"merged,omitempty"` // local branches wholly in the main one, nobody on them
	More       int          `json:"more,omitempty"`   // older local branches left out
	RemoteOnly int          `json:"remote_only,omitempty"`
}

// commitGraph is the commits of a clone that its main branch lacks.
type commitGraph struct {
	key     string
	parents map[string][]string
	cut     bool // more than maxTreeGraph: the oldest are missing
	anc     map[string]map[string]bool
}

var graphs = struct {
	sync.Mutex
	m map[string]*commitGraph // by clone folder
}{m: map[string]*commitGraph{}}

// graphOf reads the graph of these commits without what mains have; it is
// read again only when a branch moved.
func graphOf(dir string, tips, mains []string) *commitGraph {
	args := []string{"rev-list", "--parents", "--ignore-missing", "--max-count=" + strconv.Itoa(maxTreeGraph)}
	args = append(args, slices.Compact(slices.Sorted(slices.Values(tips)))...)
	for _, m := range mains {
		args = append(args, "^"+m)
	}
	key := strings.Join(args, " ")
	graphs.Lock()
	defer graphs.Unlock()
	if g := graphs.m[dir]; g != nil && g.key == key {
		return g
	}
	g := &commitGraph{key: key, parents: map[string][]string{}, anc: map[string]map[string]bool{}}
	if len(tips) > 0 {
		out, err := gitOut(dir, nil, args...)
		if err != nil {
			g.cut, g.key = true, "" // asked again; nothing is called merged
		}
		for _, l := range strings.Split(out, "\n") {
			if f := strings.Fields(l); len(f) > 0 {
				g.parents[f[0]] = f[1:]
			}
		}
		g.cut = g.cut || len(g.parents) >= maxTreeGraph
	}
	graphs.m[dir] = g
	return g
}

// history is tip and all before it that main lacks.
func (g *commitGraph) history(tip string) map[string]bool {
	if s := g.anc[tip]; s != nil {
		return s
	}
	s := map[string]bool{}
	todo := []string{tip}
	for len(todo) > 0 {
		c := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		if ps, ok := g.parents[c]; ok && !s[c] {
			s[c] = true
			todo = append(todo, ps...)
		}
	}
	g.anc[tip] = s
	return s
}

// through reports whether old is a commit tip was built on: on its first
// parents, so not one that was only merged into it.
func (g *commitGraph) through(tip, old string) bool {
	for c := tip; ; {
		ps, ok := g.parents[c]
		if !ok || len(ps) == 0 {
			return false
		}
		if c = ps[0]; c == old {
			return true
		}
	}
}

// createdFrom is the branch the reflog says b was cut from ("": unknown).
func (c *clone) createdFrom(b, head string) string {
	key := c.dir + "\x00" + b + "\x00" + head
	created.Lock()
	defer created.Unlock()
	from, ok := created.m[key]
	if !ok {
		out, _ := gitOut(c.dir, nil, "reflog", "show", "--format=%gs", "refs/heads/"+b, "--")
		ls := strings.Split(strings.TrimSpace(out), "\n")
		from, _ = strings.CutPrefix(ls[len(ls)-1], "branch: Created from ")
		if from == ls[len(ls)-1] || from == "HEAD" {
			from = ""
		}
		from = strings.TrimPrefix(strings.TrimPrefix(from, "refs/heads/"), "refs/remotes/")
		if c.local[from] == "" {
			for _, r := range c.remotes {
				from = strings.TrimPrefix(from, r+"/")
			}
		}
		if len(created.m) > 1000 {
			clear(created.m)
		}
		created.m[key] = from
	}
	return from
}

var created = struct {
	sync.Mutex
	m map[string]string
}{m: map[string]string{}}

// tipInfo is when each branch's last commit was made, and its subject.
func (c *clone) tipInfo() map[string]BranchNode {
	out, _ := gitOut(c.dir, nil, "for-each-ref", "--format=%(objectname)%09%(committerdate:unix)%09%(contents:subject)", "refs/heads", "refs/remotes")
	m := map[string]BranchNode{}
	for _, l := range strings.Split(out, "\n") {
		if f := strings.SplitN(l, "\t", 3); len(f) == 3 {
			at, _ := strconv.ParseInt(f[1], 10, 64)
			m[f[0]] = BranchNode{At: time.Unix(at, 0), Subject: hive.Clean(f[2], 200)}
		}
	}
	return m
}

// mains are the commits taken as the main branch: the remote's and the
// local one, which may be ahead.
func (c *clone) mains() []string {
	var ms []string
	for _, s := range []string{c.commit(c.defRef), c.local[c.def]} {
		if s != "" && !slices.Contains(ms, s) {
			ms = append(ms, s)
		}
	}
	return ms
}

// BranchTrees is the tree of every repository r has.
func BranchTrees(h *hive.Hive, r OfficeRepos) []BranchTree {
	var out []BranchTree
	for _, g := range r.Groups {
		out = append(out, g.tree(h))
	}
	return out
}

func (g RepoGroup) tree(h *hive.Hive) BranchTree {
	t := BranchTree{Group: g.Key}
	type node struct {
		BranchNode
		g    *commitGraph
		c    *clone
		hist map[string]bool
		up   int // its parent's place in ns (-1: none)
	}
	var ns []node
	has := map[string]bool{}
	for _, s := range g.Rows {
		ns = append(ns, node{BranchNode: BranchNode{BranchStatus: s}})
		has[s.Branch] = true
	}
	remote := map[string]bool{}
	for _, c := range g.clones {
		if !has[g.Default] && g.Default != "" {
			if head := orDefault(c.local[g.Default], c.commit(c.defRef)); head != "" {
				s := BranchStatus{Kind: KindBranch, Group: g.Key, Repo: c.dir, Branch: g.Default, Head: head}
				c.base(&s, nil)
				c.pushed(&s)
				ns, has[g.Default] = append(ns, node{BranchNode: BranchNode{BranchStatus: s}, c: c}), true
			}
		}
		// Whose rows are this clone's: a worktree says its repository, a
		// branch where it was found.
		var tips []string
		for i := range ns {
			n := &ns[i]
			if n.c == nil && n.Head != "" && (n.Repo == c.dir || len(g.clones) == 1 || n.Branch != "" && c.local[n.Branch] == n.Head) {
				n.c = c
			}
			if n.c == c {
				tips = append(tips, n.Head)
			}
		}
		for _, head := range c.local {
			tips = append(tips, head)
		}
		gr, info := graphOf(c.dir, tips, c.mains()), c.tipInfo()
		var more []string
		for b, head := range c.local {
			switch {
			case has[b] || b == g.Default:
			case len(gr.parents[head]) > 0 || gr.cut:
				more = append(more, b)
			default:
				t.Merged = append(t.Merged, b)
			}
		}
		sort.Slice(more, func(i, j int) bool {
			a, b := info[c.local[more[i]]].At, info[c.local[more[j]]].At
			if !a.Equal(b) {
				return a.After(b)
			}
			return more[i] < more[j]
		})
		if len(more) > maxTree {
			t.More += len(more) - maxTree
			more = more[:maxTree]
		}
		for _, b := range more {
			s := BranchStatus{Kind: KindBranch, Group: g.Key, Repo: c.dir, Branch: b, Head: c.local[b]}
			c.base(&s, nil)
			c.pushed(&s)
			ns, has[b] = append(ns, node{BranchNode: BranchNode{BranchStatus: s}, c: c}), true
		}
		for i := range ns {
			if n := &ns[i]; n.c == c {
				n.g, n.hist = gr, gr.history(n.Head)
				n.At, n.Subject = info[n.Head].At, info[n.Head].Subject
			}
		}
		if len(c.remotes) > 0 {
			for r := range c.heads {
				if b, ok := strings.CutPrefix(r, c.remotes[0]+"/"); ok && b != "HEAD" && b != g.Default {
					remote[b] = true
				}
			}
		}
	}
	for b := range remote {
		if !has[b] && !slices.ContainsFunc(g.clones, func(c *clone) bool { return c.local[b] != "" }) {
			t.RemoteOnly++
		}
	}
	sort.Strings(t.Merged)
	t.Merged = slices.DeleteFunc(slices.Compact(t.Merged), func(b string) bool { return has[b] })

	// The parents. The first row of a branch stands for it.
	byName := map[string]int{}
	for i, n := range ns {
		if _, ok := byName[n.Branch]; !ok && n.Branch != "" {
			byName[n.Branch] = i
		}
	}
	root := -1
	if i, ok := byName[g.Default]; ok && g.Default != "" {
		root = i
	}
	for i := range ns {
		ns[i].up = root
	}
	if root >= 0 {
		ns[root].up = -1
	}
	hang := func(i, up int) bool {
		for u := up; u >= 0; u = ns[u].up {
			if u == i {
				return false // a circle
			}
		}
		ns[i].up = up
		return true
	}
	named := func(i int, b string) bool {
		up, ok := byName[b]
		return ok && up != root && up != i && ns[up].Branch != ns[i].Branch && hang(i, up)
	}
	for i := range ns {
		n := &ns[i]
		if i == root || n.Branch != "" && n.Branch == g.Default {
			continue
		}
		best := -1
		for j := range ns {
			p := &ns[j]
			if n.g != nil && p.g == n.g && p.Branch != "" && byName[p.Branch] == j && p.Head != n.Head && n.hist[p.Head] && n.g.through(n.Head, p.Head) &&
				(best < 0 || len(p.hist) > len(ns[best].hist)) {
				best = j
			}
		}
		if best >= 0 && hang(i, best) {
			continue
		}
		if n.Kind == "" {
			if m, err := ReadWorktreeMeta(h, n.Agent); err == nil && named(i, m.BaseBranch) {
				continue
			}
		}
		if n.MR.Open() && named(i, n.MR.Base) {
			continue
		}
		shares, with := 0, ""
		for j := range ns {
			p := &ns[j]
			if j == i || p.Branch == "" || p.Branch == n.Branch || len(p.hist) == 0 {
				continue
			}
			k := 0
			for c := range n.hist {
				if p.hist[c] {
					k++
				}
			}
			if k > shares {
				shares, with = k, p.Branch
			}
		}
		if shares == 0 || n.Branch != "" && n.c.local[n.Branch] != "" && named(i, n.c.createdFrom(n.Branch, n.Head)) {
			continue
		}
		n.Shares, n.SharesN = with, shares
	}
	kids := map[int][]int{}
	for i := range ns {
		n := &ns[i]
		kids[n.up] = append(kids[n.up], i)
		if n.up < 0 {
			n.Own = n.Ahead
			continue
		}
		p := ns[n.up]
		n.Parent = p.Branch
		for c := range n.hist {
			if !p.hist[c] {
				n.Own++
			}
		}
	}
	for i := range ns { // one that comes from the other needs no note
		n := &ns[i]
		if j, ok := byName[n.Shares]; ok && n.Shares != "" {
			for u := ns[j].up; u >= 0; u = ns[u].up {
				if u == i {
					n.Shares, n.SharesN = "", 0
					break
				}
			}
		}
	}

	// Drawn: where somebody works first, then the last touched.
	busy := map[int]bool{}
	for i := range ns {
		if len(ns[i].Here) > 0 {
			for u := i; u >= 0; u = ns[u].up {
				busy[u] = true
			}
		}
	}
	var draw func(i int, lead string, last, top bool)
	draw = func(i int, lead string, last, top bool) {
		n := ns[i].BranchNode
		next := lead
		switch {
		case top:
		case last:
			n.Guide, next = lead+"└─ ", lead+"   "
		default:
			n.Guide, next = lead+"├─ ", lead+"│  "
		}
		t.Nodes = append(t.Nodes, n)
		ks := kids[i]
		sort.SliceStable(ks, func(a, b int) bool {
			x, y := ks[a], ks[b]
			if busy[x] != busy[y] {
				return busy[x]
			}
			if !ns[x].At.Equal(ns[y].At) {
				return ns[x].At.After(ns[y].At)
			}
			return ns[x].Branch < ns[y].Branch
		})
		for k, j := range ks {
			draw(j, next, k == len(ks)-1, false)
		}
	}
	if root >= 0 {
		draw(root, "", false, true)
	}
	for _, i := range kids[-1] {
		if i != root {
			draw(i, "", false, true)
		}
	}
	return t
}
