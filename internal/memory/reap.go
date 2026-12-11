package memory

// Quarantined palace segments, ported from Scranton Branch's
// src/main/palaceReap.ts. MemPalace recovers from a suspect ChromaDB
// segment by RENAMING it aside (`<uuid>.drift-<stamp>`,
// `<uuid>.corrupt-<stamp>`) and never deletes the copy; on a small palace
// that happens on every open, and the disk fills (100GB in 8 hours on one
// user's machine). So: sweep the copies, keep the newest two, never touch
// one younger than ten minutes, and back the mine loop off while the
// palace keeps quarantining.

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"time"
)

// quarantineRe matches ONLY MemPalace's own suffix (%Y%m%d-%H%M%S): a
// looser test could one day match a live collection.
var quarantineRe = regexp.MustCompile(`\.(?:drift|corrupt)-(\d{4})(\d{2})(\d{2})-(\d{2})(\d{2})(\d{2})$`)

// QuarantineStamp is the quarantine time in a segment name (local time,
// as MemPalace's datetime.now() wrote it), or false.
func QuarantineStamp(name string) (time.Time, bool) {
	m := quarantineRe.FindStringSubmatch(name)
	if m == nil {
		return time.Time{}, false
	}
	n := make([]int, 6)
	for i := range n {
		for _, c := range m[i+1] {
			n[i] = n[i]*10 + int(c-'0')
		}
	}
	t := time.Date(n[0], time.Month(n[1]), n[2], n[3], n[4], n[5], 0, time.Local)
	// time.Date normalizes 2026-13-40; a stamp that does not round-trip is not one.
	if t.Year() != n[0] || int(t.Month()) != n[1] || t.Day() != n[2] {
		return time.Time{}, false
	}
	return t, true
}

// ReapKeep and ReapMinAge: the newest copies stay for diagnosis, and a
// fresh one may still be mid-recovery.
var (
	ReapKeep   = 2
	ReapMinAge = 10 * time.Minute
)

// DirsToReap: the names to delete, newest first skipped.
func DirsToReap(names []string, now time.Time) []string {
	type q struct {
		name string
		ts   time.Time
	}
	var qs []q
	for _, n := range names {
		if ts, ok := QuarantineStamp(n); ok {
			qs = append(qs, q{n, ts})
		}
	}
	sort.Slice(qs, func(i, j int) bool {
		if !qs[i].ts.Equal(qs[j].ts) {
			return qs[i].ts.After(qs[j].ts)
		}
		return qs[i].name > qs[j].name
	})
	var out []string
	for i, x := range qs {
		if i < ReapKeep {
			continue
		}
		if now.Sub(x.ts) >= ReapMinAge {
			out = append(out, x.name)
		}
	}
	return out
}

// NextMineDelay doubles the wait after a pass that saw a fresh quarantine
// (capped) and drops back to base after a clean one.
func NextMineDelay(cur, base, maxD time.Duration, quarantined bool) time.Duration {
	if !quarantined {
		return base
	}
	return min(max(cur, base)*2, maxD)
}

// Reap deletes old quarantined copies in the palace. It returns the newest
// stamp seen (to tell a fresh quarantine from an old one) and how many it
// removed. Best effort: disk hygiene must never stop mining.
func Reap(palace string, now time.Time) (newest time.Time, removed int) {
	ents, err := os.ReadDir(palace)
	if err != nil {
		return
	}
	var names []string
	for _, e := range ents {
		names = append(names, e.Name())
		if ts, ok := QuarantineStamp(e.Name()); ok && ts.After(newest) {
			newest = ts
		}
	}
	for _, n := range DirsToReap(names, now) {
		p := filepath.Join(palace, n)
		// Lstat: a link named like a segment is removed as a link.
		if _, err := os.Lstat(p); err == nil && os.RemoveAll(p) == nil {
			removed++
		}
	}
	return
}
