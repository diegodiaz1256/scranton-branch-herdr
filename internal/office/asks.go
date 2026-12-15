package office

// Permission prompts of the workers, asked in the orchestrator's session.
// The human answers one agent, not each.
//
// A worker's Claude is about to ask: its PermissionRequest hook files the
// request (control/asks/, which no agent can write) and waits. The
// orchestrator gets a mail and calls the human_permission tool. sb's MCP
// server then shows a dialog of its own in that session (MCP elicitation)
// and files the human's answer. The orchestrator neither writes the
// question nor gives the answer: it only opens the dialog.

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
	Pid   int            `json:"pid"`             // the hook that waits
	At    time.Time      `json:"at"`
}

// askAnswer is the human's. Pane: give it back to the worker's own pane.
type askAnswer struct {
	Allow  bool   `json:"allow"`
	Always bool   `json:"always,omitempty"`
	Note   string `json:"note,omitempty"`
	Pane   bool   `json:"pane,omitempty"`
}

var askEvery = 400 * time.Millisecond // how often the hook looks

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
			_ = os.Remove(f)
			_ = os.Remove(askPath(h, r.ID, ".answer"))
			continue
		}
		if _, err := os.Stat(askPath(h, r.ID, ".answer")); err == nil {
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
	if agent == god || !godCanAsk(c, h, agent) {
		return nil
	}
	tool, _ := p["tool_name"].(string)
	input, _ := p["tool_input"].(map[string]any)
	cwd, _ := p["cwd"].(string)
	if tool == "" {
		return nil
	}
	if tool == "AskUserQuestion" { // not a permission: its boss is who it asks
		return map[string]any{"behavior": "deny", "message": "The human does not watch this pane. Ask " + god + " instead: hive_send(to=\"" + god + "\", act=\"query\") with the question and its options, then end your turn. The answer wakes you."}
	}
	var id [6]byte
	_, _ = rand.Read(id[:])
	r := PermAskReq{ID: "perm-" + hex.EncodeToString(id[:]), Agent: agent, Tool: tool, Input: input, Cwd: cwd, Rules: allowRules(p["permission_suggestions"]), Pid: os.Getpid(), At: time.Now()}
	if os.MkdirAll(asksDir(h), 0o700) != nil || hive.WriteJSONAtomic(askPath(h, r.ID, ".json"), r) != nil {
		return nil
	}
	defer os.Remove(askPath(h, r.ID, ".answer"))
	defer os.Remove(askPath(h, r.ID, ".json"))
	h.Log(map[string]any{"kind": "permission-asked", "agent": agent, "tool": tool, "id": r.ID})
	notifyAsk(c, h, r) // the human can answer in the dashboard too (approvals.go)
	// No word of the worker's goes in: the dialog shows the call, and only
	// the human reads it there.
	mail := h.Send(map[string]any{"to": god, "act": "request", "subject": "[permission] " + r.ID + ": " + agent + " waits for the human", "requires_reply": false,
		"body": "Call human_permission(id=\"" + r.ID + "\") now. It asks the human in a dialog here; they decide, not you. Then go on."}, "system", nil)
	defer func() { h.MarkDone(god, []string{mail.ID}) }() // over: nothing to answer
	_, _ = RouteAndWake(c, h)
	for n := 1; ; n++ {
		select {
		case <-stop: // answered in its own pane
			return nil
		case <-time.After(askEvery):
		}
		if b, err := os.ReadFile(askPath(h, r.ID, ".answer")); err == nil {
			var a askAnswer
			if json.Unmarshal(b, &a) != nil || a.Pane {
				return nil
			}
			h.Log(map[string]any{"kind": "permission-answered", "agent": agent, "tool": tool, "id": r.ID, "allow": a.Allow, "always": a.Always})
			return a.decision(r)
		}
		if n%25 == 0 && !godCanAsk(c, h, agent) {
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
func HumanPermission(h *hive.Hive, id string, elicit func(string, map[string]any) (string, map[string]any, error)) (string, error) {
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
	action, content, err := elicit(q, mcp.Obj([]string{"answer"}, map[string]any{
		"answer": map[string]any{"type": "string", "title": "Your answer", "enum": opts},
		"note":   map[string]any{"type": "string", "title": "Note for " + r.Agent, "description": "optional, with Deny: what to do instead"}}))
	a := askAnswer{}
	switch {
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
	if err := hive.WriteJSONAtomic(askPath(h, r.ID, ".answer"), a); err != nil {
		return "", err
	}
	switch {
	case a.Pane:
		return "This session cannot show the question. Tell the human that " + r.Agent + " asks in its own pane.", nil
	case a.Allow:
		return "The human allowed it. " + r.Agent + " goes on by itself.", nil
	}
	return "The human said no. " + r.Agent + " was told.", nil
}
