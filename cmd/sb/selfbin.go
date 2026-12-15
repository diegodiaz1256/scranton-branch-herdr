package main

// selfBin notices that sb was replaced on disk (scripts/build.sh --install)
// while a long-lived process of it runs, and replaces that process with the
// new binary: a supervisor must not prepare agents with the old code.

import (
	"os"
	"strings"
	"syscall"
)

type selfBin struct {
	path string // the executable, as it was started
	ino  uint64
	mod  int64
}

func newSelfBin() *selfBin {
	p, err := os.Executable()
	if err != nil {
		return &selfBin{}
	}
	return newSelfBinAt(strings.TrimSuffix(p, " (deleted)"))
}

func newSelfBinAt(p string) *selfBin {
	s := &selfBin{path: p}
	if st, err := os.Stat(p); err == nil {
		s.mod = st.ModTime().UnixNano()
		if sys, ok := st.Sys().(*syscall.Stat_t); ok {
			s.ino = sys.Ino
		}
	}
	return s
}

// changed: the file at path is another one now, or a new build of it.
func (s *selfBin) changed() bool {
	if s.path == "" {
		return false
	}
	if l, err := os.Readlink("/proc/self/exe"); err == nil && strings.HasSuffix(l, " (deleted)") {
		return s.usable()
	}
	st, err := os.Stat(s.path)
	if err != nil {
		return false
	}
	ino := uint64(0)
	if sys, ok := st.Sys().(*syscall.Stat_t); ok {
		ino = sys.Ino
	}
	return (ino != s.ino || st.ModTime().UnixNano() != s.mod) && s.usable()
}

// usable: there is an executable file to run (not one half written).
func (s *selfBin) usable() bool {
	st, err := os.Stat(s.path)
	return err == nil && st.Mode().IsRegular() && st.Mode()&0o111 != 0 && st.Size() > 0
}

func (s *selfBin) exec(env []string) error {
	return syscall.Exec(s.path, os.Args, env)
}
