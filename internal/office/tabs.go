package office

// By default an office opens in a workspace of its own (own), so nothing
// foreign is ever mixed with its agents. The human can ask for the caller's
// workspace instead (ask, close, keep); the tabs already open there are not the
// office's: shells, old work, agents of an office that no longer lives
// there. The open_tabs choice says what happens to them:
//
//	own   (default) open the office in a clean workspace of its own
//	ask   open in the caller's workspace; ask what to do with its tabs when
//	       interactive; anywhere else, keep them
//	close close them
//	keep  leave them
//
// Nothing is closed without that choice. The tab of the caller, the tabs
// that hold an agent of any open office, and the tabs that run sb itself
// (dashboard, popups) are never stray.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
)

// The open_tabs choices.
const (
	TabsAsk   = "ask"
	TabsClose = "close"
	TabsKeep  = "keep"
	TabsOwn   = "own"
)

// TabsModes are the valid choices.
var TabsModes = []string{TabsAsk, TabsClose, TabsKeep, TabsOwn}

// ParseTabsMode normalizes a choice; "" is valid and means the saved one.
func ParseTabsMode(s string) (string, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "here" {
		s = TabsAsk
	}
	if s == "" || slices.Contains(TabsModes, s) {
		return s, nil
	}
	return "", fmt.Errorf("tabs is own, ask (here), close or keep, not %q", s)
}

func prefsPath() string { return filepath.Join(hive.StateBase(), "open_tabs.json") }

// OpenTabsPref is the human's default, "own" when none.
func OpenTabsPref() string {
	var v struct {
		Mode string `json:"mode"`
	}
	if b, err := os.ReadFile(prefsPath()); err == nil && json.Unmarshal(b, &v) == nil {
		if m, err := ParseTabsMode(v.Mode); err == nil && m != "" {
			return m
		}
	}
	return TabsOwn
}

// SetOpenTabsPref keeps the human's default.
func SetOpenTabsPref(mode string) error {
	m, err := ParseTabsMode(mode)
	if err != nil || m == "" {
		return fmt.Errorf("tabs is own, ask (here), close or keep, not %q", mode)
	}
	_ = os.MkdirAll(filepath.Dir(prefsPath()), 0o755)
	b, _ := json.Marshal(map[string]string{"mode": m})
	return os.WriteFile(prefsPath(), b, 0o644)
}

// StrayTab is a tab that is not the office's.
type StrayTab struct {
	TabID string
	Label string
	// Busy are the commands that run in it besides an idle shell; closing
	// the tab kills them.
	Busy []string
}

var shells = []string{"bash", "zsh", "sh", "fish", "dash", "ksh", "csh", "tcsh", "nu", "nushell", "pwsh", "powershell", "elvish", "xonsh"}

// idleShell: is p a login shell (what an untouched pane runs)?
func idleShell(p herdr.PaneProc) bool {
	n := strings.TrimPrefix(strings.ToLower(filepath.Base(p.Name)), "-")
	n = strings.TrimSuffix(n, ".exe")
	return slices.Contains(shells, n)
}

// runsSb: is p sb itself (the dashboard, a popup, a supervisor)?
func runsSb(p herdr.PaneProc) bool {
	for _, s := range []string{p.Name, p.Cmdline} {
		f := strings.Fields(s)
		if len(f) > 0 {
			n := strings.TrimSuffix(strings.ToLower(filepath.Base(f[0])), ".exe")
			if n == "sb" || n == "scranton-branch-herdr" {
				return true
			}
		}
	}
	return len(p.Argv) > 0 && strings.TrimSuffix(strings.ToLower(filepath.Base(p.Argv[0])), ".exe") == "sb"
}

