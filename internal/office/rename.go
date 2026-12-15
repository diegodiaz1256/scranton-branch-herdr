package office

// Renaming an office. An office's name is its folder
// (<session>/offices/<name>/hive), and three folders outside it are keyed
// by a hash of that path: its secrets, its agents' worktrees and its run
// sockets. A rename moves the folders (os.Rename, so on the same disk and
// all at once), then fixes what keeps the old paths on disk: launch specs,
// roles, the agents' CLI configs, schedules and the other control files
// (most of them sb writes again at the next start anyway), the worktrees'
// git records (git worktree repair), Claude's transcripts of agents that
// work inside the hive (Claude files a session under its folder), and
// offices.json. Only a closed office is renamed: nothing of it may run
// while its folders move.

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
)

// ErrOfficeRunning: the office is open, or something of it still runs.
var ErrOfficeRunning = errors.New("the office is running")

// ErrRenameDefault: the office "default" keeps its name.
var ErrRenameDefault = errors.New(`the office "default" cannot be renamed: it is the hive from before offices, at <session>/hive, which sb falls back to when nothing names an office (it would make a new, empty one). Export it and import it under another name instead`)

// RenameResult is what a rename did.
type RenameResult struct {
	From, To    string
	Root        string   // the hive, under its new name
	Rewritten   []string // files whose stored paths were updated
	Worktrees   []string // agent worktrees moved and repaired
	Transcripts int      // Claude transcripts copied to the new folders
	Workspaces  []string // herdr workspaces relabeled
	Bound       []string // herdr workspaces bound to the office
	Warnings    []string
}

// RenameOffice renames a closed office of c's session (RenameOfficeFiles),
// then gives the herdr workspaces bound to it the new name when they still
// carry the old one. ErrOfficeRunning when it is open or has agents
// running in this herdr server.
func RenameOffice(c *herdr.Client, from, to string) (*RenameResult, error) {
	s := Session(c)
	if slices.Contains(RunningOffices(c), from) {
		return nil, fmt.Errorf("office %s: %w: close it first (sb office close %s)", from, ErrOfficeRunning, from)
	}
	own := ""
	if hive.OfficeExists(s, from) {
		own = (&hive.Hive{Root: hive.OfficeRoot(s, from)}).Office().Workspace
	}
	res, err := RenameOfficeFiles(s, from, to)
	if err != nil {
		return nil, err
	}
	ws := res.Bound
	if own != "" && !slices.Contains(ws, own) {
		ws = append(ws, own)
	}
	if len(ws) == 0 {
		return res, nil
	}
	labels, err := c.WorkspaceLabels()
	if err != nil {
		return res, nil // herdr is not running: no workspace to relabel
	}
	for _, id := range ws {
		// Only one that still carries the office's name (or whose label
		// herdr does not say): a label the human chose stays.
		if l, ok := labels[id]; ok && (l == from || l == "") {
			if err := c.WorkspaceRename(id, to); err != nil {
				res.Warnings = append(res.Warnings, "workspace "+id+": "+err.Error())
			} else {
				res.Workspaces = append(res.Workspaces, id)
			}
		}
	}
	return res, nil
}

