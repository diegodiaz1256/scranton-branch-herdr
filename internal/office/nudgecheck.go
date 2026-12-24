package office

// A mail nudge is typed into an idle agent with agent.prompt: its text,
// then Enter. A CLI still loading (a large session resumed after a
// restart), or one showing a notice just then, takes the text and loses
// the Enter: the nudge sits unsent on the prompt line, the agent idle, its
// mail counted as announced. So each nudge is checked a few seconds later,
// by the agent's supervisor (which can read the screen): still idle with
// the nudge on its prompt line, it gets Enter again. A CLI that resumes
// reports "unknown" for some seconds and may draw the text late, so the
// check goes on until the nudge is seen to have gone in.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
)

// nudgeCheckAfter: how long after a nudge it is checked; nudgeEnters: how
// many times Enter is sent again before sb gives up on it (LineHeld still
// sends one when more mail comes); nudgeSettle: an empty prompt line this
// long after the nudge means it went in; nudgeForget: a CLI whose state or
// prompt line cannot be made out is not looked at for ever.
const (
	nudgeCheckAfter = 6 * time.Second
	nudgeEnters     = 3
	nudgeSettle     = 30 * time.Second
	nudgeForget     = 10 * time.Minute
)

type nudgeCheck struct {
	At   time.Time `json:"at"`    // typed, or Enter sent again
	From time.Time `json:"since"` // typed
	Pane string    `json:"pane"`
	N    int       `json:"n"`
}

func nudgeCheckPath(h *hive.Hive, name string) string {
	return filepath.Join(launchDir(h), name+".nudgecheck")
}

// expectNudge: a nudge was just typed into name's pane.
func expectNudge(h *hive.Hive, name, pane string) {
	_ = os.MkdirAll(launchDir(h), 0o755)
	now := time.Now().UTC()
	_ = hive.WriteJSONAtomic(nudgeCheckPath(h, name), nudgeCheck{At: now, From: now, Pane: pane})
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

// CheckNudge looks at name's last nudge. It is forgotten once the agent
// works or its pane changed, and once an idle agent's prompt line stays
// without it; still on that line, Enter goes again, up to nudgeEnters times.
// While the agent cannot be made out (its CLI starts, no prompt is drawn,
// a dialog is open), the next poll looks again.
func CheckNudge(c *herdr.Client, h *hive.Hive, name string, now time.Time) {
	n, ok := readNudgeCheck(h, name)
	if !ok {
		return
	}
	done := func() { _ = os.Remove(nudgeCheckPath(h, name)) }
	if n.From.IsZero() {
		n.From = n.At // written by an sb before this one
	}
	age := now.Sub(n.From)
	a, err := LiveAgent(c, h, name)
	switch {
	case a != nil && (a.PaneID != n.Pane || a.Status == "working"), h.LastTurn(name).Ended.After(n.From):
		done() // it went in
		return
	case age > nudgeForget:
		done()
		return
	case err != nil || a == nil || a.Status != "idle" && a.Status != "done" || InDialog(h, name):
		return
	}
	text, err := c.PaneRead(n.Pane, "visible", "ansi", 60)
	if err != nil {
		return
	}
	switch d, drawn := promptLine(text); {
	case hive.IsNudge(d):
	case d != "": // the human's words
		done()
		return
	default:
		if drawn && age >= nudgeSettle {
			done()
		}
		return
	}
	if n.N >= nudgeEnters {
		h.Log(map[string]any{"kind": "nudge-stuck", "agent": name})
		done()
		return
	}
	if !sendEnter(c, h, name, n.Pane, n.N+1) {
		return
	}
	n.N++
	n.At = now.UTC()
	_ = hive.WriteJSONAtomic(nudgeCheckPath(h, name), n)
}

// sendEnter submits sb's own nudge, left on name's prompt line.
func sendEnter(c *herdr.Client, h *hive.Hive, name, pane string, n int) bool {
	if err := c.Call("pane.send_keys", map[string]any{"pane_id": pane, "keys": []string{"enter"}}, nil); err != nil {
		return false
	}
	h.Log(map[string]any{"kind": "nudge-enter", "agent": name, "n": n})
	return true
}
