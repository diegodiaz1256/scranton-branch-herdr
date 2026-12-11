package transfer

import (
	"path/filepath"
	"regexp"
	"strings"
)

var (
	winDriveRe = regexp.MustCompile(`^([A-Za-z]):(?:[\\/]|$)`)
	// \\wsl$\Distro\... and \\wsl.localhost\Distro\... (either slash).
	wslUncRe = regexp.MustCompile(`(?i)^[\\/]{2}wsl(?:\$|\.localhost)[\\/]([^\\/]+)(.*)$`)
	mntRe    = regexp.MustCompile(`^/mnt/([a-z])(/.*)?$`)
)

// IsWindowsPath: C:\..., C:/... or a \\wsl$ share.
func IsWindowsPath(p string) bool { return winDriveRe.MatchString(p) || wslUncRe.MatchString(p) }

// WinToWSL spells a Windows path the way WSL sees it: C:\Users\x is
// /mnt/c/Users/x, \\wsl.localhost\Ubuntu\home\x is /home/x. Other paths
// are returned as they are.
func WinToWSL(p string) string {
	if m := wslUncRe.FindStringSubmatch(p); m != nil {
		rest := strings.ReplaceAll(m[2], `\`, "/")
		if rest == "" {
			rest = "/"
		}
		return rest
	}
	if m := winDriveRe.FindStringSubmatch(p); m != nil {
		rest := strings.ReplaceAll(p[2:], `\`, "/")
		rest = strings.TrimRight(rest, "/")
		return "/mnt/" + strings.ToLower(m[1]) + rest
	}
	return p
}

// WSLToWin spells /mnt/c/x as C:\x; with a distro, other absolute Linux
// paths become \\wsl.localhost\<distro>\...; otherwise they are returned
// as they are.
func WSLToWin(p, distro string) string {
	if m := mntRe.FindStringSubmatch(p); m != nil {
		return strings.ToUpper(m[1]) + `:\` + strings.TrimPrefix(strings.ReplaceAll(m[2], "/", `\`), `\`)
	}
	if distro != "" && strings.HasPrefix(p, "/") {
		return `\\wsl.localhost\` + distro + strings.ReplaceAll(p, "/", `\`)
	}
	return p
}

// slashed: p with "/" separators and no trailing one, for comparing.
func slashed(p string) string {
	s := strings.ReplaceAll(p, `\`, "/")
	if len(s) > 1 {
		s = strings.TrimRight(s, "/")
	}
	return s
}

func under(p, base string) (string, bool) {
	if base == "" || p == "" {
		return "", false
	}
	a, b := slashed(p), slashed(base)
	fold := IsWindowsPath(a) || IsWindowsPath(b)
	ca, cb := a, b
	if fold {
		ca, cb = strings.ToLower(a), strings.ToLower(b)
	}
	if ca == cb {
		return "", true
	}
	if strings.HasPrefix(ca, cb+"/") {
		return a[len(b)+1:], true
	}
	return "", false
}

// ToPlaceholder writes cwd relative to the office's folders when it is
// one of them or below one.
func ToPlaceholder(cwd, project, agentDir, officeDir string) string {
	for _, c := range []struct{ base, ph string }{{agentDir, PhAgent}, {project, PhProject}, {officeDir, PhOffice}} {
		if rel, ok := under(cwd, c.base); ok {
			if rel == "" {
				return c.ph
			}
			return c.ph + "/" + rel
		}
	}
	return cwd
}

// FromPlaceholder fills the placeholders in with this machine's folders
// (native separators); "" when the folder it names is unknown here.
func FromPlaceholder(cwd, project, agentDir, officeDir string) string {
	for _, c := range []struct{ base, ph string }{{agentDir, PhAgent}, {project, PhProject}, {officeDir, PhOffice}} {
		if cwd == c.ph || strings.HasPrefix(cwd, c.ph+"/") {
			if c.base == "" {
				return ""
			}
			rel := strings.TrimPrefix(strings.TrimPrefix(cwd, c.ph), "/")
			if rel == "" {
				return c.base
			}
			for _, s := range strings.Split(rel, "/") {
				if s == ".." {
					return c.base // never leave the folder
				}
			}
			return filepath.Join(c.base, filepath.FromSlash(rel))
		}
	}
	return cwd
}
