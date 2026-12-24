package office

import (
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"scranton-branch-herdr/internal/cost"
	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/memory"
)

// RouteReport says what one pass did.
type RouteReport struct {
	Delivered []string `json:"delivered"` // agents that got new mail
	Woken     []string `json:"woken"`     // idle agents prompted with a nudge
	Waiting   []string `json:"waiting"`   // agents with mail that are busy (their hook steers it in)
	Hired     []string `json:"hired,omitempty"`
}

// HireBin is the sb binary new agents are configured with; empty disables
// hire requests in this process.
var HireBin string

// RouteAndWake is one router pass, run outside every sandbox (herdr's
// [[events]] hook on agent status changes, `sb watch`, or an unsandboxed
// hook/MCP right after a send):
//  1. drain outboxes into inboxes (hive.Route);
//  2. for every hive agent with unread mail: an idle/done agent is woken
//     with agent.prompt (herdr's safe submission; never typed into a busy
//     pane); a working one gets its mail through its own hook (steer);
//  3. the sidebar shows each agent's inbox backlog (pane.report_metadata);
//  4. shared memory: file what sandboxed agents queued in memory-outbox/,
//     and start a background palace mine when one is due (memory.MaybeMine),
//     or condense long memory.md files unless the human turned that off.
func RouteAndWake(c *herdr.Client, h *hive.Hive) (RouteReport, error) {
	var rep RouteReport
	if HireBin != "" && h.CanRoute() {
		rep.Hired = ProcessHires(c, h, HireBin)
		PopHireReview(c, h)
	}
	if h.CanRoute() {
		rep.Hired = append(rep.Hired, processRequests(c, h, HireBin)...) // automation.go
		memory.Ingest(h)
		memory.MaybeMine(h, HireBin)
		memory.MaybeCondense(h, HireBin)
	}
	asOf := time.Now()
	agents, err := c.Agents()
	if err != nil {
		// herdr unreachable: still route the files, wake nobody.
		rep.Delivered = h.Route(nil)
		return rep, err
	}
	live := localAgents(h, agents)
	liveSet := map[string]bool{}
	for n := range live {
		liveSet[n] = true
	}
	if h.CanRoute() {
		if claimed := Claim(c, h); len(claimed) > 0 {
			if agents, err = c.Agents(); err == nil {
				for n, a := range localAgents(h, agents) {
					live[n] = a
					liveSet[n] = true
				}
			}
		}
	}
	rep.Delivered = h.Route(liveSet)
	if h.CanRoute() {
		automate(c, h, HireBin, live, time.Now())
	}
	notifyHuman(c, h)
	if h.CanRoute() {
		ScheduleAttend(c, HireBin)    // attend.go: something waits for the human
		ScheduleWhenFree(h, HireBin)  // updatewait.go: agents that restart when free
		UsageAlerts(c, h, time.Now()) // usagealerts.go
	}
	tasks := currentTasks(h)
	asks := AsksBy(WaitingAsks(h))
	nAsks := 0
	for _, n := range asks {
		nAsks += n
	}
	ReportClientMeta(c, h, live, asks) // clientmeta.go
	god := h.Office().Orchestrator
	several := severalOpen(c, h)
	for _, name := range h.Members() {
		a, ok := live[name]
		if ok && h.CanRoute() && a.PaneID != "" {
			// The top of a "stop" breaker ladder (cost/signals.go): the
			// agent was halted, now its pane closes.
			if why, stop := cost.TakeStop(h, name); stop {
				MarkStopped(h, name)
				_ = c.PaneClose(a.PaneID)
				h.Log(map[string]any{"kind": "breaker-stop", "agent": name, "reason": why})
				Announce(c, NoticeLimit, name+" stopped by the office breaker", why)
				continue
			}
		}
		if !ok {
			// A crash loop: its supervisor waits in the pane (approvals.go).
			if _, crashed := Crashed(h, name); crashed {
				if p := SupervisorPane(h, name); p != "" {
					_ = c.ReportMetadata(p, map[string]any{"tokens": map[string]any{"sb_line": "✖ crashed: Enter in its pane, or r in Office: manage"}})
				}
			}
			if startForMail(h, name) {
				rep.Woken = append(rep.Woken, name)
			}
			continue
		}
		pending := takeRead(h, name, a.Status, asOf)
		mail := h.CountMail(name, pending)
		h.MarkSeen(name, "started", h.Unseen(name, "started", pending)) // read while it ran: no start later
		tok := map[string]any{"sb_inbox": nil, "sb_mail": nil, "sb_task": nil, "sb_office": h.Name(), "sb_order": orderToken(h, name), "sb_unread": fmt.Sprintf("%04d", mail.Open())}
		if n := mail.Open(); n > 0 { // read notices are no badge
			tok["sb_inbox"] = "✉" + strconv.Itoa(n)
			tok["sb_mail"] = "✉ " + mail.String()
		}
		role, free := "", false
		r, rerr := h.Role(name)
		if rerr == nil {
			role, free = ShortRole(r.Role), r.Sandbox == SandboxOff
			tok["sb_role"] = role
		}
		// One clear second sidebar line: what it works on, else its role.
		tok["sb_line"] = orDefault(role, "agent")
		if t := tasks[name]; t != "" {
			tok["sb_task"] = t
			tok["sb_line"] = "▸ " + t
		}
		if free {
			tok["sb_line"] = "⚠ no sandbox · " + tok["sb_line"].(string)
		}
		if asks[name] > 0 {
			tok["sb_line"] = "⚑ waits for your approval (Office: manage, Hires) · " + tok["sb_line"].(string)
		}
		if name == god && nAsks > 0 {
			tok["sb_line"] = "⚑ " + strconv.Itoa(nAsks) + " approval(s) waiting · " + tok["sb_line"].(string)
		}
		if _, crashed := Crashed(h, name); crashed {
			tok["sb_line"] = "✖ crashed · " + tok["sb_line"].(string)
		}
		if SupervisorStale(h, name) == StaleManual {
			// Its supervisor predates the self-update: the new sb (its
			// sandbox, its environment) applies only after q and a start.
			tok["sb_line"] = "⟳ sb updated: Office: apply the sb update · " + tok["sb_line"].(string)
		}
		if a.Status == "idle" || a.Status == "done" {
			// Not done: it waits for its tests, another agent, the human.
			if why := StateReason(h, name, a.Status, time.Now()); strings.HasPrefix(why, "waiting for ") && asks[name] == 0 {
				tok["sb_line"] = "◷ " + why + " · " + tok["sb_line"].(string)
			}
		}
		if HumanDraft(h, name) {
			// Its mail waits: the human has unsent text on its prompt line.
			tok["sb_line"] = "✎ mail waits until you send or clear your text · " + tok["sb_line"].(string)
		}
		line := tok["sb_line"].(string)
		if len(pending) > 0 && (a.Status == "idle" || a.Status == "done") {
			tok["sb_line"] = heldLine(WakeHeld(h, name)) + line
		}
		hold := func(reason string) { holdWake(c, h, name, a.PaneID, reason, line, len(pending)) }
		for k, v := range routeTokens(h, name, a, time.Now()) {
			tok[k] = v
		}
		meta := map[string]any{"tokens": tok}
		if rerr == nil {
			meta["display_agent"] = displayAgent(h, name, several)
		}
		_ = c.ReportMetadata(a.PaneID, meta)
		// The human's chat goes first, one turn per idle moment (it waits
		// while the breaker halts the agent).
		if (a.Status == "idle" || a.Status == "done") && h.ChatQueued(name) > 0 && !Halted(h, name) {
			if DeliverChat(c, h, name) {
				rep.Woken = append(rep.Woken, name)
				continue
			}
		}
		if len(pending) == 0 {
			clearHeld(h, name)
			if h.ChatQueued(name) == 0 {
				ClearDraftWait(h, name)
			}
			continue
		}
		switch a.Status {
		case "idle", "done":
			fresh := h.Unseen(name, "nudged", pending)
			if InDialog(h, name) {
				if len(fresh) > 0 {
					hold(HeldDialog)
				}
				rep.Waiting = append(rep.Waiting, name)
				continue
			}
			if HumanHalted(h, name) {
				hold(HeldHalted)
				continue // the human halted it: its mail waits for the unhalt
			}
			if len(fresh) == 0 {
				clearHeld(h, name)
				ClearDraftWait(h, name) // nothing waits for its line any more
				continue                // already woken for these; the inbox stays authoritative
			}
			// A halted or provider-limited agent gets no automatic text until
			// it is lifted (limits.go); the mail stays unread, not "nudged".
			if HoldAuto(c, h, name, a, time.Now()) {
				hold(autoHeld(h, name))
				rep.Waiting = append(rep.Waiting, name)
				continue
			}
			if NudgeBackoff(h, name, time.Now()) > 0 {
				hold(HeldBackoff)
				rep.Waiting = append(rep.Waiting, name) // its last turn failed: its supervisor retries
				continue
			}
			// The nudge itself lists the mail: mark it steered first, so the
			// UserPromptSubmit hook the nudge fires does not add it again.
			// If the prompt fails, the wake is retried (not "nudged").
			woken, err := wake(c, h, name, a.PaneID, pending)
			if err != nil {
				h.Log(map[string]any{"kind": "wake-failed", "agent": name, "error": err.Error()})
				continue
			}
			if !woken {
				switch { // held at the last moment, or another pass did it
				case InDialog(h, name):
					hold(HeldDialog)
				case HumanDraft(h, name):
					hold(HeldDraft)
				case Starting(h, name, time.Now()):
					hold(HeldBackoff) // no prompt drawn yet
				default:
					clearHeld(h, name)
				}
				continue
			}
			clearHeld(h, name)
			h.Log(map[string]any{"kind": "wake", "agent": name, "pending": len(pending)})
			rep.Woken = append(rep.Woken, name)
		default:
			clearHeld(h, name) // busy: its hook steers the mail in
			rep.Waiting = append(rep.Waiting, name)
		}
	}
	// The floor went quiet, or an idle agent left mail it was shown: watch it
	// (see stall.go).
	if h.CanRoute() {
		quiet := len(rep.Woken) == 0
		for _, name := range h.Members() {
			if a, ok := live[name]; ok && a.Status != "idle" && a.Status != "done" {
				quiet = false
			}
		}
		if quiet || ForgottenMail(h, live) {
			ScheduleStall(h, HireBin)
		}
	}
	return rep, nil
}

