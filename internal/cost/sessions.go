package cost

// Which CLI wrote a session file, and the formats of the other two (Claude's
// is in transcript.go). Each was read from the CLI's own public source:
//
//   - Codex (codex-rs/protocol/src/protocol.rs, rust-v0.177.4): rollouts in
//     $CODEX_HOME/sessions/YYYY/MM/DD/rollout-*.jsonl. A `token_usage_record`
//     line carries one model response (response_id, model, usage); Codex
//     before it has only `event_msg` lines of type `token_count`, with the
//     last response's usage and the running total, and the model in
//     `turn_context`. The newer ones write both, so token_count counts only
//     in a file without records. input_tokens includes the cached and the
//     cache-write ones; output_tokens includes the reasoning.
//   - Gemini CLI (packages/core/src/services/chatRecordingService.ts, the
//     JSONL sessions of 0.40 and later): ~/.gemini/tmp/<project>/chats/
//     session-*.jsonl, a subagent's in chats/<session>/. A message of type
//     `gemini` is written again whenever it changes, with the same id; its
//     `tokens` appear once known. input includes cached; thoughts (billed as
//     output) and tool (billed as input) are apart.
//
// Models without a published price keep their tokens and cost nothing
// (Row.Unpriced): a guess would feed the caps.

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"scranton-branch-herdr/internal/hive"
)

// source is where one CLI keeps its sessions and how to read them.
type source struct {
	name string
	root string // sessions live below it
	base string // "" : root may be a link (the user's folder); else no link below base
	// parse reads complete lines; fs is what it must remember between reads.
	parse func(b []byte, fs *fileState) []Record
}

// fileState is what a parser remembers about a session file between reads.
type fileState struct {
	Thread  string `json:"thread,omitempty"`  // codex: this file's thread id
	Forked  bool   `json:"forked,omitempty"`  // codex: it starts with a copy of another
	Records bool   `json:"records,omitempty"` // codex: it has token_usage_record lines
	Model   string `json:"model,omitempty"`   // codex: the turn's model
	// Last is the time of the newest record counted. A file written anew is
	// read from the start, and what is not after Skip was counted before.
	Last time.Time `json:"last,omitzero"`
	Skip time.Time `json:"skip,omitzero"`
}

// GeminiRoot is where Gemini CLI keeps its sessions. A variable so tests
// never touch the real one.
var GeminiRoot = func() string {
	home := os.Getenv("GEMINI_CLI_HOME")
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	return filepath.Join(home, ".gemini", "tmp")
}

func claudeSource() source {
	return source{name: "claude", root: ProjectsRoot(), parse: func(b []byte, _ *fileState) []Record { return ParseLines(b) }}
}

// sourceOf finds the CLI whose folder holds path, by the path alone.
func sourceOf(h *hive.Hive, name, path string) source {
	for _, s := range []source{
		// The agent can write its CODEX_HOME, so no link is followed there.
		{name: "codex", root: filepath.Join(h.AgentDir(name), ".codex", "sessions"), base: h.Root, parse: parseCodex},
		{name: "gemini", root: GeminiRoot(), parse: parseGemini},
	} {
		if _, _, ok := s.inside(path); ok {
			return s
		}
	}
	return claudeSource()
}

// maxSiblings bounds the sessions read beside the hook's own.
const maxSiblings = 50

// siblings are the sessions of an agent's subagents: their last lines may
// come after their last hook, or they have no hook at all. Codex: every
// rollout of the agent's own CODEX_HOME written today or yesterday; Gemini:
// the folder named after the session. Claude tells them in SubagentStop.
func (s source) siblings(path, session string, now time.Time) []string {
	dir := ""
	switch s.name {
	case "codex":
		dir = s.root
	case "gemini":
		if sessionRe.MatchString(session) {
			dir = filepath.Join(filepath.Dir(path), session)
		}
	}
	if dir == "" {
		return nil
	}
	var out []string
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() || !strings.HasSuffix(p, ".jsonl") || p == path {
			return nil
		}
		if st, err := d.Info(); err == nil && now.Sub(st.ModTime()) < 48*time.Hour {
			out = append(out, p)
		}
		if len(out) >= maxSiblings {
			return fs.SkipAll
		}
		return nil
	})
	return out
}

var sessionRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

type codexUsage struct {
	Input      int64 `json:"input_tokens"`
	Cached     int64 `json:"cached_input_tokens"`
	CacheWrite int64 `json:"cache_write_input_tokens"`
	Output     int64 `json:"output_tokens"`
}

func (u codexUsage) usage() Usage {
	r, w := max(u.Cached, 0), max(u.CacheWrite, 0)
	return Usage{Input: max(u.Input-r-w, 0), Output: max(u.Output, 0), CacheRead: r, CacheWrite: w}
}

