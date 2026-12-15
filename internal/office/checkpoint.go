package office

// Checkpoints: at the end of each turn of an agent working in a worktree,
// its files (committed or not, untracked too, ignored ones not) are
// snapshotted as a commit on a private ref, refs/sb/<agent>/turn-N. The
// working tree, the index and the branch are never touched: the snapshot is
// built in a throwaway index. The last CheckpointKeep stay. The human can
// put the worktree's files back as they were at the end of a turn.
//
// The snapshot is taken by the agent's own Stop hook, inside its sandbox:
// there it can write objects and its worktree's git folder, not refs/sb/.
// Then the turn is queued in that git folder, and sb (the human's side:
// the dashboard, sb worktree) files it under refs/sb/ when it next reads
// the checkpoints. Outside a sandbox the ref is written at once.

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"scranton-branch-herdr/internal/hive"
)

// CheckpointKeep: how many turns are kept per agent.
var CheckpointKeep = 20

// Checkpoint is one turn's snapshot.
type Checkpoint struct {
	Turn int
	SHA  string
	At   time.Time
}

func checkpointPrefix(name string) string { return "refs/sb/" + name + "/" }

func checkpointRef(name string, n int) string {
	return checkpointPrefix(name) + "turn-" + strconv.Itoa(n)
}

// ckGit runs git with a time limit (a hook must end in time).
func ckGit(ctx context.Context, dir string, env []string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	cmd.Env = env
	out, err := cmd.Output()
	if err != nil {
		var ee *exec.ExitError
		msg := ""
		if errors.As(err, &ee) {
			msg = strings.TrimSpace(string(ee.Stderr))
		}
		return "", fmt.Errorf("git %s: %v %s", args[0], err, msg)
	}
	return strings.TrimSpace(string(out)), nil
}

// pendingFile: turns snapshotted inside the sandbox, waiting for a ref.
func pendingFile(gitDir string) string { return filepath.Join(gitDir, "sb-checkpoints") }

type pendingCk struct {
	turn int
	sha  string
	at   int64
}

func readPending(gitDir string) []pendingCk {
	f, err := os.Open(pendingFile(gitDir))
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []pendingCk
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		p := strings.Fields(sc.Text())
		if len(p) != 3 {
			continue
		}
		n, err1 := strconv.Atoi(p[0])
		at, err2 := strconv.ParseInt(p[2], 10, 64)
		if err1 != nil || err2 != nil || n <= 0 || !isHex(p[1]) {
			continue
		}
		out = append(out, pendingCk{n, p[1], at})
	}
	return out
}

func isHex(s string) bool {
	if len(s) < 40 || len(s) > 64 {
		return false
	}
	for _, r := range s {
		if !strings.ContainsRune("0123456789abcdef", r) {
			return false
		}
	}
	return true
}

// listRefs: the agent's checkpoint refs, newest first.
func listRefs(repo, name string) []Checkpoint {
	out, err := git(repo, "for-each-ref", "--format=%(refname) %(objectname) %(creatordate:unix)", checkpointPrefix(name))
	if err != nil {
		return nil
	}
	var cs []Checkpoint
	for _, l := range strings.Split(out, "\n") {
		f := strings.Fields(l)
		if len(f) != 3 {
			continue
		}
		n, err := strconv.Atoi(strings.TrimPrefix(f[0], checkpointPrefix(name)+"turn-"))
		if err != nil {
			continue
		}
		at, _ := strconv.ParseInt(f[2], 10, 64)
		cs = append(cs, Checkpoint{Turn: n, SHA: f[1], At: time.Unix(at, 0)})
	}
	sort.Slice(cs, func(i, j int) bool { return cs[i].Turn > cs[j].Turn })
	return cs
}

// CheckpointTurn snapshots the agent's worktree as its next turn. Nothing
// is made when the files did not change since the last one (0, nil).
func CheckpointTurn(h *hive.Hive, name string) (int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	return snapshot(ctx, h, name, "turn")
}

