// Package quietinit keeps two slow package inits of the TUI's libraries out
// of every other sb command. sb is one binary, so `sb hook` and `sb route`,
// which run on every agent event, also run the init functions of:
//
//   - bubbletea, which asks the terminal for its background color and, on a
//     terminal that does not answer, waits 5 s for it (the answer may also
//     arrive later, as keys);
//   - atotto/clipboard (through bubbles/textinput), which looks for xclip,
//     xsel, clip.exe... in every PATH folder: about 0.4 s on WSL, where PATH
//     holds the Windows folders.
//
// Neither can be turned off, but the first is skipped when TERM is dumb and
// the second finds an empty PATH at once. So this package sets both before
// those inits run, and Restore puts them back before sb's own code does.
//
// The order is Go's: of the packages whose imports are ready, the one whose
// path sorts first is initialized next. This package must import nothing but
// os, so it is ready before "strings", which both libraries need. A test in
// cmd/sb checks the order.
package quietinit

import "os"

type saved struct {
	key, value string
	set        bool
}

var was []saved

func hide(key, value string) {
	v, ok := os.LookupEnv(key)
	was = append(was, saved{key, v, ok})
	if value == "" {
		_ = os.Unsetenv(key)
		return
	}
	_ = os.Setenv(key, value)
}

func init() {
	// The TUI picks its colors from the environment (setupColors), so it does
	// not need the question either.
	hide("TERM", "dumb")
	// `sb manage` is the TUI: there the search stays, for Ctrl+V in a field.
	if len(os.Args) < 2 || os.Args[1] != "manage" {
		hide("PATH", "")
	}
}

// Restore puts the environment back. cmd/sb calls it from its first init.
func Restore() {
	for _, s := range was {
		if s.set {
			_ = os.Setenv(s.key, s.value)
		} else {
			_ = os.Unsetenv(s.key)
		}
	}
	was = nil
}
