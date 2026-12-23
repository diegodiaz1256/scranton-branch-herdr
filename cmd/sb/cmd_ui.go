package main

// Management from herdr's own UI: every operation is a plugin action
// (command palette, keybindings). An action that needs input opens the
// smallest popup that asks one thing and exits; everything else (roster,
// state, inbox counts, current task) lives in herdr's sidebar through pane
// metadata tokens, and news arrives as herdr toasts.

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

func registerUICmds() {
	register("action", "herdr plugin action: sb action <id> (reads HERDR_PLUGIN_CONTEXT_JSON)", cmdAction)
	register("popup", "herdr plugin popup: one question, then exit (mode in SB_POPUP)", cmdPopup)
}

// pluginCtx is the part of herdr's PluginInvocationContext sb reads.
type pluginCtx struct {
	FocusedPaneID  string `json:"focused_pane_id"`
	FocusedPaneCwd string `json:"focused_pane_cwd"`
	WorkspaceID    string `json:"workspace_id"`
	WorkspaceCwd   string `json:"workspace_cwd"`
	SelectedText   string `json:"selected_text"`
	ClickedURL     string `json:"clicked_url"` // a link handler's (open-link)
}

func readPluginCtx() pluginCtx {
	var p pluginCtx
	if s := os.Getenv("HERDR_PLUGIN_CONTEXT_JSON"); s != "" {
		_ = json.Unmarshal([]byte(s), &p)
	}
	return p
}

// cwd: the focused pane's folder, else the workspace's, else ours.
func (p pluginCtx) cwd() string {
	if p.FocusedPaneCwd != "" {
		return p.FocusedPaneCwd
	}
	if p.WorkspaceCwd != "" {
		return p.WorkspaceCwd
	}
	d, _ := os.Getwd()
	return d
}

// focusedAgent is the hive agent in the focused pane, or "".
func focusedAgent(c *herdr.Client, h *hive.Hive, p pluginCtx) string {
	if p.FocusedPaneID == "" {
		return ""
	}
	a, err := c.AgentGet(p.FocusedPaneID)
	if err != nil || a == nil || a.Name == "" {
		return ""
	}
	// Its herdr name has its office in front (office.HerdrName).
	return office.AgentName(h, a.Name)
}

func pluginID() string {
	if id := os.Getenv("HERDR_PLUGIN_ID"); id != "" {
		return id
	}
	return "scranton-branch"
}

// openPopup opens one of the manifest's popup entrypoints with env.
func openPopup(c *herdr.Client, entry string, p pluginCtx, env map[string]string) error {
	params := map[string]any{"plugin_id": pluginID(), "entrypoint": entry, "focus": true}
	if env == nil {
		env = map[string]string{}
	}
	env["SB_CWD"] = p.cwd()
	if p.WorkspaceID != "" {
		// Popup and overlay panes always open over the active pane: herdr
		// rejects workspace_id for them (invalid_params), so the workspace
		// only travels in the env.
		env["SB_WORKSPACE"] = p.WorkspaceID
	}
	params["env"] = env
	err := c.Call("plugin.pane.open", params, nil)
	for i := 0; err != nil && i < 20 && os.Getenv("SB_AFTER_POPUP") != ""; i++ {
		time.Sleep(100 * time.Millisecond) // the popup we come from is closing
		err = c.Call("plugin.pane.open", params, nil)
	}
	return err
}

func toast(c *herdr.Client, title, body string) {
	_ = c.Notify(title, body)
}

// actionIDs are the plugin actions sb knows; herdr-plugin.toml lists the
// same ones (a test keeps them in step).
var actionIDs = []string{"open", "close", "manage", "dashboard", "launcher", "quick", "keys", "review-hires", "orchestrator", "hire", "edit", "message-god", "message-agent", "inbox", "halt", "steer", "fire", "status", "memory", "connectors", "stop-all", "schedules", "pause", "open-link", "apply-update", "gather", "away", "closing-time", "limits-clear", "policy",
	"approvals", "jump", "next", "restart", "restart-force", "approval-allow", "approval-deny", "hire-approve", "hire-reject", "office-open",
	"agent-1", "agent-2", "agent-3", "agent-4", "agent-5", "agent-6", "agent-7", "agent-8", "agent-9"}

