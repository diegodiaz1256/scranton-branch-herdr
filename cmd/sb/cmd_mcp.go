package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/mcp"
	"scranton-branch-herdr/internal/memory"
	"scranton-branch-herdr/internal/office"
	"scranton-branch-herdr/internal/policy"
)

func registerMCPCmds() {
	register("mcp", "stdio MCP server for an agent: hive mail, roster, shared memory, hire requests", cmdMCP)
}

func str(a map[string]any, k string) string {
	s, _ := a[k].(string)
	return strings.TrimSpace(s)
}

// mcpServer builds the tools for one agent (SB_AGENT).
func mcpServer(c *herdr.Client, h *hive.Hive, self string) *mcp.Server {
	route := func() string {
		if !h.CanRoute() {
			return " The office router delivers it at your next state change."
		}
		rep, err := office.RouteAndWake(c, h)
		if err != nil {
			return " Delivered to the inbox (herdr did not answer, so nobody was woken)."
		}
		if len(rep.Woken) > 0 {
			return " Delivered; woke " + strings.Join(rep.Woken, ", ") + "."
		}
		return " Delivered."
	}
	role, _ := h.Role(self)
	isGod := role != nil && (role.Orchestrator || h.Office().Orchestrator == self)
	tools := []mcp.Tool{
		{Name: "hive_reply", Description: "Answer a message from your inbox. The answer goes to whoever sent it (a done/refuse also reaches god) and the message is filed. Use this to finish every request.",
			InputSchema: mcp.Obj([]string{"in_reply_to", "body"}, map[string]any{
				"in_reply_to": mcp.Str("id of the message you answer"),
				"act":         map[string]any{"type": "string", "enum": []string{"done", "refuse", "inform", "agree", "query"}, "description": "done (default): finished; refuse: cannot, say why; inform: progress; query: you need an answer first"},
				"body":        mcp.Str("the result in 1-3 lines"), "subject": mcp.Str("one line (optional)")}),
			Handler: func(a map[string]any) (string, error) {
				id := str(a, "in_reply_to")
				orig, ok := h.Received(self, id)
				if !ok {
					return "", fmt.Errorf("no message %q in your inbox; check hive_inbox for the id", id)
				}
				if orig.From == "system" || hive.Terminal(orig.Act) {
					h.MarkDone(self, []string{id})
					return "That message is an answer or a notice (" + orig.Act + "): it needs no reply. Filed it.", nil
				}
				act := str(a, "act")
				if act == "" {
					act = "done"
				}
				subj := str(a, "subject")
				if subj == "" {
					subj = act + ": " + orig.Subject
				}
				partial := map[string]any{"to": orig.From, "act": act, "subject": subj, "body": str(a, "body"), "in_reply_to": id, "conversation": orig.Conversation}
				f, err := h.WriteOutbox(self, partial)
				if err != nil {
					return "", err
				}
				if act == "done" || act == "refuse" {
					h.MarkDone(self, []string{id})
				} else {
					_ = h.StartMail(self, id, "") // answered, and still open (an error: it was filed before)
				}
				return "Reply to " + orig.From + " queued as " + f + "." + route(), nil
			}},
		{Name: "hive_send", Description: "Send a new hive message (to answer one, use hive_reply). to: an agent name, god, human or broadcast. request/query/propose expect a reply; inform and done do not.",
			InputSchema: mcp.Obj([]string{"subject"}, map[string]any{
				"in_reply_to": mcp.Str("id of the message you answer; then 'to' may be left out (it goes to that message's sender)"),
				"to":          mcp.Str("agent name, god, human or broadcast"), "act": map[string]any{"type": "string", "enum": []string{"request", "inform", "propose", "query", "agree", "refuse", "done"}},
				"subject": mcp.Str("one-line summary"), "body": mcp.Str("the details"), "conversation": mcp.Str("thread id to carry (optional)")}),
			Handler: func(a map[string]any) (string, error) {
				partial := map[string]any{}
				for _, k := range []string{"to", "act", "subject", "body", "conversation", "in_reply_to"} {
					if v := str(a, k); v != "" {
						partial[k] = v
					}
				}
				if r := str(a, "in_reply_to"); r != "" {
					orig, ok := h.Received(self, r)
					if !ok {
						return "", fmt.Errorf("no message %q in your inbox; check hive_inbox for the id", r)
					}
					partial["to"] = orig.From // routing enforces it anyway
				} else if str(a, "to") == "" {
					return "", errors.New("to is required (or in_reply_to, to answer a message)")
				}
				f, err := h.WriteOutbox(self, partial)
				if err != nil {
					return "", err
				}
				return "Queued in your outbox as " + f + "." + route(), nil
			}},
		{Name: "hive_inbox", Description: "Your open hive messages, oldest first (full bodies). Requests stay until you answer them (hive_reply); what needs no answer (inform, done) is filed by itself once you read it here and your turn ends. hive_done files one by hand.",
			InputSchema: mcp.Obj(nil, map[string]any{}),
			Handler: func(map[string]any) (string, error) {
				p := h.Pending(self)
				if len(p) == 0 {
					return "Inbox empty.", nil
				}
				if self != "human" {
					h.MarkShown(self, p)
					h.MarkRead(self, readWhole(p), p)
				}
				b, _ := json.MarshalIndent(p, "", "  ")
				return string(b), nil
			}},
		{Name: "hive_start", Description: "Mark a request in your inbox as in progress when you will not finish it in this turn, so the office does not take it for forgotten. waiting_for: what it waits for, if anything (a background run, another agent); the office then does not remind you for an hour. It sends nothing: answer with hive_reply when it is finished.",
			InputSchema: mcp.Obj([]string{"id"}, map[string]any{"id": mcp.Str("the message id"), "waiting_for": mcp.Str("a few words, e.g. \"the test run\" (optional)")}),
			Handler: func(a map[string]any) (string, error) {
				if err := h.StartMail(self, str(a, "id"), str(a, "waiting_for")); err != nil {
					return "", err
				}
				return "Marked as in progress.", nil
			}},
		{Name: "hive_done", Description: "Move handled inbox messages to inbox/.done: ids is an array of message ids, or [\"all\"]. It says which ids it did not move, and why.",
			InputSchema: mcp.Obj(nil, map[string]any{
				"ids": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "message ids, or [\"all\"]"},
				"id":  mcp.Str("one message id (the same as ids with one)")}),
			Handler: func(a map[string]any) (string, error) {
				ids, err := doneIDs(a)
				if err != nil {
					return "", err
				}
				r, err := h.MarkDoneReport(self, ids)
				if err != nil {
					return "", err
				}
				return doneText(r)
			}},
		{Name: "hive_roster", Description: "Every hive agent: herdr state (idle, working, blocked, done), engine, role, sandbox and unread mail.",
			InputSchema: mcp.Obj(nil, map[string]any{}),
			Handler:     func(map[string]any) (string, error) { return rosterText(c, h), nil }},
		{Name: "memory_remember", Description: "Save a fact, decision or lesson to the office's shared memory (short and self-contained). Everyone can recall it with memory_search.",
			InputSchema: mcp.Obj([]string{"text"}, map[string]any{"text": mcp.Str("what to remember"), "tags": mcp.Str("comma-separated tags (optional)")}),
			Handler: func(a map[string]any) (string, error) {
				return rememberFor(h, self, str(a, "text"), str(a, "tags"))
			}},
		{Name: "memory_search", Description: "Search the office's shared memory: what every agent remembered, their memory.md notes and the research/ deliverables. By meaning when the office has MemPalace (semantic), else by words (\"phrases\", a OR b, prefix*). Empty query: the newest remembered items. Search here FIRST before redoing work.",
			InputSchema: mcp.Obj(nil, map[string]any{"query": mcp.Str("what to look for (a question or a few words)"), "limit": map[string]any{"type": "integer"}}),
			Handler: func(a map[string]any) (string, error) {
				lim := 10
				if f, ok := a["limit"].(float64); ok {
					lim = int(f)
				}
				memFilter = policy.MemoryFilter(h, self)
				return memorySearchText(h.Root, str(a, "query"), lim)
			}},
		{Name: "memory_wakeup", Description: "A short digest of what matters in the office's shared memory. Good once, at the start of a task; then memory_search for the details.",
			InputSchema: mcp.Obj(nil, map[string]any{"wing": mcp.Str("only one agent's memory (its name), or research, or lists (optional; default: the whole office)")}),
			Handler: func(a map[string]any) (string, error) {
				memFilter = policy.MemoryFilter(h, self)
				memFullDigest = policy.SeesEverything(h, self)
				return memoryWakeupText(h.Root, str(a, "wing"))
			}},
	}
	if isGod {
		tools = append(tools, mcp.Tool{Name: "hire_request", Description: "Ask for a new sandboxed agent in its own herdr pane (orchestrator only). The human reviews the request unless the office auto-approves hires. One request is one agent.",
			InputSchema: mcp.Obj([]string{"name", "role"}, map[string]any{"name": mcp.Str("herdr agent name [a-z][a-z0-9_-]{0,31}"), "role": mcp.Str("one-line role"),
				"goal": mcp.Str("standing goal (optional)"), "kind": mcp.Str("claude (default), codex, gemini, opencode, pi..."), "cwd": mcp.Str("absolute folder it works in (optional; leave empty for the office project or the agent's own folder; a deliverable for the human can use the hive's research/<topic>/)"), "model": mcp.Str("model (optional; default: the office's)"), "worktree": mcp.Bool("work in its own git worktree of the folder, on branch sb/<name> (optional)"),
				"docker": mcp.Str("Docker through the office: read (list, inspect, logs) or manage (also run, build, stop) (optional; default off). Needs the God power Docker, or the human approves it"),
				"git":    mcp.Str("git over SSH through the office to its project's remotes: read (fetch) or write (also push; main, master and deleting stay out) (optional; default off). Needs the God power Git, or the human approves it")}),
			Handler: func(a map[string]any) (string, error) {
				name := str(a, "name")
				if !hive.NameRe.MatchString(name) {
					return "", fmt.Errorf("name %q must match [a-z][a-z0-9_-]{0,31}", name)
				}
				dir := filepath.Join(h.AgentDir(self), "hires")
				if err := hive.SafeDir(h.Root, dir, true); err != nil {
					return "", err
				}
				req := office.HireRequest{Name: name, Role: str(a, "role"), Goal: str(a, "goal"), Kind: str(a, "kind"), Cwd: str(a, "cwd"), Model: str(a, "model"), Worktree: a["worktree"] == true,
					Docker: str(a, "docker")}
				switch g := strings.ToLower(fmt.Sprint(a["git"])); g {
				case "read", "true", "on":
					req.GitSSH = true
				case "write":
					req.GitSSH, req.GitWrite = true, true
				case "off", "false", "", "<nil>":
				default:
					return "", fmt.Errorf("git %q: read or write", hive.Clean(g, 20))
				}
				if req.Docker == "off" {
					req.Docker = office.DockerOff
				}
				if err := office.CheckDockerMode(req.Docker); err != nil {
					return "", err
				}
				if err := hive.WriteJSONAtomic(filepath.Join(dir, name+".json"), req); err != nil {
					return "", err
				}
				if !h.CanRoute() {
					return "Hire request filed. The human reviews it; the answer ([hired] or [hire refused]) comes to your inbox and wakes you. End your turn now.", nil
				}
				office.ProcessHires(c, h, office.HireBin)
				if office.IsPending(h, name) {
					return "Hire request filed. The human reviews it; the answer ([hired] or [hire refused]) comes to your inbox and wakes you. End your turn now; do not ask again.", nil
				}
				return "Hire request processed; the answer ([hired] or [hire refused]) is in your inbox now.", nil
			}})
	}
	tools = append(tools, runnerTools(h, self)...)
	tools = append(tools, webTools(h, self)...)
	more := automationTools(c, h, self, isGod) // temps, schedules, task changes
	if isGod {
		more = append(more, manageTools(c, h, self)...) // mcp_manage.go
		more = append(more, reviewTools(c, h, self)...) // mcp_review.go
	}
	tools = append(tools, more...)
	srv := &mcp.Server{Name: "sb", Version: version, Tools: tools,
		Instructions: "Scranton Branch hive for herdr: mail between agents (hive_*), the live roster, shared memory (memory_*), runners with secrets you never see (runner_*)" + map[bool]string{true: ", hiring (hire_request)", false: ""}[isGod] + toolNames(more) + ". Protocol: " + filepath.Join(h.Root, "PROTOCOL.md")}
	if isGod {
		srv.Tools = append(srv.Tools, mcp.Tool{Name: "human_permission", Description: "Ask the human whether a worker may do what it is waiting for (a [permission] message names the id). sb shows the question and takes the answer itself: you do not decide, summarize or answer it. Call it at once; it returns when they answered.",
			InputSchema: mcp.Obj([]string{"id"}, map[string]any{"id": mcp.Str("the request's id, perm-...")}),
			Ask: func(a map[string]any) (string, error) {
				return office.HumanPermission(h, str(a, "id"), srv.ElicitUntil)
			}})
	}
	return srv
}

