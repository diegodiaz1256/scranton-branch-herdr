package office

// sb worktrees: every agent worktree and sb/<name>/work branch of the
// office, with what decides whether it can go (merged into its base, no
// uncommitted changes, its agent fired), and the prune of those that can.

import (
	"errors"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"scranton-branch-herdr/internal/hive"
)

// WorktreeInfo is one agent's worktree and/or branch.
type WorktreeInfo struct {
	Agent  string    `json:"agent"`
	Repo   string    `json:"repo"`
	Branch string    `json:"branch"`
	Base   string    `json:"base"`           // what "merged" is checked against
	Path   string    `json:"path,omitempty"` // "" when only the branch is left
	Fired  bool      `json:"fired"`          // no such agent in the office now
	Merged bool      `json:"merged"`         // the branch's tip is in Base
	Dirty  bool      `json:"dirty"`          // uncommitted changes in the worktree
	Ahead  int       `json:"ahead"`          // commits not in Base
	Last   time.Time `json:"last"`           // the branch's newest commit
	Err    string    `json:"error,omitempty"`
}

// Prunable: fired, merged and clean.
func (w WorktreeInfo) Prunable() bool { return w.Fired && w.Merged && !w.Dirty && w.Err == "" }

// ListWorktrees lists the office's agent worktrees, and the sb/<name>/work
// branches of the repositories it knows (from the worktrees' records and
// the office's project) that have none.
func ListWorktrees(h *hive.Hive) []WorktreeInfo {
	members := h.Members()
	byKey := map[string]*WorktreeInfo{}
	repos := map[string]bool{}
	root := WorktreeRoot(h)
	ents, _ := os.ReadDir(root)
	for _, e := range ents {
		n := e.Name()
		if !strings.HasPrefix(n, ".") || !strings.HasSuffix(n, ".repo") {
			continue
		}
		name := strings.TrimSuffix(strings.TrimPrefix(n, "."), ".repo")
		if !hive.NameRe.MatchString(name) {
			continue
		}
		m, err := ReadWorktreeMeta(h, name)
		if err != nil || m.Repo == "" {
			continue
		}
		repo := canonPath(m.Repo)
		repos[repo] = true
		w := &WorktreeInfo{Agent: name, Repo: repo, Branch: m.Branch, Base: m.BaseBranch}
		if p := Worktree(h, name); p != "" {
			w.Path = p
		}
		byKey[repo+"\x00"+m.Branch] = w
	}
	if p := h.Office().Project; p != "" {
		if top, err := git(p, "rev-parse", "--show-toplevel"); err == nil {
			repos[canonPath(top)] = true
		}
	}
	for repo := range repos {
		out, err := git(repo, "for-each-ref", "--format=%(refname:short)", "refs/heads/sb/")
		if err != nil {
			continue
		}
		for _, br := range strings.Fields(out) {
			parts := strings.Split(br, "/")
			if len(parts) != 3 || parts[0] != "sb" || parts[2] != "work" || !hive.NameRe.MatchString(parts[1]) {
				continue
			}
			if _, ok := byKey[repo+"\x00"+br]; !ok {
				byKey[repo+"\x00"+br] = &WorktreeInfo{Agent: parts[1], Repo: repo, Branch: br}
			}
		}
	}
	var out []WorktreeInfo
	for _, w := range byKey {
		w.Fired = !slices.Contains(members, w.Agent)
		inspectWorktree(w)
		out = append(out, *w)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Agent != out[j].Agent {
			return out[i].Agent < out[j].Agent
		}
		return out[i].Repo < out[j].Repo
	})
	return out
}

// inspectWorktree fills merged, dirty, ahead and age from git.
func inspectWorktree(w *WorktreeInfo) {
	if _, err := git(w.Repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+w.Branch); err != nil {
		w.Err = "branch " + w.Branch + " is gone"
		return
	}
	if w.Base == "" {
		w.Base, _ = git(w.Repo, "symbolic-ref", "--short", "-q", "HEAD")
	}
	if w.Base == "" || w.Base == w.Branch {
		w.Base = "HEAD"
	}
	if _, err := git(w.Repo, "rev-parse", "--verify", "--quiet", w.Base+"^{commit}"); err != nil {
		w.Err = "base " + w.Base + " not found"
		return
	}
	_, err := git(w.Repo, "merge-base", "--is-ancestor", w.Branch, w.Base)
	w.Merged = err == nil
	if n, err := git(w.Repo, "rev-list", "--count", w.Base+".."+w.Branch); err == nil {
		w.Ahead, _ = strconv.Atoi(n)
	}
	if ts, err := git(w.Repo, "log", "-1", "--format=%ct", w.Branch); err == nil {
		if s, err := strconv.ParseInt(ts, 10, 64); err == nil {
			w.Last = time.Unix(s, 0)
		}
	}
	if w.Path != "" {
		st, err := git(w.Path, "status", "--porcelain")
		w.Dirty = err != nil || st != ""
		if err != nil {
			w.Err = "status: " + err.Error()
		}
	}
}

// PruneWorktree removes a prunable worktree and its branch (merged: its
// commits are in the base). It checks again first.
func PruneWorktree(h *hive.Hive, w WorktreeInfo) error {
	inspectWorktree(&w)
	w.Fired = !slices.Contains(h.Members(), w.Agent)
	if !w.Prunable() {
		return errors.New(w.Agent + ": no longer fired, merged and clean: kept")
	}
	if w.Path != "" {
		if _, err := git(w.Repo, "worktree", "remove", w.Path); err != nil {
			return err
		}
	}
	_, _ = git(w.Repo, "worktree", "prune")
	if _, err := git(w.Repo, "branch", "-D", w.Branch); err != nil {
		return err
	}
	dropRefsKeep(w.Repo, w.Agent)
	if m, err := ReadWorktreeMeta(h, w.Agent); err == nil && canonPath(m.Repo) == w.Repo && m.Branch == w.Branch {
		_ = os.Remove(worktreeMeta(h, w.Agent))
	}
	h.Log(map[string]any{"kind": "worktree-pruned", "agent": w.Agent, "repo": w.Repo, "branch": w.Branch, "path": w.Path})
	return nil
}
