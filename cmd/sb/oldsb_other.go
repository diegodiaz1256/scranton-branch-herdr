//go:build !linux

package main

import (
	"os"

	"scranton-branch-herdr/internal/procinfo"
)

// oldSbProcs: this user's sb processes still running a replaced binary
// (macOS: no /proc; ps lists the processes, and one is old when it started
// before the installed binary was written). The environment of another
// process cannot be read there: env stays empty (envKnown false).
func oldSbProcs() []oldProc {
	self := newSelfBin()
	if self.path == "" {
		return nil
	}
	st, err := os.Stat(self.path)
	if err != nil {
		return nil
	}
	ps, err := procinfo.All()
	if err != nil {
		return nil
	}
	return oldFrom(ps, self.path, st.ModTime(), os.Getpid())
}
