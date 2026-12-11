// Package memory is the office's shared memory. Two stores:
//
//   - memory.db: one SQLite database in the hive with a full-text index
//     (FTS5), pure Go (modernc.org/sqlite, no CGO). Always there: keyword
//     recall needs nothing installed, and it is where memory_remember
//     writes.
//   - the palace (palace.go): semantic recall through the MemPalace CLI,
//     like Scranton Branch's src/main/memory.ts, when it is installed. sb
//     mines the agents' folders, research/ and what they remembered into
//     it (mine.go).
//
// Query (query.go) picks semantic when it can and falls back to keywords,
// saying which. Each agent's memory.md stays its own.
package memory

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// DB is the shared memory.
type DB struct{ db *sql.DB }

// Item is one memory.
type Item struct {
	ID      int64  `json:"id"`
	Agent   string `json:"agent"`
	Text    string `json:"text"`
	Tags    string `json:"tags,omitempty"`
	Created string `json:"created"`
	Snippet string `json:"snippet,omitempty"`
	// Set on search results: where it came from ("memory.db" for a
	// remembered item, else the file, relative to the hive) and the
	// semantic match (cosine; 0 for a keyword hit).
	Source string  `json:"source,omitempty"`
	Score  float64 `json:"score,omitempty"`
}

var errEmpty = errors.New("empty memory")

// Path is hive/memory.db.
func Path(hiveRoot string) string { return filepath.Join(hiveRoot, "memory.db") }

// Open opens (and creates) the database.
func Open(path string) (*DB, error) {
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS memories(id INTEGER PRIMARY KEY, agent TEXT NOT NULL, text TEXT NOT NULL, tags TEXT NOT NULL DEFAULT '', created TEXT NOT NULL)`,
		`CREATE VIRTUAL TABLE IF NOT EXISTS memories_fts USING fts5(text, tags, agent, content='memories', content_rowid='id', tokenize='unicode61 remove_diacritics 2')`,
		`CREATE TRIGGER IF NOT EXISTS memories_ai AFTER INSERT ON memories BEGIN INSERT INTO memories_fts(rowid, text, tags, agent) VALUES (new.id, new.text, new.tags, new.agent); END`,
		`CREATE TRIGGER IF NOT EXISTS memories_ad AFTER DELETE ON memories BEGIN INSERT INTO memories_fts(memories_fts, rowid, text, tags, agent) VALUES ('delete', old.id, old.text, old.tags, old.agent); END`,
	}
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			db.Close()
			return nil, fmt.Errorf("memory db: %w", err)
		}
	}
	return &DB{db: db}, nil
}

func (m *DB) Close() error { return m.db.Close() }

// OpenRead opens the database for reading. Inside an agent's sandbox the
// hive root is read-only and the WAL cannot be opened for writing: then it
// is read as an immutable snapshot (what the last checkpoint holds).
func OpenRead(path string) (*DB, error) {
	if m, err := Open(path); err == nil {
		return m, nil
	} else if _, serr := os.Stat(path); serr != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro&immutable=1")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, err
	}
	return &DB{db: db}, nil
}

// Remember stores one memory.
func (m *DB) Remember(agent, text, tags string) (int64, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return 0, errEmpty
	}
	if len(text) > 8000 {
		text = text[:8000]
	}
	r, err := m.db.Exec(`INSERT INTO memories(agent, text, tags, created) VALUES (?,?,?,?)`, agent, text, tags, time.Now().UTC().Format(time.RFC3339))
	if err != nil {
		return 0, err
	}
	// Into the main file now: a sandboxed reader opens it immutable
	// (OpenRead) and would not see what is still only in the WAL.
	_, _ = m.db.Exec(`PRAGMA wal_checkpoint(PASSIVE)`)
	return r.LastInsertId()
}

// Forget deletes a memory (only its author may).
func (m *DB) Forget(agent string, id int64) (bool, error) {
	r, err := m.db.Exec(`DELETE FROM memories WHERE id=? AND (agent=? OR ?='human')`, id, agent, agent)
	if err != nil {
		return false, err
	}
	n, _ := r.RowsAffected()
	return n > 0, nil
}

// Search runs a full-text query (FTS5 syntax: words, "phrases", OR, prefix*),
// best match first. A query FTS5 cannot parse is retried as plain words.
func (m *DB) Search(query string, limit int) ([]Item, error) {
	if limit <= 0 || limit > 50 {
		limit = 10
	}
	q := strings.TrimSpace(query)
	if q == "" {
		return m.Recent(limit)
	}
	items, err := m.search(q, limit)
	if err != nil {
		items, err = m.search(quoteWords(q), limit)
	}
	return items, err
}

func (m *DB) search(q string, limit int) ([]Item, error) {
	rows, err := m.db.Query(`SELECT m.id, m.agent, m.text, m.tags, m.created, snippet(memories_fts, 0, '[', ']', '…', 12)
		FROM memories_fts JOIN memories m ON m.id = memories_fts.rowid WHERE memories_fts MATCH ? ORDER BY bm25(memories_fts) LIMIT ?`, q, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Item
	for rows.Next() {
		var it Item
		if err := rows.Scan(&it.ID, &it.Agent, &it.Text, &it.Tags, &it.Created, &it.Snippet); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

func quoteWords(q string) string {
	var parts []string
	for _, w := range strings.Fields(q) {
		w = strings.Trim(w, `"'`)
		if w != "" {
			parts = append(parts, `"`+strings.ReplaceAll(w, `"`, `""`)+`"`)
		}
	}
	return strings.Join(parts, " OR ")
}

// Recent lists the newest memories.
func (m *DB) Recent(limit int) ([]Item, error) {
	rows, err := m.db.Query(`SELECT id, agent, text, tags, created FROM memories ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Item
	for rows.Next() {
		var it Item
		if err := rows.Scan(&it.ID, &it.Agent, &it.Text, &it.Tags, &it.Created); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// Count returns how many memories there are.
func (m *DB) Count() int {
	var n int
	_ = m.db.QueryRow(`SELECT count(*) FROM memories`).Scan(&n)
	return n
}