// RenameOfficeFiles renames office from of session to to, on disk only
// (no herdr): see the top of this file. It refuses "default", a name a
// new office could not take, and an office with a supervisor alive.
func RenameOfficeFiles(session, from, to string) (*RenameResult, error) {
	switch {
	case from == hive.DefaultOffice:
		return nil, ErrRenameDefault
	case !hive.OfficeExists(session, from) || !hive.NameRe.MatchString(from):
		return nil, fmt.Errorf("no office %q", from)
	case from == to:
		return nil, fmt.Errorf("office %s already has that name", from)
	}
	if err := hive.CheckNewOfficeName(session, to); err != nil {
		return nil, err
	}
	oldH := &hive.Hive{Root: hive.OfficeRoot(session, from)}
	newH := &hive.Hive{Root: hive.OfficeRoot(session, to)}
	members := oldH.Members()
	for _, n := range members {
		if SupervisorAlive(oldH, n) {
			return nil, fmt.Errorf("office %s: %w: %s's supervisor is alive (sb office close %s)", from, ErrOfficeRunning, n, from)
		}
	}
	oldDir, newDir := filepath.Dir(oldH.Root), filepath.Dir(newH.Root)
	pairs := [][2]string{{oldDir, newDir}, {SecretsDir(oldH), SecretsDir(newH)}, {WorktreeRoot(oldH), WorktreeRoot(newH)},
		{GatewaySocket(oldH), GatewaySocket(newH)}}
	for _, n := range members {
		pairs = append(pairs, [2]string{HerdrProxySocket(oldH, n), HerdrProxySocket(newH, n)})
	}

	// The folders keyed by the hive's path first, the office last: a
	// failure puts back what moved.
	type move struct{ from, to string }
	var done []move
	undo := func() {
		for i := len(done) - 1; i >= 0; i-- {
			_ = os.Rename(done[i].to, done[i].from)
		}
	}
	for _, m := range []move{{SecretsDir(oldH), SecretsDir(newH)}, {WorktreeRoot(oldH), WorktreeRoot(newH)}, {oldDir, newDir}} {
		if _, err := os.Lstat(m.from); err != nil {
			continue
		}
		if _, err := os.Lstat(m.to); err == nil {
			undo()
			return nil, fmt.Errorf("%s exists: move it away first", m.to)
		}
		if err := os.Rename(m.from, m.to); err != nil {
			undo()
			return nil, fmt.Errorf("rename office %s: %w", from, err)
		}
		done = append(done, m)
	}

	res := &RenameResult{From: from, To: to, Root: newH.Root}
	warn := func(f string, a ...any) { res.Warnings = append(res.Warnings, fmt.Sprintf(f, a...)) }
	// A gateway left from before (it exits once it sees the old hive gone)
	// still holds the lock file: a new one locks a file of its own.
	_ = os.Remove(filepath.Join(SecretsDir(newH), "gateway.lock"))

	// Claude files a session under its folder: an agent working inside
	// the hive (the orchestrator) or a worktree finds its conversation in
	// the new folder only if it is there too. Copied: the old stays.
	for _, n := range members {
		sp, err := LoadSpec(newH, n)
		if err != nil || sp.Kind != "claude" || sp.Cwd == "" {
			continue
		}
		if cwd := replacePaths(sp.Cwd, pairs); cwd != sp.Cwd {
			k, err := copyClaudeSessions(sp.Cwd, cwd)
			res.Transcripts += k
			if err != nil {
				warn("%s's Claude transcripts: %v (its next start may begin a new conversation)", n, err)
			}
		}
	}

	// Stored paths.
	ch, w := rewriteTree(newH.Root, pairs, keepHiveFile)
	res.Rewritten = append(res.Rewritten, ch...)
	res.Warnings = append(res.Warnings, w...)
	if _, err := os.Lstat(SecretsDir(newH)); err == nil {
		ch, w := rewriteTree(SecretsDir(newH), pairs, func(string, bool) bool { return true })
		res.Rewritten = append(res.Rewritten, ch...)
		res.Warnings = append(res.Warnings, w...)
	}

	// Worktrees: git keeps each one's path in the repository.
	if ents, err := os.ReadDir(WorktreeRoot(newH)); err == nil {
		for _, e := range ents {
			n := e.Name()
			if !e.IsDir() || !hive.NameRe.MatchString(n) {
				continue
			}
			m, err := ReadWorktreeMeta(newH, n)
			if err != nil {
				continue
			}
			p := filepath.Join(WorktreeRoot(newH), n)
			if _, err := git(m.Repo, "worktree", "repair", p); err != nil {
				warn("worktree of %s: %v", n, err)
				continue
			}
			res.Worktrees = append(res.Worktrees, n)
		}
	}

	if err := newH.UpdateOffice(func(o *hive.Office) { o.Name = to }); err != nil {
		warn("office.json: %v", err)
	}
	bound, err := hive.RenameOfficeState(session, from, to)
	if err != nil {
		warn("offices.json: %v", err)
	}
	res.Bound = bound
	newH.Log(map[string]any{"kind": "office-rename", "from": from, "to": to, "rewritten": len(res.Rewritten),
		"worktrees": res.Worktrees, "transcripts": res.Transcripts, "warnings": res.Warnings})
	return res, nil
}

