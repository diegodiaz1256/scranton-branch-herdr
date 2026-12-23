package connect

// Pinned versions. `npx -y pkg` and `uvx pkg` take whatever was published
// last, each time: another program runs with the connector's key without
// anyone deciding so. sb writes the version into the command when a
// connector is added; moving to a newer one is a step the human takes
// (sb connectors update), with a test and the way back.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

// Package is what a connector's npx or uvx runs.
type Package struct {
	Runner  string // npx | uvx
	Name    string
	Version string // "" or a tag such as latest: whatever is newest
	arg     int    // its place in Args
	prefix  string // "--package=" when it is part of a flag
}

var (
	npmNameRe  = regexp.MustCompile(`^(@[a-z0-9~][a-z0-9._~-]*/)?[a-z0-9~][a-z0-9._~-]*$`)
	pypiNameRe = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9._-]*[A-Za-z0-9])?(\[[A-Za-z0-9,._-]+\])?$`)
	pinRe      = regexp.MustCompile(`^[0-9][0-9A-Za-z.+!-]*$`)
)

// Pinned: does it always run the same version?
func (p Package) Pinned() bool { return pinRe.MatchString(p.Version) }

// PackageOf finds the package of an npx or uvx connector.
func PackageOf(c office.Connector) (Package, bool) {
	runner := strings.TrimSuffix(filepath.Base(c.Command), ".cmd")
	var pkgFlags, valued []string
	switch runner {
	case "npx":
		pkgFlags, valued = []string{"-p", "--package"}, []string{"-c", "--call", "-w", "--workspace", "--registry", "--cache"}
	case "uvx":
		pkgFlags = []string{"--from"}
		valued = []string{"--with", "-p", "--python", "--index", "--default-index", "-i", "--index-url", "--extra-index-url", "-c", "--constraints", "--overrides", "--with-editable", "--with-requirements"}
	default:
		return Package{}, false
	}
	at := func(i int, prefix string) (Package, bool) {
		p := Package{Runner: runner, arg: i, prefix: prefix}
		s := strings.TrimPrefix(c.Args[i], prefix)
		if runner == "npx" {
			if j := strings.LastIndex(s, "@"); j > 0 {
				s, p.Version = s[:j], s[j+1:]
			}
			p.Name = s
			return p, npmNameRe.MatchString(s)
		}
		if n, v, ok := strings.Cut(s, "=="); ok {
			s, p.Version = n, v
		} else if n, v, ok := strings.Cut(s, "@"); ok {
			s, p.Version = n, v
		}
		p.Name = s
		return p, pypiNameRe.MatchString(s)
	}
	first := -1
	for i := 0; i < len(c.Args); i++ {
		a := c.Args[i]
		k, _, eq := strings.Cut(a, "=")
		switch {
		case slices.Contains(pkgFlags, a) && i+1 < len(c.Args):
			return at(i+1, "")
		case eq && strings.HasPrefix(a, "--") && slices.Contains(pkgFlags, k):
			return at(i, k+"=")
		case slices.Contains(valued, a):
			i++
		case !strings.HasPrefix(a, "-"):
			first = i
		}
		if first >= 0 {
			break // from here on they are the server's own
		}
	}
	if first < 0 {
		return Package{}, false
	}
	return at(first, "")
}

// WithVersion is c running version v of its package.
func WithVersion(c office.Connector, v string) (office.Connector, error) {
	p, ok := PackageOf(c)
	if !ok {
		return c, errors.New("it does not run an npx or uvx package")
	}
	if !pinRe.MatchString(v) {
		return c, fmt.Errorf("%q is not a version", hive.Clean(v, 40))
	}
	c.Args = slices.Clone(c.Args)
	sep := "@"
	if p.Runner == "uvx" {
		sep = "=="
		if p.prefix == "" && (p.arg == 0 || c.Args[p.arg-1] != "--from") {
			sep = "@" // uvx pkg@1.2: the command keeps the package's name
			if strings.Contains(p.Name, "[") {
				return c, errors.New("give uvx its package with --from to pin one with extras")
			}
		}
	}
	c.Args[p.arg] = p.prefix + p.Name + sep + v
	return c, nil
}

// Unpin is c running the newest version each time.
func Unpin(c office.Connector) (office.Connector, error) {
	p, ok := PackageOf(c)
	if !ok {
		return c, errors.New("it does not run an npx or uvx package")
	}
	c.Args = slices.Clone(c.Args)
	c.Args[p.arg] = p.prefix + p.Name
	if p.Runner == "npx" {
		c.Args[p.arg] += "@latest" // without it npx may keep an old copy
	}
	return c, nil
}

// PyPIURL is where a uvx package's versions are looked up (tests swap it).
var PyPIURL = "https://pypi.org/pypi/"

// Latest asks the registry for the newest version of p: npm through the
// user's own npm (its registry and login), PyPI over HTTPS. It installs and
// runs nothing.
func Latest(p Package, timeout time.Duration) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	v := ""
	if p.Runner == "npx" {
		cmd := exec.CommandContext(ctx, "npm", "view", p.Name, "version")
		cmd.Dir = os.TempDir() // no project's .npmrc
		out, err := cmd.Output()
		if err != nil {
			return "", fmt.Errorf("npm could not look up %s: %v", p.Name, err)
		}
		v = strings.TrimSpace(string(out))
	} else {
		if os.Getenv("UV_DEFAULT_INDEX") != "" || os.Getenv("UV_INDEX_URL") != "" {
			return "", errors.New("your uv uses an index of its own: give the version")
		}
		name, _, _ := strings.Cut(p.Name, "[")
		req, err := http.NewRequestWithContext(ctx, "GET", PyPIURL+url.PathEscape(name)+"/json", nil)
		if err != nil {
			return "", err
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return "", err
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			return "", fmt.Errorf("PyPI answered HTTP %d for %s", resp.StatusCode, name)
		}
		var r struct {
			Info struct {
				Version string `json:"version"`
			} `json:"info"`
		}
		if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<20)).Decode(&r); err != nil {
			return "", err
		}
		v = r.Info.Version
	}
	if !pinRe.MatchString(v) {
		return "", fmt.Errorf("no version of %s found", p.Name)
	}
	return v, nil
}

// versionNums are the leading numbers of a version.
func versionNums(v string) []int {
	v, _, _ = strings.Cut(v, "-")
	v, _, _ = strings.Cut(v, "+")
	var out []int
	for _, s := range strings.Split(v, ".") {
		n, err := strconv.Atoi(s)
		if err != nil {
			break
		}
		out = append(out, n)
	}
	return out
}

// VersionJump says how far it is from one version to another: "major" (its
// tools and settings may change; 0.x counts by its second number), "older",
// "" for a small step.
func VersionJump(from, to string) string {
	a, b := versionNums(from), versionNums(to)
	if slices.Compare(b, a) < 0 {
		return "older"
	}
	at := func(v []int, i int) int {
		if i < len(v) {
			return v[i]
		}
		return 0
	}
	if at(a, 0) != at(b, 0) || at(a, 0) == 0 && at(a, 1) != at(b, 1) {
		return "major"
	}
	return ""
}
