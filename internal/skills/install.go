package skills

// Getting a skill's files into the office store, from a local folder, an
// archive (.zip, .tar, .tar.gz/.tgz), a git repository or an HTTPS download
// (skillArchive.ts + skills.ts installSkill). The rules, for every source:
//   - only regular files and folders are written; links, devices and FIFOs
//     are skipped and reported, never created or followed;
//   - every path goes through SafeRelPath before anything is written (an
//     unsafe one refuses the whole skill) and the write itself is no-follow
//     inside the hive (safefs.go);
//   - the skill's size and file count are checked from the listing BEFORE
//     extraction, and the bytes actually written are counted again;
//   - files land in a staging folder moved into place only when complete.

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"scranton-branch-herdr/internal/hive"
)

// AddOpts: where in the source the skill is, and who gets it.
type AddOpts struct {
	Path   string   // the skill's folder inside the source ("" = find it)
	Agents []string // default: everyone
	Owner  string   // the publisher (marketplace installs)
	Name   string   // the skill name a repo-root source is searched for
	Limits Limits   // zero: DefaultLimits
}

// Result of an install.
type Result struct {
	Entry   Entry
	Files   int
	Bytes   int64
	Skipped []string // links and special files left out
}

type kind int

const (
	kFile kind = iota
	kDir
	kOther
)

// member is one entry of a source, its path relative to the source root.
type member struct {
	path string
	kind kind
	size int64
	exec bool
}

// source is something the planner lists and the writer walks.
type source interface {
	members() ([]member, error)
	// each calls fn for every regular file of the source, in any order.
	each(fn func(rel string, r io.Reader) error) error
}

// Add installs a skill from a folder, an archive file, a git URL or an
// HTTPS URL (a GitHub folder or repo, or an archive). Network is used only
// for a URL source.
func Add(h *hive.Hive, src string, o AddOpts) (*Result, error) {
	src = strings.TrimSpace(src)
	if src == "" {
		return nil, errors.New("no source given")
	}
	if st, err := os.Stat(src); err == nil {
		abs, _ := filepath.Abs(src)
		if st.IsDir() {
			if inside(abs, StoreDir(h)) {
				return nil, errors.New("that skill is already in the office store")
			}
			return install(h, &dirSource{root: abs}, abs, o)
		}
		s, err := archiveSource(abs)
		if err != nil {
			return nil, err
		}
		return install(h, s, abs, o)
	}
	if strings.HasPrefix(src, "http://") {
		return nil, errors.New("only https downloads are allowed")
	}
	if strings.HasPrefix(src, "https://") {
		return addURL(h, src, o)
	}
	if isGitURL(src) {
		return addGit(h, src, "", o)
	}
	return nil, fmt.Errorf("%s: not a folder, an archive, a git URL or an https URL", src)
}

func inside(p, root string) bool {
	r, err := filepath.Rel(root, p)
	return err == nil && r != ".." && !strings.HasPrefix(r, "../") && !filepath.IsAbs(r)
}

var scpGit = regexp.MustCompile(`^[A-Za-z0-9._-]+@[A-Za-z0-9.-]+:[A-Za-z0-9._/~-]+$`)

func isGitURL(s string) bool {
	if strings.HasPrefix(s, "-") || strings.Contains(s, "::") {
		return false
	}
	return strings.HasPrefix(s, "ssh://") || strings.HasPrefix(s, "git://") || scpGit.MatchString(s)
}

// GitHubSource is a github.com folder or repo URL (skills.ts parseGitHubSourceUrl).
type GitHubSource struct{ Owner, Repo, Ref, Path string }

var (
	ghTree = regexp.MustCompile(`^https://github\.com/([^/]+)/([^/]+)/tree/([^/]+)/?(.*)$`)
	ghRoot = regexp.MustCompile(`^https://github\.com/([^/]+)/([^/]+)$`)
	ghName = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
)

