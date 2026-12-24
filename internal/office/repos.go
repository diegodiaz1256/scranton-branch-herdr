package office

// The office's repositories as the Changes view shows them: the project
// folders, the folders the agents work in and their sb worktrees, grouped by
// repository, with the branch of each checkout, the branches pushed through
// the office's git access, those worked on lately, and their merge requests.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"scranton-branch-herdr/internal/hive"
)

// recentWork: how long a branch that is not checked out any more, or was
// pushed, stays listed without an open merge request.
const recentWork = 14 * 24 * time.Hour

// RepoRemote is a remote of a repository whose URL names a host.
type RepoRemote struct {
	Name string `json:"name"`
	Host string `json:"host"`
	Repo string `json:"repo"` // org/proj
}

// RepoGroup is one repository: every clone of it in the office.
type RepoGroup struct {
	Key     string         `json:"key"`
	Name    string         `json:"name"`             // org/proj, or the folder
	Path    string         `json:"path,omitempty"`   // its first checkout ("": only pushed to)
	Default string         `json:"default"`          // its main branch
	Remotes []RepoRemote   `json:"remotes"`          // origin first
	Local   []string       `json:"-"`                // every local branch
	MRErr   string         `json:"mr_err,omitempty"` // why its merge requests are not shown
	Rows    []BranchStatus `json:"rows"`

	clones []*clone // of it, for the tree
}

// OfficeRepos is every repository, and why an agent or a project is in none.
type OfficeRepos struct {
	Groups   []RepoGroup `json:"groups"`
	Unlisted []string    `json:"unlisted,omitempty"`
}

// repoRemotes are the remotes of the repository at dir, origin first.
func repoRemotes(dir string) []RepoRemote {
	out, err := gitOut(dir, nil, "config", "--get-regexp", `^remote\..*\.url$`)
	if err != nil {
		return nil
	}
	var rs []RepoRemote
	for _, l := range strings.Split(out, "\n") {
		k, v, _ := strings.Cut(strings.TrimSpace(l), " ")
		if host, _, repo, ok := ParseRemoteURL(v); ok {
			rs = append(rs, RepoRemote{Name: strings.TrimSuffix(strings.TrimPrefix(k, "remote."), ".url"), Host: host, Repo: repo})
		}
	}
	sort.SliceStable(rs, func(i, j int) bool { return rs[i].Name == "origin" && rs[j].Name != "origin" })
	return rs
}

// clone is one repository on disk (its worktrees share it).
type clone struct {
	dir     string // a checkout of it
	remotes []string
	heads   map[string]string // refs/heads and refs/remotes, short name → commit
	local   map[string]string // refs/heads only
	def     string            // main
	defRef  string            // origin/main, or main without a remote
	group   int
}

func readClone(dir string) *clone {
	c := &clone{dir: dir, heads: map[string]string{}, local: map[string]string{}}
	if out, err := gitOut(dir, nil, "remote"); err == nil {
		c.remotes = strings.Fields(out)
		sort.SliceStable(c.remotes, func(i, j int) bool { return c.remotes[i] == "origin" && c.remotes[j] != "origin" })
	}
	out, _ := gitOut(dir, nil, "for-each-ref", "--format=%(refname) %(objectname) %(symref)", "refs/heads", "refs/remotes")
	for _, l := range strings.Split(out, "\n") {
		f := strings.Fields(l)
		if len(f) < 2 {
			continue
		}
		if b, ok := strings.CutPrefix(f[0], "refs/heads/"); ok {
			c.local[b] = f[1]
			continue
		}
		b := strings.TrimPrefix(f[0], "refs/remotes/")
		c.heads[b] = f[1]
		if len(f) == 3 && len(c.remotes) > 0 && b == c.remotes[0]+"/HEAD" {
			c.defRef = strings.TrimPrefix(f[2], "refs/remotes/")
			c.def = strings.TrimPrefix(c.defRef, c.remotes[0]+"/")
		}
	}
	for _, b := range []string{"main", "master", "develop", "trunk"} {
		if c.def != "" {
			break
		}
		if r := c.remoteRef(b); r != "" {
			c.def, c.defRef = b, r
		}
	}
	for _, b := range []string{"main", "master", "develop", "trunk"} {
		if c.def == "" && c.local[b] != "" {
			c.def, c.defRef = b, b
		}
	}
	return c
}

