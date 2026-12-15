package transfer

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// writer builds an archive: members in the order added, folders implied.
type writer struct {
	tw    *tar.Writer
	gz    *gzip.Writer
	dirs  map[string]bool
	total int64
	n     int
	mtime time.Time
	lim   limits
}

func newWriter(w io.Writer, lim limits) *writer {
	gz := gzip.NewWriter(w)
	return &writer{tw: tar.NewWriter(gz), gz: gz, dirs: map[string]bool{}, mtime: time.Now().UTC().Truncate(time.Second), lim: lim}
}

// fits: one more member of size n stays inside the limits.
func (w *writer) fits(n int64) bool {
	return n <= w.lim.file && w.total+n <= w.lim.total && w.n+1 <= w.lim.entries
}

// stream adds a member read from the file src as it is (size bytes): only
// for files too big to hold in memory, which --include-large lets in.
func (w *writer) stream(p, src string, size int64) error {
	if !SafeRel(p) {
		return fmt.Errorf("refusing to write member %q", p)
	}
	f, err := openRegular(src)
	if err != nil {
		return err
	}
	defer f.Close()
	if !w.fits(size) {
		return errors.New("the office is too big for one file")
	}
	w.n++
	w.total += size
	if err := w.dir(path.Dir(p)); err != nil {
		return err
	}
	if err := w.tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: p, Mode: 0o644, Size: size, ModTime: w.mtime, Format: tar.FormatPAX}); err != nil {
		return err
	}
	n, err := io.Copy(w.tw, io.LimitReader(f, size))
	if err == nil && n != size {
		err = fmt.Errorf("%s changed while it was read", src)
	}
	return err
}

func (w *writer) dir(p string) error {
	if p == "." || p == "" || w.dirs[p] {
		return nil
	}
	if err := w.dir(path.Dir(p)); err != nil {
		return err
	}
	w.dirs[p] = true
	return w.tw.WriteHeader(&tar.Header{Typeflag: tar.TypeDir, Name: p + "/", Mode: 0o755, ModTime: w.mtime, Format: tar.FormatPAX})
}

func (w *writer) file(p string, b []byte) error {
	if !SafeRel(p) {
		return fmt.Errorf("refusing to write member %q", p)
	}
	if int64(len(b)) > w.lim.file {
		return fmt.Errorf("%s is over %s", p, HumanSize(w.lim.file))
	}
	if !w.fits(int64(len(b))) {
		return errors.New("the office is too big for one file")
	}
	w.n++
	w.total += int64(len(b))
	if err := w.dir(path.Dir(p)); err != nil {
		return err
	}
	if err := w.tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: p, Mode: 0o644, Size: int64(len(b)), ModTime: w.mtime, Format: tar.FormatPAX}); err != nil {
		return err
	}
	_, err := w.tw.Write(b)
	return err
}

func (w *writer) close() error {
	if err := w.tw.Close(); err != nil {
		return err
	}
	return w.gz.Close()
}

// countingReader fails past a byte budget (the stored archive's size).
type countingReader struct {
	r   io.Reader
	n   int64
	max int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	if c.n > c.max {
		return n, fmt.Errorf("the file is over %d MiB", c.max>>20)
	}
	return n, err
}

// Unpack reads an archive into dest (a new, empty folder it creates):
// only the format's own paths, only regular files and folders, inside the
// size limits. Skipped members (links, devices) are reported, never
// created; so is a member too big for the limits, which is left out while
// the rest lands. Any bad path refuses the whole file.
func Unpack(r io.Reader, dest string) (skipped []string, err error) {
	skipped, large, err := unpack(r, dest, defaultLimits, nil)
	for _, s := range large {
		skipped = append(skipped, s.String())
	}
	return skipped, err
}

