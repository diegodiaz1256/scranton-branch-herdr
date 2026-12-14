package hive

// Pause and tool gates, the original app's control.ts (pause, gateTool)
// and its floor-wide "auto-delivery" switch. Kept in hive/control/, which
// no agent can write, and separate from the human's halt (control.go) and
// the cost breaker's halt: none of them clears another.
//
//   - control/office.paused: the whole office is paused. Nothing starts a
//     turn by itself (mail nudges, stall pings, schedules, temps); running
//     turns end on their own, sessions stay, and what the human types is
//     still delivered.
//   - control/<name>.paused: one agent is paused: every tool call it makes
//     is refused, and no mail wakes it, until it is resumed.
//   - control/<name>.gates.json: tools the human gated for an agent.

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// "office" is a valid agent name: the office's own file has a name no
// agent file can have.
func (h *Hive) officePausePath() string { return filepath.Join(h.controlDir(), "@office.paused") }

func (h *Hive) agentPausePath(name string) string {
	return filepath.Join(h.controlDir(), name+".paused")
}

func (h *Hive) gatesPath(name string) string {
	return filepath.Join(h.controlDir(), name+".gates.json")
}

func exists(p string) bool { _, err := os.Lstat(p); return err == nil }

// OfficePaused: the human paused the whole office.
func (h *Hive) OfficePaused() bool { return exists(h.officePausePath()) }

// SetOfficePaused pauses or resumes the office; false: it already was.
func (h *Hive) SetOfficePaused(on bool) (bool, error) {
	return h.setStamp(h.officePausePath(), on)
}

// AgentPaused: the human paused this agent.
func (h *Hive) AgentPaused(name string) bool {
	return NameRe.MatchString(name) && exists(h.agentPausePath(name))
}

// SetAgentPaused pauses or resumes one agent; false: it already was.
func (h *Hive) SetAgentPaused(name string, on bool) (bool, error) {
	if !NameRe.MatchString(name) {
		return false, fmt.Errorf("bad agent name %q", name)
	}
	return h.setStamp(h.agentPausePath(name), on)
}

func (h *Hive) setStamp(p string, on bool) (bool, error) {
	if exists(p) == on {
		return false, nil
	}
	if !on {
		return true, os.Remove(p)
	}
	return true, WriteNoFollow(h.Root, p, []byte(time.Now().UTC().Format(time.RFC3339)+"\n"), 0o644)
}

// AutoPaused: nothing automatic may start a turn of this agent now.
func (h *Hive) AutoPaused(name string) bool { return h.OfficePaused() || h.AgentPaused(name) }

var toolNameRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.:-]{0,127}$`)

// Gates lists the tools gated for an agent, sorted.
func (h *Hive) Gates(name string) []string {
	if !NameRe.MatchString(name) {
		return nil
	}
	var g []string
	if b, err := ReadNoFollow(h.Root, h.gatesPath(name)); err == nil {
		_ = json.Unmarshal(b, &g)
	}
	sort.Strings(g)
	return g
}

// GateTool gates or frees one tool for an agent.
func (h *Hive) GateTool(name, tool string, on bool) error {
	if !NameRe.MatchString(name) {
		return fmt.Errorf("bad agent name %q", name)
	}
	if !toolNameRe.MatchString(tool) {
		return errors.New("a tool name is letters, digits and _ . : - (Bash, WebFetch, mcp__github__create_issue)")
	}
	defer h.lock("gates-" + name)()
	var out []string
	for _, t := range h.Gates(name) {
		if !strings.EqualFold(t, tool) {
			out = append(out, t)
		}
	}
	if on {
		out = append(out, tool)
	}
	if len(out) == 0 {
		err := os.Remove(h.gatesPath(name))
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	return h.writeJSON(h.gatesPath(name), out)
}

// ToolBlock is why the human's controls refuse this tool call, or "".
func (h *Hive) ToolBlock(name, tool string) string {
	if h.AgentPaused(name) {
		return "Paused by the human: no tool runs until you are resumed. End your turn now and wait."
	}
	for _, t := range h.Gates(name) {
		if strings.EqualFold(t, tool) {
			return "The tool " + tool + " is gated by the human. Do without it, or say in your reply that you need it; do not work around it."
		}
	}
	return ""
}

// ClearControls forgets the pause and the gates of an agent that left.
func (h *Hive) ClearControls(name string) {
	if NameRe.MatchString(name) {
		_ = os.Remove(h.agentPausePath(name))
		_ = os.Remove(h.gatesPath(name))
	}
}
