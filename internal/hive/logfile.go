package hive

// log.jsonl is bounded: past LogMaxBytes the writer that crosses the cap
// rotates it (under hive/.log.lock) to log.1.jsonl (log.2, ... up to
// LogKeep old files; the oldest is dropped) and starts the new file with a
// "floor" checkpoint line: the open requests, each agent's last message and
// the last floor activity at that moment. So ReadFloor needs only the
// current file, and the live readers (dashboard, router, stall check) never
// scan more than LogMaxBytes. Readers that want history ask for it
// (LogFiles, LogTail).

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"syscall"
	"time"
)

// LogMaxBytes and LogKeep bound log.jsonl (variables so tests can shrink them).
var (
	LogMaxBytes int64 = 8 << 20
	LogKeep           = 3
)

// LogPath is hive/log.jsonl, the current event feed.
func (h *Hive) LogPath() string { return filepath.Join(h.Root, "log.jsonl") }

// rotatedLog is log.<i>.jsonl (1 = newest old file).
func (h *Hive) rotatedLog(i int) string {
	return filepath.Join(h.Root, "log."+strconv.Itoa(i)+".jsonl")
}

// LogFiles are the feed's files that exist, oldest first, the current one
// last. history=false is just the current file.
func (h *Hive) LogFiles(history bool) []string {
	var out []string
	if history {
		for i := LogKeep; i >= 1; i-- {
			if st, err := os.Lstat(h.rotatedLog(i)); err == nil && st.Mode().IsRegular() {
				out = append(out, h.rotatedLog(i))
			}
		}
	}
	if st, err := os.Lstat(h.LogPath()); err == nil && st.Mode().IsRegular() {
		out = append(out, h.LogPath())
	}
	return out
}

// LogTail is the last max bytes of the feed, whole lines only, reaching
// into the rotated files when the current one is shorter (just rotated).
func (h *Hive) LogTail(max int64) []byte {
	files := h.LogFiles(true)
	var chunks [][]byte
	left := max
	for i := len(files) - 1; i >= 0 && left > 0; i-- {
		b, whole := tailOf(files[i], left)
		if len(b) > 0 {
			chunks = append(chunks, b)
			left -= int64(len(b))
		}
		if !whole {
			break
		}
	}
	var out []byte
	for i := len(chunks) - 1; i >= 0; i-- {
		c := chunks[i]
		if len(c) > 0 && c[len(c)-1] != '\n' {
			c = append(c, '\n')
		}
		out = append(out, c...)
	}
	return out
}

// tailOf reads the last max bytes of p from a line start; whole says the
// whole file fit.
func tailOf(p string, max int64) ([]byte, bool) {
	f, err := os.Open(p)
	if err != nil {
		return nil, true
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, true
	}
	if st.Size() <= max {
		b, _ := io.ReadAll(f)
		return b, true
	}
	_, _ = f.Seek(st.Size()-max, io.SeekStart)
	b, _ := io.ReadAll(io.LimitReader(f, max))
	if i := bytes.IndexByte(b, '\n'); i >= 0 {
		b = b[i+1:]
	} else {
		b = nil
	}
	return b, false
}

