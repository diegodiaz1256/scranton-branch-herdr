package main

import "scranton-branch-herdr/internal/quietinit"

// restored: package variables come before any init function of this package,
// and the files come in name order, so the environment is back before sb
// reads it.
var restored = func() bool { quietinit.Restore(); return true }()
