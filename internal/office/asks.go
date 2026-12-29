package office

// Permission prompts of the workers, in the human's queue.
//
// A worker's Claude is about to ask: its PermissionRequest hook files the
// request (control/asks/, which no agent can write) and waits, while the
// CLI shows its own dialog in the worker's pane. The human answers either
// there or from their queue: the dashboard's approvals (Hires view), the
// toast, sb jump, the phone. The first answer wins and closes the other:
// an answer from the queue is the hook's decision (the CLI closes its
// dialog); one in the pane ends the hook, and the request leaves the queue.
// The orchestrator is not in the way: its turn never waits on a worker's
// question. With approvals = orchestrator (sb config set approvals) it also
// gets a mail and opens a dialog of sb's own in its session (MCP
// elicitation, the human_permission tool), withdrawn when the request is
// answered elsewhere. Each answer is logged with where it came from.

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/mcp"
)

// PermAskReq is one waiting request.
type PermAskReq struct {
	ID    string         `json:"id"`
	Agent string         `json:"agent"`
	Tool  string         `json:"tool"`
	Input map[string]any `json:"input"`
	Cwd   string         `json:"cwd,omitempty"`
	Rules []any          `json:"rules,omitempty"` // what "always" would allow
	Sub   string         `json:"sub,omitempty"`   // the subagent that asks (Claude's agent_id), "" the agent itself
	Pid   int            `json:"pid"`             // the hook that waits
	At    time.Time      `json:"at"`
}

// askAnswer is the human's. Pane: give it back to the worker's own pane.
// Via: where it was given (dashboard, orchestrator dialog, …).
type askAnswer struct {
	Allow  bool      `json:"allow"`
	Always bool      `json:"always,omitempty"`
	Note   string    `json:"note,omitempty"`
	Pane   bool      `json:"pane,omitempty"`
	Via    string    `json:"via,omitempty"`
	By     string    `json:"by,omitempty"`
	At     time.Time `json:"at,omitempty"`
}

// Where an answer was given (askAnswer.Via, the log).
const (
	ViaDashboard = "dashboard"
	ViaDialog    = "orchestrator dialog"
	ViaPane      = "its own pane"
)

// Approvals modes (hive.Office.Approvals).
const (
	ApprovalsHuman        = "human"
	ApprovalsOrchestrator = "orchestrator"
)

// ApprovalsMode is where the office sends workers' permission prompts.
func ApprovalsMode(h *hive.Hive) string {
	if h.Office().Approvals == ApprovalsOrchestrator {
		return ApprovalsOrchestrator
	}
	return ApprovalsHuman
}

// ErrAnswered: someone answered the request first.
var ErrAnswered = errors.New("already answered")

// fileAnswer files the one answer of a request: the first one wins (a
// second, from anywhere, is ErrAnswered), and the file is whole when the
// hook sees it (written aside, then linked in).
func fileAnswer(h *hive.Hive, id string, a askAnswer) error {
	if a.At.IsZero() {
		a.At = time.Now().UTC()
	}
	if a.By == "" {
		a.By = askWho()
	}
	b, err := json.Marshal(a)
	if err != nil {
		return err
	}
	dst := askPath(h, id, ".answer")
	tmp := dst + "." + strconv.Itoa(os.Getpid()) + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	defer os.Remove(tmp)
	if err := os.Link(tmp, dst); err != nil {
		if os.IsExist(err) {
			return ErrAnswered
		}
		return err
	}
	return nil
}

// askAnswerOf reads a filed answer.
func askAnswerOf(h *hive.Hive, id string) (askAnswer, bool) {
	var a askAnswer
	b, err := os.ReadFile(askPath(h, id, ".answer"))
	return a, err == nil && json.Unmarshal(b, &a) == nil
}

// askWho: the human at this machine (their login name), for the log.
func askWho() string {
	for _, k := range []string{"USER", "LOGNAME", "USERNAME"} {
		if v := os.Getenv(k); v != "" {
			return hive.Clean(v, 64)
		}
	}
	return "human"
}

var askEvery = 400 * time.Millisecond // how often the hook looks