// rememberFor saves one memory for an agent. Outside the OS sandbox (a
// Claude Code agent's MCP server, the human) it goes straight into
// memory.db; inside it (bwrap: the hive root is read-only) it is queued in
// the agent's own memory-outbox/ and the router files it.
func rememberFor(h *hive.Hive, self, text, tags string) (string, error) {
	if !h.CanRoute() {
		if _, err := memory.QueueRemember(h, self, text, tags); err != nil {
			return "", err
		}
		return "Queued for the shared memory; the office files it at its next routing pass.", nil
	}
	m, err := memory.Open(memory.Path(h.Root))
	if err != nil {
		return "", err
	}
	defer m.Close()
	id, err := m.Remember(self, text, tags)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("Remembered as #%d.", id), nil
}

// memFilter, when set, hides what the agent's clearance does not cover
// (policy.MemoryFilter); memFullDigest: it may see the unfiltered digest.
var (
	memFilter     func(author, source string) bool
	memFullDigest = true
)

// memoryWakeupText is memory_wakeup's answer.
func memoryWakeupText(root, wing string) (string, error) {
	d, err := memory.WakeUp(root, strings.TrimSpace(wing))
	if err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "mode: %s\n", d.Label)
	if d.Note != "" {
		fmt.Fprintf(&b, "(mempalace wake-up failed: %s)\n", hive.Clean(d.Note, 300))
	}
	if memFilter != nil {
		// The digest is one text: it cannot be cut by clearance.
		var keep []memory.Item
		for _, it := range d.Items {
			if memFilter(it.Agent, it.Source) {
				keep = append(keep, it)
			}
		}
		d.Items = keep
		if !memFullDigest {
			d.Text = ""
		}
	}
	if d.Text != "" {
		b.WriteString(d.Text + "\n")
		return b.String(), nil
	}
	if len(d.Items) == 0 {
		b.WriteString("Nothing remembered yet.\n")
		return b.String(), nil
	}
	b.WriteString("Newest remembered items:\n")
	for _, it := range d.Items {
		fmt.Fprintf(&b, "#%d %s (%s%s): %s\n", it.ID, it.Agent, day(it.Created), tagSuffix(it.Tags), it.Text)
	}
	return b.String(), nil
}