// replacePaths replaces each pair's old path by its new one in s, where
// it stands as a whole path or a path's start (not inside a longer name).
func replacePaths(s string, pairs [][2]string) string {
	for _, p := range pairs {
		if p[0] == "" || p[0] == p[1] || !strings.Contains(s, p[0]) {
			continue
		}
		var b strings.Builder
		rest := s
		for {
			i := strings.Index(rest, p[0])
			if i < 0 {
				b.WriteString(rest)
				break
			}
			j := i + len(p[0])
			if (j < len(rest) && pathByte(rest[j])) || (i > 0 && (pathByte(rest[i-1]) || rest[i-1] == '/')) {
				b.WriteString(rest[:j]) // inside a longer path: not ours
			} else {
				b.WriteString(rest[:i])
				b.WriteString(p[1])
			}
			rest = rest[j:]
		}
		s = b.String()
	}
	return s
}

func pathByte(c byte) bool {
	return c == '_' || c == '-' || c == '.' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

// Folders of an agent with its CLI's own config (sb's control files).
var agentConfigDirs = []string{".codex", ".pi-agent", ".gemini-hive", ".gemini", ".opencode", ".cursor", ".claude"}

// Files in an agent's folder that sb writes and that may name paths.
var agentConfigFiles = []string{"role.json", "identity.md", "settings.json", "mcp.json", "guard.json", "cursor.json", "opencode.json"}

// keepHiveFile: is the hive path rel (a folder when dir) one whose stored
// paths a rename updates? sb's own files are; history (log.jsonl, mail),
// deliverables, memory and what agents write are not.
func keepHiveFile(rel string, dir bool) bool {
	parts := strings.Split(filepath.ToSlash(rel), "/")
	switch parts[0] {
	case "palace", "research", "backups", ".git":
		return false
	case "agents":
		switch {
		case len(parts) <= 2:
			return dir // agents/, agents/<name>/
		case len(parts) == 3 && dir:
			return slices.Contains(agentConfigDirs, parts[2])
		case len(parts) == 3:
			return slices.Contains(agentConfigFiles, parts[2])
		}
		return slices.Contains(agentConfigDirs, parts[2])
	}
	return true
}

// rewriteTree updates the stored paths in the JSON and TOML files (and
// identity.md, which says where an agent works) under root that keep
// says, never through a link; the changed files' paths.
func rewriteTree(root string, pairs [][2]string, keep func(rel string, dir bool) bool) (changed, warns []string) {
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == root {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		if d.IsDir() {
			if !keep(rel, true) {
				return filepath.SkipDir
			}
			return nil
		}
		ext := filepath.Ext(p)
		if !d.Type().IsRegular() || (ext != ".json" && ext != ".toml" && ext != ".good" && d.Name() != "identity.md") || !keep(rel, false) {
			return nil
		}
		info, err := d.Info()
		if err != nil || info.Size() > 8<<20 {
			return nil
		}
		b, err := hive.ReadNoFollow(root, p)
		if err != nil {
			warns = append(warns, rel+": "+err.Error())
			return nil
		}
		out := replacePaths(string(b), pairs)
		if out == string(b) {
			return nil
		}
		if err := hive.WriteNoFollow(root, p, []byte(out), info.Mode().Perm()); err != nil {
			warns = append(warns, rel+": "+err.Error())
			return nil
		}
		changed = append(changed, p)
		return nil
	})
	return changed, warns
}

// claudeProjectDir is the folder Claude Code files a cwd's sessions in:
// the path with every character but a letter or digit made "-".
func claudeProjectDir(cwd string) string {
	b := []byte(cwd)
	for i, c := range b {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9') {
			b[i] = '-'
		}
	}
	return string(b)
}

// copyClaudeSessions copies Claude's transcripts of oldCwd to newCwd's
// folder (a file already there stays); how many files it copied.
func copyClaudeSessions(oldCwd, newCwd string) (int, error) {
	proj := ClaudeProjects()
	src, dst := filepath.Join(proj, claudeProjectDir(oldCwd)), filepath.Join(proj, claudeProjectDir(newCwd))
	if st, err := os.Lstat(src); err != nil || !st.IsDir() {
		return 0, nil // no conversation yet
	}
	if len(claudeProjectDir(newCwd)) > 200 {
		return 0, errors.New("the new folder's path is too long for sb to know where Claude keeps it")
	}
	n := 0
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		to := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(to, 0o700)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		if _, err := os.Lstat(to); err == nil {
			return nil
		}
		if err := copyFile(p, to); err != nil {
			return err
		}
		n++
		return nil
	})
	return n, err
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	st, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, st.Mode().Perm())
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(dst)
		return err
	}
	return out.Close()
}