// askMax is how long a hook waits at most: a little under the day its CLI
// gives it (sandbox.ClaudeSettings), so none is left behind for ever.
var askMax = 23 * time.Hour

// askParent is the hook's parent process. Claude runs a hook through a
// shell: ending that shell can leave the hook itself running, with a new
// parent.
var askParent = os.Getppid

func asksDir(h *hive.Hive) string { return filepath.Join(h.Root, "control", "asks") }

func askPath(h *hive.Hive, id, ext string) string { return filepath.Join(asksDir(h), id+ext) }

// WaitingAsks are the requests whose worker still waits, oldest first.
func WaitingAsks(h *hive.Hive) []PermAskReq {
	fs, _ := filepath.Glob(filepath.Join(asksDir(h), "*.json"))
	var out []PermAskReq
	for _, f := range fs {
		var r PermAskReq
		b, err := os.ReadFile(f)
		if err != nil || json.Unmarshal(b, &r) != nil || r.ID+".json" != filepath.Base(f) {
			continue
		}
		if syscall.Kill(r.Pid, 0) == syscall.ESRCH { // answered in its pane, or stopped
			_, answered := askAnswerOf(h, r.ID)
			if os.Remove(f) == nil && !answered { // (one reader logs it)
				h.Log(map[string]any{"kind": "permission-over", "agent": r.Agent, "tool": r.Tool, "id": r.ID, "reason": "its hook ended without an answer"})
			}
			_ = os.Remove(askPath(h, r.ID, ".answer"))
			continue
		}
		if _, err := os.Stat(askPath(h, r.ID, ".answer")); err == nil {
			continue
		}
		// Its hook took the answer and removed both files since the read: over.
		if _, err := os.Lstat(f); err != nil {
			continue
		}
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].At.Before(out[j].At) })
	return out
}

// InDialog: a question for the human is open in name's session. Nothing is
// typed there meanwhile: an Enter of ours would answer it.
func InDialog(h *hive.Hive, name string) bool {
	if name == h.Office().Orchestrator {
		fs, _ := filepath.Glob(filepath.Join(asksDir(h), "*.open"))
		for _, f := range fs {
			b, _ := os.ReadFile(f)
			if pid, err := strconv.Atoi(strings.TrimSpace(string(b))); err != nil || syscall.Kill(pid, 0) == syscall.ESRCH {
				_ = os.Remove(f)
				continue
			}
			return true
		}
		return false
	}
	return slices.ContainsFunc(WaitingAsks(h), func(r PermAskReq) bool { return r.Agent == name })
}

// settle ends a request the worker no longer waits on: answered in its own
// pane. Its hook, if it still runs, sees that and exits.
func settle(h *hive.Hive, r PermAskReq, seen string) bool {
	if fileAnswer(h, r.ID, askAnswer{Pane: true, Via: ViaPane}) != nil {
		return false
	}
	h.Log(map[string]any{"kind": "permission-answered", "agent": r.Agent, "tool": r.Tool, "id": r.ID, "via": ViaPane, "seen": seen})
	return true
}

// AsksSettled drops agent's requests that a later hook event of its proves
// over; the CLI may leave the waiting hook running after the human answered
// in the pane. It returns how many it dropped.
//   - the tool call ran (or failed): that request, and only that one;
//   - the turn ended: the agent's own (a background subagent may still ask);
//   - a prompt went in, the session started, or the CLI says it sits idle at
//     its prompt: no dialog is open there, so all of them.
func AsksSettled(h *hive.Hive, agent, event string, p map[string]any) int {
	sub, _ := p["agent_id"].(string)
	var over func(PermAskReq) bool
	one := false
	switch event {
	case "PostToolUse", "PostToolUseFailure":
		tool, _ := p["tool_name"].(string)
		in, _ := json.Marshal(p["tool_input"])
		one = true // the same call asked twice: the oldest ran
		over = func(r PermAskReq) bool {
			b, _ := json.Marshal(r.Input)
			return r.Tool == tool && r.Sub == sub && string(b) == string(in)
		}
	case "Stop", "StopFailure":
		over = func(r PermAskReq) bool { return r.Sub == "" }
	case "SessionStart":
		if p["source"] == "compact" { // mid-turn
			return 0
		}
		over = func(PermAskReq) bool { return true }
	case "Notification":
		if p["notification_type"] != "idle_prompt" {
			return 0
		}
		over = func(PermAskReq) bool { return true }
	case "UserPromptSubmit":
		over = func(PermAskReq) bool { return true }
	default:
		return 0
	}
	n := 0
	for _, r := range WaitingAsks(h) {
		if r.Agent == agent && over(r) && settle(h, r, event) {
			n++
			if one {
				break
			}
		}
	}
	return n
}

