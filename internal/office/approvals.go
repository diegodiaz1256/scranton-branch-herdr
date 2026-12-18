package office

// The human answers a worker's permission request from the dashboard
// (Hires view, Approvals) instead of the orchestrator's dialog: the same
// answer file (control/asks/<id>.answer) the human_permission tool writes,
// so the waiting hook decides the same way. And a crash-looping agent's
// supervisor leaves a mark the dashboard and the sidebar show.

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
)

// ErrAskOver: the request is answered already, or its agent stopped waiting.
var ErrAskOver = errors.New("that request is over (answered, or the agent stopped waiting)")

// AnswerAsk files the human's answer to a waiting permission request.
// always applies the "always allow" rules Claude Code suggested (session
// only), when there are any; note goes to the agent with a deny.
func AnswerAsk(h *hive.Hive, id string, allow, always bool, note string) (PermAskReq, error) {
	return AnswerAskVia(h, id, allow, always, note, ViaDashboard)
}

// AnswerAskVia is AnswerAsk from somewhere else (via: the log's "where").
// Only the first answer to a request counts: later ones are ErrAskOver.
func AnswerAskVia(h *hive.Hive, id string, allow, always bool, note, via string) (PermAskReq, error) {
	for _, r := range WaitingAsks(h) {
		if r.ID != id {
			continue
		}
		a := askAnswer{Allow: allow, Always: allow && always && len(r.Rules) > 0, Note: CleanText(note, 1000), Via: hive.Clean(via, 40)}
		if err := fileAnswer(h, r.ID, a); errors.Is(err, ErrAnswered) {
			return r, ErrAskOver
		} else if err != nil {
			return r, err
		}
		h.Log(map[string]any{"kind": "permission-answered-human", "agent": r.Agent, "tool": r.Tool, "id": r.ID, "allow": a.Allow, "always": a.Always, "via": a.Via})
		return r, nil
	}
	return PermAskReq{}, ErrAskOver
}

// AsksBy counts the waiting requests per agent.
func AsksBy(asks []PermAskReq) map[string]int {
	out := map[string]int{}
	for _, r := range asks {
		out[r.Agent]++
	}
	return out
}

// Summary is one line for a list: "Bash: go test ./..." (the first input
// that says what the call does).
func (r PermAskReq) Summary(max int) string {
	for _, k := range []string{"command", "file_path", "url", "pattern", "description", "plan"} {
		if s, ok := r.Input[k].(string); ok && s != "" {
			return hive.Clean(r.Tool+": "+strings.ReplaceAll(s, "\n", " "), max)
		}
	}
	return hive.Clean(r.Tool, max)
}

// notifyAsk is the toast for a new request.
func notifyAsk(c *herdr.Client, h *hive.Hive, r PermAskReq) {
	if c == nil {
		return
	}
	_ = c.Call("notification.show", map[string]any{
		"title": "Approval: " + AvatarOf(h, r.Agent).Prefix() + hive.Clean(r.Agent, 32) + " asks",
		"body":  r.Summary(120) + " · Office: manage, Hires (6): l allow · d deny, or in its pane", "sound": "request"}, nil)
}

// CrashPath is the mark a supervisor leaves while its CLI keeps crashing
// and it waits for the human (launch/<name>.crashed).
func CrashPath(h *hive.Hive, name string) string {
	return filepath.Join(launchDir(h), name+".crashed")
}

// CrashInfo is what the mark says.
type CrashInfo struct {
	Exits int       `json:"exits"`
	At    time.Time `json:"at"`
	Pid   int       `json:"pid"` // the supervisor that waits
}

// MarkCrashed records that name's CLI exited exits times in a row; the
// supervisor clears it (ClearCrashed) when it starts the CLI again.
func MarkCrashed(h *hive.Hive, name string, exits int) {
	if !hive.NameRe.MatchString(name) {
		return
	}
	_ = os.MkdirAll(launchDir(h), 0o755)
	_ = hive.WriteJSONAtomic(CrashPath(h, name), CrashInfo{Exits: exits, At: time.Now().UTC(), Pid: os.Getpid()})
	h.Log(map[string]any{"kind": "crash-loop", "agent": name, "exits": exits})
}

// ClearCrashed removes the mark.
func ClearCrashed(h *hive.Hive, name string) {
	if hive.NameRe.MatchString(name) {
		_ = os.Remove(CrashPath(h, name))
	}
}

// Crashed: name's supervisor waits after a crash loop. A mark whose
// supervisor is gone is stale and removed.
func Crashed(h *hive.Hive, name string) (CrashInfo, bool) {
	var ci CrashInfo
	if !hive.NameRe.MatchString(name) {
		return ci, false
	}
	b, err := os.ReadFile(CrashPath(h, name))
	if err != nil || json.Unmarshal(b, &ci) != nil {
		return ci, false
	}
	if ci.Pid <= 0 || syscall.Kill(ci.Pid, 0) == syscall.ESRCH {
		_ = os.Remove(CrashPath(h, name))
		return ci, false
	}
	return ci, true
}

// NotifyCrashed is the toast for a crash loop.
func NotifyCrashed(c *herdr.Client, h *hive.Hive, name string, exits int, window time.Duration) {
	if c == nil {
		return
	}
	_ = c.Call("notification.show", map[string]any{
		"title": AvatarOf(h, name).Prefix() + hive.Clean(name, 32) + " keeps crashing",
		"body":  "exited " + strconv.Itoa(exits) + " times in " + window.String() + ": it waits. Enter in its pane, r in Office: manage or sb restart " + name + " starts it again.", "sound": "request"}, nil)
}
