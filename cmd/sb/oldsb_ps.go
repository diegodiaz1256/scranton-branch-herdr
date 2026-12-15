package main

import (
	"path/filepath"
	"time"

	"scranton-branch-herdr/internal/procinfo"
)

// oldFrom picks, from ps's list, the sb processes running the binary at
// path that started before mod (the install time). A process counts as sb
// when its command is that path, or a file called like it (sb was found by
// PATH: "sb manage ..."). The start-time check is what makes it old: a
// current sb is never picked. Used on macOS; plain code, tested everywhere.
func oldFrom(ps []procinfo.Proc, path string, mod time.Time, self int) []oldProc {
	var out []oldProc
	for _, p := range ps {
		if p.PID == self || len(p.Args) == 0 || !p.Start.Before(mod) {
			continue
		}
		if p.Args[0] != path && filepath.Base(p.Args[0]) != filepath.Base(path) {
			continue
		}
		out = append(out, oldProc{pid: p.PID, args: p.Args, env: map[string]string{}})
	}
	return out
}