// godCanAsk: is the orchestrator there to ask?
func godCanAsk(c *herdr.Client, h *hive.Hive, agent string) bool {
	god := h.Office().Orchestrator
	if god == "" || god == agent || h.OfficePaused() || h.AgentPaused(god) || Halted(h, god) || HumanHalted(h, god) {
		return false
	}
	r, err := h.Role(god)
	if err != nil || r.Kind != "claude" && r.Kind != "" {
		return false
	}
	a, err := LiveAgent(c, h, god)
	return err == nil && a != nil
}

// AskPermission is a worker's PermissionRequest hook: the decision for
// Claude Code, or nil to leave the prompt in the worker's pane.
func AskPermission(c *herdr.Client, h *hive.Hive, agent string, p map[string]any, stop <-chan os.Signal) map[string]any {
	god := h.Office().Orchestrator
	if agent == god || !hive.NameRe.MatchString(agent) {
		return nil // the human answers the orchestrator in its pane
	}
	viaGod := ApprovalsMode(h) == ApprovalsOrchestrator && godCanAsk(c, h, agent)
	tool, _ := p["tool_name"].(string)
	input, _ := p["tool_input"].(map[string]any)
	cwd, _ := p["cwd"].(string)
	sub, _ := p["agent_id"].(string)
	if tool == "" {
		return nil
	}
	if tool == "AskUserQuestion" { // not a permission: its boss is who it asks
		if god == "" {
			return nil
		}
		return map[string]any{"behavior": "deny", "message": "The human does not watch this pane. Ask " + god + " instead: hive_send(to=\"" + god + "\", act=\"query\") with the question and its options, then end your turn. The answer wakes you."}
	}
	var id [6]byte
	_, _ = rand.Read(id[:])
	r := PermAskReq{ID: "perm-" + hex.EncodeToString(id[:]), Agent: agent, Tool: tool, Input: input, Cwd: cwd, Rules: allowRules(p["permission_suggestions"]), Sub: sub, Pid: os.Getpid(), At: time.Now()}
	parent := askParent()
	if os.MkdirAll(asksDir(h), 0o700) != nil || hive.WriteJSONAtomic(askPath(h, r.ID, ".json"), r) != nil {
		return nil
	}
	defer os.Remove(askPath(h, r.ID, ".answer"))
	defer os.Remove(askPath(h, r.ID, ".json"))
	h.Log(map[string]any{"kind": "permission-asked", "agent": agent, "tool": tool, "id": r.ID, "to": map[bool]string{true: ApprovalsOrchestrator, false: ApprovalsHuman}[viaGod]})
	notifyAsk(c, h, r) // the human's queue: the dashboard, sb jump, the phone
	if viaGod {
		// No word of the worker's goes in: the dialog shows the call, and
		// only the human reads it there.
		mail := h.Send(map[string]any{"to": god, "act": "request", "subject": "[permission] " + r.ID + ": " + agent + " waits for the human", "requires_reply": false,
			"body": "Call human_permission(id=\"" + r.ID + "\") now. It asks the human in a dialog here; they decide, not you. Then go on."}, "system", nil)
		defer func() { h.MarkDone(god, []string{mail.ID}) }() // over: nothing to answer
		_, _ = RouteAndWake(c, h)
	}
	for {
		select {
		case <-stop: // answered in its own pane: the CLI ended the hook
			// Taken by nobody else from now on (a late answer elsewhere is
			// refused), and logged with where it was given.
			settle(h, r, "the CLI ended the hook")
			return nil
		case <-time.After(askEvery):
		}
		if a, ok := askAnswerOf(h, r.ID); ok {
			if a.Pane {
				return nil
			}
			h.Log(map[string]any{"kind": "permission-answered", "agent": agent, "tool": tool, "id": r.ID, "allow": a.Allow, "always": a.Always, "via": a.Via, "by": a.By})
			return a.decision(r)
		}
		if askParent() != parent { // as a signal: the CLI let go of it
			settle(h, r, "the CLI ended the hook's shell")
			return nil
		}
		if time.Since(r.At) > askMax {
			if fileAnswer(h, r.ID, askAnswer{Pane: true, Via: "expired"}) == nil {
				h.Log(map[string]any{"kind": "permission-expired", "agent": agent, "tool": tool, "id": r.ID})
			}
			return nil
		}
	}
}