// ParseGitHub reads https://github.com/owner/repo[/tree/ref/path].
func ParseGitHub(u string) (GitHubSource, bool) {
	clean := strings.TrimSpace(u)
	if i := strings.IndexAny(clean, "#?"); i >= 0 {
		clean = clean[:i]
	}
	clean = strings.TrimRight(clean, "/")
	if m := ghTree.FindStringSubmatch(clean); m != nil {
		g := GitHubSource{m[1], strings.TrimSuffix(m[2], ".git"), m[3], strings.TrimRight(m[4], "/")}
		if ghName.MatchString(g.Owner) && ghName.MatchString(g.Repo) && ghName.MatchString(g.Ref) {
			return g, true
		}
		return GitHubSource{}, false
	}
	if m := ghRoot.FindStringSubmatch(clean); m != nil {
		switch strings.ToLower(m[1]) {
		case "orgs", "topics", "collections", "sponsors", "features":
			return GitHubSource{}, false
		}
		g := GitHubSource{Owner: m[1], Repo: strings.TrimSuffix(m[2], ".git")}
		if ghName.MatchString(g.Owner) && ghName.MatchString(g.Repo) {
			return g, true
		}
	}
	return GitHubSource{}, false
}

var archiveExt = regexp.MustCompile(`(?i)\.(zip|tar|tgz|tar\.gz)$`)

func addURL(h *hive.Hive, raw string, o AddOpts) (*Result, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return nil, fmt.Errorf("%s: not an https URL", raw)
	}
	if strings.EqualFold(strings.TrimPrefix(u.Host, "www."), "officialskills.sh") {
		gh, err := resolveOfficialSkills(raw)
		if err != nil {
			return nil, err
		}
		raw = gh
	}
	if gh, ok := ParseGitHub(raw); ok {
		ref := gh.Ref
		if ref == "" {
			ref = "HEAD" // the default branch: no guessing main or master
		}
		dl := "https://codeload.github.com/" + url.PathEscape(gh.Owner) + "/" + url.PathEscape(gh.Repo) + "/tar.gz/" + url.PathEscape(ref)
		if o.Path == "" {
			o.Path = gh.Path
		}
		if o.Owner == "" {
			o.Owner = strings.ToLower(gh.Owner)
		}
		hint := gh.Repo
		if o.Name != "" {
			hint = o.Name
		}
		return addDownload(h, dl, raw, ".tar.gz", hint, o)
	}
	if strings.HasSuffix(strings.ToLower(u.Path), ".git") {
		return addGit(h, raw, "", o)
	}
	m := archiveExt.FindString(u.Path)
	if m == "" {
		return nil, fmt.Errorf("%s: an https source must be a GitHub folder or repo, a .git URL or an archive (.zip, .tar.gz, .tgz, .tar)", raw)
	}
	return addDownload(h, raw, raw, strings.ToLower(m), "", o)
}