// unpack is Unpack with its limits; leave(name) drops members the human
// left out (--no-research). Members left out for their size come back in
// large.
func unpack(r io.Reader, dest string, lim limits, leave func(string) bool) (skipped []string, large []Skipped, err error) {
	if err := os.Mkdir(dest, 0o700); err != nil {
		return nil, nil, err
	}
	gz, err := gzip.NewReader(&countingReader{r: r, max: lim.archive})
	if err != nil {
		return nil, nil, errors.New("not a .sboffice file (not gzip)")
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	var total int64
	n := 0
	seen := map[string]bool{}
	for {
		hd, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return skipped, large, fmt.Errorf("not a valid .sboffice file: %w", err)
		}
		n++
		if n > lim.entries {
			return skipped, large, fmt.Errorf("more than %d members", lim.entries)
		}
		name := strings.TrimSuffix(hd.Name, "/")
		name = strings.TrimPrefix(name, "./")
		switch hd.Typeflag {
		case tar.TypeReg, tar.TypeDir:
		case tar.TypeXGlobalHeader:
			continue
		default:
			skipped = append(skipped, name+" (not a regular file)")
			continue
		}
		if !SafeRel(name) {
			return skipped, large, fmt.Errorf("unsafe or unknown member path %q", hd.Name)
		}
		target := filepath.Join(dest, filepath.FromSlash(name))
		if rel, err := filepath.Rel(dest, target); err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return skipped, large, fmt.Errorf("member %q leaves the folder", hd.Name)
		}
		if leave != nil && leave(name) {
			continue
		}
		if hd.Typeflag == tar.TypeDir {
			if err := mkdirNoLink(dest, target); err != nil {
				return skipped, large, err
			}
			continue
		}
		if seen[name] {
			return skipped, large, fmt.Errorf("member %q appears twice", name)
		}
		seen[name] = true
		if hd.Size < 0 {
			return skipped, large, fmt.Errorf("%s has a bad size", name)
		}
		if name == "manifest.json" && hd.Size > MaxManifestBytes {
			return skipped, large, errors.New("manifest.json is too big")
		}
		// Too big: left out (its body is passed over), the rest still lands.
		if hd.Size > lim.file && name != "manifest.json" {
			large = append(large, Skipped{Path: name, Size: hd.Size, Why: whyFile(lim)})
			continue
		}
		if total+hd.Size > lim.total && name != "manifest.json" {
			large = append(large, Skipped{Path: name, Size: hd.Size, Why: whyTotal(lim)})
			continue
		}
		total += hd.Size
		if err := mkdirNoLink(dest, filepath.Dir(target)); err != nil {
			return skipped, large, err
		}
		f, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return skipped, large, err
		}
		_, cerr := io.Copy(f, io.LimitReader(tr, hd.Size))
		if err := f.Close(); cerr == nil {
			cerr = err
		}
		if cerr != nil {
			return skipped, large, cerr
		}
	}
	return skipped, large, nil
}

// mkdirNoLink makes dir (below root) one folder at a time, refusing any
// existing component that is not a real folder.
func mkdirNoLink(root, dir string) error {
	rel, err := filepath.Rel(root, dir)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("%s is outside %s", dir, root)
	}
	if rel == "." {
		return nil
	}
	cur := root
	for _, s := range strings.Split(rel, string(filepath.Separator)) {
		cur = filepath.Join(cur, s)
		st, err := os.Lstat(cur)
		if errors.Is(err, os.ErrNotExist) {
			if err := os.Mkdir(cur, 0o700); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return err
		}
		if !st.IsDir() {
			return fmt.Errorf("%s is not a folder", cur)
		}
	}
	return nil
}

// walkFiles lists regular files below dir (relative, "/"-separated,
// sorted), never following a link; links are reported in skipped.
func walkFiles(dir string) (files, skipped []string) {
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(dir, p)
		if d.Type()&os.ModeSymlink != 0 {
			skipped = append(skipped, filepath.ToSlash(rel)+" (a link)")
			return nil
		}
		if d.Type().IsRegular() {
			files = append(files, filepath.ToSlash(rel))
		}
		return nil
	})
	sort.Strings(files)
	return files, skipped
}

// readRegular reads a regular file, refusing links and big files.
func readRegular(p string) ([]byte, error) {
	st, err := os.Lstat(p)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", p)
	}
	if st.Size() > MaxFileBytes {
		return nil, fmt.Errorf("%s is over %d MiB", p, MaxFileBytes>>20)
	}
	return os.ReadFile(p)
}

// readRegularMax is readRegular with its own size limit.
func readRegularMax(p string, max int64) ([]byte, error) {
	if max <= MaxFileBytes {
		return readRegular(p)
	}
	f, err := openRegular(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if st.Size() > max {
		return nil, fmt.Errorf("%s is over %s", p, HumanSize(max))
	}
	return io.ReadAll(io.LimitReader(f, max))
}

// openRegular opens a regular file, refusing links.
func openRegular(p string) (*os.File, error) {
	st, err := os.Lstat(p)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", p)
	}
	return os.Open(p)
}