func snapshot(ctx context.Context, h *hive.Hive, name, why string) (int, error) {
	wt := Worktree(h, name)
	if wt == "" || !hive.NameRe.MatchString(name) {
		return 0, nil
	}
	m, err := ReadWorktreeMeta(h, name)
	if err != nil {
		return 0, err
	}
	gitDir, err := ckGit(ctx, wt, nil, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return 0, err
	}
	idx := filepath.Join(gitDir, "sb-checkpoint.index")
	_ = os.Remove(idx)
	defer os.Remove(idx)
	env := append(gitEnv(m.Repo), "GIT_INDEX_FILE="+idx)
	if _, err := ckGit(ctx, wt, env, "read-tree", "HEAD"); err != nil {
		return 0, err
	}
	if _, err := ckGit(ctx, wt, env, "add", "-A", "--", "."); err != nil {
		return 0, err
	}
	tree, err := ckGit(ctx, wt, env, "write-tree")
	if err != nil {
		return 0, err
	}
	last, pend := 0, readPending(gitDir)
	lastSHA := ""
	if rs := listRefs(m.Repo, name); len(rs) > 0 {
		last, lastSHA = rs[0].Turn, rs[0].SHA
	}
	for _, p := range pend {
		if p.turn > last {
			last, lastSHA = p.turn, p.sha
		}
	}
	if lastSHA != "" && why == "turn" {
		if t, err := ckGit(ctx, wt, nil, "rev-parse", lastSHA+"^{tree}"); err == nil && t == tree {
			return 0, nil // nothing changed this turn
		}
	}
	n := last + 1
	sha, err := ckGit(ctx, wt, env, "commit-tree", tree, "-p", "HEAD", "-m", fmt.Sprintf("sb checkpoint: %s %s %d", name, why, n))
	if err != nil {
		return 0, err
	}
	if _, err := ckGit(ctx, m.Repo, nil, "update-ref", checkpointRef(name, n), sha); err != nil {
		// In the sandbox: queued for sb to file (AdoptCheckpoints).
		f, ferr := os.OpenFile(pendingFile(gitDir), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if ferr != nil {
			return 0, fmt.Errorf("checkpoint: %v (and %v)", err, ferr)
		}
		defer f.Close()
		_, ferr = fmt.Fprintf(f, "%d %s %d\n", n, sha, time.Now().Unix())
		return n, ferr
	}
	pruneCheckpoints(m.Repo, name)
	return n, nil
}

// pruneCheckpoints keeps the last CheckpointKeep refs.
func pruneCheckpoints(repo, name string) {
	rs := listRefs(repo, name)
	for _, c := range rs[min(len(rs), max(CheckpointKeep, 1)):] {
		_, _ = git(repo, "update-ref", "-d", checkpointRef(name, c.Turn), c.SHA)
	}
}

// AdoptCheckpoints files the turns the agent's sandboxed hook queued under
// refs/sb/ (each must be a commit of this repository).
func AdoptCheckpoints(h *hive.Hive, name string) {
	wt := Worktree(h, name)
	m, err := ReadWorktreeMeta(h, name)
	if wt == "" || err != nil {
		return
	}
	gitDir, err := git(wt, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return
	}
	pend := readPending(gitDir)
	if len(pend) == 0 {
		return
	}
	for _, p := range pend {
		if t, err := git(m.Repo, "cat-file", "-t", p.sha); err != nil || t != "commit" {
			continue
		}
		_, _ = git(m.Repo, "update-ref", checkpointRef(name, p.turn), p.sha)
	}
	_ = os.Remove(pendingFile(gitDir))
	pruneCheckpoints(m.Repo, name)
}

// Checkpoints are the agent's turns, newest first (queued ones filed first).
func Checkpoints(h *hive.Hive, name string) []Checkpoint {
	AdoptCheckpoints(h, name)
	m, err := ReadWorktreeMeta(h, name)
	if err != nil {
		return nil
	}
	return listRefs(m.Repo, name)
}

// DropCheckpoints deletes the agent's checkpoint refs (its branch is gone).
func DropCheckpoints(repo, name string) {
	for _, c := range listRefs(repo, name) {
		_, _ = git(repo, "update-ref", "-d", checkpointRef(name, c.Turn), c.SHA)
	}
}

// Rollback puts the files of the agent's worktree back as they were at the
// end of turn n: what was there then comes back, what came after goes. Its
// branch, commits and index are not touched; the state before the rollback
// is kept as a checkpoint itself (so it can be undone). The agent is told.
// Returns the turn of that safety checkpoint.
func Rollback(h *hive.Hive, name string, n int) (int, error) {
	wt := Worktree(h, name)
	m, err := ReadWorktreeMeta(h, name)
	if wt == "" || err != nil {
		return 0, fmt.Errorf("%s has no worktree", name)
	}
	var target *Checkpoint
	for _, c := range Checkpoints(h, name) {
		if c.Turn == n {
			c := c
			target = &c
		}
	}
	if target == nil {
		return 0, fmt.Errorf("%s has no checkpoint of turn %d", name, n)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	safety, err := snapshot(ctx, h, name, "before rollback to")
	if err != nil {
		return 0, fmt.Errorf("could not keep the current files first: %w", err)
	}
	now, err := gitOut(wt, nil, "ls-files", "-c", "-o", "--exclude-standard", "-z")
	if err != nil {
		return safety, err
	}
	then, err := gitOut(m.Repo, nil, "ls-tree", "-r", "--name-only", "-z", target.SHA)
	if err != nil {
		return safety, err
	}
	keep := map[string]bool{}
	for _, p := range strings.Split(then, "\x00") {
		keep[p] = true
	}
	for _, p := range strings.Split(now, "\x00") {
		if p != "" && !keep[p] {
			_ = os.Remove(filepath.Join(wt, filepath.FromSlash(p)))
		}
	}
	if _, err := git(wt, "checkout", target.SHA, "--", "."); err != nil {
		return safety, err
	}
	// checkout also staged them: the index goes back to what it was (HEAD's
	// for what the agent had not staged is the closest; its own commits stay).
	_, _ = git(wt, "reset", "-q")
	h.Log(map[string]any{"kind": "rollback", "agent": name, "turn": n, "kept_as": safety})
	h.Send(map[string]any{"to": name, "act": "inform", "requires_reply": false, "subject": fmt.Sprintf("Your worktree was rolled back to turn %d", n),
		"body": fmt.Sprintf("The human put the files of your worktree (%s) back as they were at the end of your turn %d. Your branch and its commits are unchanged; what you changed after that turn is gone from the files (kept by sb as turn %d). Run git status and git diff before you go on.", wt, n, safety)}, "human", nil)
	return safety, nil
}
