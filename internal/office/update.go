package office

// ApplyUpdate: after sb was updated, the office's idle agents start again
// (session resumed) with the new sb, so its sandbox, environment and
// engine folders apply now, not at some later restart.

import (
	"fmt"
	"maps"
	"os"
	"slices"
	"sort"
	"strings"
	"time"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
)

// UpdateReport says what ApplyUpdate did to each agent.
type UpdateReport struct {
	Restarted []string            // with the new sb, resumed
	Later     []string            // they restart as soon as they are free
	Held      map[string][]string // left alone, and what a restart would lose
	Failed    map[string]string   // name: why
}

func (r UpdateReport) String() string {
	s := fmt.Sprintf("%d restarted with the new sb %v", len(r.Restarted), r.Restarted)
	if len(r.Later) > 0 {
		s += fmt.Sprintf(", %d restart when they are free %v", len(r.Later), r.Later)
	}
	if len(r.Held) > 0 {
		var l []string
		for _, n := range slices.Sorted(maps.Keys(r.Held)) {
			l = append(l, n+" ("+strings.Join(r.Held[n], "; ")+")")
		}
		s += fmt.Sprintf(", %d left alone: %s", len(r.Held), strings.Join(l, ", "))
	}
	if len(r.Failed) > 0 {
		s += fmt.Sprintf(", %d failed: %v", len(r.Failed), r.Failed)
	}
	return s
}

// NeedsUpdate: name runs under a replaced sb.
func NeedsUpdate(h *hive.Hive, name string) bool { return SupervisorStale(h, name) != StaleNo }

// StaleAgent is one that runs a replaced sb.
type StaleAgent struct {
	Name     string
	Live     bool
	Pane     string
	Blockers []string // what a restart now would lose
	Later    bool     // it restarts when it is free
}

// StaleAgents lists them, with what holds each one.
func StaleAgents(c *herdr.Client, h *hive.Hive) ([]StaleAgent, error) {
	live, err := LiveAgents(c, h)
	if err != nil {
		return nil, err
	}
	later := WhenFreeList(h)
	names := h.Members()
	sort.Strings(names)
	var out []StaleAgent
	for _, n := range names {
		if !NeedsUpdate(h, n) {
			continue
		}
		s := StaleAgent{Name: n, Later: slices.Contains(later, n)}
		if a, ok := live[n]; ok {
			s.Live, s.Pane, s.Blockers = true, a.PaneID, RestartBlockers(c, h, n, a)
		}
		out = append(out, s)
	}
	return out, nil
}

// What ApplyUpdate does with an agent.
const (
	UpdateNow   = "now"
	UpdateLater = "later" // when it is free
	UpdateLeave = "leave"
)

// ApplyUpdate restarts the agents whose supervisor runs a replaced sb.
// choose (nil: the free ones now, the rest left) says what to do with each;
// UpdateNow restarts it whatever that loses.
func ApplyUpdate(c *herdr.Client, h *hive.Hive, choose func(StaleAgent) string) UpdateReport {
	rep := UpdateReport{Held: map[string][]string{}, Failed: map[string]string{}}
	stale, err := StaleAgents(c, h)
	if err != nil {
		rep.Failed["herdr"] = err.Error()
		return rep
	}
	for _, s := range stale {
		if !s.Live {
			// herdr does not list it (just started, not named yet, or its
			// CLI exited): one that reloads itself is asked to start again;
			// an older one is left for its next start.
			if SupervisorStale(h, s.Name) == StaleAuto && Recycle(h, s.Name) == nil {
				h.Log(map[string]any{"kind": "update-applied", "agent": s.Name})
				rep.Restarted = append(rep.Restarted, s.Name)
			}
			continue
		}
		do := UpdateNow
		if choose != nil {
			do = choose(s)
		} else if len(s.Blockers) > 0 {
			if do = UpdateLeave; s.Later {
				do = UpdateLater // as you asked before
			}
		}
		switch do {
		case UpdateLater:
			if err := WhenFree(h, s.Name, true); err != nil {
				rep.Failed[s.Name] = err.Error()
				continue
			}
			rep.Later = append(rep.Later, s.Name)
		case UpdateNow:
			if err := updateAgent(c, h, s.Name, s.Pane); err != nil {
				rep.Failed[s.Name] = err.Error()
				continue
			}
			_ = WhenFree(h, s.Name, false)
			rep.Restarted = append(rep.Restarted, s.Name)
		default:
			_ = WhenFree(h, s.Name, false)
			rep.Held[s.Name] = s.Blockers
		}
	}
	if len(rep.Later) > 0 {
		ScheduleWhenFree(h, HireBin)
	}
	return rep
}

// updateAgent starts a live agent again with the new sb. A supervisor that
// reloads itself is only asked to start its CLI again (same pane); an older
// one is closed and the agent started anew.
func updateAgent(c *herdr.Client, h *hive.Hive, name, pane string) error {
	var err error
	if SupervisorStale(h, name) == StaleManual {
		err = replaceSupervisor(c, h, name, pane)
	} else {
		err = Recycle(h, name)
	}
	if err == nil {
		h.Log(map[string]any{"kind": "update-applied", "agent": name})
	}
	return err
}

// replaceSupervisor closes an agent whose supervisor cannot reload itself
// and starts it again, resumed, under the new sb.
func replaceSupervisor(c *herdr.Client, h *hive.Hive, name, pane string) error {
	MarkStopped(h, name)
	if err := c.PaneClose(pane); err != nil {
		_ = os.Remove(StopPath(h, name))
		return err
	}
	for i := 0; i < 50; i++ {
		live, _ := LiveAgent(c, h, name)
		if live == nil && !SupervisorAlive(h, name) {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	_, err := Restart(c, h, name, 60*time.Second)
	return err
}
