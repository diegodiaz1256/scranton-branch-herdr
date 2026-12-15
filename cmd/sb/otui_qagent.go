package main

// The quick menu's focused-agent section: everything sb can do to the
// agent in front of the human, each a step or a small picker.

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

func (m *tuiModel) quickAgent(target string) []qItem {
	h := m.h
	e, err := office.CurrentEdit(h, target)
	if err != nil {
		return nil
	}
	n := hive.Clean(office.DisplayName(h, target), 24)
	god := h.Office().Orchestrator == target
	row := func() manageRow {
		r := manageRow{Name: target, God: god}
		if a, _ := office.LiveAgent(m.c, m.h, target); a != nil {
			r.Live, r.Pane, r.State = true, a.PaneID, a.Status
		}
		r.HumanHalted = office.HumanHalted(m.h, target)
		r.Paused = m.h.AgentPaused(target)
		return r
	}
	act := func(k string) func(m *tuiModel) tea.Cmd {
		return func(m *tuiModel) tea.Cmd { return m.agentAction(k, row()) }
	}
	var items []qItem
	add := func(id, title, key string, run func(m *tuiModel) tea.Cmd) {
		items = append(items, qItem{"agent." + id, secAgent, title, key, run})
	}
	back := backToQuick(target)
	sel := strings.TrimSpace(m.ctx.SelectedText)

	// Talk to it.
	if sel != "" {
		add("send-selection", "Send the selected text to "+n, "", func(m *tuiModel) tea.Cmd {
			m.status = "sending to " + target + "…"
			return m.chat(target, sel)
		})
	}
	add("message", "Message "+n, "m", func(m *tuiModel) tea.Cmd { m.openMessage(target, sel); return nil })
	add("steer", "Steer "+n+" mid-turn", "t", act("t"))
	add("mail", "New hive message to "+n+" (a conversation)…", "", func(m *tuiModel) tea.Cmd { m.ensureRows(); m.openCompose(target); return nil })
	add("task", "Give "+n+" a new task…", "", func(m *tuiModel) tea.Cmd {
		m.ensureRows()
		m.openTask(nil)
		m.modal.named("Who").pick(target)
		m.modal.back = back
		return nil
	})
	add("schedule", "Schedule something for "+n+"…", "", func(m *tuiModel) tea.Cmd {
		m.ensureRows()
		m.schedForm(nil)
		if m.modal != nil {
			if f := m.modal.named("To"); f != nil {
				f.pick(target)
			}
			m.modal.back = back
		}
		return nil
	})

	// Its run.
	add("interrupt", "Interrupt "+n+"'s turn (Esc)", "", func(m *tuiModel) tea.Cmd {
		return m.run(func() statusMsg {
			msg, err := office.Interrupt(m.c, m.h, target)
			if err != nil {
				return failed("interrupt: " + err.Error())
			}
			return statusMsg{text: msg}
		})
	})
	add("halt", map[bool]string{true: "Unhalt ", false: "Halt "}[office.HumanHalted(h, target)]+n, "h", act("h"))
	add("pause", map[bool]string{true: "Resume ", false: "Pause "}[h.AgentPaused(target)]+n+" (its mail wakes and tools)", "", func(m *tuiModel) tea.Cmd {
		return m.toggleAgentPause(row())
	})
	add("restart", "Restart "+n+" (session resumed)", "r", act("r"))
	add("fresh", "Start "+n+" fresh (a new session)…", "", func(m *tuiModel) tea.Cmd {
		m.modal = newConfirm("Start "+n+" fresh", "Close "+n+"'s session and start a new one? Its role, mail, tasks and memory stay; the conversation so far is not resumed.", func(m *tuiModel) tea.Cmd {
			m.status = "starting " + target + " fresh…"
			return m.run(func() statusMsg {
				msg, err := office.StartFresh(m.c, m.h, target, office.IsActive(m.c, m.h))
				if err != nil {
					return failed("fresh start: " + err.Error())
				}
				return statusMsg{text: msg, reload: true}
			})
		})
		m.modal.ok, m.modal.back = "Start fresh", back
		return nil
	})

	// How it runs.
	if office.TakesModel(e.Kind) {
		add("model", "Model: "+orDefaultStr(e.Model, "default")+" · change…", "", func(m *tuiModel) tea.Cmd { m.pickModel(target, e); return nil })
	}
	if effs := office.Efforts(e.Kind); len(effs) > 0 {
		add("effort", "Effort: "+orDefaultStr(e.Effort, "default")+" · change…", "", func(m *tuiModel) tea.Cmd {
			var its []menuItem
			for _, v := range append([]string{""}, effs...) {
				v := v
				its = append(its, menuItem{orDefaultStr(v, "Default"), map[bool]string{true: "now"}[v == e.Effort], func(m *tuiModel) tea.Cmd {
					return m.quickEdit(target, func(x *office.AgentEdit) { x.Effort = v })
				}})
			}
			m.modal = newMenu("Effort of "+n, its)
			m.modal.back = back
			return nil
		})
	}
	if e.Kind == "claude" {
		perms := []struct{ id, mode, label string }{{"perm-auto", office.PermAuto, "auto (a check by Claude)"}, {"perm-ask", office.PermAsk, "asks before it edits or runs"},
			{"perm-edits", office.PermEdits, "edits files, asks for the rest"}, {"perm-never", office.PermNever, "never asks"}}
		for _, p := range perms {
			if p.mode == e.Perm {
				continue
			}
			p := p
			add(p.id, "Permissions → "+p.label, "", func(m *tuiModel) tea.Cmd {
				return m.quickEdit(target, func(x *office.AgentEdit) { x.Perm = p.mode })
			})
		}
		if e.NoSandbox {
			add("sandbox", "Sandbox: turn it back on", "", func(m *tuiModel) tea.Cmd {
				return m.quickEdit(target, func(x *office.AgentEdit) { x.NoSandbox = false })
			})
		} else {
			add("sandbox", "Sandbox: turn it off (dangerous)…", "", func(m *tuiModel) tea.Cmd {
				m.modal = newForm("Turn off "+n+"'s sandbox", []field{withHint(textField(fSure, "", target),
					"its shell can then read and change every file you can (SSH keys, cloud and git logins), reach any server, and change the other agents' work. Type "+target+" to go on")},
					func(m *tuiModel, v []string) tea.Cmd {
						if v[0] != target {
							m.modal.err = "type " + target + " to turn its sandbox off"
							return nil
						}
						return m.quickEdit(target, func(x *office.AgentEdit) { x.NoSandbox = true })
					})
				m.modal.ok, m.modal.back = "Turn it off", back
				return nil
			})
		}
	}
	add("rename", "Rename "+n+" (the name shown)…", "", func(m *tuiModel) tea.Cmd {
		m.modal = newForm("Rename "+n, []field{withHint(textField("Name shown", e.Display, target), "its address stays "+target)}, func(m *tuiModel, v []string) tea.Cmd {
			return m.quickEdit(target, func(x *office.AgentEdit) { x.Display = v[0] })
		})
		m.modal.ok, m.modal.back = "Save", back
		return nil
	})
	add("role", "Role, goal and instructions of "+n+"…", "", func(m *tuiModel) tea.Cmd {
		m.modal = newForm("Role of "+n, []field{textField("Role", e.Role, "what it does"), areaField("Goal", e.Goal, "standing goal (optional)"),
			areaField("Instructions", e.Instructions, "how it should work (optional)")}, func(m *tuiModel, v []string) tea.Cmd {
			return m.quickEdit(target, func(x *office.AgentEdit) { x.Role, x.Goal, x.Instructions = v[0], v[1], v[2] })
		})
		m.modal.ok, m.modal.back = "Save", back
		return nil
	})
	if !god {
		add("engine", "Engine: "+e.Kind+" · change (a new session)…", "", func(m *tuiModel) tea.Cmd {
			var its []menuItem
			for _, k := range engineKinds {
				k := k
				label := k
				if !office.EngineInstalled(k) {
					label += "  (not installed)"
				}
				its = append(its, menuItem{label, map[bool]string{true: "now"}[k == e.Kind], func(m *tuiModel) tea.Cmd {
					if k == e.Kind {
						return nil
					}
					if !office.EngineInstalled(k) {
						m.modal = newText("Engine "+k, []string{k + " is not installed here: the Setup view (,) says how."})
						m.modal.back = back
						return nil
					}
					return m.quickEdit(target, func(x *office.AgentEdit) { x.Kind = k })
				}})
			}
			m.modal = newMenu("Engine of "+n+" (another one starts a new session)", its)
			m.modal.back = back
			return nil
		})
	}
	add("edit", "Edit everything of "+n+"…", "e", func(m *tuiModel) tea.Cmd { m.openEdit(target); return nil })
	add("access", "Connectors and skills "+n+" may use", "A", func(m *tuiModel) tea.Cmd { m.openAccess(target); return nil })
	add("secrets", "Secrets "+n+" gets", "", func(m *tuiModel) tea.Cmd {
		lines := []string{}
		for _, v := range office.LoadSecrets(m.h) {
			if v.For(target) {
				who := "every agent"
				if len(v.Agents) > 0 {
					who = strings.Join(v.Agents, ", ")
				}
				lines = append(lines, fit(v.Name, 28)+"  "+v.Kind+" · for "+hive.Clean(who, 60))
			}
		}
		if len(lines) == 0 {
			lines = []string{"None: no secret of this office is for " + target + "."}
		}
		m.modal = newText("Secrets of "+n, lines)
		m.modal.btns = []modalBtn{{"v", "Secrets and runners", true, func(m *tuiModel) tea.Cmd { m.openVault(); return nil }}}
		m.modal.back = back
		return nil
	})

	// What it has.
	add("inbox", n+"'s inbox", "i", func(m *tuiModel) tea.Cmd { return m.openInbox(target) })
	add("tasks", n+"'s tasks", "", after("view-tasks@"+target))
	add("deliverables", n+"'s deliverables", "", after("view-deliverables@"+target))
	add("memory", n+"'s memory notes", "", after("view-memory@"+target))
	add("cost", n+"'s cost and limits", "", func(m *tuiModel) tea.Cmd { m.showAgentCost(target, n); return nil })
	add("screen", n+"'s screen now", "", func(m *tuiModel) tea.Cmd {
		r := row()
		if !r.Live {
			m.status = target + " is not running"
			return nil
		}
		out, err := office.PaneTail(m.c, r.Pane, 200)
		if err != nil {
			m.status = "its screen: " + err.Error()
			return nil
		}
		m.modal = newText(n+"'s screen", strings.Split(plainText(out), "\n"))
		m.modal.top = 1 << 20
		m.modal.back = back
		return nil
	})
	if id, tr := office.SessionInfo(h, target); tr != "" || id != "" {
		if tr != "" {
			add("transcript", n+"'s transcript in the viewer", "", func(m *tuiModel) tea.Cmd { return m.afterDo(quickDo{Kind: "view", Path: tr}) })
		}
		add("session", n+"'s session id", "", func(m *tuiModel) tea.Cmd {
			m.modal = newText("Session of "+n, []string{"Session id: " + orDefaultStr(id, "none recorded yet"), "Transcript: " + orDefaultStr(tr, "none")})
			m.toast(target + " session " + id)
			m.modal.back = back
			return nil
		})
	}

	// Its folder.
	cwd := e.Cwd
	add("shell", "Shell in "+n+"'s folder (a new pane)", "", func(m *tuiModel) tea.Cmd {
		return m.afterDo(quickDo{Kind: "split", Cwd: cwd, Pane: m.ctx.FocusedPaneID})
	})
	add("folder", "Open "+n+"'s folder in the viewer", "", func(m *tuiModel) tea.Cmd { return m.afterDo(quickDo{Kind: "view", Path: cwd}) })
	add("folder-path", n+"'s folder path", "", func(m *tuiModel) tea.Cmd {
		m.toast(cwd)
		m.modal = newText("Folder of "+n, []string{cwd, "", "Its hive folder: " + filepath.Join(h.Root, "agents", target)})
		m.modal.back = back
		return nil
	})
	if !god {
		if wt := office.Worktree(h, target); wt != "" {
			add("worktree", n+"'s worktree: commits and how to merge", "", func(m *tuiModel) tea.Cmd {
				lines, err := office.WorktreeStatus(m.h, target)
				if err != nil {
					lines = []string{err.Error()}
				}
				m.modal = newText("Worktree of "+n, lines)
				m.modal.back = back
				return nil
			})
			add("worktree-remove", "Remove "+n+"'s worktree (back to the project, a new session)…", "", func(m *tuiModel) tea.Cmd {
				m.modal = newConfirm("Remove "+n+"'s worktree", "Move "+n+" back to the project and remove "+tilde(wt)+"? Its branch "+office.WorktreeBranch(h, target)+" stays; uncommitted changes refuse.", func(m *tuiModel) tea.Cmd {
					return m.run(func() statusMsg { return worktreeRemove(m, target, wt) })
				})
				m.modal.ok, m.modal.back = "Remove", back
				return nil
			})
		} else if office.IsGitRepo(cwd) {
			add("worktree-new", "Give "+n+" its own git worktree (a new session)…", "", func(m *tuiModel) tea.Cmd {
				m.modal = newConfirm("A worktree for "+n, n+" moves to its own checkout on branch sb/"+target+"/work and starts a new session there.", func(m *tuiModel) tea.Cmd {
					return m.run(func() statusMsg {
						if r := row(); r.Live && r.State != "idle" && r.State != "done" {
							return failed(target + " is " + r.State + ": try when it is idle")
						}
						p, err := office.AddWorktree(m.h, target, cwd)
						if err != nil {
							return failed("worktree: " + err.Error())
						}
						x, _ := office.CurrentEdit(m.h, target)
						x.Cwd = p
						msg, err := office.Edit(m.c, m.h, target, x)
						if err != nil {
							return failed("worktree made, " + target + " not moved: " + err.Error())
						}
						return statusMsg{text: "worktree " + tilde(p) + ": " + msg, reload: true}
					})
				})
				m.modal.ok, m.modal.back = "Make it", back
				return nil
			})
		}
	}

	// Its place.
	add("up", "Move "+n+" up (Alt number)", "<", quickMove(target, -1))
	add("down", "Move "+n+" down (Alt number)", ">", quickMove(target, 1))
	add("fire", "Fire "+n+"…", "f", act("f"))
	return items
}

