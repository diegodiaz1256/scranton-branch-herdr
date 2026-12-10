package hive

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// Chat from the human is not hive mail: it is typed into the agent's own
// session as a normal user turn, and the agent answers there. It is never
// filed in an inbox (so it is not open work for the stall check); it is
// only logged. A message for a busy agent waits in hive/.chat/<name>.json
// until the router sees it idle.

func (h *Hive) chatPath(name string) string { return filepath.Join(h.Root, ".chat", name+".json") }

// LogChat records a human chat turn in log.jsonl.
func (h *Hive) LogChat(to, text string) {
	h.Log(map[string]any{"kind": "chat", "from": "human", "to": to, "text": Clean(text, 2000)})
}

// QueueChat appends a chat turn for name.
func (h *Hive) QueueChat(name, text string) error {
	if !NameRe.MatchString(name) {
		return os.ErrInvalid
	}
	unlock := h.lock("chat")
	defer unlock()
	q := h.readChat(name)
	q = append(q, text)
	_ = os.MkdirAll(filepath.Join(h.Root, ".chat"), 0o755)
	return WriteJSONAtomic(h.chatPath(name), q)
}

// PopChat takes the oldest queued chat turn for name.
func (h *Hive) PopChat(name string) (string, bool) {
	if !NameRe.MatchString(name) {
		return "", false
	}
	unlock := h.lock("chat")
	defer unlock()
	q := h.readChat(name)
	if len(q) == 0 {
		return "", false
	}
	if len(q) == 1 {
		_ = os.Remove(h.chatPath(name))
	} else {
		_ = WriteJSONAtomic(h.chatPath(name), q[1:])
	}
	return q[0], true
}

// UnpopChat puts a turn back at the front (its delivery failed).
func (h *Hive) UnpopChat(name, text string) {
	unlock := h.lock("chat")
	defer unlock()
	q := append([]string{text}, h.readChat(name)...)
	_ = os.MkdirAll(filepath.Join(h.Root, ".chat"), 0o755)
	_ = WriteJSONAtomic(h.chatPath(name), q)
}

// ChatQueued is how many turns wait for name.
func (h *Hive) ChatQueued(name string) int { return len(h.readChat(name)) }

func (h *Hive) readChat(name string) []string {
	var q []string
	if b, err := os.ReadFile(h.chatPath(name)); err == nil {
		_ = json.Unmarshal(b, &q)
	}
	return q
}