// cmdAction runs one plugin action. Actions have no terminal: results and
// errors go to a herdr toast.
func cmdAction(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: sb action <" + strings.Join(actionIDs, "|") + ">")
	}
	p := readPluginCtx()
	if p.WorkspaceID != "" && os.Getenv("SB_WORKSPACE") == "" {
		// The action is for this workspace: its office, else the picker
		// (officeRoot never falls back to another office for it).
		os.Setenv("SB_WORKSPACE", p.WorkspaceID)
	}
	if args[0] == "quick" {
		// The quick menu: the focused agent's actions when it is one, then
		// every office action. Without an office: the global ones only.
		c, h, err := openHive()
		target := ""
		if err == nil {
			target = focusedAgent(c, h, p)
		}
		return openPopup(herdr.New(), "quick", p, map[string]string{"SB_POPUP": "quick", "SB_TARGET": target, "SB_CTX": os.Getenv("HERDR_PLUGIN_CONTEXT_JSON")})
	}
	if args[0] == "approvals" { // every open office's: it needs none here
		return openPopup(herdr.New(), "approvals", p, map[string]string{"SB_POPUP": "approvals"})
	}
	if args[0] == "quick-do" {
		// What a quick menu item left to do once its popup closed (a pane
		// beside the human's, the viewer): SB_QUICK_DO.
		c := herdr.New()
		err := runQuickDo(c, p, os.Getenv("SB_QUICK_DO"))
		if err != nil {
			toast(c, "Scranton Branch: quick menu", err.Error())
		}
		return err
	}
	if args[0] == "open-link" {
		// A Ctrl+clicked deliverable link (herdr link handler): the office
		// comes from the link, not from this workspace.
		return openLinkAction(p)
	}
	if args[0] == "office-open" {
		// An office by name (the selected text: a client passes it as
		// selected_text), from any workspace.
		return officeOpenAction(herdr.New(), p)
	}
	if args[0] == "keys" || args[0] == "launcher" {
		// No office needed: the cheatsheet and the launcher (which runs
		// the chosen action with this same context).
		return runAction(herdr.New(), nil, args[0], p)
	}
	c, h, err := openHive()
	if args[0] == "open" || errors.Is(err, hive.ErrNoOffice) {
		// No office for this workspace yet: the human picks one, then the
		// action runs in it.
		return openPopup(c, "office", p, map[string]string{"SB_POPUP": "office", "SB_THEN": args[0]})
	}
	if err != nil {
		toast(c, "Scranton Branch: "+args[0], err.Error())
		return err
	}
	err = runAction(c, h, args[0], p)
	if err != nil {
		toast(c, "Scranton Branch: "+args[0], err.Error())
	}
	return err
}

