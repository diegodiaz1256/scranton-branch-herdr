package main

// Links between deliverables. Agents cite other files of the office in
// what they write: as markdown links ([review](./review.md),
// [plan](research/plan.md), [x](http://sb.localhost/<office>/research/x.md))
// or by name in backticks (`deferred.md`). The Deliverables preview draws
// each one that names a file of the office as an OSC 8 hyperlink to its
// deliverable URL (a Ctrl+click in herdr opens it the usual way), and a
// plain click on it opens that file in the same preview; Backspace goes
// back to the file it came from.

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"

	"scranton-branch-herdr/internal/hive"
)

// mdLinker turns the links of one file into URLs: dir is the file's
// folder (relative links start there), root the office's hive, url the
// deliverable URL of a path from root.
type mdLinker struct {
	dir, root, office string
	url               func(rel string) string
	exists            func(p string) bool // nil: os.Stat
}

// delivLinker: the linker for a file of this office.
func (m *tuiModel) delivLinker(d deliverable) *mdLinker {
	if m.h == nil {
		return nil
	}
	return &mdLinker{dir: filepath.Dir(d.Path), root: m.h.Root, office: m.h.Name(), url: m.h.DeliverableURL}
}

// isWebURL: an address on the web (or mail), not a file of the office.
func isWebURL(s string) bool {
	l := strings.ToLower(s)
	if strings.HasPrefix(l, "mailto:") {
		return true
	}
	if !strings.HasPrefix(l, "http://") && !strings.HasPrefix(l, "https://") {
		return false
	}
	u, err := url.Parse(s)
	return err == nil && !strings.EqualFold(u.Hostname(), hive.LinkHost)
}

// safeURL: an address a terminal can take in an OSC 8 sequence (printable
// ASCII, nothing that ends the sequence early).
func safeURL(s string) bool {
	if s == "" || len(s) > 2000 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] <= ' ' || s[i] >= 0x7f {
			return false
		}
	}
	return true
}

// target is where raw, a link of the file (or a name in backticks when
// code), goes: a web address as it is, a file of the office as its
// deliverable URL; "" when it is neither (a file that is not there, a
// folder, a path out of the office, code that only looks like a name).
func (lk *mdLinker) target(raw string, code bool) string {
	if lk == nil {
		return ""
	}
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.HasPrefix(raw, "#") {
		return ""
	}
	if !code {
		if t, _, ok := strings.Cut(raw, " \""); ok { // [x](url "title")
			raw = t
		}
		raw = strings.Trim(raw, "<>")
		if isWebURL(raw) {
			if safeURL(raw) {
				return raw
			}
			return ""
		}
	}
	p := raw
	if i := strings.Index(p, "://"); i > 0 && !strings.ContainsAny(p[:i], "/ ") {
		u, err := url.Parse(p)
		if err != nil {
			return ""
		}
		switch strings.ToLower(u.Scheme) {
		case "http", "https", "sb":
			pp := u.Path
			if strings.EqualFold(u.Scheme, "sb") {
				pp = u.Host + "/" + u.Path
			}
			pl, err := officeLink(pp)
			if err != nil || pl.Office != lk.office {
				// Another office's file: its link as the agent wrote it.
				if err == nil && safeURL(raw) {
					return raw
				}
				return ""
			}
			return lk.fileURL(filepath.Join(lk.root, pl.Rel))
		case "file":
			return lk.fileURL(filepath.FromSlash(u.Path))
		}
		return ""
	}
	if code && (strings.ContainsAny(p, " \t()=;|&$<>*?{}[]'\"") || !strings.Contains(filepath.Base(p), ".")) {
		return "" // `go test ./...`, `foo()`: code, not a file name
	}
	if !code {
		p, _, _ = strings.Cut(p, "#")
		p, _, _ = strings.Cut(p, "?")
		if u, err := url.PathUnescape(p); err == nil {
			p = u
		}
	}
	return lk.fileURL(lk.localFile(p, code))
}

// localFile: the file of the office p (a path or, when code, a name in
// backticks) names, from the file being read; "" for none.
func (lk *mdLinker) localFile(p string, code bool) string {
	if p == "" {
		return ""
	}
	if strings.HasPrefix(p, "~/") {
		home, _ := os.UserHomeDir()
		p = filepath.Join(home, p[2:])
	}
	p = filepath.FromSlash(p)
	var cands []string
	switch {
	case filepath.IsAbs(p):
		cands = []string{p}
	case code:
		// A bare name: next to the file, then where agents put things.
		cands = []string{filepath.Join(lk.dir, p), filepath.Join(lk.root, p), filepath.Join(lk.root, "research", p)}
	default:
		cands = []string{filepath.Join(lk.dir, p), filepath.Join(lk.root, p)}
	}
	for _, c := range cands {
		if lk.fileURL(c) != "" {
			return filepath.Clean(c)
		}
	}
	return ""
}

// fileURL: the deliverable URL of p, a file inside the office; "" for
// anything else.
func (lk *mdLinker) fileURL(p string) string {
	if p == "" {
		return ""
	}
	p = filepath.Clean(p)
	rel, err := filepath.Rel(lk.root, p)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return ""
	}
	if lk.exists != nil {
		if !lk.exists(p) {
			return ""
		}
	} else if st, err := os.Stat(p); err != nil || st.IsDir() {
		return ""
	}
	u := lk.url(rel)
	if !safeURL(u) {
		return ""
	}
	return u
}

// osc8 wraps styled text in a hyperlink to url ("" leaves it as it is).
func osc8(url, s string) string {
	if url == "" || s == "" {
		return s
	}
	return "\x1b]8;;" + url + "\x1b\\" + s + "\x1b]8;;\x1b\\"
}

