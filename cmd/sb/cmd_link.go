package main

// Deliverable links. herdr makes OSC 8 hyperlinks and plain http(s) URLs
// Ctrl+clickable in every pane and hands clicks whose URL matches a
// plugin's [[link_handlers]] pattern to one of its actions (open-link,
// herdr-plugin.toml). Agents print their deliverables as
// http://sb.localhost/<office>/<path from the hive root> (protocol.go), so
// the link is clickable whatever the agent CLI renders; a click opens the
// office view on Deliverables with that file selected and previewed.
// file:// hyperlinks into an office work the same way. Anything else
// opens as before: http(s) in the browser, other files in the viewer pane.

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

func registerLinkCmds() {
	register("open", "open a deliverable link or path in the office view: sb open <sb://...|http://sb.localhost/...|file://...|PATH>", cmdOpen)
	register("links", "deliverable links: sb links fix [--dry-run] FILE.md (file names in backticks become links); in Windows (WSL): sb links install|uninstall|status", cmdLinks)
}

// winLinkKey is where Windows looks for the sb: URL scheme (per user: no
// administrator needed).
const winLinkKey = `HKCU\Software\Classes\sb`

// winLinkCommand is what Windows runs for an sb:// link: this sb in this
// WSL distro, opening it, with no console window (conhost --headless).
// -e: wsl.exe runs sb itself, not through a shell, so a link with ; or
// $(...) in it is only ever sb open's argument.
func winLinkCommand(distro, sb string) string {
	return `C:\Windows\System32\conhost.exe --headless C:\Windows\System32\wsl.exe -d ` + distro + ` -e "` + sb + `" open "%1"`
}

// cmdLinks registers sb:// with Windows, from WSL: a click the terminal
// keeps for itself (Windows Terminal, the browser) still opens the
// office's Deliverables view.
func cmdLinks(args []string) error {
	if len(args) > 0 && args[0] == "fix" {
		return linksFix(args[1:])
	}
	distro := os.Getenv("WSL_DISTRO_NAME")
	if _, err := exec.LookPath("reg.exe"); err != nil || distro == "" {
		return errors.New("sb links is for WSL: elsewhere herdr's link handler opens sb:// links (Ctrl+click)")
	}
	reg := func(a ...string) error {
		out, err := exec.Command("reg.exe", a...).CombinedOutput()
		if err != nil {
			return fmt.Errorf("reg.exe %s: %v: %s", a[0], err, strings.TrimSpace(string(out)))
		}
		return nil
	}
	switch strings.Join(args, " ") {
	case "install":
		sb := sbBin()
		if abs, err := filepath.Abs(sb); err == nil {
			sb = abs
		}
		for _, a := range [][]string{
			{"add", winLinkKey, "/ve", "/d", "URL:Scranton Branch deliverable", "/f"},
			{"add", winLinkKey, "/v", "URL Protocol", "/d", "", "/f"},
			{"add", winLinkKey + `\shell\open\command`, "/ve", "/d", winLinkCommand(distro, sb), "/f"},
		} {
			if err := reg(a...); err != nil {
				return err
			}
		}
		fmt.Printf("sb:// links now open in the office (Windows runs: %s)\n", winLinkCommand(distro, sb))
		return nil
	case "uninstall":
		if err := reg("delete", winLinkKey, "/f"); err != nil {
			return err
		}
		fmt.Println("sb:// links unregistered")
		return nil
	case "status", "":
		out, err := exec.Command("reg.exe", "query", winLinkKey+`\shell\open\command`, "/ve").CombinedOutput()
		if err != nil {
			fmt.Println("sb:// links: not registered (sb links install)")
			return nil
		}
		fmt.Printf("sb:// links: registered\n%s\n", strings.TrimSpace(string(out)))
		return nil
	}
	return errors.New("usage: sb links fix [--dry-run] FILE.md | install|uninstall|status")
}

func cmdOpen(args []string) error {
	if len(args) != 1 {
		return errors.New("usage: sb open <http://sb.localhost/<office>/<path>|file://...|PATH>")
	}
	msg, err := openLink(herdr.New(), args[0], readPluginCtx())
	if msg != "" {
		fmt.Println(msg)
	}
	logOpen(args[0], msg, err)
	return err
}