func runAction(c *herdr.Client, h *hive.Hive, id string, p pluginCtx) error {
	if err, ok := quickwinAction(c, h, id, p); ok { // jump, next (cmd_jump.go)
		return err
	}
	if d, ok := strings.CutPrefix(id, "agent-"); ok {
		return goToAgent(c, h, atoiSafe(d))
	}
	if v, ok := strings.CutPrefix(id, "view-"); ok {
		// One of the dashboard's views in the manage popup (the quick menu);
		// view-tasks@jim narrows it to jim.
		v, agent, _ := strings.Cut(v, "@")
		env := map[string]string{"SB_VIEW": v}
		if agent != "" && hive.NameRe.MatchString(agent) {
			env["SB_TARGET"] = agent
		}
		return openPopup(c, "manage", p, env)
	}
	switch id {
	case "orchestrator":
		if err := office.AdoptWorkspace(c, h, p.WorkspaceID); err != nil {
			return err
		}
		msg, err := startOrchestrator(c, h, p.WorkspaceID)
		if err != nil {
			return err
		}
		toast(c, "Orchestrator · office "+h.Name(), msg)
		return nil
	case "close":
		return openPopup(c, "ask", p, map[string]string{"SB_POPUP": "office-close", "SB_OFFICE": h.Name()})
	case "hire":
		return openPopup(c, "hire", p, nil)
	case "edit": // the agent in front, or it asks which
		return openPopup(c, "edit", p, map[string]string{"SB_POPUP": "edit", "SB_TARGET": focusedAgent(c, h, p)})
	case "message-god":
		if t := strings.TrimSpace(p.SelectedText); t != "" {
			return sendFromHuman(c, h, "god", t)
		}
		return openPopup(c, "ask", p, map[string]string{"SB_POPUP": "send", "SB_TARGET": "god"})
	case "message-agent":
		name := focusedAgent(c, h, p)
		if name == "" {
			return errors.New("focus a hive agent's pane first (or use message god)")
		}
		if t := strings.TrimSpace(p.SelectedText); t != "" {
			return sendFromHuman(c, h, name, t)
		}
		return openPopup(c, "ask", p, map[string]string{"SB_POPUP": "send", "SB_TARGET": name})
	case "inbox":
		name := focusedAgent(c, h, p)
		if name == "" {
			name = "human" // not on an agent: the human's own mail
		}
		return openPopup(c, "inbox", p, map[string]string{"SB_POPUP": "inbox", "SB_TARGET": name})
	case "halt":
		name := focusedAgent(c, h, p)
		if name == "" {
			return errors.New("focus the pane of the hive agent to halt first")
		}
		msg := toggleHalt(c, h, manageRow{Name: name, HumanHalted: office.HumanHalted(h, name)})
		toast(c, "Office: halt", msg)
		return nil
	case "steer":
		name := focusedAgent(c, h, p)
		if name == "" {
			return errors.New("focus the pane of the hive agent to steer first")
		}
		return openPopup(c, "ask", p, map[string]string{"SB_POPUP": "steer", "SB_TARGET": name})
	case "fire":
		name := focusedAgent(c, h, p)
		if name == "" {
			return errors.New("focus the pane of the hive agent to fire first")
		}
		return openPopup(c, "ask", p, map[string]string{"SB_POPUP": "fire", "SB_TARGET": name})
	case "stop-all":
		return openPopup(c, "ask", p, map[string]string{"SB_POPUP": "stop-all"})
	case "launcher":
		return openPopup(c, "launcher", p, map[string]string{"SB_CTX": os.Getenv("HERDR_PLUGIN_CONTEXT_JSON")})
	case "keys":
		return openPopup(c, "keys", p, nil)
	case "dashboard":
		return openDashboard(c, p)
	case "apply-update":
		// What a restart would lose is the human's to weigh: the popup asks
		// when there is something.
		if stale, err := office.StaleAgents(c, h); err == nil && slices.ContainsFunc(stale, func(s office.StaleAgent) bool { return len(s.Blockers) > 0 }) {
			if openPopup(c, "ask", p, map[string]string{"SB_POPUP": "update"}) == nil {
				return nil
			}
		}
		toast(c, "sb update", applyUpdate(c, h, nil))
		return nil
	case "away":
		return openPopup(c, "away", p, map[string]string{"SB_POPUP": "away"})
	case "gather":
		msg, err := gatherOffice(c, h)
		if err != nil {
			return err
		}
		toast(c, "Office: gather", msg)
		return nil
	case "closing-time":
		return startClosingJob(c, h) // its toasts say how it goes
	case "limits-clear":
		msg, err := clearLimits(c, h, nil, time.Now())
		if err != nil {
			return err
		}
		toast(c, "Office: usage limits cleared", msg)
		return nil
	case "schedules":
		return openPopup(c, "manage", p, map[string]string{"SB_VIEW": "schedules"})
	case "policy":
		return openPopup(c, "manage", p, map[string]string{"SB_VIEW": "policy"})
	case "pause":
		msg, err := setOfficePause(h, !h.OfficePaused())
		if err != nil {
			return err
		}
		_, _ = office.RouteAndWake(c, h)
		toast(c, "Office: pause", msg)
		return nil
	case "restart", "restart-force":
		name := focusedAgent(c, h, p)
		if name == "" {
			return errors.New("focus the pane of the hive agent to restart first")
		}
		msg, err := restartAgent(c, h, name, id == "restart-force", "action")
		if err != nil {
			return err
		}
		toast(c, "Office: restart", msg)
		return nil
	case "approval-allow", "approval-deny":
		r, err := pickAsk(h, focusedAgent(c, h, p))
		if err != nil {
			return err
		}
		allow := id == "approval-allow"
		if _, err := office.AnswerAskVia(h, r.ID, allow, false, "", "action"); err != nil {
			return err
		}
		verb := "allowed"
		if !allow {
			verb = "denied"
		}
		_, _ = office.RouteAndWake(c, h)
		toast(c, "Office: approval", verb+": "+hive.Clean(r.Agent, 32)+" · "+r.Summary(120))
		return nil
	case "hire-approve", "hire-reject":
		name, err := pickHire(h, p.SelectedText)
		if err != nil {
			return err
		}
		msg := name + " rejected"
		if id == "hire-approve" {
			res, err := office.ApproveHire(c, h, name, sbBin())
			if err != nil {
				return err
			}
			msg = fmt.Sprintf("%s hired (%s)", res.Name, displayState(res.Status))
		} else if err := office.RejectHire(h, name, ""); err != nil {
			return err
		}
		_, _ = office.RouteAndWake(c, h)
		toast(c, "Office: hire", msg)
		return nil
	case "manage", "review-hires":
		return openPopup(c, "manage", p, nil)
	case "status", "memory", "connectors":
		return openPopup(c, id, p, map[string]string{"SB_POPUP": id})
	}
	return fmt.Errorf("unknown action %q", id)
}

