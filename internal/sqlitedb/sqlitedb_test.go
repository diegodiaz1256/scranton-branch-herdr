package sqlitedb

import (
	"fmt"
	"path/filepath"
	"sync"
	"testing"
)

// Many first openers of one new file: none may fail (it used to lose about
// one start in eight with four openers).
func TestManyFirstOpeners(t *testing.T) {
	for round := range 15 {
		p := filepath.Join(t.TempDir(), fmt.Sprintf("%d.db", round))
		var wg sync.WaitGroup
		start := make(chan struct{})
		for range 8 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				db, err := Open(p, `CREATE TABLE IF NOT EXISTS t(x INTEGER)`)
				if err != nil {
					t.Error(err)
					return
				}
				defer db.Close()
				if _, err := db.Exec(`INSERT INTO t VALUES (1)`); err != nil {
					t.Error(err)
				}
			}()
		}
		close(start)
		wg.Wait()
		db, err := Open(p)
		if err != nil {
			t.Fatal(err)
		}
		var n int
		_ = db.QueryRow(`SELECT count(*) FROM t`).Scan(&n)
		db.Close()
		if n != 8 {
			t.Fatalf("round %d: %d rows", round, n)
		}
	}
}
