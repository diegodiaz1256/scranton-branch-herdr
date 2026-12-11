package memory

// A sandboxed reader's palace. Under bwrap or sandbox-exec the hive is
// read-only, and `mempalace search` cannot open a read-only palace (Chroma
// writes its sqlite journal and locks), so a sandboxed `sb mcp` searched by
// keywords only. Instead it searches a private copy in its own temp folder
// (a private /tmp in the sandbox), refreshed once per mine pass.

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// MaxSnapshot bounds the copy; a bigger palace is searched by keywords.
var MaxSnapshot int64 = 512 << 20

func writable(dir string) bool { return syscall.Access(dir, 2) == nil }

// searchPath is the palace to search: the office's own when this process
// may write it, else a fresh private snapshot.
func searchPath(root, palace string) (string, error) {
	if writable(palace) {
		return palace, nil
	}
	st := LoadState(root)
	sum := sha256.Sum256([]byte(palace))
	prefix := "sb-palace-" + hex.EncodeToString(sum[:6]) + "-"
	dst := filepath.Join(os.TempDir(), prefix+strconv.FormatInt(st.LastMine.Unix(), 10))
	if fi, err := os.Lstat(filepath.Join(dst, ".complete")); err == nil && fi.Mode().IsRegular() {
		return dst, nil
	}
	old, _ := filepath.Glob(filepath.Join(os.TempDir(), prefix+"*"))
	for _, o := range old {
		_ = os.RemoveAll(o)
	}
	var total int64
	if err := copyTree(palace, dst, &total); err != nil {
		_ = os.RemoveAll(dst)
		return "", err
	}
	if err := os.WriteFile(filepath.Join(dst, ".complete"), nil, 0o600); err != nil {
		return "", err
	}
	return dst, nil
}

// copyTree copies regular files and folders only (a link is skipped).
func copyTree(src, dst string, total *int64) error {
	if err := os.MkdirAll(dst, 0o700); err != nil {
		return err
	}
	ents, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	for _, e := range ents {
		s, d := filepath.Join(src, e.Name()), filepath.Join(dst, e.Name())
		switch {
		case e.Type()&os.ModeSymlink != 0:
		case e.IsDir():
			if err := copyTree(s, d, total); err != nil {
				return err
			}
		case e.Type().IsRegular():
			if strings.HasSuffix(e.Name(), ".lock") {
				continue
			}
			if err := copyFile(s, d, total); err != nil {
				return err
			}
		}
	}
	return nil
}

func copyFile(s, d string, total *int64) error {
	in, err := os.OpenFile(s, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer in.Close()
	fi, err := in.Stat()
	if err != nil {
		return err
	}
	if *total += fi.Size(); *total > MaxSnapshot {
		return errors.New("palace too large to copy into the sandbox")
	}
	out, err := os.OpenFile(d, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