// takeRead is name's open mail, with what it read since its last failed turn
// or restart taken into account: that is not announced again (an agent inside
// a sandbox cannot write the router's own marks). An engine without hooks
// has no Stop to file what it read and need not answer: here, once idle at
// asOf.
func takeRead(h *hive.Hive, name, status string, asOf time.Time) []hive.Message {
	fail, _ := readTurnFail(h, name)
	if status == "idle" || status == "done" {
		if r, err := h.Role(name); err == nil && !HookKinds[r.Kind] {
			h.FileRead(name, fail.At, asOf)
		}
	}
	pending := h.Pending(name)
	read := h.ReadMail(name)
	var known []hive.Message
	for _, m := range h.Unseen(name, "nudged", pending) {
		if at, ok := read[m.ID]; ok && at.After(fail.At) {
			known = append(known, m)
		}
	}
	h.MarkSeen(name, "nudged", known)
	return pending
}

// currentTasks is each agent's oldest unanswered request (what it is on),
// cleaned for the sidebar's $sb_task token.
func currentTasks(h *hive.Hive) map[string]string {
	out := map[string]string{}
	for _, r := range h.ReadFloor().Open {
		if _, ok := out[r.Owner]; !ok && r.Owner != "" {
			out[r.Owner] = hive.Clean(r.Subject, 40)
		}
	}
	return out
}

