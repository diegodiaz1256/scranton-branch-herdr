package hive

// No-follow file IO for everything an agent can write into (its own
// folder: inbox/, outbox/, outbox/.sent/, memory.md...). The router, the
// hooks and `sb mcp` run outside the OS sandbox, so a link an agent plants
// (`.sent -> ~`, `inbox -> /etc`, `memory.md -> ~/.bashrc`, a hard link to
// a file the sandbox hides) must never be followed: every directory from
// the hive root down is Lstat'ed and must be a real directory (a link in
// its place is replaced), files are opened with O_NOFOLLOW and must be
// regular with one link, and writes go to a fresh temp file renamed over
// the target (rename replaces a link, it never writes through it). Same
// idea as the original app's src/main/noFollowFs.ts.

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// MaxFile bounds what sb reads from a file an agent wrote.
const MaxFile = 8 << 20

// ErrUnsafePath: a link, a non-regular file or a path outside the hive.
var ErrUnsafePath = errors.New("unsafe path (link, special file or outside the hive)")

// relParts splits p (inside root) into its components below root.
func relParts(root, p string) ([]string, error) {
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(p))
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return nil, fmt.Errorf("%s: %w", p, ErrUnsafePath)
	}
	if rel == "." {
		return nil, nil
	}
	return strings.Split(rel, string(filepath.Separator)), nil
}

// SafeDir checks that dir (root or below it) is a chain of real
// directories. create: make missing ones and replace a link (or any
// non-directory) in the way; else such a path is an error.
func SafeDir(root, dir string, create bool) error {
	parts, err := relParts(root, dir)
	if err != nil {
		return err
	}
	cur := filepath.Clean(root)
	if st, err := os.Lstat(cur); err != nil || !st.IsDir() {
		return fmt.Errorf("%s: %w", cur, ErrUnsafePath)
	}
	for _, part := range parts {
		cur = filepath.Join(cur, part)
		st, err := os.Lstat(cur)
		switch {
		case err == nil && st.IsDir():
			continue
		case err == nil && !create:
			return fmt.Errorf("%s: %w", cur, ErrUnsafePath)
		case err == nil:
			// A link (or a file) planted where a folder belongs: remove
			// the entry itself, never what it points at.
			if err := os.Remove(cur); err != nil {
				return err
			}
		case !errors.Is(err, os.ErrNotExist):
			return err
		case !create:
			return err
		}
		if err := os.Mkdir(cur, 0o755); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
		if st, err := os.Lstat(cur); err != nil || !st.IsDir() {
			return fmt.Errorf("%s: %w", cur, ErrUnsafePath)
		}
	}
	return nil
}

// ReadNoFollow reads a regular, singly-linked file below root, never
// through a link. At most MaxFile bytes.
func ReadNoFollow(root, p string) ([]byte, error) {
	if err := SafeDir(root, filepath.Dir(p), false); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(p, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) {
			return nil, fmt.Errorf("%s: %w", p, ErrUnsafePath)
		}
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, fmt.Errorf("%s: %w", p, ErrUnsafePath)
	}
	if s, ok := st.Sys().(*syscall.Stat_t); ok && s.Nlink > 1 {
		return nil, fmt.Errorf("%s (hard link): %w", p, ErrUnsafePath)
	}
	return io.ReadAll(io.LimitReader(f, MaxFile))
}

// WriteNoFollow writes data to p below root via a fresh temp file renamed
// over p: a link at p is replaced, never followed. Missing folders are
// made; a link in place of a folder is replaced.
func WriteNoFollow(root, p string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(p)
	if err := SafeDir(root, dir, true); err != nil {
		return err
	}
	return writeTempRename(p, data, perm)
}

// writeTempRename: an exclusive, no-follow temp file in p's folder, then
// rename over p.
func writeTempRename(p string, data []byte, perm os.FileMode) error {
	tmp := fmt.Sprintf("%s.tmp-%s", p, randHex(6))
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, perm)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, p); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

// ReadDirNoFollow lists dir (below root) only if it is a real directory.
func ReadDirNoFollow(root, dir string) ([]os.DirEntry, error) {
	if err := SafeDir(root, dir, false); err != nil {
		return nil, err
	}
	return os.ReadDir(dir)
}

// RenameNoFollow moves the entry src (a link moves as a link) into a
// checked folder below root.
func RenameNoFollow(root, src, dst string) error {
	if err := SafeDir(root, filepath.Dir(src), false); err != nil {
		return err
	}
	if err := SafeDir(root, filepath.Dir(dst), true); err != nil {
		return err
	}
	return os.Rename(src, dst)
}

// writeJSON writes v as indented JSON below the hive root, no-follow.
func (h *Hive) writeJSON(p string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return WriteNoFollow(h.Root, p, append(b, '\n'), 0o644)
}
