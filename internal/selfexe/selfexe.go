// Package selfexe notices that the sb binary was replaced on disk while a
// long-lived process of it runs, so that process can continue as the new
// binary. One logic for Linux and macOS: the file at the start path is
// another file (inode) or a newer build (mtime). On Linux a running binary
// that was deleted or renamed over is also seen through /proc/self/exe.
package selfexe

import (
	"os"
	"runtime"
	"strings"
	"syscall"
)

// Self is the executable as it was when the process started.
type Self struct {
	Path string // as it was started; "" when unknown
	ino  uint64
	mod  int64
}

// New records the running executable.
func New() *Self {
	p, err := os.Executable()
	if err != nil {
		return &Self{}
	}
	return At(strings.TrimSuffix(p, " (deleted)"))
}

// At records the file at p.
func At(p string) *Self {
	s := &Self{Path: p}
	s.ino, s.mod = stat(p)
	return s
}

func stat(p string) (ino uint64, mod int64) {
	st, err := os.Stat(p)
	if err != nil {
		return 0, 0
	}
	if sys, ok := st.Sys().(*syscall.Stat_t); ok {
		ino = uint64(sys.Ino)
	}
	return ino, st.ModTime().UnixNano()
}

// Changed: the file at Path is another one now, or a new build of it, and
// it can be run.
func (s *Self) Changed() bool {
	if s.Path == "" {
		return false
	}
	if runtime.GOOS == "linux" {
		if l, err := os.Readlink("/proc/self/exe"); err == nil && strings.HasSuffix(l, " (deleted)") {
			return s.Usable()
		}
	}
	if _, err := os.Stat(s.Path); err != nil {
		return false
	}
	ino, mod := stat(s.Path)
	return (ino != s.ino || mod != s.mod) && s.Usable()
}

// Usable: there is an executable file to run (not one half written).
func (s *Self) Usable() bool {
	st, err := os.Stat(s.Path)
	return err == nil && st.Mode().IsRegular() && st.Mode()&0o111 != 0 && st.Size() > 0
}

// Exec replaces this process with the file at Path.
func (s *Self) Exec(env []string) error {
	return syscall.Exec(s.Path, os.Args, env)
}