// goToAgent takes the human to the office's agent n (office.Order). One
// that is not running is started, its session resumed, if the office is open.
func goToAgent(c *herdr.Client, h *hive.Hive, n int) error {
	names := office.Order(h)
	if n < 1 || n > len(names) {
		return fmt.Errorf("office %s has no agent %d (it has %d)", h.Name(), n, len(names))
	}
	name := names[n-1]
	a, err := office.LiveAgent(c, h, name)
	if err != nil {
		return err
	}
	if a == nil {
		if !office.IsActive(c, h) {
			return fmt.Errorf("%s is not running: office %s is closed, Alt+U opens it", name, h.Name())
		}
		toast(c, name+" was stopped: starting it", "its session is resumed")
		res, err := office.Restart(c, h, name, 60*time.Second)
		if err != nil {
			return err
		}
		a = &herdr.Agent{PaneID: res.Pane}
		if ps, err := c.Panes(""); err == nil {
			for _, p := range ps {
				if p.PaneID == res.Pane {
					a.TabID = p.TabID
				}
			}
		}
	}
	// An attached client follows tab.focus and pane.focus.
	_ = c.Call("tab.focus", map[string]any{"tab_id": a.TabID}, nil)
	return c.Call("pane.focus", map[string]any{"pane_id": a.PaneID}, nil)
}

// sendFromHuman types the human's text into the agent's session as a
// normal chat turn (not hive mail); an offline agent is started first.
func sendFromHuman(c *herdr.Client, h *hive.Hive, to, body string) error {
	res, err := office.Chat(c, h, to, body, func(name string) {
		toast(c, name+" is offline — starting it", "your message is typed in when it is ready")
	})
	if err != nil {
		return err
	}
	// From herdr's UI the human goes where the answer comes.
	if res.Pane != "" {
		_ = c.Call("agent.focus", map[string]any{"target": res.Pane}, nil)
	}
	switch {
	case res.Truncated:
		toast(c, "Sent to "+res.Agent+", cut", "messages are cut to 4000 characters; newlines become spaces")
	case res.Attached != "":
		toast(c, "Sent to "+res.Agent+" as a file", "it reads the whole text in "+res.Attached)
	case res.Delivered:
		toast(c, "Sent to "+res.Agent, hive.Clean(body, 100))
	default:
		toast(c, res.Agent+" is busy", "your message is typed in when it finishes this turn")
	}
	return nil
}