// memorySearchText is memory_search's answer: the mode first, then one
// line per hit with its author, day and source.
func memorySearchText(root, q string, lim int) (string, error) {
	ans, err := memory.Query(root, q, lim)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "mode: %s\n", ans.Label)
	if ans.Note != "" {
		fmt.Fprintf(&b, "(semantic search failed: %s)\n", hive.Clean(ans.Note, 300))
	}
	if len(ans.Items) == 0 {
		b.WriteString("No memories match.\n")
		return b.String(), nil
	}
	for i := 0; i < len(ans.Items); i++ {
		if memFilter != nil && !memFilter(ans.Items[i].Agent, ans.Items[i].Source) {
			ans.Items = append(ans.Items[:i], ans.Items[i+1:]...)
			i--
		}
	}
	if len(ans.Items) == 0 {
		b.WriteString("No memories match.\n")
		return b.String(), nil
	}
	for _, it := range ans.Items {
		id := ""
		if it.ID > 0 {
			id = fmt.Sprintf("#%d ", it.ID)
		}
		src := ""
		if it.Source != "" && it.Source != "memory.db" {
			src = "; " + it.Source
		}
		score := ""
		if it.Score > 0 {
			score = fmt.Sprintf("; match %.2f", it.Score)
		}
		fmt.Fprintf(&b, "%s%s (%s%s%s%s): %s\n", id, it.Agent, day(it.Created), src, tagSuffix(it.Tags), score, it.Text)
	}
	return b.String(), nil
}

