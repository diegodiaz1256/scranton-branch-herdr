// Package sqlitedb opens the hive's SQLite files (memory.db, cost.db), which
// several sb processes open at the same time.
package sqlitedb

import (
	"database/sql"
	"errors"
	"time"

	"modernc.org/sqlite"
)

// BusyWait is how long Open waits for another process that is creating the
// same file.
const BusyWait = 5 * time.Second

// Open opens path in WAL mode and runs the schema statements.
//
// Switching a new file to WAL needs it exclusively, and SQLite does not call
// the busy handler there: whoever comes second gets SQLITE_BUSY at once,
// whatever busy_timeout says. So the opening is retried here.
func Open(path string, schema ...string) (*sql.DB, error) {
	deadline := time.Now().Add(BusyWait)
	for wait := time.Millisecond; ; wait = min(2*wait, 50*time.Millisecond) {
		db, err := open(path, schema)
		if err == nil || !busy(err) || time.Now().After(deadline) {
			return db, err
		}
		time.Sleep(wait)
	}
}

func open(path string, schema []string) (*sql.DB, error) {
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	for _, s := range schema {
		if _, err := db.Exec(s); err != nil {
			db.Close()
			return nil, err
		}
	}
	return db, nil
}

// busy: SQLITE_BUSY (5) or SQLITE_LOCKED (6), extended codes included.
func busy(err error) bool {
	var e *sqlite.Error
	if !errors.As(err, &e) {
		return false
	}
	c := e.Code() & 0xff
	return c == 5 || c == 6
}