// logOpen notes each sb open in StateBase()/open.log: run by Windows for
// an sb:// click (sb links install), nobody sees its output.
func logOpen(link, msg string, err error) {
	f, ferr := os.OpenFile(filepath.Join(hive.StateBase(), "open.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if ferr != nil {
		return
	}
	defer f.Close()
	res := "ok " + msg
	if err != nil {
		res = "error " + err.Error()
	}
	fmt.Fprintf(f, "%s %q %s\n", time.Now().Format(time.RFC3339), hive.Clean(link, 400), hive.Clean(res, 400))
}

// openLinkAction is the open-link action: the clicked URL (a link
// handler), else the selected text (the command palette on a selection).
func openLinkAction(p pluginCtx) error {
	raw := orDefaultStr(os.Getenv("HERDR_PLUGIN_CLICKED_URL"), orDefaultStr(p.ClickedURL, p.SelectedText))
	c := herdr.New()
	msg, err := openLink(c, raw, p)
	if err != nil {
		toast(c, "Scranton Branch: open link", err.Error())
		return err
	}
	if msg != "" {
		toast(c, "Scranton Branch", msg)
	}
	return nil
}

// parsedLink is what a clicked or selected link points at: a deliverable
// URL (Office, Rel), a file (Path: absolute, ~/ or relative), or a web
// URL (URL).
type parsedLink struct {
	Office, Rel string
	Path        string
	URL         string
}

var lineSuffix = regexp.MustCompile(`:[0-9]+(:[0-9]+)?$`)

// parseLink reads a link as herdr hands it over, or as an agent printed it
// (in quotes, backticks, <...>, a markdown link, before a full stop).
func parseLink(raw string) (parsedLink, error) {
	s := strings.TrimSpace(raw)
	if i := strings.Index(s, "]("); i >= 0 && strings.HasSuffix(s, ")") {
		s = s[i+2 : len(s)-1] // [text](url)
	}
	for prev := ""; prev != s; { // <link>. and "path",
		prev = s
		s = strings.TrimRight(strings.Trim(s, "\"'`<>()[] \t\r\n"), ".,;:!?")
	}
	if s == "" {
		return parsedLink{}, errors.New("no link to open (Ctrl+click a deliverable link, or select a path first)")
	}
	if i := strings.Index(s, "://"); i > 0 && !strings.ContainsAny(s[:i], "/ ") {
		u, err := url.Parse(s)
		if err != nil {
			return parsedLink{}, fmt.Errorf("bad link %q: %v", s, err)
		}
		switch strings.ToLower(u.Scheme) {
		case "http", "https":
			if !strings.EqualFold(u.Hostname(), hive.LinkHost) {
				return parsedLink{URL: s}, nil
			}
			return officeLink(u.Path)
		case "sb": // sb://<office>/<path>
			return officeLink(u.Host + "/" + u.Path)
		case "file": // file:///abs, file://host/abs
			if u.Path == "" {
				return parsedLink{}, fmt.Errorf("bad link %q", s)
			}
			return parsedLink{Path: filepath.FromSlash(u.Path)}, nil
		}
		return parsedLink{}, fmt.Errorf("sb does not open %s links: %s", u.Scheme, s)
	}
	if strings.HasPrefix(s, "~/") {
		home, _ := os.UserHomeDir()
		s = filepath.Join(home, s[2:])
	}
	return parsedLink{Path: s}, nil
}

// officeLink splits <office>/<path from the hive root>.
func officeLink(p string) (parsedLink, error) {
	p = strings.Trim(p, "/")
	name, rel, _ := strings.Cut(p, "/")
	if !hive.NameRe.MatchString(name) {
		return parsedLink{}, fmt.Errorf("bad office %q in the link", name)
	}
	rel = path.Clean("/" + rel)[1:] // never above the hive
	if rel == "" {
		return parsedLink{}, errors.New("the link names no file")
	}
	return parsedLink{Office: name, Rel: filepath.FromSlash(rel)}, nil
}

// hiveRootOf finds the office hive a file is in: base/<session>/hive or
// base/<session>/offices/<name>/hive (hive.OfficeRoot), and the file's
// path from it. Folders that only look like a hive elsewhere do not count.
func hiveRootOf(base, p string) (root, rel string, ok bool) {
	r, err := filepath.Rel(base, p)
	if err != nil || r == ".." || strings.HasPrefix(r, ".."+string(filepath.Separator)) {
		return "", "", false
	}
	parts := strings.Split(r, string(filepath.Separator))
	switch {
	case len(parts) >= 3 && parts[1] == "hive":
		return filepath.Join(base, parts[0], "hive"), filepath.Join(parts[2:]...), true
	case len(parts) >= 5 && parts[1] == "offices" && parts[3] == "hive" && hive.NameRe.MatchString(parts[2]):
		return filepath.Join(base, parts[0], "offices", parts[2], "hive"), filepath.Join(parts[4:]...), true
	}
	return "", "", false
}

// officeRootByName finds a named office: in this herdr session first,
// else in the only session that has one by that name.
func officeRootByName(session, name string) (string, error) {
	if hive.OfficeExists(session, name) {
		return hive.OfficeRoot(session, name), nil
	}
	var found []string
	ents, _ := os.ReadDir(hive.StateBase())
	for _, e := range ents {
		if e.IsDir() && hive.OfficeExists(e.Name(), name) {
			found = append(found, hive.OfficeRoot(e.Name(), name))
		}
	}
	if len(found) == 1 {
		return found[0], nil
	}
	return "", fmt.Errorf("no office %q here", name)
}

// isHiveRoot: a folder sb made (hive.Open writes PROTOCOL.md and agents/).
func isHiveRoot(root string) bool {
	st, err := os.Stat(filepath.Join(root, "agents"))
	if err != nil || !st.IsDir() {
		return false
	}
	_, err = os.Stat(filepath.Join(root, "PROTOCOL.md"))
	return err == nil
}

// resolveLink turns a parsed link into an existing file's absolute path.
// Relative paths are tried against the pane's folder, then the office's
// hive (research/... as agents write it).
func resolveLink(pl parsedLink, session, cwd, ctxRoot string) (string, error) {
	if pl.Office != "" {
		root, err := officeRootByName(session, pl.Office)
		if err != nil {
			return "", err
		}
		p := filepath.Join(root, pl.Rel)
		if _, err := os.Stat(p); err != nil {
			return "", fmt.Errorf("office %s has no %s", pl.Office, filepath.ToSlash(pl.Rel))
		}
		return p, nil
	}
	var cands []string
	if filepath.IsAbs(pl.Path) {
		cands = []string{pl.Path}
	} else {
		for _, d := range []string{cwd, ctxRoot} {
			if d != "" {
				cands = append(cands, filepath.Join(d, pl.Path))
			}
		}
	}
	for _, c := range cands {
		for _, p := range []string{c, lineSuffix.ReplaceAllString(c, "")} { // file.md:12
			if _, err := os.Stat(p); err == nil {
				return filepath.Clean(p), nil
			}
		}
	}
	return "", fmt.Errorf("no such file: %s", pl.Path)
}

// findDeliverable: the deliverables-list entry for an office file.
func findDeliverable(l []deliverable, p string) (deliverable, bool) {
	for _, d := range l {
		if filepath.Clean(d.Path) == filepath.Clean(p) {
			return d, true
		}
	}
	return deliverable{}, false
}

// openLink opens what a link points at and returns the line to show.
func openLink(c *herdr.Client, raw string, p pluginCtx) (string, error) {
	pl, err := parseLink(raw)
	if err != nil {
		return "", err
	}
	if pl.URL != "" { // a web page: the browser, as herdr would
		return openSystem(pl.URL), nil
	}
	ctxRoot := ""
	if _, h, err := openHive(); err == nil {
		ctxRoot = h.Root
	}
	f, err := resolveLink(pl, office.Session(c), p.cwd(), ctxRoot)
	if err != nil {
		return "", err
	}
	base := hive.StateBase()
	root, rel, ok := hiveRootOf(base, f)
	if !ok {
		// StateBase reached through a symlink: compare real paths.
		if rb, err1 := filepath.EvalSymlinks(base); err1 == nil {
			if rf, err2 := filepath.EvalSymlinks(f); err2 == nil {
				root, rel, ok = hiveRootOf(rb, rf)
			}
		}
	}
	if ok && isHiveRoot(root) {
		h, err := hive.Open(root)
		if err != nil {
			return "", err
		}
		if d, found := findDeliverable(loadDeliverables(h, 300), filepath.Join(h.Root, rel)); found {
			// The whole screen: the dashboard, in a tab of its own, on that
			// file (the popup was too small to read a document in).
			env := map[string]string{"SB_DASHBOARD": "1", "SB_VIEW": "deliverable", "SB_TARGET": d.Path, "SB_HIVE": h.Root}
			params := map[string]any{"plugin_id": pluginID(), "entrypoint": "dashboard", "placement": "tab", "focus": true, "env": env}
			if p.WorkspaceID != "" {
				params["workspace_id"] = p.WorkspaceID
			}
			if err := openPluginTab(c, params, "file"); err != nil {
				if err := openPopup(c, "manage", p, map[string]string{"SB_VIEW": "deliverable", "SB_TARGET": d.Path, "SB_HIVE": h.Root}); err != nil {
					return "", err
				}
			}
			return "", nil
		}
	}
	// Not in a Deliverables list: pictures and documents in their app,
	// the rest (text, folders, anything executable) in the viewer pane.
	if st, err := os.Stat(f); err == nil && !st.IsDir() && isRich(f) {
		return openSystem(f), nil
	}
	if err := openViewer(c, f); err != nil {
		return "", err
	}
	return "opened " + f + " in a pane (q closes it)", nil
}
