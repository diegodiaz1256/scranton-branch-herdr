package cost

// The ledger: hive/cost.db (pure Go SQLite, like memory.db). One row per
// agent, day (local) and model, plus one read cursor per transcript. The
// cursor moves in the same transaction as the totals, so a crash never
// counts a line twice. Only sb writes it (the hive root is not writable
// for agents).

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"time"

	"scranton-branch-herdr/internal/sqlitedb"
)

// DBPath is hive/cost.db.
func DBPath(hiveRoot string) string { return filepath.Join(hiveRoot, "cost.db") }

// Store is the cost ledger of one hive.
type Store struct {
	db   *sql.DB
	root string
}

// OpenStore opens (and creates) hive/cost.db.
func OpenStore(hiveRoot string) (*Store, error) {
	db, err := sqlitedb.Open(DBPath(hiveRoot),
		`CREATE TABLE IF NOT EXISTS usage(agent TEXT NOT NULL, day TEXT NOT NULL, model TEXT NOT NULL,
			input INTEGER NOT NULL DEFAULT 0, output INTEGER NOT NULL DEFAULT 0,
			cache_read INTEGER NOT NULL DEFAULT 0, cache_write INTEGER NOT NULL DEFAULT 0,
			usd REAL NOT NULL DEFAULT 0, PRIMARY KEY(agent, day, model))`,
		`CREATE TABLE IF NOT EXISTS cursors(path TEXT PRIMARY KEY, agent TEXT NOT NULL,
			off INTEGER NOT NULL, ino INTEGER NOT NULL, ids TEXT NOT NULL DEFAULT '[]', updated TEXT NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS cursor_state(path TEXT PRIMARY KEY, state TEXT NOT NULL)`,
	)
	if err != nil {
		return nil, fmt.Errorf("cost db: %w", err)
	}
	return &Store{db: db, root: hiveRoot}, nil
}

func (s *Store) Close() error { return s.db.Close() }

// Cursor is where the next read of a transcript starts.
type Cursor struct {
	Off int64
	Ino uint64
	IDs []string // recent message ids (dedupe across reads)
	// File is what the format's parser remembers (Codex, Gemini).
	File fileState
}

// Cursor returns the read position of path.
func (s *Store) Cursor(path string) Cursor {
	var c Cursor
	var ids string
	var ino int64
	if s.db.QueryRow(`SELECT off, ino, ids FROM cursors WHERE path=?`, path).Scan(&c.Off, &ino, &ids) == nil {
		c.Ino = uint64(ino)
		_ = json.Unmarshal([]byte(ids), &c.IDs)
	}
	var state string
	if s.db.QueryRow(`SELECT state FROM cursor_state WHERE path=?`, path).Scan(&state) == nil {
		_ = json.Unmarshal([]byte(state), &c.File)
	}
	return c
}

// keepIDs bounds the dedupe memory per transcript: the lines of one message
// are written one after the other.
const keepIDs = 64

// Day is the ledger's day key (local time).
func Day(t time.Time) string { return t.Local().Format("2006-01-02") }

