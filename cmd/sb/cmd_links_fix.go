package main

// sb links fix: the file names an agent wrote in backticks (`review.md`)
// become Markdown links relative to the file ([review.md](./review.md)),
// for each one that names a file of the office. Fenced code, inline code
// that is not a file name, and names already inside a link stay as they
// are.

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"scranton-branch-herdr/internal/hive"
)

// linksFix: sb links fix [--dry-run] FILE...
func linksFix(args []string) error {
	dry := false
	var files []string
	for _, a := range args {
		switch a {
		case "--dry-run", "-n":
			dry = true
		default:
			files = append(files, a)
		}
	}
	if len(files) == 0 {
		return errors.New("usage: sb links fix [--dry-run] FILE.md...")
	}
	for _, f := range files {
		abs, err := filepath.Abs(f)
		if err != nil {
			return err
		}
		lk, err := linkerFor(abs)
		if err != nil {
			return err
		}
		b, err := os.ReadFile(abs)
		if err != nil {
			return err
		}
		out, changes := fixLinks(string(b), lk)
		for _, c := range changes {
			fmt.Printf("%s:%d: %s\n", f, c.line, c.text)
		}
		if len(changes) == 0 {
			fmt.Printf("%s: nothing to change\n", f)
			continue
		}
		if dry {
			fmt.Printf("%s: %d link(s) to make (--dry-run: not written)\n", f, len(changes))
			continue
		}
		if err := hive.WriteAtomic(abs, []byte(out)); err != nil {
			return err
		}
		fmt.Printf("%s: %d link(s) made\n", f, len(changes))
	}
	return nil
}

// linkerFor: the linker of a file of an office: the hive it is in (the
// nearest folder up that sb made, isHiveRoot).
func linkerFor(abs string) (*mdLinker, error) {
	root := ""
	for d := filepath.Dir(abs); ; d = filepath.Dir(d) {
		if isHiveRoot(d) {
			root = d
			break
		}
		if filepath.Dir(d) == d {
			break
		}
	}
	if root == "" {
		return nil, fmt.Errorf("%s is not in an office", abs)
	}
	h, err := hive.Open(root)
	if err != nil {
		return nil, err
	}
	return &mdLinker{dir: filepath.Dir(abs), root: h.Root, office: h.Name(), url: h.DeliverableURL}, nil
}

type linkFix struct {
	line int
	text string
}

// fixLinks rewrites src: each `name` that lk finds becomes [name](rel).
func fixLinks(src string, lk *mdLinker) (string, []linkFix) {
	lines := strings.Split(src, "\n")
	var changes []linkFix
	fence := ""
	for n, l := range lines {
		if m := reMdFence.FindStringSubmatch(l); m != nil {
			switch {
			case fence == "":
				fence = m[1]
			case strings.HasPrefix(strings.TrimSpace(l), fence):
				fence = ""
			}
			continue
		}
		if fence != "" || strings.HasPrefix(l, "    ") || strings.HasPrefix(l, "\t") {
			continue
		}
		var b strings.Builder
		for i := 0; i < len(l); {
			if l[i] != '`' {
				b.WriteByte(l[i])
				i++
				continue
			}
			k := i
			for k < len(l) && l[k] == '`' {
				k++
			}
			tick := l[i:k]
			j := strings.Index(l[k:], tick)
			if j < 0 {
				b.WriteString(l[i:])
				break
			}
			code := l[k : k+j]
			end := k + j + len(tick)
			inLink := i > 0 && l[i-1] == '[' && end < len(l) && l[end] == ']'
			f := ""
			if len(tick) == 1 && !inLink && !strings.Contains(code, "://") {
				f = lk.localFile(filepath.FromSlash(strings.TrimSpace(code)), true)
			}
			if f == "" {
				b.WriteString(l[i:end])
				i = end
				continue
			}
			rel, err := filepath.Rel(lk.dir, f)
			if err != nil {
				b.WriteString(l[i:end])
				i = end
				continue
			}
			rel = filepath.ToSlash(rel)
			if !strings.HasPrefix(rel, "../") {
				rel = "./" + rel
			}
			link := "[" + strings.TrimSpace(code) + "](" + mdEscapeURL(rel) + ")"
			b.WriteString(link)
			changes = append(changes, linkFix{n + 1, "`" + code + "` → " + link})
			i = end
		}
		lines[n] = b.String()
	}
	return strings.Join(lines, "\n"), changes
}

// mdEscapeURL: a path as a Markdown link destination (spaces and
// brackets escaped).
func mdEscapeURL(p string) string {
	r := strings.NewReplacer(" ", "%20", "(", "%28", ")", "%29", "<", "%3C", ">", "%3E")
	return r.Replace(p)
}
