package office

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
)

// Fire stops a hive agent and archives its folder: its herdr pane is
// closed (that ends the CLI), and agents/<name> moves to
// archive/<name>-<stamp>, so it leaves the roster but its mail, memory.md
// and config stay readable. A later hire of the same name starts clean.
// Returns the archive path.
func Fire(c *herdr.Client, h *hive.Hive, name string) (string, error) {
	if !hive.NameRe.MatchString(name) {
		return "", fmt.Errorf("agent name %q must match [a-z][a-z0-9_-]{0,31}", name)
	}
	if _, err := h.Role(name); err != nil {
		return "", NotHere(c, h, name)
	}
	MarkStopped(h, name) // its supervisor must not start it again
	if a, _ := LiveAgent(c, h, name); a != nil && a.PaneID != "" {
		if err := c.PaneClose(a.PaneID); err != nil {
			return "", fmt.Errorf("closing %s's pane: %w", name, err)
		}
	}
	dir := filepath.Join(h.Root, "archive")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	stamp := strings.NewReplacer(":", "-", ".", "-").Replace(time.Now().UTC().Format("2006-01-02T15:04:05.000Z"))
	dst := filepath.Join(dir, name+"-"+stamp)
	if err := os.Rename(h.AgentDir(name), dst); err != nil {
		return "", err
	}
	if sp, err := LoadSpec(h, name); err == nil && sp.Pane != "" {
		if p := deadPane(c, name, sp.Pane); p != "" {
			_ = c.PaneClose(p) // a supervisor between two starts
		}
	}
	_ = os.Remove(SpecPath(h, name))
	// Its gateway capability and its connector copy die with it.
	RevokeAgentToken(h, name)
	_ = os.Remove(AgentConnectorsPath(h, name))
	for _, kind := range []string{"nudged", "notified"} {
		_ = os.Remove(h.SeenPath(name, kind))
	}
	ForgetTemp(h, name) // its temp record, pause and gates
	h.Log(map[string]any{"kind": "fire", "agent": name, "archive": dst})
	return dst, nil
}

// StopAll closes the pane of every live hive agent. Folders, mail and
// memory stay: hire or start the orchestrator again to resume.
func StopAll(c *herdr.Client, h *hive.Hive) ([]string, error) {
	agents, err := c.Agents()
	if err != nil {
		return nil, err
	}
	members := map[string]bool{}
	for _, n := range h.Members() {
		members[n] = true
	}
	var stopped []string
	for _, a := range agents {
		if l, ok := Local(h, a); ok && members[l.Name] && a.PaneID != "" {
			MarkStopped(h, l.Name)
			if c.PaneClose(a.PaneID) == nil {
				stopped = append(stopped, l.Name)
			}
		}
	}
	h.Log(map[string]any{"kind": "stop-all", "agents": stopped})
	return stopped, nil
}

// NotHere says that this office has no such agent, and which one has: a
// shell outside herdr talks to the office opened last.
func NotHere(c *herdr.Client, h *hive.Hive, name string) error {
	s := Session(c)
	for _, of := range hive.ListOffices(s) {
		n := of.Name
		if o := (&hive.Hive{Root: hive.OfficeRoot(s, n)}); o.Root != h.Root {
			if _, err := o.Role(name); err == nil {
				return fmt.Errorf("%s is not an agent of office %s, it is in %s: run this in its workspace, or with SB_OFFICE=%s", name, h.Name(), n, n)
			}
		}
	}
	return fmt.Errorf("%s is not an agent of office %s", name, h.Name())
}