// Apply adds records to the ledger and moves the cursor, in one
// transaction. Records already seen (by id) are skipped. It returns what
// was added.
func (s *Store) Apply(agent, path string, cur Cursor, recs []Record, t *Table, now time.Time) (Usage, float64, error) {
	seen := map[string]bool{}
	for _, id := range cur.IDs {
		seen[id] = true
	}
	type key struct{ day, model string }
	sum := map[key]Usage{}
	cost := map[key]float64{}
	var added Usage
	var usd float64
	for _, r := range recs {
		if r.ID != "" {
			if seen[r.ID] {
				continue
			}
			seen[r.ID] = true
			cur.IDs = append(cur.IDs, r.ID)
		}
		if r.Usage.Total() == 0 || (r.Strict && !r.Time.After(cur.File.Skip) && !r.Time.IsZero()) {
			continue
		}
		if r.Strict && r.Time.After(cur.File.Last) {
			cur.File.Last = r.Time
		}
		when := r.Time
		if when.IsZero() {
			when = now
		}
		k := key{Day(when), r.Model}
		u := sum[k]
		u.Add(r.Usage)
		sum[k] = u
		cost[k] += t.price(r, when)
	}
	if len(cur.IDs) > keepIDs {
		cur.IDs = cur.IDs[len(cur.IDs)-keepIDs:]
	}
	tx, err := s.db.Begin()
	if err != nil {
		return added, 0, err
	}
	defer tx.Rollback()
	keys := make([]key, 0, len(sum))
	for k := range sum {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i].day+keys[i].model < keys[j].day+keys[j].model })
	for _, k := range keys {
		u := sum[k]
		c := cost[k]
		if _, err := tx.Exec(`INSERT INTO usage(agent, day, model, input, output, cache_read, cache_write, usd) VALUES(?,?,?,?,?,?,?,?)
			ON CONFLICT(agent, day, model) DO UPDATE SET input=input+excluded.input, output=output+excluded.output,
			cache_read=cache_read+excluded.cache_read, cache_write=cache_write+excluded.cache_write, usd=usd+excluded.usd`,
			agent, k.day, k.model, u.Input, u.Output, u.CacheRead, u.CacheWrite, c); err != nil {
			return Usage{}, 0, err
		}
		added.Add(u)
		usd += c
	}
	ids, _ := json.Marshal(cur.IDs)
	if _, err := tx.Exec(`INSERT INTO cursors(path, agent, off, ino, ids, updated) VALUES(?,?,?,?,?,?)
		ON CONFLICT(path) DO UPDATE SET agent=excluded.agent, off=excluded.off, ino=excluded.ino, ids=excluded.ids, updated=excluded.updated`,
		path, agent, cur.Off, int64(cur.Ino), string(ids), now.UTC().Format(time.RFC3339)); err != nil {
		return Usage{}, 0, err
	}
	if cur.File != (fileState{}) {
		b, _ := json.Marshal(cur.File)
		if _, err := tx.Exec(`INSERT INTO cursor_state(path, state) VALUES(?,?) ON CONFLICT(path) DO UPDATE SET state=excluded.state`, path, string(b)); err != nil {
			return Usage{}, 0, err
		}
	}
	return added, usd, tx.Commit()
}

// Row is one line of a report.
type Row struct {
	Agent  string   `json:"agent"`
	USD    float64  `json:"usd"`
	Usage  Usage    `json:"tokens"`
	Models []string `json:"models,omitempty"`
	// Unpriced are the models among them with tokens and no known price.
	Unpriced []string `json:"unpriced,omitempty"`
}

// ByAgent totals per agent, for one day ("" = every day).
func (s *Store) ByAgent(day string) ([]Row, error) {
	q := `SELECT agent, model, SUM(input), SUM(output), SUM(cache_read), SUM(cache_write), SUM(usd) FROM usage`
	var args []any
	if day != "" {
		q += ` WHERE day=?`
		args = append(args, day)
	}
	q += ` GROUP BY agent, model ORDER BY agent, model`
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Row
	idx := map[string]int{}
	for rows.Next() {
		var agent, model string
		var u Usage
		var usd float64
		if err := rows.Scan(&agent, &model, &u.Input, &u.Output, &u.CacheRead, &u.CacheWrite, &usd); err != nil {
			return nil, err
		}
		i, ok := idx[agent]
		if !ok {
			i = len(out)
			idx[agent] = i
			out = append(out, Row{Agent: agent})
		}
		out[i].USD += usd
		out[i].Usage.Add(u)
		out[i].Models = append(out[i].Models, model)
		if usd == 0 && model != "<synthetic>" {
			out[i].Unpriced = append(out[i].Unpriced, model)
		}
	}
	return out, rows.Err()
}

// Agent is one agent's totals for a day ("" = every day).
func (s *Store) Agent(agent, day string) (Usage, float64) {
	q := `SELECT COALESCE(SUM(input),0), COALESCE(SUM(output),0), COALESCE(SUM(cache_read),0), COALESCE(SUM(cache_write),0), COALESCE(SUM(usd),0) FROM usage WHERE agent=?`
	args := []any{agent}
	if day != "" {
		q += ` AND day=?`
		args = append(args, day)
	}
	var u Usage
	var usd float64
	_ = s.db.QueryRow(q, args...).Scan(&u.Input, &u.Output, &u.CacheRead, &u.CacheWrite, &usd)
	return u, usd
}

// Office is the whole office's spend for a day ("" = every day).
func (s *Store) Office(day string) float64 {
	q := `SELECT COALESCE(SUM(usd),0) FROM usage`
	var args []any
	if day != "" {
		q += ` WHERE day=?`
		args = append(args, day)
	}
	var usd float64
	_ = s.db.QueryRow(q, args...).Scan(&usd)
	return usd
}
