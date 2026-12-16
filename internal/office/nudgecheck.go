package office

// A mail nudge is typed into an idle agent with agent.prompt: its text,
// then Enter. A CLI still loading (a large session resumed after a
// restart), or one showing a notice just then, takes the text and loses
// the Enter: the nudge sits unsent on the prompt line, the agent idle, its
// mail counted as announced. So each nudge is checked a few seconds later,
// by the agent's supervisor (which can read the screen): still idle with
// the nudge on its prompt line, it gets Enter again.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
)

// nudgeCheckAfter: how long after a nudge it is checked; nudgeEnters: how
// many times Enter is sent again before sb gives up on it.
const (
	nudgeCheckAfter = 6 * time.Second
	nudgeEnters     = 3
)

type nudgeCheck struct {
	At   time.Time `json:"at"`
	Pane string    `json:"pane"`
	N    int       `json:"n"`
}

func nudgeCheckPath(h *hive.Hive, name string) string {
	return filepath.Join(launchDir(h), name+".nudgecheck")
}

// expectNudge: a nudge was just typed into name's pane.
func expectNudge(h *hive.Hive, name, pane string) {
	_ = os.MkdirAll(launchDir(h), 0o755)
	_ = hive.WriteJSONAtomic(nudgeCheckPath(h, name), nudgeCheck{At: time.Now().UTC(), Pane: pane})
}

func readNudgeCheck(h *hive.Hive, name string) (nudgeCheck, bool) {
	var n nudgeCheck
	b, err := os.ReadFile(nudgeCheckPath(h, name))
	if err != nil || json.Unmarshal(b, &n) != nil {
		return n, false
	}
	return n, true
}

// NudgeCheckDue: a nudge typed into name waits to be checked.
func NudgeCheckDue(h *hive.Hive, name string, now time.Time) bool {
	n, ok := readNudgeCheck(h, name)
	return ok && now.Sub(n.At) >= nudgeCheckAfter
}

// CheckNudge looks at name's last nudge: gone in (the agent works, or its
// prompt line no longer holds it), it is forgotten; still on an idle
// agent's prompt line, Enter goes again, up to nudgeEnters times.
func CheckNudge(c *herdr.Client, h *hive.Hive, name string) {
	n, ok := readNudgeCheck(h, name)
	if !ok {
		return
	}
	done := func() { _ = os.Remove(nudgeCheckPath(h, name)) }
	a, err := LiveAgent(c, h, name)
	if err != nil {
		return // cannot tell: the next poll looks again
	}
	if a == nil || a.PaneID != n.Pane || a.Status != "idle" && a.Status != "done" {
		done()
		return
	}
	text, err := c.PaneRead(n.Pane, "visible", "ansi", 60)
	if err != nil {
		done()
		return
	}
	if !hive.IsNudge(PromptDraft(text)) {
		done()
		return
	}
	if n.N >= nudgeEnters {
		h.Log(map[string]any{"kind": "nudge-stuck", "agent": name})
		done()
		return
	}
	if err := c.Call("pane.send_keys", map[string]any{"pane_id": n.Pane, "keys": []string{"enter"}}, nil); err != nil {
		return
	}
	n.N++
	n.At = time.Now().UTC()
	_ = hive.WriteJSONAtomic(nudgeCheckPath(h, name), n)
	h.Log(map[string]any{"kind": "nudge-enter", "agent": name, "n": n.N})
}