// remoteRef is the remote's copy of a branch, as last fetched or pushed ("").
func (c *clone) remoteRef(b string) string {
	for _, r := range c.remotes {
		if c.heads[r+"/"+b] != "" {
			return r + "/" + b
		}
	}
	return ""
}

func (c *clone) commit(ref string) string {
	if s := c.heads[ref]; s != "" {
		return s
	}
	return c.local[ref]
}

// base sets what a row is compared with: its merge request's target, else
// the main branch; the main branch itself with its remote copy.
func (c *clone) base(s *BranchStatus, mr *MR) {
	ref := c.defRef
	if mr != nil {
		if r := c.remoteRef(mr.Base); r != "" {
			ref = r
		} else if c.local[mr.Base] != "" {
			ref = mr.Base
		}
	}
	if ref == "" || ref == s.Branch {
		s.Base, s.BaseHead, s.MergeBase = orDefault(s.Branch, "HEAD"), s.Head, s.Head
		return
	}
	s.Base, s.BaseHead = ref, c.commit(ref)
	s.compare(c.dir)
}

// pushed sets the remote copy and what it lacks.
func (c *clone) pushed(s *BranchStatus) {
	if s.Branch == "" || s.Err != "" {
		return
	}
	if s.Remote = c.remoteRef(s.Branch); s.Remote != "" && c.heads[s.Remote] != s.Head {
		_, s.Unpushed = leftRight(c.dir, c.heads[s.Remote], s.Head)
	}
}

// place is where git finds the checkout around dir.
func place(dir string) (top, common string, err error) {
	if st, serr := os.Stat(dir); serr != nil || !st.IsDir() {
		return "", "", fmt.Errorf("%s does not exist", dir)
	}
	out, err := gitOut(dir, nil, "rev-parse", "--show-toplevel")
	if err != nil {
		if strings.Contains(err.Error(), "not a git repository") {
			return "", "", fmt.Errorf("%s is not in a git repository", dir)
		}
		_, msg, _ := strings.Cut(err.Error(), "fatal: ")
		msg, _, _ = strings.Cut(msg, "\n")
		return "", "", fmt.Errorf("git cannot read %s: %s", dir, orDefault(msg, err.Error()))
	}
	top = canonPath(strings.TrimSpace(out))
	common, err = commonDir(top)
	return top, common, err
}

// push is the last push of a branch through the office's git access.
type push struct {
	host, repo, branch, agent string
	at                        time.Time
}

// officePushes reads the hive log's allowed pushes, the last of each branch,
// oldest first; a deleted branch is dropped.
func officePushes(h *hive.Hive) []push {
	last := map[string]push{}
	for _, l := range bytes.Split(h.LogTail(4<<20), []byte("\n")) {
		if !bytes.Contains(l, []byte(`"git-push"`)) {
			continue
		}
		var e struct {
			Kind, Agent, Host, Repo string
			Refs                    []string
			Allowed                 bool
			TS                      time.Time
		}
		if json.Unmarshal(l, &e) != nil || e.Kind != "git-push" || !e.Allowed {
			continue
		}
		for _, r := range e.Refs {
			r, del := strings.CutSuffix(r, " (delete)")
			b, ok := strings.CutPrefix(r, "refs/heads/")
			key := e.Host + " " + e.Repo + " " + b
			if del {
				delete(last, key)
			} else if ok {
				last[key] = push{e.Host, e.Repo, b, e.Agent, e.TS}
			}
		}
	}
	var out []push
	for _, p := range last {
		if time.Since(p.at) < recentWork {
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].at.Equal(out[j].at) {
			return out[i].at.Before(out[j].at)
		}
		return out[i].branch < out[j].branch
	})
	return out
}

