package main

// Where a deliverable opens. The human picks it in the "Open with" menu (w
// in Deliverables) and may keep it for the file's type; Enter and a
// Ctrl+clicked link use the same choice. The choices are the human's, not
// an office's: open-with.json beside notify.json.

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
)

// The ways to open a file.
const (
	howPreview = "preview" // the Deliverables view, on that file
	howFull    = "full"    // the reader alone, the whole screen
	howRight   = "right"   // the reader in a split
	howDown    = "down"
	howTab     = "tab" // the reader in a tab of its own
	howBrowser = "browser"
	howEditor  = "editor"
	howApp     = "app" // the desktop's app for the type
)

type openHow struct{ how, key, title string }

var openHows = []openHow{
	{howPreview, "p", "Preview, beside the list"},
	{howFull, "z", "Full screen"},
	{howRight, "r", "Split, to the right"},
	{howDown, "b", "Split, below"},
	{howTab, "t", "New tab"},
	{howBrowser, "w", "Browser"},
	{howEditor, "e", "Editor (SB_EDITOR, VS Code)"},
	{howApp, "o", "Desktop app"},
}

func openHowTitle(how string) string {
	for _, o := range openHows {
		if o.how == how {
			return strings.ToLower(o.title)
		}
	}
	return how
}

func validHow(how string) bool {
	return slices.ContainsFunc(openHows, func(o openHow) bool { return o.how == how })
}

func openWithPath() string { return filepath.Join(hive.StateBase(), "open-with.json") }

// loadOpenWith: extension (".md"; "(none)" without one) → how.
func loadOpenWith() map[string]string {
	m := map[string]string{}
	if b, err := os.ReadFile(openWithPath()); err == nil {
		_ = json.Unmarshal(b, &m)
	}
	for k, v := range m {
		if !validHow(v) {
			delete(m, k)
		}
	}
	return m
}

func openType(p string) string { return orDefaultStr(strings.ToLower(fileExt(p)), "(none)") }

// openPref is the human's choice for a file's type ("": none made).
func openPref(p string) string { return loadOpenWith()[openType(p)] }

// setOpenPref keeps how for a type ("" forgets it).
func setOpenPref(typ, how string) error {
	if how != "" && !validHow(how) {
		return fmt.Errorf("unknown way to open %q", how)
	}
	m := loadOpenWith()
	if how == "" {
		delete(m, typ)
	} else {
		m[typ] = how
	}
	if err := os.MkdirAll(hive.StateBase(), 0o755); err != nil {
		return err
	}
	return hive.WriteJSONAtomic(openWithPath(), m)
}

// openWith opens an office file (or any other: h nil) one of the ways
// outside the view it is asked from, and returns the line to show.
func openWith(c *herdr.Client, h *hive.Hive, p, how string, ctx pluginCtx) (string, error) {
	name := hive.Clean(filepath.Base(p), 80)
	env := map[string]string{"SB_VIEW": p}
	if h != nil {
		env["SB_HIVE"] = h.Root
	}
	params := map[string]any{"plugin_id": pluginID(), "entrypoint": "viewer", "focus": true, "env": env}
	inTab := func() error {
		params["placement"] = "tab"
		delete(params, "direction")
		if ws := tabWorkspace(c, h, ctx); ws != "" {
			params["workspace_id"] = ws
		}
		return openPluginTab(c, params, name)
	}
	switch how {
	case howPreview:
		if h == nil {
			return "", errors.New("only an office's files have a preview")
		}
		// The dashboard, in a tab of its own, on that file (the popup was
		// too small to read a document in).
		view := map[string]string{"SB_VIEW": "deliverable", "SB_TARGET": p, "SB_HIVE": h.Root}
		params["entrypoint"], params["env"] = "dashboard", map[string]string{"SB_DASHBOARD": "1", "SB_VIEW": "deliverable", "SB_TARGET": p, "SB_HIVE": h.Root}
		if err := inTab(); err != nil {
			return "", openPopup(c, "manage", ctx, view)
		}
		return "", nil
	case howFull, howTab:
		return "opened " + name + " in its own tab (q closes it)", inTab()
	case howRight, howDown:
		params["placement"], params["direction"] = "split", how
		if err := c.Call("plugin.pane.open", params, nil); err != nil {
			return "opened " + name + " in its own tab (q closes it)", inTab()
		}
		return "opened " + name + " in a pane (q closes it)", nil
	case howBrowser:
		return openBrowser(p), nil
	case howEditor:
		return openEditor(p), nil
	case howApp:
		return openSystem(p), nil
	}
	return "", fmt.Errorf("unknown way to open %q", how)
}

// tabWorkspace is where a file's tab opens: the workspace the human asked
// from, this pane's, or the office's. Left to herdr it is the focused one,
// which can be another office's.
func tabWorkspace(c *herdr.Client, h *hive.Hive, ctx pluginCtx) string {
	if ctx.WorkspaceID != "" {
		return ctx.WorkspaceID
	}
	labels, err := c.WorkspaceLabels()
	if err != nil {
		return ""
	}
	own := ""
	if h != nil {
		own = h.Office().Workspace
	}
	return firstOpen(labels, os.Getenv("HERDR_WORKSPACE_ID"), own)
}

// firstOpen is the first of ids that herdr still has ("": none).
func firstOpen(labels map[string]string, ids ...string) string {
	for _, id := range ids {
		if id != "" && hasKey(labels, id) {
			return id
		}
	}
	return ""
}

// browserCmds: the browsers to try with a file, as commands that take its
// path last. No shell is in between: a file's name is never a command.
func browserCmds() [][]string {
	var out [][]string
	if b := strings.Fields(os.Getenv("BROWSER")); len(b) > 0 {
		out = append(out, b)
	}
	if runtime.GOOS == "darwin" {
		return append(out, []string{"open", "-a", "Google Chrome"}, []string{"open", "-a", "Safari"})
	}
	if os.Getenv("WSL_DISTRO_NAME") != "" {
		for _, p := range []string{
			"/mnt/c/Program Files/Google/Chrome/Application/chrome.exe",
			"/mnt/c/Program Files/Mozilla Firefox/firefox.exe",
			"/mnt/c/Program Files (x86)/Microsoft/Edge/Application/msedge.exe",
		} {
			out = append(out, []string{p})
		}
	}
	if os.Getenv("DISPLAY") != "" || os.Getenv("WAYLAND_DISPLAY") != "" {
		for _, n := range []string{"google-chrome", "chromium", "firefox", "brave-browser", "microsoft-edge"} {
			out = append(out, []string{n})
		}
	}
	return out
}

// openBrowser shows a file in a web browser whatever its type; without a
// known one, the desktop's app for it.
func openBrowser(p string) string {
	for _, argv := range browserCmds() {
		bin, err := exec.LookPath(argv[0])
		if err != nil {
			continue
		}
		arg := p
		if strings.HasSuffix(bin, ".exe") {
			out, err := exec.Command("wslpath", "-w", p).Output()
			if err != nil {
				continue
			}
			arg = strings.TrimSpace(string(out))
		}
		cmd := exec.Command(bin, append(argv[1:len(argv):len(argv)], arg)...)
		if runtime.GOOS == "darwin" && argv[0] == "open" {
			if cmd.Run() != nil { // that browser is not installed
				continue
			}
		} else {
			if cmd.Start() != nil {
				continue
			}
			go func() { _ = cmd.Wait() }()
		}
		return "opened " + p + " in " + filepath.Base(argv[len(argv)-1])
	}
	return openSystem(p)
}