// worktreeRemove moves the agent back to the folder it had in the
// project, then removes its worktree (its branch stays).
func worktreeRemove(m *tuiModel, target, wt string) statusMsg {
	if a, _ := office.LiveAgent(m.c, m.h, target); a != nil && a.Status != "idle" && a.Status != "done" {
		return failed(target + " is " + a.Status + ": try when it is idle")
	}
	meta, err := office.ReadWorktreeMeta(m.h, target)
	if err != nil {
		return failed("worktree: its repository is unknown")
	}
	x, _ := office.CurrentEdit(m.h, target)
	base := meta.Repo
	if rel, err := filepath.Rel(wt, x.Cwd); err == nil && rel != "." && !strings.HasPrefix(rel, "..") && isDir(filepath.Join(meta.Repo, rel)) {
		base = filepath.Join(meta.Repo, rel)
	}
	msg := ""
	if strings.HasPrefix(x.Cwd+string(filepath.Separator), wt+string(filepath.Separator)) {
		x.Cwd = base
		if msg, err = office.Edit(m.c, m.h, target, x); err != nil {
			return failed("not moved: " + err.Error())
		}
		msg += "; "
	}
	if err := office.RemoveWorktree(m.h, target, false); err != nil {
		return failed(msg + "worktree kept: " + err.Error())
	}
	return statusMsg{text: msg + "worktree removed, branch " + meta.Branch + " kept", reload: true}
}