// cmdPopup is the body of the small popups. Each asks one thing and exits;
// herdr closes the popup when it does. They are dialogs of the Office TUI
// (otui_solo.go); what follows is the previous line version (SB_PLAIN=1).
func cmdPopup(args []string) error {
	mode, target := os.Getenv("SB_POPUP"), os.Getenv("SB_TARGET")
	if len(args) > 0 {
		mode = args[0]
	}
	if len(args) > 1 {
		target = args[1]
	}
	if tuiMode(mode) && !plainUI() {
		return popupTUI(mode, target, os.Getenv("SB_THEN"))
	}
	in := bufio.NewReader(os.Stdin)
	switch mode {
	case "keys":
		return keysPopup()
	case "launcher":
		return launcherPopup()
	}
	if mode == "office" {
		c := herdr.New()
		office.HireBin = sbBin()
		then := os.Getenv("SB_THEN")
		if officePicker(c, in, os.Getenv("SB_WORKSPACE"), os.Getenv("SB_CWD"), then) && then == "manage" {
			// Office: manage without an office: the view runs right here.
			return cmdManage(nil)
		}
		return nil
	}
	c, h, err := openHive()
	if err != nil {
		fmt.Println(err)
		pause(in)
		return err
	}
	switch mode {
	case "office-close":
		fmt.Printf("\x1b[1mClose office %s?\x1b[0m Its agents stop; folders, mail and memory stay. Nothing of it starts until you open it again.\n\nType y and Enter to confirm: ", hive.Clean(h.Name(), 32))
		line, ok := readLine(in)
		if !ok || !strings.EqualFold(line, "y") {
			return nil
		}
		stopped, err := office.CloseOffice(c, h)
		if err != nil {
			toast(c, "Close office", err.Error())
			return nil
		}
		toast(c, "Office "+h.Name()+" closed", fmt.Sprintf("%d agent(s) stopped", len(stopped)))
		return nil
	case "send":
		if target == "" {
			target = "god"
		}
		fmt.Printf("\x1b[1mMessage to %s\x1b[0m  (Enter sends · empty line or Esc cancels)\n\n> ", hive.Clean(target, 32))
		line, ok := readLine(in)
		if !ok {
			return nil
		}
		return sendFromHuman(c, h, target, line)
	case "steer":
		fmt.Printf("\x1b[1mNote for %s, mid-turn\x1b[0m  (it gets it at its next step, before its mail; idle: as its next prompt · Enter sends · empty line or Esc cancels)\n\n> ", hive.Clean(target, 32))
		line, ok := readLine(in)
		if !ok {
			return nil
		}
		msg, err := office.Steer(c, h, target, line)
		if err != nil {
			toast(c, "Steer "+target, err.Error())
			return nil
		}
		toast(c, "Steer "+target, msg)
		return nil
	case "fire":
		fmt.Printf("\x1b[1mFire %s?\x1b[0m Closes its pane and moves its folder to the hive archive.\n\nType y and Enter to confirm: ", hive.Clean(target, 32))
		line, ok := readLine(in)
		if !ok || !strings.EqualFold(line, "y") {
			return nil
		}
		docker := office.DockerMode(h, target) != office.DockerOff
		dst, err := office.Fire(c, h, target)
		if err != nil {
			toast(c, "Fire "+target, err.Error())
			return nil
		}
		toast(c, target+" fired", "archived in "+dst)
		if wt, br := office.Worktree(h, target), office.WorktreeBranch(h, target); wt != "" {
			fmt.Printf("\nRemove worktree %s (%s)? Its branch stays. y/N: ", br, wt)
			if line, ok := readLine(in); ok && strings.EqualFold(line, "y") {
				if err := office.RemoveWorktree(h, target, false); err != nil {
					toast(c, "worktree kept", err.Error())
				} else {
					toast(c, "worktree removed", "branch "+br+" kept")
				}
			}
		}
		if docker {
			fmt.Print("\nRemove its Docker containers, volumes, networks and images (labelled for it)? y/N: ")
			if line, ok := readLine(in); ok && strings.EqualFold(line, "y") {
				var b strings.Builder
				if err := dockerPrune(h, target, &b); err != nil {
					toast(c, "Docker clean-up", err.Error())
				} else {
					toast(c, "Docker clean-up", strings.TrimSpace(b.String()))
				}
			}
		}
		return nil
	case "stop-all":
		fmt.Print("\x1b[1mStop every hive agent?\x1b[0m Their panes close; folders, mail and memory stay.\n\nType y and Enter to confirm: ")
		line, ok := readLine(in)
		if !ok || !strings.EqualFold(line, "y") {
			return nil
		}
		stopped, err := office.StopAll(c, h)
		if err != nil {
			toast(c, "Stop all", err.Error())
			return nil
		}
		toast(c, "Office stopped", fmt.Sprintf("%d agent(s): %s", len(stopped), strings.Join(stopped, ", ")))
		return nil
	case "inbox":
		return inboxPopup(h, target, in)
	case "connectors":
		return connectorsPopup(h, in)
	case "status":
		return cmdStatus([]string{"--wait"})
	case "memory":
		return cmdMemory(nil)
	}
	return fmt.Errorf("unknown popup %q", mode)
}