func tagSuffix(t string) string {
	if t == "" {
		return ""
	}
	return "; " + t
}

func rosterText(c *herdr.Client, h *hive.Hive) string {
	live, _ := office.LiveAgents(c, h)
	if live == nil {
		live = map[string]herdr.Agent{}
	}
	var b strings.Builder
	god := h.Office().Orchestrator
	for _, n := range h.Members() {
		r, _ := h.Role(n)
		state := "offline"
		pane := ""
		if a, ok := live[n]; ok {
			state, pane = a.Status, a.PaneID
		}
		mark := ""
		if w := office.StateReason(h, n, state, time.Now()); w != "" {
			mark = " [" + w + "]"
		}
		if w := office.WakeHeldText(h, n); w != "" && (state == "idle" || state == "done") {
			mark += " [mail waits: " + w + "]"
		}
		if n == god {
			mark = " [orchestrator]" + mark
		}
		mail := h.CountMail(n, h.Pending(n))
		inbox := fmt.Sprint(mail.Open())
		if d := mail.Detail(); d != "" {
			inbox += " (" + d + ")"
		}
		fmt.Fprintf(&b, "%-12s %-8s %-7s pane=%-7s inbox=%s sandbox=%s role=%q%s\n", n, state, r.Kind, pane, inbox, r.Sandbox, r.Role, mark)
	}
	if b.Len() == 0 {
		return "No hive agents yet."
	}
	return b.String()
}