// linkRun is a hyperlink on a drawn line: cells [x0, x1).
type linkRun struct {
	x0, x1 int
	url    string
}

// lineLinks finds the OSC 8 hyperlinks of a styled line, by cell.
func lineLinks(s string) []linkRun {
	var out []linkRun
	x, cur, start := 0, "", 0
	end := func() {
		if cur != "" && x > start {
			if n := len(out); n > 0 && out[n-1].url == cur && out[n-1].x1 == start {
				out[n-1].x1 = x // the same link again, right after: one run
			} else {
				out = append(out, linkRun{start, x, cur})
			}
		}
	}
	for i := 0; i < len(s); {
		if s[i] == 0x1b && i+1 < len(s) {
			switch s[i+1] {
			case ']': // OSC, to ST (ESC \) or BEL
				j := i + 2
				for j < len(s) && s[j] != 0x07 && !(s[j] == 0x1b && j+1 < len(s) && s[j+1] == '\\') {
					j++
				}
				body := s[i+2 : min(j, len(s))]
				if strings.HasPrefix(body, "8;") {
					_, u, _ := strings.Cut(body[2:], ";")
					end()
					cur, start = u, x
				}
				if j < len(s) && s[j] == 0x07 {
					j++
				} else {
					j += 2
				}
				i = j
				continue
			case '[': // CSI, to its final byte
				j := i + 2
				for j < len(s) && (s[j] < 0x40 || s[j] > 0x7e) {
					j++
				}
				i = j + 1
				continue
			}
			i += 2
			continue
		}
		r, n := utf8.DecodeRuneInString(s[i:])
		x += runeWidth(r)
		i += n
	}
	end()
	return out
}

// linkZones: a zone for each hyperlink of the preview's drawn lines, the
// first at row y, starting at column x. Their URLs are m.dv.links.
func (m *tuiModel) linkZones(x, y int, lines []string) {
	for i, l := range lines {
		if !strings.Contains(l, "\x1b]8;") {
			continue
		}
		for _, r := range lineLinks(l) {
			m.z.add(x+r.x0, y+i, r.x1-r.x0, 1, "plink:"+itoa(len(m.dv.links)))
			m.dv.links = append(m.dv.links, r.url)
		}
	}
}

// followLink: a click on a link of the preview. A file of this office
// opens in the preview (Backspace comes back); a web page in the browser;
// another office's file the way a Ctrl+click would.
func (m *tuiModel) followLink(raw string) tea.Cmd {
	if isWebURL(raw) {
		u := raw
		return m.run(func() statusMsg { return statusMsg{text: openSystem(u)} })
	}
	pl, err := parseLink(raw)
	if err != nil || pl.Office != m.h.Name() {
		c, ctx := m.c, m.ctx
		return m.run(func() statusMsg {
			msg, err := openLink(c, raw, ctx)
			if err != nil {
				return failed(err.Error())
			}
			return statusMsg{text: msg}
		})
	}
	p := filepath.Join(m.h.Root, pl.Rel)
	from := ""
	if d := m.delivSelected(); d != nil {
		from = d.Path
	}
	if !m.showDeliv(p) {
		return nil
	}
	if from != "" && from != p {
		m.dv.back = append(m.dv.back, from)
		if len(m.dv.back) > 50 {
			m.dv.back = m.dv.back[1:]
		}
	}
	m.status = "opened " + hive.Clean(filepath.ToSlash(pl.Rel), 200)
	if len(m.dv.back) > 0 {
		m.status += " · Backspace goes back"
	}
	return nil
}

// showDeliv selects a deliverable and opens its preview. false: it is not
// in the list (the status says why).
func (m *tuiModel) showDeliv(p string) bool {
	p = filepath.Clean(p)
	if m.rd.on { // any file there is, listed or not
		if _, err := deliverableAt(m.h, p); err == nil {
			m.rd.path, m.prevOpen, m.prevTop, m.vf.hist = p, true, 0, nil
			return true
		}
	}
	for _, d := range m.delivs() {
		if filepath.Clean(d.Path) != p {
			continue
		}
		if !m.selDelivRow(d.Path) { // in a closed folder
			for _, r := range m.delivRows() {
				if r.head && r.folded && (r.topic == topicOfDeliv(d) || r.topic == pinnedTopic) {
					m.foldTopic(r.topic, false)
				}
			}
			m.selDelivRow(d.Path)
		}
		m.prevOpen, m.prevTop = true, 0
		m.vf.hist = nil
		return true
	}
	rel, _ := filepath.Rel(m.h.Root, p)
	name := hive.Clean(filepath.ToSlash(rel), 200)
	if d, ok := findDeliverable(m.d.Delivs, p); ok && !m.delivFiltered() && m.workingHidden(d) {
		m.dl.all = true // a working file, asked for by name
		return m.showDeliv(p)
	} else if ok {
		m.status = name + " is hidden by the filter (Esc clears it)"
	} else if _, err := os.Stat(p); err != nil {
		m.status = "no such file: " + name
	} else {
		m.status = name + " is not in the Deliverables list (o opens it with the system's app)"
	}
	m.bad = true
	return false
}

// linkBack: Backspace, to the file a link was followed from.
func (m *tuiModel) linkBack() bool {
	for len(m.dv.back) > 0 {
		p := m.dv.back[len(m.dv.back)-1]
		m.dv.back = m.dv.back[:len(m.dv.back)-1]
		if m.showDeliv(p) {
			m.status, m.bad = "back to "+hive.Clean(filepath.Base(p), 200), false
			return true
		}
	}
	return false
}