func parseCodex(b []byte, st *fileState) []Record {
	var out []Record
	for _, line := range bytes.Split(b, []byte{'\n'}) {
		if !bytes.Contains(line, []byte(`"session_meta"`)) && !bytes.Contains(line, []byte(`"turn_context"`)) &&
			!bytes.Contains(line, []byte(`"token_usage_record"`)) && !bytes.Contains(line, []byte(`"token_count"`)) {
			continue
		}
		var l struct {
			Timestamp string          `json:"timestamp"`
			Type      string          `json:"type"`
			Payload   json.RawMessage `json:"payload"`
		}
		if json.Unmarshal(line, &l) != nil {
			continue
		}
		r := Record{Strict: true}
		r.Time, _ = time.Parse(time.RFC3339Nano, l.Timestamp)
		switch l.Type {
		case "session_meta":
			var p struct {
				ID         string `json:"id"`
				ForkedFrom string `json:"forked_from_id"`
			}
			if json.Unmarshal(l.Payload, &p) == nil && st.Thread == "" {
				st.Thread, st.Forked = p.ID, p.ForkedFrom != ""
			}
			continue
		case "turn_context":
			var p struct {
				Model string `json:"model"`
			}
			if json.Unmarshal(l.Payload, &p) == nil && p.Model != "" {
				st.Model = p.Model
			}
			continue
		case "token_usage_record":
			var p struct {
				Thread   string     `json:"thread_id"`
				Response string     `json:"response_id"`
				Model    string     `json:"model"`
				Usage    codexUsage `json:"usage"`
			}
			if json.Unmarshal(l.Payload, &p) != nil {
				continue
			}
			st.Records = true
			if st.Thread != "" && p.Thread != st.Thread {
				continue // copied from the thread this one was forked from
			}
			r.ID, r.Model, r.Usage = p.Response, p.Model, p.Usage.usage()
		case "event_msg":
			var p struct {
				Type string `json:"type"`
				Info *struct {
					Total json.RawMessage `json:"total_token_usage"`
					Last  codexUsage      `json:"last_token_usage"`
				} `json:"info"`
			}
			// A fork's copied lines cannot be told from its own here: left out.
			if st.Records || st.Forked || json.Unmarshal(l.Payload, &p) != nil || p.Type != "token_count" || p.Info == nil {
				continue
			}
			// Sent again with the same totals when only the rate limits moved.
			r.ID, r.Usage = string(p.Info.Total), p.Info.Last.usage()
		default:
			continue
		}
		if r.Model == "" {
			r.Model = st.Model
		}
		if r.Model == "" {
			r.Model = "codex (model unknown)"
		}
		out = append(out, r)
	}
	return out
}

func parseGemini(b []byte, _ *fileState) []Record {
	var out []Record
	for _, line := range bytes.Split(b, []byte{'\n'}) {
		if !bytes.Contains(line, []byte(`"tokens"`)) {
			continue
		}
		var l struct {
			ID        string `json:"id"`
			Timestamp string `json:"timestamp"`
			Type      string `json:"type"`
			Model     string `json:"model"`
			Tokens    *struct {
				Input    int64 `json:"input"`
				Output   int64 `json:"output"`
				Cached   int64 `json:"cached"`
				Thoughts int64 `json:"thoughts"`
				Tool     int64 `json:"tool"`
			} `json:"tokens"`
		}
		if json.Unmarshal(line, &l) != nil || l.Type != "gemini" || l.Tokens == nil {
			continue
		}
		k := l.Tokens
		r := Record{ID: l.ID, Model: l.Model, Strict: true, Usage: Usage{
			Input:     max(k.Input-max(k.Cached, 0), 0) + max(k.Tool, 0),
			Output:    max(k.Output, 0) + max(k.Thoughts, 0),
			CacheRead: max(k.Cached, 0),
		}}
		if r.Model == "" {
			r.Model = "gemini (model unknown)"
		}
		r.Time, _ = time.Parse(time.RFC3339Nano, l.Timestamp)
		out = append(out, r)
	}
	return out
}

// ingestSiblings adds the sessions of the agent's subagents, then refreshes
// s's totals of the day.
func ingestSiblings(h *hive.Hive, name, path, session string, s *State, now time.Time) {
	if path == "" {
		return
	}
	others := sourceOf(h, name, path).siblings(path, session, now)
	for _, o := range others {
		_ = ingestOther(h, name, o, now)
	}
	if len(others) > 0 {
		_ = ingest(h, name, path, s, now)
	}
}

// sessionFile, in the agent's own folder, names the Codex or Gemini session
// its hooks saw last. Those CLIs run whole inside the OS sandbox, hooks
// included, where the ledger is read-only: the router reads the session
// from outside (Sweep).
const sessionFile = ".session.json"

type sessionNote struct {
	Path    string `json:"path"`
	Session string `json:"session,omitempty"`
}

func sessionPath(h *hive.Hive, name string) string {
	return filepath.Join(h.AgentDir(name), sessionFile)
}

func noteSession(h *hive.Hive, name, path, session string) {
	if path == "" || sourceOf(h, name, path).name == "claude" {
		return
	}
	b, _ := json.Marshal(sessionNote{path, session})
	if old, err := hive.ReadNoFollow(h.Root, sessionPath(h, name)); err == nil && bytes.Equal(old, b) {
		return
	}
	_ = hive.WriteNoFollow(h.Root, sessionPath(h, name), b, 0o644)
}

// Sweep reads a Codex or Gemini agent's sessions from outside its sandbox
// and halts the agent when a cap is reached (its next tool call is refused).
// The router calls it for every agent: when nothing was appended it costs
// two small reads and a stat. The note is the agent's to write, so its path
// is checked like a hook's.
func Sweep(h *hive.Hive, name string, now time.Time) {
	if !hive.NameRe.MatchString(name) {
		return
	}
	b, err := hive.ReadNoFollow(h.Root, sessionPath(h, name))
	var n sessionNote
	if err != nil || json.Unmarshal(b, &n) != nil || n.Path == "" || sourceOf(h, name, n.Path).name == "claude" {
		return
	}
	s := LoadState(h, name)
	st, err := os.Lstat(n.Path)
	if err != nil || (s.Transcript == n.Path && s.Off == st.Size()) || now.Sub(s.LastIngest) < IngestEvery {
		return
	}
	caps := h.Office().Caps
	Update(h, name, func(s *State) {
		_ = ingest(h, name, n.Path, s, now)
		ingestSiblings(h, name, n.Path, n.Session, s, now)
		if v := Evaluate(caps, *s, now); v.Halt {
			halt(h, name, s, v.Why, now)
		}
	})
}
