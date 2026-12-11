package memory

// The memory outbox: how a sandboxed agent saves a memory. Inside bwrap the
// hive root is read-only, so `sb mcp` (which runs inside the agent's
// sandbox for every engine but Claude Code) cannot write memory.db or the
// palace. It drops agents/<self>/memory-outbox/<stamp>.json in the agent's
// own folder instead, and the router, outside every sandbox, files it
// (Ingest). Same pattern as the hive's outbox/ → inbox/ mail.

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"scranton-branch-herdr/internal/hive"
)

// OutboxDir is agents/<name>/memory-outbox.
func OutboxDir(h *hive.Hive, name string) string {
	return filepath.Join(h.AgentDir(name), "memory-outbox")
}

type outboxNote struct {
	Text string `json:"text"`
	Tags string `json:"tags,omitempty"`
	At   string `json:"at,omitempty"`
}

// QueueRemember writes one memory to the agent's memory outbox.
func QueueRemember(h *hive.Hive, agent, text, tags string) (string, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return "", errEmpty
	}
	r := make([]byte, 4)
	_, _ = rand.Read(r)
	name := time.Now().UTC().Format("20060102T150405.000000000") + "-" + hex.EncodeToString(r) + ".json"
	b, _ := json.Marshal(outboxNote{Text: text, Tags: tags, At: time.Now().UTC().Format(time.RFC3339)})
	p := filepath.Join(OutboxDir(h, agent), name)
	if err := hive.WriteNoFollow(h.Root, p, b, 0o644); err != nil {
		return "", err
	}
	return name, nil
}

// MaxIngest bounds one router pass.
const MaxIngest = 200

// Ingest files every agent's queued memories into memory.db (the author
// is the folder's owner, never a field in the file) and removes them. A
// link or anything that is not a regular JSON note is removed unread.
func Ingest(h *hive.Hive) int {
	type note struct {
		agent, path string
	}
	var todo []note
	for _, m := range h.Members() {
		dir := OutboxDir(h, m)
		ents, err := hive.ReadDirNoFollow(h.Root, dir)
		if err != nil {
			continue
		}
		for _, e := range ents {
			if strings.HasSuffix(e.Name(), ".json") && len(todo) < MaxIngest {
				todo = append(todo, note{m, filepath.Join(dir, e.Name())})
			}
		}
	}
	if len(todo) == 0 {
		return 0
	}
	db, err := Open(Path(h.Root))
	if err != nil {
		return 0
	}
	defer db.Close()
	n := 0
	for _, t := range todo {
		b, err := hive.ReadNoFollow(h.Root, t.path)
		var on outboxNote
		if err == nil && json.Unmarshal(b, &on) == nil && strings.TrimSpace(on.Text) != "" {
			if _, err := db.Remember(t.agent, on.Text, hive.Clean(on.Tags, 200)); err == nil {
				n++
			} else {
				continue // keep it for the next pass
			}
		}
		_ = os.Remove(t.path) // removes a link itself, never its target
	}
	if n > 0 {
		h.Log(map[string]any{"kind": "memory-ingest", "count": n})
	}
	return n
}