// notifyHuman shows a herdr toast for each new message in the human's
// inbox (hive/human/inbox: mail written to "human" or flagged
// needs_human). Read it with the plugin's inbox action or `sb inbox human`.
func notifyHuman(c *herdr.Client, h *hive.Hive) {
	fresh := h.Unseen("human", "notified", h.Pending("human"))
	if len(fresh) == 0 {
		return
	}
	m := fresh[len(fresh)-1]
	title := "Mail from " + AvatarOf(h, m.From).Prefix() + hive.Clean(m.From, 32)
	if len(fresh) > 1 {
		title = strconv.Itoa(len(fresh)) + " new messages for you"
	}
	body := hive.Clean(m.Subject, 100)
	if b := hive.Clean(m.Body, 200); b != "" && b != body {
		body += " — " + b
	}
	Announce(c, NoticeMail, title, body)
	h.MarkSeen("human", "notified", fresh) // told, or silenced on purpose: the inbox count stays
}

// CurrentTasks is each agent's current task (its oldest open request).
func CurrentTasks(h *hive.Hive) map[string]string { return currentTasks(h) }

// Order is the office's agents as the Agents view lists them and Alt+1..9
// counts them: the orchestrator, then by name, running or not.
func Order(h *hive.Hive) []string {
	o := h.Office()
	members := h.Members()
	var out []string
	for _, n := range o.AgentOrder {
		if slices.Contains(members, n) && !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	var rest []string
	for _, n := range members {
		if slices.Contains(out, n) {
			continue
		}
		if n == o.Orchestrator {
			rest = append([]string{n}, rest...)
		} else {
			rest = append(rest, n)
		}
	}
	return append(out, rest...)
}

// MoveAgent moves name by delta places in the order (Alt+1…9 follow it).
func MoveAgent(h *hive.Hive, name string, delta int) ([]string, error) {
	order := Order(h)
	i := slices.Index(order, name)
	if i < 0 {
		return nil, fmt.Errorf("%s is not an agent of this office", name)
	}
	j := max(0, min(len(order)-1, i+delta))
	order = slices.Delete(order, i, i+1)
	order = slices.Insert(order, j, name)
	return order, h.UpdateOffice(func(o *hive.Office) { o.AgentOrder = order })
}

// SetOrder puts these agents first, in this order.
func SetOrder(h *hive.Hive, names []string) ([]string, error) {
	for _, n := range names {
		if _, err := h.Role(n); err != nil {
			return nil, fmt.Errorf("%s is not an agent of this office", hive.Clean(n, 40))
		}
	}
	if err := h.UpdateOffice(func(o *hive.Office) { o.AgentOrder = names }); err != nil {
		return nil, err
	}
	return Order(h), nil
}

// DisplayName is the name the human gave the agent, or its name.
func DisplayName(h *hive.Hive, name string) string {
	if r, err := h.Role(name); err == nil && r.Display != "" {
		return r.Display
	}
	return name
}

// KeyPrefix is the digit that goes to the agent with Alt ("2 "), "" past 9.
func KeyPrefix(h *hive.Hive, name string) string {
	if i := slices.Index(Order(h), name); i >= 0 && i < 9 {
		return fmt.Sprintf("%d ", i+1)
	}
	return ""
}

// SidebarName is the agent's first sidebar line: its name (god starred).
func SidebarName(name string, god bool) string {
	if god {
		return name + " ★"
	}
	return name
}

// ShortRole cuts a role to its first clause, short enough for the sidebar:
// "frontend web developer: builds small static…" → "frontend web developer".
func ShortRole(role string) string {
	role = hive.Clean(role, 80)
	if i := strings.IndexAny(role, ":;,(—"); i > 0 {
		role = strings.TrimSpace(role[:i])
	}
	return hive.Clean(role, 24)
}

// wake types the mail nudge into an idle agent, once: passes run side by
// side (herdr's events, hooks, sends), and a second nudge would land in
// whatever the first one opened.
func wake(c *herdr.Client, h *hive.Hive, name, pane string, pending []hive.Message) (bool, error) {
	defer h.Lock("wake-" + name)()
	fresh := h.Unseen(name, "nudged", pending)
	if len(fresh) == 0 || InDialog(h, name) {
		return false, nil
	}
	if a, err := LiveAgent(c, h, name); err != nil || a == nil || a.PaneID != pane || a.Status != "idle" && a.Status != "done" {
		return false, err // no longer idle: its mail reaches it at its next step
	}
	if LineHeld(c, h, name, pane) {
		return false, nil // the human is writing: its supervisor tries again when the line is free
	}
	h.MarkSeen(name, "steered", pending)
	if err := c.AgentPrompt(pane, h.MailText(name, fresh, pending), 0); err != nil {
		return false, err
	}
	ClearDraftWait(h, name)
	h.MarkSeen(name, "nudged", fresh)
	expectNudge(h, name, pane) // nudgecheck.go: its Enter may be lost
	return true, nil
}

// startForMail starts an offline agent that has new mail, resuming its
// session (the app's worker wake): the orchestrator writes to a worker that
// is not running, and it comes up and reads it. Not one the human halted or
// paused, nor one the breaker halted; once per message; the start runs in
// its own process (`sb restart`), so the router does not wait for it.
func startForMail(h *hive.Hive, name string) bool {
	if HireBin == "" || !h.CanRoute() {
		return false
	}
	pending := h.Pending(name)
	if len(pending) == 0 || HumanHalted(h, name) || h.AutoPaused(name) || Halted(h, name) || SupervisorAlive(h, name) {
		return false
	}
	defer h.Lock("wake-" + name)()
	fresh := h.Unseen(name, "started", pending)
	if len(fresh) == 0 {
		return false
	}
	h.MarkSeen(name, "started", fresh)
	// Only new mail: what waited unread when the human stopped it, or came
	// with an imported office, does not start it again by itself.
	if !slices.ContainsFunc(fresh, func(m hive.Message) bool { return recentMail(m, time.Now()) }) {
		return false
	}
	cmd := exec.Command(HireBin, "restart", name)
	cmd.Env = append(os.Environ(), "SB_HIVE="+h.Root, TriggerEnv+"=start-for-mail")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		h.Log(map[string]any{"kind": "wake-failed", "agent": name, "error": err.Error()})
		return false
	}
	_ = cmd.Process.Release()
	h.Log(map[string]any{"kind": "start-for-mail", "agent": name, "pending": len(pending)})
	return true
}

// recentMail: m was written in the last few minutes.
func recentMail(m hive.Message, now time.Time) bool {
	t, err := time.Parse(time.RFC3339Nano, m.CreatedAt)
	return err == nil && now.Sub(t) < 10*time.Minute
}