// quickEdit changes one thing of the agent and applies it (office.Edit).
func (m *tuiModel) quickEdit(name string, fn func(e *office.AgentEdit)) tea.Cmd {
	e, err := office.CurrentEdit(m.h, name)
	if err != nil {
		m.status = err.Error()
		return nil
	}
	fn(&e)
	m.status = "saving " + name + "…"
	return m.run(func() statusMsg {
		msg, err := office.Edit(m.c, m.h, name, e)
		if err != nil {
			return failed("edit: " + err.Error())
		}
		return statusMsg{text: msg, reload: true}
	})
}

// pickModel: the engine's models (the edit form's list), or any name.
func (m *tuiModel) pickModel(name string, e office.AgentEdit) {
	ids, labels := modelOptions(e.Kind)
	var its []menuItem
	for i, id := range ids {
		id := id
		its = append(its, menuItem{labels[i], map[bool]string{true: "now"}[id == e.Model], func(m *tuiModel) tea.Cmd {
			return m.quickEdit(name, func(x *office.AgentEdit) { x.Model = id })
		}})
	}
	its = append(its, menuItem{"Another: type its name…", "", func(m *tuiModel) tea.Cmd {
		m.modal = newForm("Model of "+hive.Clean(name, 32), []field{textField("Name", e.Model, "exactly as "+e.Kind+" takes it")}, func(m *tuiModel, v []string) tea.Cmd {
			return m.quickEdit(name, func(x *office.AgentEdit) { x.Model = v[0] })
		})
		m.modal.ok = "Save"
		return nil
	}})
	m.modal = newMenu("Model of "+hive.Clean(office.DisplayName(m.h, name), 32)+" ("+e.Kind+")", its)
	m.modal.back = backToQuick(name)
}