// formatInbox renders unread mail for a terminal: every field from mail
// goes through hive.Clean, so a subject cannot carry escape sequences.
func formatInbox(name string, msgs []hive.Message) string {
	var b strings.Builder
	fmt.Fprintf(&b, "\x1b[1mInbox of %s\x1b[0m: %d unread\n\n", hive.Clean(name, 32), len(msgs))
	if len(msgs) == 0 {
		b.WriteString("  (empty)\n")
	}
	for _, m := range msgs {
		fmt.Fprintf(&b, "\x1b[33m%s\x1b[0m  %s from %s: \x1b[1m%s\x1b[0m\n", hive.Clean(m.ID, 64), hive.Clean(m.Act, 12), hive.Clean(m.From, 32), hive.Clean(m.Subject, 100))
		if body := hive.Clean(m.Body, 400); body != "" && body != hive.Clean(m.Subject, 100) {
			fmt.Fprintf(&b, "    %s\n", body)
		}
	}
	return b.String()
}

func inboxPopup(h *hive.Hive, name string, in *bufio.Reader) error {
	if name == "" {
		name = "human"
	}
	msgs := h.Pending(name)
	fmt.Print(formatInbox(name, msgs))
	if name == "human" && len(msgs) > 0 {
		fmt.Print("\nType r and Enter to mark all read, Enter to close: ")
		if l, ok := readLine(in); ok && strings.EqualFold(l, "r") {
			h.MarkDone("human", []string{"all"})
		}
		return nil
	}
	fmt.Print("\nEnter to close")
	_, _ = in.ReadString('\n')
	return nil
}

func connectorsPopup(h *hive.Hive, in *bufio.Reader) error {
	for {
		fmt.Print("\x1b[2J\x1b[H\x1b[1mConnectors\x1b[0m (external MCP servers for agents)\n\n")
		_ = cmdConnectors([]string{"list"})
		fmt.Print("\nadd:    <id> <command args...>   or   <id> https://url\n" +
			"remove: -<id>\nEmpty line closes.\n\n> ")
		line, ok := readLine(in)
		if !ok {
			return nil
		}
		f := strings.Fields(line)
		var err error
		switch {
		case strings.HasPrefix(f[0], "-"):
			err = cmdConnectors([]string{"remove", strings.TrimPrefix(f[0], "-")})
		case len(f) < 2:
			err = errors.New("give an id and a command or URL")
		case strings.HasPrefix(f[1], "http://") || strings.HasPrefix(f[1], "https://"):
			err = cmdConnectors([]string{"add", f[0], "--url", f[1]})
		default:
			err = cmdConnectors(append([]string{"add", f[0], "--"}, f[1:]...))
		}
		if err != nil {
			fmt.Println("error:", err)
		}
		fmt.Print("Enter to continue")
		_, _ = in.ReadString('\n')
	}
}
