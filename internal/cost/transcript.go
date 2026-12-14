package cost

// Claude Code transcripts (~/.claude/projects/<dir>/<session>.jsonl) are
// append-only JSONL. Each assistant record carries message.usage and
// message.model; a message split into several content blocks is written as
// several lines with the same message.id, so ids are deduplicated (the
// original app summed every line). Only complete lines are consumed: a torn
// trailing line is read again once the writer finishes it.
//
// The hook runs outside every sandbox and the path comes from the hook
// payload, so the file is read only below the Claude projects folder, never
// through a link (folders Lstat'ed by hive.SafeDir, the file opened with
// O_NOFOLLOW, regular and singly linked).

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"scranton-branch-herdr/internal/hive"
)

// Usage is a token split.
type Usage struct {
	Input      int64 `json:"input"`
	Output     int64 `json:"output"`
	CacheRead  int64 `json:"cache_read"`
	CacheWrite int64 `json:"cache_write"`
}

// Total is every kind of token.
func (u Usage) Total() int64 { return u.Input + u.Output + u.CacheRead + u.CacheWrite }

// Work is what the agent's own work put through the model: cache reads are
// left out (breaker.ts workTokensOf, #189: they grow with the request count
// against a fixed context, not with what the agent does).
func (u Usage) Work() int64 { return u.Input + u.Output + u.CacheWrite }

func (u *Usage) Add(o Usage) {
	u.Input += o.Input
	u.Output += o.Output
	u.CacheRead += o.CacheRead
	u.CacheWrite += o.CacheWrite
}

// Record is one assistant record of a transcript.
type Record struct {
	ID    string // message.id (+ requestId): the dedupe key
	Model string
	Time  time.Time
	Usage Usage
	// ErrText is the text of an API error record (usage limit, 429,
	// overloaded), "" otherwise.
	ErrText string
	// Strict: a model without a rule has no price (not the table's default,
	// which is a Claude one).
	Strict bool
}

type rawLine struct {
	Type              string `json:"type"`
	Timestamp         string `json:"timestamp"`
	RequestID         string `json:"requestId"`
	IsAPIErrorMessage bool   `json:"isApiErrorMessage"`
	Error             any    `json:"error"`
	Message           *struct {
		ID      string          `json:"id"`
		Model   string          `json:"model"`
		Content json.RawMessage `json:"content"`
		Usage   *struct {
			Input      int64 `json:"input_tokens"`
			Output     int64 `json:"output_tokens"`
			CacheRead  int64 `json:"cache_read_input_tokens"`
			CacheWrite int64 `json:"cache_creation_input_tokens"`
		} `json:"usage"`
	} `json:"message"`
}

// ParseLines reads complete JSONL lines; anything that is not an assistant
// record is skipped.
func ParseLines(b []byte) []Record {
	var out []Record
	for _, line := range bytes.Split(b, []byte{'\n'}) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 || !bytes.Contains(line, []byte(`"assistant"`)) {
			continue
		}
		var l rawLine
		if json.Unmarshal(line, &l) != nil || l.Type != "assistant" || l.Message == nil {
			continue
		}
		r := Record{Model: NormalizeModel(l.Message.Model)}
		r.Time, _ = time.Parse(time.RFC3339Nano, l.Timestamp)
		if l.Message.ID != "" {
			r.ID = l.Message.ID + ":" + l.RequestID
		}
		if u := l.Message.Usage; u != nil {
			r.Usage = Usage{Input: max(u.Input, 0), Output: max(u.Output, 0), CacheRead: max(u.CacheRead, 0), CacheWrite: max(u.CacheWrite, 0)}
		}
		if l.IsAPIErrorMessage || l.Error != nil || r.Model == "<synthetic>" {
			r.ErrText = contentText(l.Message.Content)
			if s, ok := l.Error.(string); ok && r.ErrText == "" {
				r.ErrText = s
			}
		}
		out = append(out, r)
	}
	return out
}

func contentText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	_ = json.Unmarshal(raw, &blocks)
	var parts []string
	for _, b := range blocks {
		if b.Text != "" {
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// ProjectsRoot is where Claude Code keeps transcripts: $CLAUDE_CONFIG_DIR/
// projects, else ~/.claude/projects. A variable so tests never touch the
// real one.
var ProjectsRoot = func() string {
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		return filepath.Join(d, "projects")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".claude", "projects")
}

// ErrOutside: a transcript path outside the projects folder.
var ErrOutside = errors.New("transcript outside the CLI's sessions folder")

// MaxRead bounds one incremental read.
const MaxRead = 16 << 20

// inside resolves the sessions folder (the user's own config folder may be a
// link, an agent's may not; nothing below either may be) and checks path is
// a .jsonl below it, named either through the link or the real folder.
func (s source) inside(path string) (root, p string, ok bool) {
	link := filepath.Clean(s.root)
	root = link
	if r, err := filepath.EvalSymlinks(link); err == nil && s.base == "" {
		root = r
	}
	p = filepath.Clean(path)
	if !filepath.IsAbs(p) || !strings.HasSuffix(p, ".jsonl") {
		return root, p, false
	}
	for _, base := range []string{root, link} {
		rel, err := filepath.Rel(base, p)
		if err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return root, filepath.Join(root, rel), true
		}
	}
	return root, p, false
}

// ReadTail is readTail for a Claude transcript.
func ReadTail(path string, offset int64, ino uint64) ([]byte, int64, uint64, error) {
	return claudeSource().readTail(path, offset, ino)
}

// readTail reads the complete lines of a transcript after offset, never
// through a link. A file that shrank or was replaced (other inode) is read
// from the start. It returns the bytes, the new offset and the inode.
func (s source) readTail(path string, offset int64, ino uint64) ([]byte, int64, uint64, error) {
	root, path, ok := s.inside(path)
	if !ok {
		return nil, offset, ino, fmt.Errorf("%s: %w", path, ErrOutside)
	}
	if s.base != "" {
		root = s.base
	}
	if err := hive.SafeDir(root, filepath.Dir(path), false); err != nil {
		return nil, offset, ino, err
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) {
			return nil, offset, ino, fmt.Errorf("%s: %w", path, hive.ErrUnsafePath)
		}
		return nil, offset, ino, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, offset, ino, err
	}
	if !st.Mode().IsRegular() {
		return nil, offset, ino, fmt.Errorf("%s: %w", path, hive.ErrUnsafePath)
	}
	var curIno uint64
	if s, ok := st.Sys().(*syscall.Stat_t); ok {
		if s.Nlink > 1 {
			return nil, offset, ino, fmt.Errorf("%s (hard link): %w", path, hive.ErrUnsafePath)
		}
		curIno = s.Ino
	}
	if (ino != 0 && curIno != ino) || st.Size() < offset {
		offset = 0
	}
	if st.Size() == offset {
		return nil, offset, curIno, nil
	}
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return nil, offset, curIno, err
	}
	b, err := io.ReadAll(io.LimitReader(f, MaxRead))
	if err != nil {
		return nil, offset, curIno, err
	}
	nl := bytes.LastIndexByte(b, '\n')
	if nl < 0 {
		if len(b) == MaxRead {
			// One line longer than MaxRead: skip it rather than stall forever.
			return nil, offset + int64(len(b)), curIno, nil
		}
		return nil, offset, curIno, nil
	}
	b = b[:nl+1]
	return b, offset + int64(len(b)), curIno, nil
}
