package main

// selfBin notices that sb was replaced on disk (scripts/build.sh --install)
// while a long-lived process of it runs, and replaces that process with the
// new binary: a supervisor must not prepare agents with the old code. The
// logic is internal/selfexe's (the same on Linux and macOS).

import "scranton-branch-herdr/internal/selfexe"

type selfBin struct {
	*selfexe.Self
	path string // the executable, as it was started
}

func newSelfBin() *selfBin { return wrapSelf(selfexe.New()) }

func newSelfBinAt(p string) *selfBin { return wrapSelf(selfexe.At(p)) }

func wrapSelf(s *selfexe.Self) *selfBin { return &selfBin{Self: s, path: s.Path} }

func (s *selfBin) changed() bool { return s.Changed() }

func (s *selfBin) usable() bool { return s.Usable() }

func (s *selfBin) exec(env []string) error { return s.Exec(env) }
