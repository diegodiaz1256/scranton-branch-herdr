package office

// Small per-agent operations for the quick menu (cmd/sb otui_quick.go):
// interrupt the current turn, start a new session, what its worktree holds
// against its base, and where its transcript is.

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
)

// Interrupt presses Esc in the agent's pane: the CLI ends its current
// turn, as if the human had pressed it there. Unlike Halt it marks
// nothing: its mail goes on waking it.
func Interrupt(c *herdr.Client, h *hive.Hive, name string) (string, error) {
	a, err := LiveAgent(c, h, name)
	if err != nil {
		return "", err
	}
	if a == nil || a.PaneID == "" {
		return "", fmt.Errorf("%s is not running", name)
	}
	if a.Status == "idle" || a.Status == "done" {
		return name + " is idle: nothing to interrupt", nil
	}
	if err := c.Call("pane.send_keys", map[string]any{"pane_id": a.PaneID, "keys": []string{"esc"}}, nil); err != nil {
		return "", err
	}
	h.Log(map[string]any{"kind": "interrupt", "agent": name, "by": "human"})
	return name + ": Esc pressed, its turn ends", nil
}

// MarkFresh makes the agent's next start a new session (no resume), as an
// edit of its engine or folder does. Its role, mail and memory stay.
func MarkFresh(h *hive.Hive, name string) error {
	defer h.Lock("start-" + name)()
	s, err := agentSpec(h, name)
	if err != nil {
		return err
	}
	s.Fresh, s.SessionID, s.Continue = true, "", false
	if err := SaveSpec(h, s); err != nil {
		return err
	}
	h.Log(map[string]any{"kind": "fresh", "agent": name})
	return nil
}

// StartFresh starts the agent again in a new session: an idle one's pane
// closes and a new one opens; a stopped one starts if start says so.
func StartFresh(c *herdr.Client, h *hive.Hive, name string, start bool) (string, error) {
	a, err := LiveAgent(c, h, name)
	if err != nil {
		return "", err
	}
	if a != nil && a.Status != "idle" && a.Status != "done" {
		return "", fmt.Errorf("%s is %s: interrupt or halt it first, then start it fresh", name, hive.Clean(a.Status, 12))
	}
	if err := MarkFresh(h, name); err != nil {
		return "", err
	}
	if a == nil && !start {
		return name + ": its next start is a new session", nil
	}
	if a != nil {
		MarkStopped(h, name)
		if err := c.PaneClose(a.PaneID); err != nil {
			_ = os.Remove(StopPath(h, name))
			return "", err
		}
		for i := 0; i < 40; i++ {
			live, _ := LiveAgent(c, h, name)
			if live == nil && !SupervisorAlive(h, name) {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
	res, err := Restart(c, h, name, 60*time.Second)
	if err != nil {
		return "", fmt.Errorf("%s: its next start is a new session, but it did not start: %w", name, err)
	}
	return name + " started in a new session (pane " + res.Pane + ")", nil
}

// WorktreeStatus says what an agent's worktree holds against the commit
// it started from: its branch, commits ahead and behind, uncommitted
// files, and the commands that merge it.
func WorktreeStatus(h *hive.Hive, name string) ([]string, error) {
	path := Worktree(h, name)
	if path == "" {
		return nil, fmt.Errorf("%s has no worktree", name)
	}
	m, err := ReadWorktreeMeta(h, name)
	if err != nil {
		return nil, fmt.Errorf("worktree %s: its repository is unknown", path)
	}
	base := m.BaseBranch
	if base == "" {
		base = m.BaseSHA
	}
	out := []string{"Worktree: " + path, "Branch:   " + m.Branch, "Repo:     " + m.Repo}
	if base != "" {
		out = append(out, "Base:     "+base)
		if lr, err := git(m.Repo, "rev-list", "--left-right", "--count", base+"..."+m.Branch); err == nil {
			if f := strings.Fields(lr); len(f) == 2 {
				behind, _ := strconv.Atoi(f[0])
				ahead, _ := strconv.Atoi(f[1])
				out = append(out, fmt.Sprintf("Commits:  %d ahead of %s, %d behind", ahead, base, behind))
			}
		}
	}
	if st, err := git(path, "status", "--porcelain"); err == nil {
		n := 0
		if st != "" {
			n = len(strings.Split(st, "\n"))
		}
		out = append(out, fmt.Sprintf("Uncommitted: %d file(s)", n))
	}
	if log, err := git(m.Repo, "log", "--oneline", "-n", "10", base+".."+m.Branch); err == nil && base != "" && log != "" {
		out = append(out, "", "Its commits (newest first):")
		for _, l := range strings.Split(log, "\n") {
			out = append(out, "  "+hive.Clean(l, 200))
		}
	}
	if m.BaseBranch != "" {
		out = append(out, "", "To merge it:", "  git -C "+shellWord(m.Repo)+" switch "+shellWord(m.BaseBranch), "  git -C "+shellWord(m.Repo)+" merge "+shellWord(m.Branch))
	}
	return out, nil
}

// shellWord quotes s for a POSIX shell when it needs it.
func shellWord(s string) string {
	if s != "" && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789/._-:@+=") == "" {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// SessionInfo is the agent's session id ("" none recorded) and, for
// claude, the transcript file of it ("" not written yet).
func SessionInfo(h *hive.Hive, name string) (id, transcript string) {
	s, err := LoadSpec(h, name)
	if err != nil {
		return "", ""
	}
	id = s.SessionID
	if s.Kind == "claude" && uuidRe.MatchString(id) {
		home, _ := os.UserHomeDir()
		if m, _ := filepath.Glob(filepath.Join(home, ".claude", "projects", "*", id+".jsonl")); len(m) > 0 {
			transcript = m[0]
		}
	}
	return id, transcript
}
