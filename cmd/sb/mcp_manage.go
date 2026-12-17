package main

// The orchestrator's management tools: what the human lets it do by itself
// (Settings → God powers, hive.GodPowers), checked at every call, so a
// change there needs no restart. An agent's sandbox is never among them.

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/mcp"
	"scranton-branch-herdr/internal/office"
)

func manageTools(c *herdr.Client, h *hive.Hive, self string) []mcp.Tool {
	may := func(power string, ok func(hive.GodPowers) bool) error {
		if !ok(h.Office().Powers()) {
			return fmt.Errorf("the human has not given you this power (%s). They can in sb: Settings → God powers. Until then, ask them", power)
		}
		if !h.CanRoute() {
			return errors.New("the office cannot do this from where you run; ask the human")
		}
		return nil
	}
	member := func(a map[string]any, notSelf bool) (string, error) {
		n := str(a, "name")
		if _, err := h.Role(n); err != nil {
			return "", fmt.Errorf("%s is not an agent of this office (hive_roster lists them)", hive.Clean(n, 40))
		}
		if notSelf && n == self {
			return "", errors.New("not on yourself")
		}
		return n, nil
	}
	logged := func(what, name string) {
		h.Log(map[string]any{"kind": "god-manage", "action": what, "agent": name, "by": self})
	}
	name := map[string]any{"name": mcp.Str("the agent's name")}
	return []mcp.Tool{
		{Name: "agent_start", Description: "Start an agent that is not running, resuming its session. (Mail to an offline agent starts it too.)",
			InputSchema: mcp.Obj([]string{"name"}, name),
			Handler: func(a map[string]any) (string, error) {
				if err := may("start", func(p hive.GodPowers) bool { return p.Start }); err != nil {
					return "", err
				}
				n, err := member(a, true)
				if err != nil {
					return "", err
				}
				r, err := office.Restart(c, h, n, 60*time.Second)
				if err != nil {
					return "", err
				}
				logged("start", n)
				return fmt.Sprintf("%s: %s in pane %s", n, orNote(r.Note, "started"), r.Pane), nil
			}},
		{Name: "agent_stop", Description: "Stop a running agent: its pane closes; folder, mail and memory stay. Mail or agent_start brings it back.",
			InputSchema: mcp.Obj([]string{"name"}, name),
			Handler: func(a map[string]any) (string, error) {
				if err := may("start", func(p hive.GodPowers) bool { return p.Start }); err != nil {
					return "", err
				}
				n, err := member(a, true)
				if err != nil {
					return "", err
				}
				office.MarkStopped(h, n)
				if l, _ := office.LiveAgent(c, h, n); l != nil && l.PaneID != "" {
					if err := c.PaneClose(l.PaneID); err != nil {
						return "", err
					}
				}
				logged("stop", n)
				return n + " stopped", nil
			}},
		{Name: "agent_restart", Description: "Restart an agent (resumed): it picks up a change made with agent_edit, or gets unstuck. Refused while it works or waits on a question (it would lose the turn: tests, builds, a commit half done): unread mail is no reason, sb announces it again after any restart. force with a reason restarts it anyway.",
			InputSchema: mcp.Obj([]string{"name"}, map[string]any{"name": mcp.Str("the agent's name"),
				"force":  mcp.Bool("restart even mid-turn (its turn is lost)"),
				"reason": mcp.Str("why it must restart mid-turn (needed with force)")}),
			Handler: func(a map[string]any) (string, error) {
				if err := may("start", func(p hive.GodPowers) bool { return p.Start }); err != nil {
					return "", err
				}
				n, err := member(a, true)
				if err != nil {
					return "", err
				}
				force, _ := a["force"].(bool)
				reason, _ := a["reason"].(string)
				if l, _ := office.LiveAgent(c, h, n); l != nil && (l.Status == "working" || l.Status == "blocked") {
					if !force || strings.TrimSpace(reason) == "" {
						return "", fmt.Errorf("%s is %s: a restart now cuts its turn. Wait until it is idle (its unread mail is announced again after any restart, and reaches it at its next step anyway), or pass force with a reason", n, l.Status)
					}
					h.Log(map[string]any{"kind": "god-manage", "op": "restart-forced", "agent": n, "status": l.Status, "reason": hive.Clean(reason, 200)})
				}
				logged("restart", n)
				if office.Recycle(h, n) == nil {
					return n + " restarts now, resumed", nil
				}
				r, err := office.Restart(c, h, n, 60*time.Second)
				if err != nil {
					return "", err
				}
				return fmt.Sprintf("%s: %s in pane %s", n, orNote(r.Note, "started"), r.Pane), nil
			}},
		{Name: "agent_edit", Description: "Change an agent. Give only what changes. An idle agent restarts with it, a busy one gets it at its next start. Its folders and permission mode need their own powers; its sandbox only the human changes.",
			InputSchema: mcp.Obj([]string{"name"}, map[string]any{"name": mcp.Str("the agent's name"),
				"display": mcp.Str("the name shown for it (sidebar, tabs); its real name, the one mail goes to, stays. Empty: its real name again"),
				"role":    mcp.Str("what it does"), "goal": mcp.Str("its standing goal"), "instructions": mcp.Str("how it should work (replaces the current ones)"),
				"engine": mcp.Str("claude, codex, gemini... (a new session)"), "model": mcp.Str("model id or alias"), "effort": mcp.Str("low, medium, high, xhigh, max"),
				"permissions": mcp.Str("auto, manual, acceptEdits or never"), "folders": mcp.Str("other folders it may write in, comma separated (replaces them)"),
				"cwd":    mcp.Str("its folder (a new session)"),
				"docker": mcp.Str("Docker through the office: off, read or manage (needs the God power Docker)"),
				"git":    mcp.Str("git over SSH through the office to its project's remotes: off, read (fetch) or write (also push; main, master and deleting stay out) (needs the God power Git)")}),
			Handler: func(a map[string]any) (string, error) {
				if err := may("edit", func(p hive.GodPowers) bool { return p.Edit }); err != nil {
					return "", err
				}
				n, err := member(a, false)
				if err != nil {
					return "", err
				}
				e, err := office.CurrentEdit(h, n)
				if err != nil {
					return "", err
				}
				set := func(k string, p *string) bool {
					if v, ok := a[k].(string); ok {
						*p = v
						return true
					}
					return false
				}
				set("display", &e.Display)
				set("role", &e.Role)
				set("goal", &e.Goal)
				set("instructions", &e.Instructions)
				set("engine", &e.Kind)
				set("model", &e.Model)
				set("effort", &e.Effort)
				if set("permissions", &e.Perm) {
					if err := may("permissions", func(p hive.GodPowers) bool { return p.Perms }); err != nil {
						return "", err
					}
					if e.Perm == "ask" {
						e.Perm = office.PermAsk
					}
				}
				if set("folders", &e.Folders) || set("cwd", &e.Cwd) {
					if err := may("folders", func(p hive.GodPowers) bool { return p.Folders }); err != nil {
						return "", err
					}
				}
				var dockerTo string
				if set("docker", &dockerTo) {
					if err := may("Docker", func(p hive.GodPowers) bool { return p.Docker }); err != nil {
						return "", err
					}
					if dockerTo == "off" {
						dockerTo = office.DockerOff
					}
					if err := office.CheckDockerMode(dockerTo); err != nil {
						return "", err
					}
					e.Docker = dockerTo
				}
				var gitTo, gitMode string
				if set("git", &gitTo) {
					if err := may("Git", func(p hive.GodPowers) bool { return p.Git }); err != nil {
						return "", err
					}
					switch strings.ToLower(gitTo) {
					case "read", "on", "true", "yes":
						gitMode, e.GitSSH = office.GitRead, true
					case "write":
						gitMode, e.GitSSH = office.GitWrite, true
					case "off", "false", "no":
						e.GitSSH = false
					default:
						return "", fmt.Errorf("git %q: off, read or write", hive.Clean(gitTo, 20))
					}
				}
				msg, err := office.Edit(c, h, n, e) // e.NoSandbox stays as the human left it
				if err != nil {
					return "", err
				}
				if gitMode != "" {
					// Its project's remotes, readable or writable.
					if _, err := office.GitSetRemotes(h, n, gitMode); err != nil {
						return msg, fmt.Errorf("git over SSH is on, but its rules could not be set: %w", err)
					}
				}
				if gitTo != "" || a["docker"] != nil {
					h.Log(map[string]any{"kind": "god-access", "agent": n, "by": self, "docker": e.Docker, "git_ssh": e.GitSSH, "git": gitMode})
				}
				logged("edit", n)
				return msg, nil
			}},
		{Name: "agent_order", Description: "The order agents are listed in, and their Alt+1..9 keys: the names given come first, in that order, the rest after them.",
			InputSchema: mcp.Obj([]string{"names"}, map[string]any{"names": mcp.Str("agent names, comma separated, first first")}),
			Handler: func(a map[string]any) (string, error) {
				if err := may("edit", func(p hive.GodPowers) bool { return p.Edit }); err != nil {
					return "", err
				}
				var names []string
				for _, n := range strings.Split(str(a, "names"), ",") {
					if n = strings.TrimSpace(n); n != "" {
						names = append(names, n)
					}
				}
				order, err := office.SetOrder(h, names)
				if err != nil {
					return "", err
				}
				logged("order", strings.Join(order, " "))
				return "order: " + strings.Join(order, ", "), nil
			}},
		{Name: "office_pause", Description: "Pause or resume one agent, or the whole office (no nudges, schedules or temps; the human's chat still goes through).",
			InputSchema: mcp.Obj([]string{"on"}, map[string]any{"name": mcp.Str("the agent (leave out: the whole office)"), "on": map[string]any{"type": "boolean", "description": "true pauses, false resumes"}}),
			Handler: func(a map[string]any) (string, error) {
				if err := may("pause", func(p hive.GodPowers) bool { return p.Pause }); err != nil {
					return "", err
				}
				on, _ := a["on"].(bool)
				word := map[bool]string{true: "paused", false: "resumed"}[on]
				if strings.TrimSpace(str(a, "name")) == "" {
					if _, err := h.SetOfficePaused(on); err != nil {
						return "", err
					}
					logged("office-"+word, "")
					_, _ = office.RouteAndWake(c, h)
					return "the office is " + word, nil
				}
				n, err := member(a, false)
				if err != nil {
					return "", err
				}
				if _, err := h.SetAgentPaused(n, on); err != nil {
					return "", err
				}
				logged(word, n)
				_, _ = office.RouteAndWake(c, h)
				return n + " is " + word, nil
			}},
		{Name: "agent_fire", Description: "Fire an agent: its pane closes and its folder is archived (mail, memory and deliverables stay readable).",
			InputSchema: mcp.Obj([]string{"name"}, name),
			Handler: func(a map[string]any) (string, error) {
				if err := may("fire", func(p hive.GodPowers) bool { return p.Fire }); err != nil {
					return "", err
				}
				n, err := member(a, true)
				if err != nil {
					return "", err
				}
				dst, err := office.Fire(c, h, n)
				if err != nil {
					return "", err
				}
				logged("fire", n)
				return n + " fired; archived in " + dst, nil
			}},
	}
}

func orNote(note, def string) string {
	if note != "" {
		return note
	}
	return def
}
