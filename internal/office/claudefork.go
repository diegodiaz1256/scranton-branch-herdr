package office

// When Claude Code resumes a session made under another account (the
// human logged in again with another one), it copies it to a new id and
// marks the copy's first records with {"forkedFrom":{"sessionId":"<old>"}}.
// Resuming the old id again makes another copy, and the conversation since
// is lost each time: sb follows the copies to the newest one.

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// FollowClaudeForks returns the newest copy of session id (copies of
// copies too) in the projects folder that holds it; id itself when none.
func FollowClaudeForks(projects, id string) string {
	seen := map[string]bool{}
	for !seen[id] {
		seen[id] = true
		m, _ := filepath.Glob(filepath.Join(projects, "*", id+".jsonl"))
		if len(m) == 0 {
			return id
		}
		next, best := "", int64(0)
		files, _ := filepath.Glob(filepath.Join(filepath.Dir(m[0]), "*.jsonl"))
		for _, f := range files {
			child := strings.TrimSuffix(filepath.Base(f), ".jsonl")
			if child == id || seen[child] || forkedFrom(f) != id {
				continue
			}
			if st, err := os.Stat(f); err == nil && st.ModTime().UnixNano() > best {
				next, best = child, st.ModTime().UnixNano()
			}
		}
		if next == "" {
			return id
		}
		id = next
	}
	return id
}

// forkedFrom: the session a transcript was copied from, read from its
// first records.
func forkedFrom(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 8<<20)
	for i := 0; i < 8 && sc.Scan(); i++ {
		line := sc.Bytes()
		if !strings.Contains(string(line), `"forkedFrom"`) {
			continue
		}
		var r struct {
			ForkedFrom struct {
				SessionID string `json:"sessionId"`
			} `json:"forkedFrom"`
		}
		if json.Unmarshal(line, &r) == nil && r.ForkedFrom.SessionID != "" {
			return r.ForkedFrom.SessionID
		}
	}
	return ""
}

// ClaudeProjects: Claude Code's transcripts folder.
func ClaudeProjects() string {
	home, _ := os.UserHomeDir()
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		return filepath.Join(d, "projects")
	}
	return filepath.Join(home, ".claude", "projects")
}
