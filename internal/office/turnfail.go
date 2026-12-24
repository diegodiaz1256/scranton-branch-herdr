package office

// A turn that ends in an API error (StopFailure) never read the mail its
// nudge announced: the router announces it again, after a backoff (30s,
// doubling to 10m) so an API that stays down is not hammered. The agent's
// supervisor polls (DraftPoll) and routes when the wait is over; a turn
// that ends well clears the record.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"scranton-branch-herdr/internal/hive"
)

type turnFail struct {
	N       int       `json:"n"`
	At      time.Time `json:"at"`
	Restart bool      `json:"restart,omitempty"` // a (re)start, not a failure: a short wait
}

// restartWait: after a (re)start the mail is announced again once the CLI
// has settled, not into its startup.
const restartWait = 8 * time.Second

func turnFailPath(h *hive.Hive, name string) string {
	return filepath.Join(h.Root, ".wake", name+".fail.json")
}

func readTurnFail(h *hive.Hive, name string) (turnFail, bool) {
	var f turnFail
	b, err := os.ReadFile(turnFailPath(h, name))
	if err != nil || json.Unmarshal(b, &f) != nil || f.N <= 0 && !f.Restart {
		return turnFail{}, false
	}
	return f, true
}

// TurnEnded records how name's turn ended (hook.TurnEnd).
func TurnEnded(h *hive.Hive, name string, failed bool) {
	if !hive.NameRe.MatchString(name) {
		return
	}
	if !failed {
		ClearTurnFail(h, name)
		return
	}
	f, _ := readTurnFail(h, name)
	f.Restart = false
	f.N++
	f.At = time.Now().UTC()
	_ = os.MkdirAll(filepath.Dir(turnFailPath(h, name)), 0o755)
	_ = hive.WriteJSONAtomic(turnFailPath(h, name), f)
	h.ForgetNudged(name)
	h.Log(map[string]any{"kind": "turn-failed", "agent": name, "n": f.N, "retry_in": nudgeWait(f.N).String()})
}

// Restarted: name's CLI (re)starts; a nudge it was given before went
// nowhere, so its unread mail is announced again after restartWait.
func Restarted(h *hive.Hive, name string) {
	if !hive.NameRe.MatchString(name) {
		return
	}
	_ = os.MkdirAll(filepath.Dir(turnFailPath(h, name)), 0o755)
	_ = hive.WriteJSONAtomic(turnFailPath(h, name), turnFail{At: time.Now().UTC(), Restart: true})
	h.ForgetNudged(name)
}

// ClearTurnFail forgets name's failed turns.
func ClearTurnFail(h *hive.Hive, name string) { _ = os.Remove(turnFailPath(h, name)) }

func nudgeWait(n int) time.Duration {
	d := 30 * time.Second
	for i := 1; i < n && d < 10*time.Minute; i++ {
		d *= 2
	}
	if d > 10*time.Minute {
		d = 10 * time.Minute
	}
	return d
}

// NudgeBackoff is how long name's mail waits before it is announced again
// after a failed turn; 0 when it may be now.
func NudgeBackoff(h *hive.Hive, name string, now time.Time) time.Duration {
	f, ok := readTurnFail(h, name)
	if !ok {
		return 0
	}
	wait := nudgeWait(f.N)
	if f.Restart {
		wait = restartWait
	}
	if left := f.At.Add(wait).Sub(now); left > 0 {
		return left
	}
	return 0
}

// startWait: how long after a (re)start sb waits for a prompt to be drawn
// before it types; past it the screen is taken as one it cannot read.
const startWait = 2 * time.Minute

// Starting: name's CLI was (re)started a moment ago and ended no turn since,
// so text may be typed only once its prompt is drawn. Only the engines whose
// prompt line sb knows.
func Starting(h *hive.Hive, name string, now time.Time) bool {
	f, ok := readTurnFail(h, name)
	if !ok || !f.Restart || now.Sub(f.At) > startWait {
		return false
	}
	r, err := h.Role(name)
	return err == nil && HookKinds[r.Kind]
}

// NudgeRetryDue: a failed turn's wait is over and mail waits to be
// announced again.
func NudgeRetryDue(h *hive.Hive, name string, now time.Time) bool {
	if _, ok := readTurnFail(h, name); !ok || NudgeBackoff(h, name, now) > 0 {
		return false
	}
	return len(h.Unseen(name, "nudged", h.Pending(name))) > 0
}