// appendLog writes one line under the log lock and rotates past the cap.
// Without the lock (a read-only hive root) it appends and never rotates.
func (h *Hive) appendLog(line []byte) {
	unlock := h.tryLogLock()
	defer unlock.fn()
	f, err := os.OpenFile(h.LogPath(), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	_, werr := f.Write(line)
	var size int64
	if st, err := f.Stat(); err == nil {
		size = st.Size()
	}
	f.Close()
	if werr == nil && unlock.held && size > LogMaxBytes {
		h.rotateLog()
	}
}

type logLock struct {
	held bool
	fn   func()
}

func (h *Hive) tryLogLock() logLock {
	f, err := os.OpenFile(filepath.Join(h.Root, ".log.lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return logLock{fn: func() {}}
	}
	if syscall.Flock(int(f.Fd()), syscall.LOCK_EX) != nil {
		f.Close()
		return logLock{fn: func() {}}
	}
	return logLock{held: true, fn: func() { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN); f.Close() }}
}

// floorCheckpoint is the first line of a rotated-in log.jsonl.
type floorCheckpoint struct {
	Kind         string          `json:"kind"` // "floor"
	Open         []OpenRequest   `json:"open"`
	LastSent     map[string]Sent `json:"last_sent"`
	LastActivity time.Time       `json:"last_activity"`
	Ts           string          `json:"ts"`
}

// rotateLog: the caller holds the log lock. The new file (checkpoint line)
// replaces log.jsonl atomically; the old one is kept as log.1.jsonl by a
// hard link made before the swap, so a reader always finds a full file.
func (h *Hive) rotateLog() {
	cur := h.LogPath()
	st := newFloorState()
	fh, err := os.Open(cur)
	if err != nil {
		return
	}
	st.feed(fh)
	fh.Close()
	fl := st.floor()
	cp := floorCheckpoint{Kind: "floor", Open: fl.Open, LastSent: fl.LastSent, LastActivity: fl.LastActivity,
		Ts: time.Now().UTC().Format(time.RFC3339Nano)}
	b, err := json.Marshal(cp)
	if err != nil {
		return
	}
	_ = os.Remove(h.rotatedLog(LogKeep))
	for i := LogKeep - 1; i >= 1; i-- {
		_ = os.Rename(h.rotatedLog(i), h.rotatedLog(i+1))
	}
	if LogKeep < 1 {
		_ = WriteAtomic(cur, append(b, '\n'))
		return
	}
	if err := os.Link(cur, h.rotatedLog(1)); err != nil {
		// No hard links here: copy what we have, then swap.
		if data, rerr := os.ReadFile(cur); rerr == nil {
			_ = WriteAtomic(h.rotatedLog(1), data)
		}
	}
	_ = WriteAtomic(cur, append(b, '\n'))
}

// floorState is ReadFloor's running state, fed line by line.
type floorState struct {
	open     map[floorKey]OpenRequest
	seq      map[floorKey]int
	next     int
	lastSent map[string]Sent
	lastAct  time.Time
}

type floorKey struct{ id, owner string }

func newFloorState() *floorState {
	return &floorState{open: map[floorKey]OpenRequest{}, seq: map[floorKey]int{}, lastSent: map[string]Sent{}}
}

// feed reads every complete line of r; it returns the bytes consumed (a
// last line without its newline is left for the next read).
func (s *floorState) feed(r io.Reader) int64 {
	b, _ := io.ReadAll(r)
	var n int64
	for {
		i := bytes.IndexByte(b, '\n')
		if i < 0 {
			break
		}
		s.line(b[:i])
		b = b[i+1:]
		n += int64(i + 1)
	}
	return n
}

func (s *floorState) line(l []byte) {
	if len(l) == 0 {
		return
	}
	var e logEntry
	if json.Unmarshal(l, &e) != nil {
		return
	}
	at, _ := time.Parse(time.RFC3339Nano, e.Ts)
	switch e.Kind {
	case "msg":
	case "floor": // a rotation checkpoint: the state at that moment
		var cp floorCheckpoint
		if json.Unmarshal(l, &cp) != nil {
			return
		}
		*s = *newFloorState()
		for _, r := range cp.Open {
			k := floorKey{r.ID, r.Owner}
			s.open[k], s.seq[k] = r, s.next
			s.next++
		}
		for n, v := range cp.LastSent {
			s.lastSent[n] = v
		}
		s.lastAct = cp.LastActivity
		return
	case "cancelled": // a request taken back (tasks.go)
		s.drop(floorKey{e.ID, e.To})
		return
	case "wake", "hire", "stall":
		if at.After(s.lastAct) {
			s.lastAct = at
		}
		return
	default:
		return
	}
	if at.After(s.lastAct) {
		s.lastAct = at
	}
	s.lastSent[e.From] = Sent{ID: e.ID, To: e.To, Act: e.Act, Subject: e.Subject, At: at}
	if e.InReplyTo != "" {
		s.drop(floorKey{e.InReplyTo, e.From})
	}
	if e.Act == "request" || e.Act == "query" || e.Act == "propose" {
		for _, d := range e.Delivered {
			if d == e.From {
				continue
			}
			k := floorKey{e.ID, d}
			if _, ok := s.seq[k]; !ok {
				s.seq[k] = s.next
				s.next++
			}
			s.open[k] = OpenRequest{ID: e.ID, From: e.From, Owner: d, Act: e.Act, Subject: e.Subject, At: at}
		}
	}
}

func (s *floorState) drop(k floorKey) {
	delete(s.open, k)
	delete(s.seq, k)
}

// floor is a copy of the state (open requests in the order they came).
func (s *floorState) floor() Floor {
	f := Floor{LastSent: make(map[string]Sent, len(s.lastSent)), LastActivity: s.lastAct}
	for n, v := range s.lastSent {
		f.LastSent[n] = v
	}
	keys := make([]floorKey, 0, len(s.open))
	for k := range s.open {
		keys = append(keys, k)
	}
	sortKeys(keys, s.seq)
	for _, k := range keys {
		f.Open = append(f.Open, s.open[k])
	}
	return f
}

func sortKeys(keys []floorKey, seq map[floorKey]int) {
	for i := 1; i < len(keys); i++ {
		for j := i; j > 0 && seq[keys[j]] < seq[keys[j-1]]; j-- {
			keys[j], keys[j-1] = keys[j-1], keys[j]
		}
	}
}

// floorCache keeps each hive's floor between calls in this process: a tick
// reads only the bytes appended since the last one. A different file
// (rotation), a shorter one, or changed bytes before the offset start over.
type floorCache struct {
	mu    sync.Mutex
	ino   uint64
	off   int64
	guard []byte // the bytes just before off, to catch a rewritten file
	st    *floorState
}

var floorCaches sync.Map // root -> *floorCache

const floorGuard = 64

func (h *Hive) readFloorCached() Floor {
	v, _ := floorCaches.LoadOrStore(filepath.Clean(h.Root), &floorCache{})
	fc := v.(*floorCache)
	fc.mu.Lock()
	defer fc.mu.Unlock()
	fh, err := os.Open(h.LogPath())
	if err != nil {
		fc.st, fc.off, fc.ino, fc.guard = nil, 0, 0, nil
		return newFloorState().floor()
	}
	defer fh.Close()
	info, err := fh.Stat()
	if err != nil {
		return newFloorState().floor()
	}
	var ino uint64
	if s, ok := info.Sys().(*syscall.Stat_t); ok {
		ino = uint64(s.Ino)
	}
	if fc.st == nil || ino != fc.ino || info.Size() < fc.off || !fc.guardOK(fh) {
		fc.st, fc.off, fc.ino = newFloorState(), 0, ino
	}
	if _, err := fh.Seek(fc.off, io.SeekStart); err != nil {
		fc.st, fc.off = newFloorState(), 0
		_, _ = fh.Seek(0, io.SeekStart)
	}
	fc.off += fc.st.feed(io.LimitReader(fh, info.Size()-fc.off))
	fc.guard = nil
	if fc.off > 0 {
		start := fc.off - floorGuard
		if start < 0 {
			start = 0
		}
		buf := make([]byte, fc.off-start)
		if _, err := fh.ReadAt(buf, start); err == nil {
			fc.guard = buf
		}
	}
	return fc.st.floor()
}

func (fc *floorCache) guardOK(fh *os.File) bool {
	if len(fc.guard) == 0 {
		return fc.off == 0
	}
	buf := make([]byte, len(fc.guard))
	if _, err := fh.ReadAt(buf, fc.off-int64(len(buf))); err != nil {
		return false
	}
	return bytes.Equal(buf, fc.guard)
}