// ClassifyStray picks the stray tabs: those with no pane in keep (agent
// panes of the open offices) and no pane that runs sb, and that are not the
// tab of caller. procs maps a pane to its foreground processes.
func ClassifyStray(tabs []herdr.Tab, panes []herdr.Pane, procs map[string][]herdr.PaneProc, keep map[string]bool, caller string) []StrayTab {
	callerTab := ""
	byTab := map[string][]herdr.Pane{}
	for _, p := range panes {
		byTab[p.TabID] = append(byTab[p.TabID], p)
		if caller != "" && p.PaneID == caller {
			callerTab = p.TabID
		}
	}
	var out []StrayTab
	for _, t := range tabs {
		if t.TabID == "" || t.TabID == callerTab {
			continue
		}
		protected := false
		var busy []string
		for _, p := range byTab[t.TabID] {
			if keep[p.PaneID] || p.PaneID == caller {
				protected = true
			}
			for _, pr := range procs[p.PaneID] {
				switch {
				case runsSb(pr):
					protected = true
				case !idleShell(pr):
					busy = append(busy, hive.Clean(pr.Text(), 60))
				}
			}
		}
		if protected {
			continue
		}
		out = append(out, StrayTab{TabID: t.TabID, Label: t.Label, Busy: busy})
	}
	return out
}

// officesIn are the offices whose agents keep their tabs: every open one,
// and extra (the one being opened).
func officesIn(c *herdr.Client, extra *hive.Hive) []*hive.Hive {
	s := Session(c)
	var out []*hive.Hive
	seen := map[string]bool{}
	add := func(h *hive.Hive) {
		if h != nil && !seen[h.Name()] {
			seen[h.Name()] = true
			out = append(out, h)
		}
	}
	add(extra)
	for _, n := range hive.OpenOffices(s, c.ServerID()) {
		add(&hive.Hive{Root: hive.OfficeRoot(s, n)})
	}
	return out
}

// StrayTabs lists the tabs of ws that do not belong to an office (extra is
// the one being opened, nil when it does not exist yet). caller is the pane
// sb runs in: its tab stays.
func StrayTabs(c *herdr.Client, ws, caller string, extra *hive.Hive) ([]StrayTab, error) {
	if ws == "" {
		return nil, nil
	}
	tabs, err := c.Tabs(ws)
	if err != nil || len(tabs) == 0 {
		return nil, err
	}
	panes, err := c.Panes(ws)
	if err != nil {
		return nil, err
	}
	keep := map[string]bool{}
	agents, _ := c.Agents()
	for _, h := range officesIn(c, extra) {
		for _, a := range localAgents(h, agents) {
			keep[a.PaneID] = true
		}
		for _, n := range Order(h) {
			if p := SupervisorPane(h, n); p != "" {
				keep[p] = true
			}
		}
	}
	procs := map[string][]herdr.PaneProc{}
	for _, p := range panes {
		if !keep[p.PaneID] {
			if pr, ok := c.PaneProcs(p.PaneID); ok {
				procs[p.PaneID] = pr
			}
		}
	}
	return ClassifyStray(tabs, panes, procs, keep, caller), nil
}

// TargetWorkspace is the workspace the office opens its agent tabs in.
func TargetWorkspace(c *herdr.Client, h *hive.Hive, ws string) string {
	got, _, err := officeWorkspace(c, h, ws)
	if err != nil {
		return ws
	}
	return got
}

// CloseStray closes the stray tabs; it never closes the last tab of a
// workspace (herdr would close the workspace with it). It returns how many
// it closed.
func CloseStray(c *herdr.Client, ws string, stray []StrayTab) int {
	left := 0
	if tabs, err := c.Tabs(ws); err == nil {
		left = len(tabs)
	}
	n := 0
	for _, t := range stray {
		if left > 0 && left <= 1 {
			break
		}
		if c.TabClose(t.TabID) == nil {
			n++
			left--
		}
	}
	return n
}

// BusyCount is how many stray tabs run something besides an idle shell.
func BusyCount(stray []StrayTab) int {
	n := 0
	for _, t := range stray {
		if len(t.Busy) > 0 {
			n++
		}
	}
	return n
}