// addDownload fetches an archive (capped) into a temp folder and installs from it.
func addDownload(h *hive.Hive, dl, origin, ext, hint string, o AddOpts) (*Result, error) {
	tmp, err := os.MkdirTemp("", "sb-skill-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	file := filepath.Join(tmp, "download"+ext)
	if err := Download(dl, file, maxArchiveBytes); err != nil {
		return nil, err
	}
	s, err := archiveSource(file)
	if err != nil {
		return nil, err
	}
	if hint != "" {
		if as, ok := s.(interface{ setHint(string) }); ok {
			as.setHint(hint)
		}
	}
	return install(h, s, origin, o)
}

// HTTPClient is the client every download uses (tests swap it).
var HTTPClient = &http.Client{Timeout: 5 * time.Minute}

// Download saves an https URL to file, refusing more than limit bytes.
func Download(u, file string, limit int64) error {
	if !strings.HasPrefix(u, "https://") {
		return fmt.Errorf("%s: only https downloads are allowed", u)
	}
	req, err := http.NewRequest("GET", u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "sb-skills")
	resp, err := HTTPClient.Do(req)
	if err != nil {
		return fmt.Errorf("could not download %s: %w", u, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("could not download %s: %s", u, resp.Status)
	}
	if resp.ContentLength > limit {
		return fmt.Errorf("that download is %d MB; the limit is %d MB", resp.ContentLength>>20, limit>>20)
	}
	f, err := os.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	n, err := io.Copy(f, io.LimitReader(resp.Body, limit+1))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if n > limit {
		return fmt.Errorf("that download is over %d MB, the limit", limit>>20)
	}
	return nil
}

var officialLink = regexp.MustCompile(`https://github\.com/[^/"'\s]+/[^/"'\s]+/tree/[^"'\s<>)]+`)

// resolveOfficialSkills: an officialskills.sh page links to its GitHub folder.
func resolveOfficialSkills(u string) (string, error) {
	b, err := getText(u, 4<<20)
	if err != nil {
		return "", err
	}
	m := officialLink.FindString(string(b))
	if m == "" {
		return "", errors.New("no GitHub source on that page: install it by hand")
	}
	return strings.TrimRight(m, ".,)"), nil
}

// addGit clones a repository (shallow, no prompts) and installs from it.
func addGit(h *hive.Hive, repo, ref string, o AddOpts) (*Result, error) {
	if _, err := exec.LookPath("git"); err != nil {
		return nil, errors.New("git is not installed")
	}
	tmp, err := os.MkdirTemp("", "sb-skill-git-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	dst := filepath.Join(tmp, "repo")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	args := []string{"-c", "protocol.file.allow=never", "-c", "core.symlinks=false", "clone", "--depth", "1", "--quiet", "--no-recurse-submodules"}
	if ref != "" {
		args = append(args, "--branch", ref)
	}
	args = append(args, "--", repo, dst)
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_LFS_SKIP_SMUDGE=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("git clone %s: %v: %s", repo, err, strings.TrimSpace(string(out)))
	}
	return install(h, &dirSource{root: dst}, repo, o)
}

// ---- plan and write ----

// install plans the skill inside s, checks it, and writes it to the store.
func install(h *hive.Hive, s source, origin string, o AddOpts) (*Result, error) {
	lim := o.Limits
	if lim.MaxBytes == 0 {
		lim = DefaultLimits
	}
	ag := o.Agents
	if len(ag) == 0 {
		ag = []string{"*"}
	}
	agents, err := CleanAgents(ag)
	if err != nil {
		return nil, err
	}
	all, err := s.members()
	if err != nil {
		return nil, err
	}
	hint := ""
	if hs, ok := s.(interface{ hint() string }); ok {
		hint = hs.hint()
	}
	sub, err := resolveSkillPath(all, o.Path, hint)
	if err != nil {
		return nil, err
	}
	prefix := ""
	if sub != "" {
		prefix = sub + "/"
	}
	files, total := 0, int64(0)
	var skipped []string
	hasMD := false
	want := map[string]bool{} // source path -> write it
	execs := map[string]bool{}
	for _, m := range all {
		if m.path == "" || (prefix != "" && !strings.HasPrefix(m.path, prefix)) {
			continue
		}
		raw := strings.TrimPrefix(m.path, prefix)
		if raw == "" {
			continue
		}
		rel := SafeRelPath(raw)
		if rel == "" {
			return nil, fmt.Errorf("refusing an unsafe path in that skill: %s", raw)
		}
		switch m.kind {
		case kFile:
			files++
			total += m.size
			want[m.path] = true
			execs[m.path] = m.exec
			if rel == "SKILL.md" {
				hasMD = true
			}
		case kOther:
			skipped = append(skipped, rel)
		}
	}
	if !hasMD {
		return nil, fmt.Errorf("no SKILL.md in %s", orStr(sub, "the source root"))
	}
	if msg := overLimit(files, total, lim); msg != "" {
		return nil, errors.New(msg)
	}

	// The name: the SKILL.md frontmatter, else the folder name.
	var md []byte
	if err := s.each(func(p string, r io.Reader) error {
		if p == prefix+"SKILL.md" {
			md, _ = io.ReadAll(io.LimitReader(r, hive.MaxFile))
		}
		return nil
	}); err != nil {
		return nil, err
	}
	fmName, _ := Frontmatter(string(md))
	base := path.Base("/" + sub)
	if sub == "" {
		base = hint
	}
	dir := SafeDirName(fmName)
	if dir == "" {
		dir = SafeDirName(base)
	}
	if dir == "" {
		return nil, errors.New("that skill has a name sb will not create a folder for")
	}
	if isBundled(dir) {
		return nil, fmt.Errorf("%s is the name of a bundled skill: rename it (SKILL.md name) first", dir)
	}
	off, err := Load(h)
	if err != nil {
		return nil, err
	}
	if k := find(off, dir); k != "" {
		return nil, fmt.Errorf("%s is already an office skill (sb skills remove %s first)", k, k)
	}
	store := StoreDir(h)
	if err := hive.SafeDir(h.Root, store, true); err != nil {
		return nil, err
	}
	dest := filepath.Join(store, dir)
	if _, err := os.Lstat(dest); err == nil {
		return nil, fmt.Errorf("already installed at %s", dest)
	}
	staging := filepath.Join(Root(h), fmt.Sprintf(".staging-%d-%d", os.Getpid(), time.Now().UnixNano()))
	defer os.RemoveAll(staging)
	if err := hive.SafeDir(h.Root, staging, true); err != nil {
		return nil, err
	}
	var written int64
	n := 0
	err = s.each(func(p string, r io.Reader) error {
		if !want[p] {
			return nil
		}
		rel := SafeRelPath(strings.TrimPrefix(p, prefix))
		n++
		data, err := io.ReadAll(io.LimitReader(r, lim.MaxBytes-written+1))
		if err != nil {
			return err
		}
		written += int64(len(data))
		if msg := overLimit(n, written, lim); msg != "" {
			return errors.New(msg) // a listing that lied about its sizes
		}
		perm := os.FileMode(0o644)
		if execs[p] || (len(data) > 1 && data[0] == '#' && data[1] == '!') {
			perm = 0o755
		}
		return hive.WriteNoFollow(h.Root, filepath.Join(staging, filepath.FromSlash(rel)), data, perm)
	})
	if err != nil {
		return nil, err
	}
	if err := os.Rename(staging, dest); err != nil {
		return nil, err
	}
	e := Entry{Name: orStr(fmName, dir), Source: origin, Owner: o.Owner, Dir: dir, Agents: agents, AddedAt: now()}
	off.Skills[dir] = e
	if err := Save(h, off); err != nil {
		_ = os.RemoveAll(dest)
		return nil, err
	}
	return &Result{Entry: e, Files: n, Bytes: written, Skipped: skipped}, nil
}

func overLimit(files int, bytes int64, l Limits) string {
	mb := func(n int64) string { return fmt.Sprintf("%.1f MB", float64(n)/(1<<20)) }
	if bytes > l.MaxBytes {
		return fmt.Sprintf("that skill is %s unpacked (%d files); the limit is %s", mb(bytes), files, mb(l.MaxBytes))
	}
	if files > l.MaxFiles {
		return fmt.Sprintf("that skill has %d files; the limit is %d", files, l.MaxFiles)
	}
	return ""
}

// resolveSkillPath finds the folder holding the skill's SKILL.md
// (skills.ts resolveRepoRootSkillDir): the explicit path; the root; a
// GitHub archive's single top folder; skills/<name>, .claude/skills/<name>,
// <name> under it; else the only SKILL.md there is.
func resolveSkillPath(all []member, want, hint string) (string, error) {
	has := map[string]bool{}
	tops := map[string]bool{}
	var mds []string
	for _, m := range all {
		if m.path == "" {
			continue
		}
		top, _, _ := strings.Cut(m.path, "/")
		tops[top] = true
		if m.kind == kFile {
			has[m.path] = true
			if path.Base(m.path) == "SKILL.md" {
				mds = append(mds, path.Dir(m.path))
			}
		}
	}
	md := func(dir string) bool {
		if dir == "" || dir == "." {
			return has["SKILL.md"]
		}
		return has[dir+"/SKILL.md"]
	}
	base := ""
	if !md("") && len(tops) == 1 {
		for t := range tops {
			if !has[t] { // a folder, not a lone file
				base = t
			}
		}
	}
	join := func(a, b string) string {
		if a == "" {
			return b
		}
		if b == "" {
			return a
		}
		return a + "/" + b
	}
	if want = strings.Trim(want, "/"); want != "" {
		if SafeRelPath(want) != want {
			return "", fmt.Errorf("unsafe skill path %q", want)
		}
		for _, c := range []string{want, join(base, want)} {
			if md(c) {
				return c, nil
			}
		}
		return "", fmt.Errorf("no SKILL.md in %s", want)
	}
	if md("") {
		return "", nil
	}
	if base != "" && md(base) {
		return base, nil
	}
	if n := SafeDirName(hint); n != "" {
		for _, c := range []string{"skills/" + n, ".claude/skills/" + n, n} {
			if md(join(base, c)) {
				return join(base, c), nil
			}
		}
	}
	if len(mds) == 1 {
		if mds[0] == "." {
			return "", nil
		}
		return mds[0], nil
	}
	if len(mds) > 1 {
		if len(mds) > 8 {
			mds = append(mds[:8], "…")
		}
		return "", fmt.Errorf("that source holds several skills: pick one with --path (%s)", strings.Join(mds, ", "))
	}
	return "", errors.New("no SKILL.md in that source")
}

// ---- sources ----

// dirSource walks a local folder: regular files and folders only (a link
// is skipped, never followed, so a skill cannot pull in ~/.ssh), .git left out.
type dirSource struct {
	root string
	list []member
}

func (d *dirSource) hint() string { return filepath.Base(d.root) }

func (d *dirSource) members() ([]member, error) {
	var out []member
	var walk func(abs, rel string, depth int) error
	walk = func(abs, rel string, depth int) error {
		if depth > maxFolderDepth {
			return errors.New("that folder nests deeper than sb will follow")
		}
		ents, err := os.ReadDir(abs)
		if err != nil {
			return err
		}
		for _, e := range ents {
			if e.Name() == ".git" {
				continue
			}
			childRel := e.Name()
			if rel != "" {
				childRel = rel + "/" + e.Name()
			}
			st, err := os.Lstat(filepath.Join(abs, e.Name()))
			if err != nil {
				return err
			}
			switch {
			case st.IsDir():
				out = append(out, member{path: childRel, kind: kDir})
				if err := walk(filepath.Join(abs, e.Name()), childRel, depth+1); err != nil {
					return err
				}
			case st.Mode().IsRegular():
				out = append(out, member{path: childRel, kind: kFile, size: st.Size(), exec: st.Mode()&0o111 != 0})
			default:
				out = append(out, member{path: childRel, kind: kOther})
			}
		}
		return nil
	}
	if err := walk(d.root, "", 0); err != nil {
		return nil, err
	}
	d.list = out
	return out, nil
}

func (d *dirSource) each(fn func(string, io.Reader) error) error {
	for _, m := range d.list {
		if m.kind != kFile {
			continue
		}
		p := filepath.Join(d.root, filepath.FromSlash(m.path))
		// Re-checked at copy time: a file swapped for a link since the plan is skipped.
		f, err := openNoFollow(p)
		if err != nil {
			continue
		}
		err = fn(m.path, f)
		f.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

// archiveSource picks the reader by extension.
func archiveSource(file string) (source, error) {
	low := strings.ToLower(file)
	switch {
	case strings.HasSuffix(low, ".zip"):
		return &zipSource{file: file}, nil
	case strings.HasSuffix(low, ".tar.gz"), strings.HasSuffix(low, ".tgz"):
		return &tarSource{file: file, gz: true}, nil
	case strings.HasSuffix(low, ".tar"):
		return &tarSource{file: file}, nil
	}
	return nil, fmt.Errorf("%s: not a folder or an archive sb reads (.zip, .tar, .tar.gz, .tgz)", file)
}

type zipSource struct {
	file string
	name string
}

func (z *zipSource) setHint(s string) { z.name = s }
func (z *zipSource) hint() string {
	if z.name != "" {
		return z.name
	}
	return trimArchiveExt(filepath.Base(z.file))
}

func (z *zipSource) members() ([]member, error) {
	r, err := zip.OpenReader(z.file)
	if err != nil {
		return nil, fmt.Errorf("that is not a valid zip archive: %w", err)
	}
	defer r.Close()
	var out []member
	for _, f := range r.File {
		p := strings.TrimRight(f.Name, "/")
		mode := f.Mode()
		switch {
		case strings.HasSuffix(f.Name, "/") || mode.IsDir():
			out = append(out, member{path: p, kind: kDir})
		case mode.IsRegular():
			out = append(out, member{path: p, kind: kFile, size: int64(f.UncompressedSize64), exec: mode&0o111 != 0})
		default:
			out = append(out, member{path: p, kind: kOther})
		}
	}
	return out, nil
}

func (z *zipSource) each(fn func(string, io.Reader) error) error {
	r, err := zip.OpenReader(z.file)
	if err != nil {
		return err
	}
	defer r.Close()
	for _, f := range r.File {
		if strings.HasSuffix(f.Name, "/") || !f.Mode().IsRegular() {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		err = fn(strings.TrimRight(f.Name, "/"), rc)
		rc.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

type tarSource struct {
	file string
	gz   bool
	name string
}

func (t *tarSource) setHint(s string) { t.name = s }
func (t *tarSource) hint() string {
	if t.name != "" {
		return t.name
	}
	return trimArchiveExt(filepath.Base(t.file))
}

func (t *tarSource) walk(fn func(*tar.Header, io.Reader) error) error {
	f, err := os.Open(t.file)
	if err != nil {
		return err
	}
	defer f.Close()
	var r io.Reader = f
	if t.gz {
		gz, err := gzip.NewReader(f)
		if err != nil {
			return fmt.Errorf("that is not a valid .tar.gz archive: %w", err)
		}
		defer gz.Close()
		r = gz
	}
	tr := tar.NewReader(r)
	for {
		hd, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("that is not a valid archive: %w", err)
		}
		if err := fn(hd, tr); err != nil {
			return err
		}
	}
}

func (t *tarSource) members() ([]member, error) {
	var out []member
	err := t.walk(func(hd *tar.Header, _ io.Reader) error {
		p := strings.TrimRight(strings.TrimPrefix(hd.Name, "./"), "/")
		switch hd.Typeflag {
		case tar.TypeDir:
			out = append(out, member{path: p, kind: kDir})
		case tar.TypeReg, tar.TypeRegA, tar.TypeCont:
			out = append(out, member{path: p, kind: kFile, size: hd.Size, exec: hd.Mode&0o111 != 0})
		case tar.TypeXGlobalHeader:
		default: // symlinks, hard links, devices, FIFOs
			out = append(out, member{path: p, kind: kOther})
		}
		return nil
	})
	return out, err
}

func (t *tarSource) each(fn func(string, io.Reader) error) error {
	return t.walk(func(hd *tar.Header, r io.Reader) error {
		switch hd.Typeflag {
		case tar.TypeReg, tar.TypeRegA, tar.TypeCont:
			return fn(strings.TrimRight(strings.TrimPrefix(hd.Name, "./"), "/"), r)
		}
		return nil
	})
}

func trimArchiveExt(s string) string {
	return archiveExt.ReplaceAllString(s, "")
}