func (a askAnswer) decision(r PermAskReq) map[string]any {
	if !a.Allow {
		msg := "The human said no."
		if a.Note != "" {
			msg += " They add: " + a.Note
		}
		return map[string]any{"behavior": "deny", "message": msg}
	}
	d := map[string]any{"behavior": "allow"}
	if r.Tool == "ExitPlanMode" { // it takes its input back
		d["updatedInput"] = r.Input
	}
	if a.Always && len(r.Rules) > 0 {
		d["updatedPermissions"] = r.Rules
	}
	return d
}

// allowRules are the "always allow" rules Claude Code suggests, for this
// session only. Nothing else it suggests is taken: not a change of mode,
// not another folder.
func allowRules(v any) []any {
	l, _ := v.([]any)
	var out []any
	for _, x := range l {
		m, _ := x.(map[string]any)
		if rs, ok := m["rules"].([]any); ok && m["type"] == "addRules" && m["behavior"] == "allow" && len(rs) > 0 {
			out = append(out, map[string]any{"type": "addRules", "behavior": "allow", "rules": rs, "destination": "session"})
		}
	}
	return out
}

func rulesText(rules []any) string {
	var out []string
	for _, x := range rules {
		m, _ := x.(map[string]any)
		rs, _ := m["rules"].([]any)
		for _, y := range rs {
			r, _ := y.(map[string]any)
			t, _ := r["toolName"].(string)
			if c, _ := r["ruleContent"].(string); c != "" {
				t += "(" + c + ")"
			}
			out = append(out, t)
		}
	}
	return hive.Clean(strings.Join(out, ", "), 120)
}

// Question is what the human reads: the whole call, as the worker made it.
func (r PermAskReq) Question(role string) string {
	who := r.Agent
	if role != "" {
		who += " (" + hive.Clean(role, 60) + ")"
	}
	keys := make([]string, 0, len(r.Input))
	for k := range r.Input {
		keys = append(keys, k)
	}
	first := map[string]int{"command": 1, "file_path": 1, "url": 1, "plan": 1, "description": 2}
	sort.Slice(keys, func(i, j int) bool {
		a, b := first[keys[i]], first[keys[j]]
		if a == 0 {
			a = 9
		}
		if b == 0 {
			b = 9
		}
		return a < b || a == b && keys[i] < keys[j]
	})
	out := []string{who + " asks: " + hive.Clean(r.Tool, 80)}
	for _, k := range keys {
		s, ok := r.Input[k].(string)
		if !ok {
			b, _ := json.Marshal(r.Input[k])
			s = string(b)
		}
		hidden := strings.ContainsFunc(s, func(r rune) bool {
			return r != '\n' && r != '\t' && (unicode.IsControl(r) || unicode.Is(unicode.Cf, r))
		})
		full := CleanText(s, 1<<20)
		s = CleanText(s, 1500)
		if s != full { // never a cut that looks whole
			s += fmt.Sprintf("\n[CUT: %d characters in all. Look in %s's pane before you allow it.]", len([]rune(full)), r.Agent)
		}
		if hidden { // what is shown is not all there is
			s += "\n[HAS HIDDEN CHARACTERS, not shown here.]"
		}
		out = append(out, hive.Clean(k, 40)+": "+s)
	}
	if r.Cwd != "" {
		out = append(out, "in "+hive.Clean(r.Cwd, 300))
	}
	return strings.Join(out, "\n")
}