func cmdMCP(args []string) error {
	self := os.Getenv("SB_AGENT")
	c := herdr.New()
	root := os.Getenv("SB_HIVE")
	if root == "" {
		root = hive.DefaultRoot(herdr.SessionName(c.Socket))
	}
	if self == "" {
		self = "human"
	}
	h := &hive.Hive{Root: root}
	office.HireBin = sbBin()
	return mcpServer(c, h, self).Serve(os.Stdin, os.Stdout)
}

// inboxWhole is how much of hive_inbox's answer surely reaches the model: a
// CLI cuts a longer tool result (Codex at about 10k tokens).
const inboxWhole = 24 << 10

// readWhole is the messages hive_inbox shows in full: those after
// inboxWhole are not taken as read, and come again next time.
func readWhole(p []hive.Message) []hive.Message {
	size := 0
	for i, m := range p {
		b, _ := json.MarshalIndent(m, "  ", "  ")
		if size += len(b) + 4; size > inboxWhole {
			return p[:i]
		}
	}
	return p
}

// doneIDs reads hive_done's ids: an array (ids), or one id (id, or ids
// given as a string). Nothing usable is an error, never "moved 0".
func doneIDs(a map[string]any) ([]string, error) {
	const need = `ids is required: an array of message ids, such as {"ids": ["<id>"]}, or ["all"]`
	var ids []string
	for _, k := range []string{"ids", "id"} {
		switch v := a[k].(type) {
		case nil:
		case string:
			ids = append(ids, strList(v)...)
		case []any:
			for _, x := range v {
				s, ok := x.(string)
				if !ok {
					return nil, fmt.Errorf("%s: every id is a string (got %v). %s", k, x, need)
				}
				if s = strings.TrimSpace(s); s != "" {
					ids = append(ids, s)
				}
			}
		default:
			return nil, fmt.Errorf("%s: %T is not a list of ids. %s", k, v, need)
		}
	}
	if len(ids) == 0 {
		return nil, errors.New(need)
	}
	if len(ids) > 1 {
		for _, id := range ids {
			if id == "all" {
				return nil, errors.New(`"all" goes alone: {"ids": ["all"]}`)
			}
		}
	}
	return ids, nil
}

// doneText is hive_done's answer: what moved, and each id that did not with
// its reason. Nothing moved, for any reason but "already handled", is an
// error.
func doneText(r hive.DoneReport) (string, error) {
	var b strings.Builder
	fmt.Fprintf(&b, "Moved %d message(s) to inbox/.done", len(r.Moved))
	if len(r.Moved) > 0 {
		b.WriteString(": " + strings.Join(r.Moved, ", "))
	}
	b.WriteString(".")
	if len(r.NotDone) > 0 {
		b.WriteString(" Not moved:")
		for _, n := range r.NotDone {
			fmt.Fprintf(&b, " %s (%s);", n.ID, n.Why)
		}
		out := strings.TrimSuffix(b.String(), ";") + ". hive_inbox lists the ids still in your inbox."
		for _, n := range r.NotDone {
			if len(r.Moved) == 0 && n.Why != hive.WhyAlreadyDone {
				return "", errors.New(out)
			}
		}
		return out, nil
	}
	return b.String(), nil
}
