package hive

// Activity: what each agent is doing, for the Office dashboard. The agent's
// own hook process (`sb hook`, inside the agent's sandbox) appends one
// compact line per lifecycle event to agents/<name>/activity.jsonl, its own
// folder; the dashboard reads the tail. Bounded: past ActivityMaxBytes the
// file is rewritten with its newest ActivityKeep lines. Display only: an
// agent can write anything there, so every field is cleaned before it is
// shown, and nothing decides on it.

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// Activity is one event line.
type Activity struct {
	Ts     string `json:"ts"`               // RFC3339 (UTC)
	Agent  string `json:"agent,omitempty"`  // filled in by the reader
	Kind   string `json:"kind"`             // prompt | tool | denied | stop | start
	Tool   string `json:"tool,omitempty"`   // the tool's name
	Target string `json:"target,omitempty"` // file, command, pattern... (cut)
	Text   string `json:"text,omitempty"`   // the prompt, or the last reply line
}

// Time parses Ts (zero when unreadable).
func (a Activity) Time() time.Time {
	t, _ := time.Parse(time.RFC3339Nano, a.Ts)
	return t
}

const (
	ActivityKeep     = 200
	ActivityMaxBytes = 96 << 10
	activityFile     = "activity.jsonl"
)

// ActivityPath is agents/<name>/activity.jsonl.
func (h *Hive) ActivityPath(name string) string {
	return filepath.Join(h.AgentDir(name), activityFile)
}

// AppendActivity appends one event (no-follow; a link in its place is
// replaced, never written through). Errors are ignored by callers: the
// feed never blocks a hook.
func (h *Hive) AppendActivity(name string, a Activity) error {
	if !NameRe.MatchString(name) {
		return ErrUnsafePath
	}
	if a.Ts == "" {
		a.Ts = time.Now().UTC().Format(time.RFC3339Nano)
	}
	a.Agent = ""
	a.Tool, a.Target, a.Text = Clean(a.Tool, 64), Clean(a.Target, 200), Clean(a.Text, 300)
	line, err := json.Marshal(a)
	if err != nil {
		return err
	}
	line = append(line, '\n')
	dir := h.AgentDir(name)
	if err := SafeDir(h.Root, dir, false); err != nil {
		return err
	}
	p := filepath.Join(dir, activityFile)
	// One writer at a time (hook processes of one agent can overlap): the
	// rotation's read-and-rewrite must not drop a line appended meanwhile.
	defer activityLock(dir)()
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_APPEND|os.O_CREATE|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0o644)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) {
			// A link where the feed belongs: replace it with a fresh file.
			return WriteNoFollow(h.Root, p, line, 0o644)
		}
		return err
	}
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		f.Close()
		return WriteNoFollow(h.Root, p, line, 0o644)
	}
	if s, ok := st.Sys().(*syscall.Stat_t); ok && s.Nlink > 1 {
		f.Close()
		return WriteNoFollow(h.Root, p, line, 0o644)
	}
	_, err = f.Write(line)
	size := st.Size() + int64(len(line))
	f.Close()
	if err == nil && size > ActivityMaxBytes {
		// Rotate: keep the newest lines (temp file + rename).
		if b, rerr := ReadNoFollow(h.Root, p); rerr == nil {
			lines := bytes.Split(bytes.TrimRight(b, "\n"), []byte{'\n'})
			if len(lines) > ActivityKeep {
				lines = lines[len(lines)-ActivityKeep:]
			}
			_ = WriteNoFollow(h.Root, p, append(bytes.Join(lines, []byte{'\n'}), '\n'), 0o644)
		}
	}
	return err
}

// activityLock flocks agents/<name>/.activity.lock (no-follow); it returns
// the unlock. Without a lock file it locks nothing.
func activityLock(dir string) func() {
	f, err := os.OpenFile(filepath.Join(dir, ".activity.lock"), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0o644)
	if err != nil {
		return func() {}
	}
	if syscall.Flock(int(f.Fd()), syscall.LOCK_EX) != nil {
		f.Close()
		return func() {}
	}
	return func() { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN); f.Close() }
}

// ReadActivity returns an agent's newest max events, oldest first, read
// from the tail of its feed (at most 64 KiB).
func (h *Hive) ReadActivity(name string, max int) []Activity {
	p := h.ActivityPath(name)
	if SafeDir(h.Root, filepath.Dir(p), false) != nil {
		return nil
	}
	f, err := os.OpenFile(p, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return nil
	}
	const tail = 64 << 10
	if st.Size() > tail {
		_, _ = f.Seek(st.Size()-tail, io.SeekStart)
	}
	b, _ := io.ReadAll(io.LimitReader(f, tail))
	var out []Activity
	for _, l := range bytes.Split(b, []byte{'\n'}) {
		var a Activity
		if len(l) == 0 || json.Unmarshal(l, &a) != nil || a.Kind == "" {
			continue
		}
		a.Agent = name
		out = append(out, a)
	}
	if max > 0 && len(out) > max {
		out = out[len(out)-max:]
	}
	return out
}