// HumanPermission is the orchestrator's tool: it shows the request to the
// human and files their answer. What it returns is for the orchestrator.
// The dialog is withdrawn (elicit's done closes) as soon as the request is
// answered elsewhere or its worker stops waiting.
func HumanPermission(h *hive.Hive, id string, elicit func(string, map[string]any, <-chan struct{}) (string, map[string]any, error)) (string, error) {
	waiting := WaitingAsks(h)
	var r *PermAskReq
	for i := range waiting {
		if waiting[i].ID == id || id == "" {
			r = &waiting[i]
			break
		}
	}
	if r == nil {
		return "Nothing to do: that request is over (answered, or the agent stopped waiting).", nil
	}
	const once, always, no = "Allow once", "Always allow", "Deny"
	opts := []string{once, no}
	q := ""
	if role, err := h.Role(r.Agent); err == nil {
		q = r.Question(role.Role)
	} else {
		q = r.Question("")
	}
	if len(r.Rules) > 0 {
		opts = []string{once, always, no}
		q += "\n\n" + always + ": " + rulesText(r.Rules) + ", for " + r.Agent + ", until it restarts."
	}
	open := askPath(h, r.ID, ".open")
	_ = os.WriteFile(open, []byte(strconv.Itoa(os.Getpid())), 0o600)
	defer os.Remove(open)
	done, quit := make(chan struct{}), make(chan struct{})
	defer close(quit)
	go func() { // answered elsewhere, or no longer waited for
		for {
			select {
			case <-quit:
				return
			case <-time.After(askEvery):
			}
			if !slices.ContainsFunc(WaitingAsks(h), func(w PermAskReq) bool { return w.ID == r.ID }) {
				close(done)
				return
			}
		}
	}()
	action, content, err := elicit(q, mcp.Obj([]string{"answer"}, map[string]any{
		"answer": map[string]any{"type": "string", "title": "Your answer", "enum": opts},
		"note":   map[string]any{"type": "string", "title": "Note for " + r.Agent, "description": "optional, with Deny: what to do instead"}}), done)
	a := askAnswer{Via: ViaDialog}
	switch {
	case errors.Is(err, mcp.ErrWithdrawn):
		return answeredElsewhere(h, *r), nil
	case errors.Is(err, mcp.ErrCannotAsk):
		a.Pane = true
	case err != nil:
		return "", err
	case action == "cancel":
		return "The human closed the question without an answer: " + r.Agent + " still waits. Call human_permission(id=\"" + r.ID + "\") again when they tell you to.", nil
	case action == "accept":
		ans, _ := content["answer"].(string)
		if !slices.Contains(opts, ans) {
			return "", fmt.Errorf("no valid answer: %s still waits", r.Agent)
		}
		a.Allow, a.Always = ans != no, ans == always
		note, _ := content["note"].(string)
		a.Note = CleanText(note, 1000)
	}
	if err := fileAnswer(h, r.ID, a); errors.Is(err, ErrAnswered) {
		return answeredElsewhere(h, *r), nil
	} else if err != nil {
		return "", err
	}
	h.Log(map[string]any{"kind": "permission-answered-human", "agent": r.Agent, "tool": r.Tool, "id": r.ID, "allow": a.Allow, "always": a.Always, "via": a.Via})
	switch {
	case a.Pane:
		return "This session cannot show the question. Tell the human that " + r.Agent + " asks in its own pane.", nil
	case a.Allow:
		return "The human allowed it. " + r.Agent + " goes on by itself.", nil
	}
	return "The human said no. " + r.Agent + " was told.", nil
}

// answeredElsewhere is what the orchestrator hears when its dialog lost
// the race: the human answered in the dashboard or the worker's pane.
func answeredElsewhere(h *hive.Hive, r PermAskReq) string {
	if a, ok := askAnswerOf(h, r.ID); ok && a.Via != "" {
		return "Nothing to do: the human already answered " + r.Agent + "'s request (" + a.Via + "). Go on."
	}
	return "Nothing to do: " + r.Agent + "'s request is over (answered in its pane, or it stopped waiting). Go on."
}