// recentBranches: the branches lately checked out at dir (its HEAD's
// reflog), the last first.
func recentBranches(dir string) []string {
	out, err := gitOut(dir, nil, "reflog", "show", "-n", "200", "--date=unix", "--format=%gd%x09%gs", "HEAD")
	if err != nil {
		return nil
	}
	var bs []string
	for _, l := range strings.Split(out, "\n") {
		when, what, _ := strings.Cut(l, "\t")
		var at int64
		if _, err := fmt.Sscanf(when, "HEAD@{%d}", &at); err != nil || time.Since(time.Unix(at, 0)) > recentWork {
			continue
		}
		if move, ok := strings.CutPrefix(what, "checkout: moving from "); ok {
			from, to, _ := strings.Cut(move, " to ")
			for _, b := range []string{to, from} {
				if !slices.Contains(bs, b) {
					bs = append(bs, b)
				}
			}
		}
	}
	return bs
}

// ReadRepos reads the office's repositories. mrs is what FetchMRs said of
// each group, by its Key (nil: nothing yet).
func ReadRepos(h *hive.Hive, mrs map[string]MRSet) OfficeRepos {
	var out OfficeRepos
	clones := map[string]*clone{} // by common dir
	unlist := func(who, why string) { out.Unlisted = append(out.Unlisted, who+": "+why) }
	cloneAt := func(top, common string) *clone {
		c := clones[common]
		if c != nil {
			return c
		}
		c = readClone(top)
		clones[common] = c
		g := RepoGroup{Key: common, Name: filepath.Base(top), Path: top, Default: c.def, Remotes: repoRemotes(top)}
		if len(g.Remotes) > 0 {
			g.Key, g.Name = g.Remotes[0].Host+"/"+g.Remotes[0].Repo, g.Remotes[0].Repo
		}
		for i := range out.Groups {
			if out.Groups[i].Key == g.Key { // another clone of it
				c.group = i
				for _, b := range slices.Sorted(maps.Keys(c.local)) {
					if !slices.Contains(out.Groups[i].Local, b) {
						out.Groups[i].Local = append(out.Groups[i].Local, b)
					}
				}
				return c
			}
		}
		g.Local = slices.Sorted(maps.Keys(c.local))
		out.Groups, c.group = append(out.Groups, g), len(out.Groups)
		return c
	}
	mrOf := func(c *clone, s *BranchStatus) *MR {
		g := out.Groups[c.group]
		if s.Branch == "" || s.Branch == g.Default {
			return nil
		}
		m := mrs[g.Key].By[s.Branch]
		if m != nil && !m.Open() && s.Head != "" && m.Head != s.Head {
			return nil // landed, and the branch went on: that one is history
		}
		return m
	}
	add := func(c *clone, s BranchStatus) {
		s.Group = out.Groups[c.group].Key
		s.MR = mrOf(c, &s)
		if s.Kind != "" && s.Err == "" && s.Head != "" {
			c.base(&s, s.MR)
		}
		c.pushed(&s)
		out.Groups[c.group].Rows = append(out.Groups[c.group].Rows, s)
	}

	// Where everybody works: a checkout has one row, with all its agents.
	type spot struct {
		top, common string
		agents      []string
		worktree    string // the agent whose sb worktree it is
	}
	var spots []*spot
	at := func(top, common string) *spot {
		for _, s := range spots {
			if s.top == top {
				return s
			}
		}
		spots = append(spots, &spot{top: top, common: common})
		return spots[len(spots)-1]
	}
	for _, d := range h.Office().ProjectDirs() {
		if top, common, err := place(d); err != nil {
			unlist("project "+filepath.Base(d), err.Error())
		} else {
			at(top, common)
		}
	}
	members := h.Members()
	god := h.Office().Orchestrator
	sort.SliceStable(members, func(i, j int) bool { return members[i] != god && members[j] == god }) // god only looks on
	for _, n := range members {
		if wt := Worktree(h, n); wt != "" {
			if top, common, err := place(wt); err == nil {
				s := at(top, common)
				s.worktree, s.agents = n, append([]string{n}, s.agents...)
				continue
			}
		}
		dir := GitCwd(h, n)
		if dir == "" {
			if r, err := h.Role(n); err == nil {
				dir = r.Cwd
			}
		}
		if dir == "" {
			unlist(n, "it has no working folder")
			continue
		}
		top, common, err := place(dir)
		if err != nil {
			unlist(n, err.Error())
			continue
		}
		s := at(top, common)
		s.agents = append(s.agents, n)
	}
	for _, sp := range spots {
		c := cloneAt(sp.top, sp.common)
		b, _ := gitOut(sp.top, nil, "symbolic-ref", "--short", "-q", "HEAD")
		b = strings.TrimSpace(b)
		if sp.worktree != "" {
			s := BranchStatusOf(h, sp.worktree, "")
			s.Agents = sp.agents
			if s.Branch == b {
				s.Here = sp.agents
			}
			add(c, s)
			if s.Branch == b {
				continue
			}
		}
		s := BranchStatus{Kind: KindCheckout, Repo: sp.top, Worktree: sp.top, Branch: b, Agents: sp.agents, Here: sp.agents}
		if len(sp.agents) > 0 {
			s.Agent = sp.agents[0]
		}
		if head, err := gitOut(sp.top, nil, "rev-parse", "--verify", "-q", "HEAD^{commit}"); err != nil {
			s.Err = "no commit yet"
		} else {
			s.Head = strings.TrimSpace(head)
			s.Dirty = dirtyFiles(sp.top)
		}
		add(c, s)
	}

	// The branches nobody has checked out now.
	find := func(g *RepoGroup, branch string) *BranchStatus {
		for i := range g.Rows {
			if g.Rows[i].Branch == branch {
				return &g.Rows[i]
			}
		}
		return nil
	}
	inGroup := func(gi int) []*clone {
		var cs []*clone
		for _, c := range clones {
			if c.group == gi {
				cs = append(cs, c)
			}
		}
		sort.Slice(cs, func(i, j int) bool { return cs[i].dir < cs[j].dir })
		return cs
	}
	addBranch := func(gi int, branch string, p *push) {
		s := BranchStatus{Kind: KindBranch, Branch: branch}
		var from *clone
		for _, c := range inGroup(gi) {
			head := c.local[branch]
			if head == "" {
				head = c.commit(c.remoteRef(branch))
			}
			if head != "" {
				s.Repo, s.Head, from = c.dir, head, c
				break
			}
		}
		if from == nil {
			from = &clone{group: gi}
		}
		if p != nil {
			s.Agent, s.Agents, s.PushedAt, s.PushedBy = p.agent, []string{p.agent}, p.at, p.agent
		}
		add(from, s)
		g := &out.Groups[gi]
		if r := g.Rows[len(g.Rows)-1]; r.Head != "" && r.Err == "" && r.Ahead == 0 && !r.MR.Open() {
			g.Rows = g.Rows[:len(g.Rows)-1] // all of it is in the base
		}
	}
	for _, p := range officePushes(h) {
		gi := slices.IndexFunc(out.Groups, func(g RepoGroup) bool {
			return slices.ContainsFunc(g.Remotes, func(r RepoRemote) bool { return r.Host == p.host && r.Repo == p.repo })
		})
		if gi < 0 {
			gi = len(out.Groups)
			out.Groups = append(out.Groups, RepoGroup{Key: p.host + "/" + p.repo, Name: p.repo, Remotes: []RepoRemote{{Name: "origin", Host: p.host, Repo: p.repo}}})
		}
		if s := find(&out.Groups[gi], p.branch); s != nil {
			s.PushedAt, s.PushedBy = p.at, p.agent
			if !slices.Contains(s.Agents, p.agent) {
				s.Agents = append(slices.Clone(s.Agents), p.agent)
				s.Agent = orDefault(s.Agent, p.agent)
			}
			continue
		}
		addBranch(gi, p.branch, &p)
	}
	for gi := range out.Groups {
		var more []string
		for _, sp := range spots {
			if clones[sp.common].group == gi && sp.worktree == "" {
				more = append(more, recentBranches(sp.top)...)
			}
		}
		by := mrs[out.Groups[gi].Key].By
		for _, b := range out.Groups[gi].Local {
			if by[b].Open() {
				more = append(more, b)
			}
		}
		n := 0
		for _, b := range more {
			g := &out.Groups[gi]
			if n < maxBranches && b != g.Default && slices.Contains(g.Local, b) && find(g, b) == nil {
				addBranch(gi, b, nil)
				n++
			}
		}
		out.Groups[gi].clones = inGroup(gi)
		out.Groups[gi].MRErr = mrs[out.Groups[gi].Key].Err
	}
	return out
}
