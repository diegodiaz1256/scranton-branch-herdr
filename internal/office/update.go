package office

// ApplyUpdate: after sb was updated, the office's idle agents start again
// (session resumed) with the new sb, so its sandbox, environment and
// engine folders apply now, not at some later restart.

import (
	"fmt"
	"os"
	"sort"
	"time"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
)

// UpdateReport says what ApplyUpdate did to each agent.
type UpdateReport struct {
	Restarted []string          // with the new sb, resumed
	Busy      []string          // mid-turn: left alone, they update at their next start
	Failed    map[string]string // name: why
}

func (r UpdateReport) String() string {
	s := fmt.Sprintf("%d restarted with the new sb %v", len(r.Restarted), r.Restarted)
	if len(r.Busy) > 0 {
		s += fmt.Sprintf(", %d busy (they update at their next start: %v)", len(r.Busy), r.Busy)
	}
	if len(r.Failed) > 0 {
		s += fmt.Sprintf(", %d failed: %v", len(r.Failed), r.Failed)
	}
	return s
}

// NeedsUpdate: name runs under a replaced sb.
func NeedsUpdate(h *hive.Hive, name string) bool { return SupervisorStale(h, name) != StaleNo }

// ApplyUpdate restarts every idle agent whose supervisor runs a replaced
// sb. A supervisor that reloads itself is only asked to start its CLI
// again (same pane); an older one is closed and the agent started anew.
func ApplyUpdate(c *herdr.Client, h *hive.Hive) UpdateReport {
	rep := UpdateReport{Failed: map[string]string{}}
	names := h.Members()
	sort.Strings(names)
	for _, n := range names {
		stale := SupervisorStale(h, n)
		if stale == StaleNo {
			continue
		}
		a, err := LiveAgent(c, h, n)
		if err != nil {
			rep.Failed[n] = err.Error()
			continue
		}
		if a == nil {
			// herdr does not list it (just started, not named yet, or its
			// CLI exited): one that reloads itself is asked to start again;
			// an older one is left for its next start.
			if stale == StaleAuto && Recycle(h, n) == nil {
				h.Log(map[string]any{"kind": "update-applied", "agent": n})
				rep.Restarted = append(rep.Restarted, n)
			}
			continue
		}
		if a.Status != "idle" && a.Status != "done" {
			rep.Busy = append(rep.Busy, n)
			continue
		}
		if stale == StaleAuto {
			if err := Recycle(h, n); err != nil {
				rep.Failed[n] = err.Error()
				continue
			}
		} else if err := replaceSupervisor(c, h, n, a.PaneID); err != nil {
			rep.Failed[n] = err.Error()
			continue
		}
		h.Log(map[string]any{"kind": "update-applied", "agent": n})
		rep.Restarted = append(rep.Restarted, n)
	}
	return rep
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