// showAgentCost: what the agent spent, its state and the office's caps.
func (m *tuiModel) showAgentCost(target, n string) {
	ci := office.ManageCost(m.h, time.Now())[target]
	o := m.h.Office()
	capText := func(v float64) string {
		if v == 0 {
			return "no cap"
		}
		return fmt.Sprintf("$%.2f a day", v)
	}
	lines := []string{fmt.Sprintf("Today:     $%.2f", ci.Today), fmt.Sprintf("All days:  $%.2f", ci.Total)}
	switch ci.State {
	case "halted":
		lines = append(lines, "State:     halted by the cost breaker: "+hive.Clean(ci.Reason, 200))
	case "limited":
		lines = append(lines, "State:     limited until "+ci.Until.Local().Format("15:04")+": "+hive.Clean(ci.Reason, 200))
	}
	lines = append(lines, "", "Cap for each agent: "+capText(o.CostCapUSD), "Cap for the office: "+capText(o.OfficeCapUSD))
	m.modal = newText("Cost of "+n, lines)
	m.modal.btns = []modalBtn{
		{"c", "Change the caps", true, func(m *tuiModel) tea.Cmd { m.openSettings(); m.modal.focusField(2); return nil }},
		{"v", "Cost view", false, after("view-cost")},
	}
	m.modal.back = backToQuick(target)
}
