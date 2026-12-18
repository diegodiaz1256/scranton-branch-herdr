package main

// The TUI's agent forms: edit (e in Agents, E from anywhere, Alt+e in its
// pane), the connectors and skills it has (A), and the fields they share
// with the hire form. `sb edit` is the command.

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
	"scranton-branch-herdr/internal/policy"
	"scranton-branch-herdr/internal/skills"
)

func registerEditCmds() {
	register("edit", "change an agent: sb edit <name> [--role R] [--goal G] [--instructions T] [--model M] [--effort E] [--permissions P] [--block TOOLS] [--also DIRS] [--kind K] [--cwd DIR] [--display NAME] [--clearance LEVEL] [--no-sandbox --confirm NAME | --no-sandbox=false]", cmdEdit)
	register("models", "the models sb knows per engine: sb models [engine]", cmdModels)
}

func cmdModels(args []string) error {
	kinds := engineKinds
	if len(args) > 0 {
		kinds = args[:1]
	}
	for _, k := range kinds {
		for _, c := range office.Models(k) {
			fmt.Printf("%-9s %-36s %s\n", k, c.ID, c.Label)
		}
	}
	return nil
}

func cmdEdit(args []string) error {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return errors.New("usage: sb edit <name> [flags] (sb edit <name> -h lists them)")
	}
	c, h, err := openHive()
	if err != nil {
		return err
	}
	name := args[0]
	if !hive.NameRe.MatchString(name) {
		return fmt.Errorf("bad agent name %q", hive.Clean(name, 40))
	}
	e, err := office.CurrentEdit(h, name)
	if err != nil {
		return err
	}
	fs := flag.NewFlagSet("edit", flag.ContinueOnError)
	fs.StringVar(&e.Display, "display", e.Display, "the name shown in the sidebar and the views (its address stays)")
	fs.StringVar(&e.Role, "role", e.Role, "what it does")
	fs.StringVar(&e.Goal, "goal", e.Goal, "standing goal")
	fs.StringVar(&e.Instructions, "instructions", e.Instructions, "your own words, added to its role prompt")
	fs.StringVar(&e.Model, "model", e.Model, "model (sb models lists them; empty: the engine's default)")
	fs.StringVar(&e.Effort, "effort", e.Effort, "claude, codex: low, medium, high, xhigh (claude: max)")
	fs.StringVar(&e.Perm, "permissions", e.Perm, "claude: auto (default), ask, acceptEdits or never; the sandbox and the guard stay on in all")
	fs.StringVar(&e.Blocked, "block", e.Blocked, "claude: tools it may not use, e.g. WebFetch,Bash(git push:*)")
	fs.StringVar(&e.Folders, "also", e.Folders, "folders it may write in besides its own, comma separated")
	fs.StringVar(&e.Kind, "kind", e.Kind, "engine (a new session)")
	fs.StringVar(&e.Cwd, "cwd", e.Cwd, "folder (a new session)")
	wasOff := e.NoSandbox
	fs.BoolVar(&e.NoSandbox, "no-sandbox", e.NoSandbox, "claude: its shell runs without an OS sandbox and can read and change all you can (needs --confirm NAME); =false puts it back")
	confirm := fs.String("confirm", "", "the agent's name, to confirm --no-sandbox")
	clr := fs.String("clearance", "", "sensitivity zones: its clearance level (sb policy)")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected %q", fs.Arg(0))
	}
	if e.Perm == "ask" {
		e.Perm = office.PermAsk
	}
	if e.NoSandbox && !wasOff && *confirm != name {
		return fmt.Errorf("without its sandbox, %s's shell can read and change every file you can (SSH keys, cloud and git logins included), reach any server, and change the other agents' work and sb itself. Only the guard on its file tools and the office's control files stay. To go on: sb edit %s --no-sandbox --confirm %s", name, name, name)
	}
	if *clr != "" {
		p, err := policy.Load(h)
		if err != nil || p == nil {
			return errors.New("this office has no policy: sb policy init")
		}
		if err := policy.SetClearance(h, p, name, *clr, policyWho()); err != nil {
			return err
		}
	}
	msg, err := office.Edit(c, h, name, e)
	if err != nil {
		return err
	}
	fmt.Println(msg)
	return nil
}

// ---- Fields shared by the hire and edit forms ----

const (
	fEngine = "Engine"
	fModel  = "Model"
	fEffort = "Effort"
	fPerm   = "Permissions"
	fBlock  = "Blocked tools"
	fFolder = "Folder"
	fAlso   = "Also writes in"
	fSand   = "Sandbox"
	fSure   = "Type its name"
	fClear  = "Clearance"
)

func withHint(f field, hint string) field { f.hint = hint; return f }

// engineField lists the engines and says which are missing here.
func engineField(cur string) field {
	f := selectField(fEngine, engineKinds, cur)
	for _, k := range f.opts {
		l := k
		if !office.EngineInstalled(k) {
			l += "  (not installed: , says how)"
		}
		f.labels = append(f.labels, l)
	}
	return f
}

// modelOptions are an engine's models; the first is its default.
func modelOptions(kind string) (ids, labels []string) {
	ids, labels = []string{""}, []string{"Default (what " + kind + " uses)"}
	for _, c := range append(append([]office.ModelChoice{}, office.Models(kind)...), office.LocalModels(kind)...) {
		ids, labels = append(ids, c.ID), append(labels, c.Label)
	}
	return
}

func modelField(kind, cur string) field {
	f := field{label: fModel, kind: fSelect, free: true}
	f.opts, f.labels = modelOptions(kind)
	f.pick(cur)
	return f
}

// syncEngine makes the fields that depend on the engine follow it. was*
// are what the agent has with its current engine.
func syncEngine(wasKind, wasModel, wasEffort string) func(md *modal) {
	return func(md *modal) {
		kind := md.val(fEngine)
		if md.named(fEngine) == nil {
			kind = wasKind
		}
		if f := md.named(fModel); f != nil {
			f.opts, f.labels = modelOptions(kind)
			f.opt, f.na = 0, ""
			if kind == wasKind {
				f.pick(wasModel)
			}
			if !office.TakesModel(kind) {
				f.na = "set it in " + kind + "'s own config"
			}
		}
		if f := md.named(fEffort); f != nil {
			f.opts, f.labels = append([]string{""}, office.Efforts(kind)...), append([]string{"Default"}, office.Efforts(kind)...)
			f.opt, f.na = 0, ""
			if len(f.opts) == 1 {
				f.na = kind + " has no effort setting"
			} else if kind == wasKind {
				f.pick(wasEffort)
			}
		}
		for _, l := range []string{fPerm, fBlock, fSand} {
			if f := md.named(l); f != nil {
				f.na = ""
				if kind != "claude" {
					f.na = "claude only: " + kind + " asks its own way, inside the sandbox"
				}
			}
		}
	}
}

func permField(cur string) field {
	return field{label: fPerm, kind: fSelect, opts: []string{office.PermAuto, office.PermAsk, office.PermEdits, office.PermNever},
		labels: []string{"Auto: a check by Claude, asks when in doubt", "Asks before it edits or runs", "Edits files, asks for the rest", "Never asks"},
		opt:    map[string]int{office.PermAsk: 1, office.PermEdits: 2, office.PermNever: 3}[cur],
		hint:   "a worker asks through the orchestrator; the sandbox stays on in all"}
}

func sandField(off bool) field {
	f := field{label: fSand, kind: fSelect, opts: []string{"on", "off"},
		labels: []string{"On: its shell runs in an OS sandbox", "Off: its shell runs like yours (dangerous)"},
		hint:   "off only for a task that needs it; turn it back on after"}
	if off {
		f.opt = 1
	}
	return f
}

func effortField() field {
	return withHint(field{label: fEffort, kind: fSelect, opts: []string{""}}, "how hard it thinks: more costs more")
}

// openEdit is an agent's form: all the human can change about it.
func (m *tuiModel) openEdit(name string) {
	if m.h == nil {
		return
	}
	e, err := office.CurrentEdit(m.h, name)
	if err != nil {
		m.status, m.bad = err.Error(), true
		if m.solo {
			m.modal = newText("Edit", []string{err.Error()})
		}
		return
	}
	god := m.h.Office().Orchestrator == name
	var tildes []string
	for _, p := range strings.Split(e.Folders, ",") {
		if p = strings.TrimSpace(p); p != "" {
			tildes = append(tildes, tilde(p))
		}
	}
	also := strings.Join(tildes, ", ")
	fs := []field{withHint(textField("Name shown", e.Display, name), "what the sidebar and the views call it; its address stays "+name),
		withHint(textField("Role", e.Role, "what it does, e.g. backend dev"), "shown under its name in the sidebar")}
	if !god {
		f := withHint(engineField(e.Kind), "another engine starts a new session")
		f.onChange = syncEngine(e.Kind, e.Model, e.Effort)
		fs = append(fs, f)
	}
	fs = append(fs, withHint(modelField(e.Kind, e.Model), "Enter lists them; the last row takes any name"), effortField(), permField(e.Perm),
		withHint(areaField("Goal", e.Goal, "standing goal (optional)"), "what it works towards in every task"),
		withHint(areaField("Instructions", e.Instructions, "how it should work, what to avoid… (optional)"), "added to its role prompt; the Prompt tab shows it whole"),
		withHint(textField(fBlock, e.Blocked, "e.g. WebFetch, Bash(git push:*)"), "Claude Code tool names or rules, comma separated"),
		withHint(textField(fAlso, also, "no other folder"), "whole paths, comma separated: they open its sandbox there"),
		sandField(e.NoSandbox), withHint(textField(fSure, "", "only to turn the sandbox off"), "turning it off: its shell can read and change all you can, keys and logins included"))
	fs = append(fs, accessFields(m.h, name, e)...) // otui_access.go
	pol, _ := policy.Load(m.h)
	clr0 := ""
	if pol != nil {
		clr0 = policy.ClearanceOf(m.h, pol, name)
		fs = append(fs, withHint(selectField(fClear, levelNames(pol), clr0), "what it may read and handle (sensitivity zones); applies at its next start; only you set it"))
	}
	if !god {
		fs = append(fs, withHint(textField(fFolder, tilde(e.Cwd), ""), "another folder starts a new session"))
	}
	hasWT := office.Worktree(m.h, name) != ""
	if hasWT {
		aw := office.AgentWorktreeSettings(m.h, name)
		fs = append(fs, withHint(textField(fWTSetup, aw.Setup, "the office's (sb worktree config)"), "run in its worktree before it starts (u in Changes reruns it)"),
			withHint(textField(fWTTeardown, aw.Teardown, "the office's (sb worktree config)"), "run before its worktree is removed"))
	}
	m.modal = newForm("Edit "+hive.Clean(name, 32), fs, func(m *tuiModel, _ []string) tea.Cmd {
		md, n := m.modal, e
		n.Role, n.Goal, n.Instructions, n.Display = md.val("Role"), md.val("Goal"), md.val("Instructions"), md.val("Name shown")
		n.Model, n.Effort, n.Perm, n.Blocked = md.val(fModel), md.val(fEffort), md.val(fPerm), md.val(fBlock)
		if n.Model != "" && md.named(fModel).na != "" {
			n.Model = ""
		}
		if _, err := office.ParseTools(n.Blocked); err != nil {
			return md.fail(fBlock, err.Error())
		}
		if v := md.val(fAlso); v != also {
			var ps []string
			for _, p := range strings.Split(v, ",") {
				if p = strings.TrimSpace(p); p != "" {
					ps = append(ps, expandPath(p, e.Cwd))
				}
			}
			n.Folders = strings.Join(ps, ", ")
			if _, err := office.ParseFolders(m.h, name, n.Folders); err != nil {
				return md.fail(fAlso, err.Error())
			}
		}
		n.NoSandbox = md.val(fSand) == "off" && md.named(fSand).na == ""
		acc, aerr := accessValues(md, e)
		if aerr != nil {
			return md.fail(fGitRules, aerr.Error())
		}
		n.SSH, n.GitSSH, n.Web, n.Docker = acc.SSH, acc.GitSSH, acc.Web, acc.Docker
		if n.NoSandbox && !e.NoSandbox && md.val(fSure) != name {
			return md.fail(fSure, "type "+name+" to run it without its sandbox: its shell can then read and change every file you can (SSH keys, cloud and git logins), reach any server, and change the other agents' work. Only the guard on its file tools and the office's control files stay")
		}
		if !god {
			n.Kind = md.val(fEngine)
			if n.Kind != e.Kind && !office.EngineInstalled(n.Kind) {
				return md.fail(fEngine, n.Kind+" is not installed: the Setup view (,) says how")
			}
			if v := md.val(fFolder); v != tilde(e.Cwd) {
				if n.Cwd = expandPath(v, e.Cwd); !isDir(n.Cwd) {
					return md.fail(fFolder, n.Cwd+" is not a folder")
				}
			}
		}
		if hasWT {
			if err := office.SetAgentWorktreeSettings(m.h, name, md.val(fWTSetup), md.val(fWTTeardown)); err != nil {
				return md.fail(fWTSetup, err.Error())
			}
		}
		newClr := ""
		if pol != nil {
			newClr = md.val(fClear)
		}
		m.status = "saving " + name + "…"
		return m.run(func() statusMsg {
			if pol != nil && newClr != clr0 {
				if err := policy.SetClearance(m.h, pol, name, newClr, policyWho()); err != nil {
					return failed("clearance: " + err.Error())
				}
			}
			if md.named(fGitRules) != nil {
				if err := office.SetGitRules(m.h, name, acc.GitRules); err != nil {
					return failed("git rules: " + err.Error())
				}
			}
			msg, err := office.Edit(m.c, m.h, name, n)
			if err != nil {
				return failed("edit: " + err.Error())
			}
			return statusMsg{text: msg, reload: true}
		})
	})
	m.modal.ok = "Save"
	syncEngine(e.Kind, e.Model, e.Effort)(m.modal)
	m.modal.first = strings.Join(m.modal.values(), "\x00")
}

// pickAgent asks which agent, then runs do with it (with one agent: it).
func (m *tuiModel) pickAgent(title string, do func(m *tuiModel, name string)) {
	if m.h == nil {
		return
	}
	var items []menuItem
	for i, n := range office.Order(m.h) {
		e, err := office.CurrentEdit(m.h, n)
		if err != nil {
			continue
		}
		engine := e.Kind
		if e.Model != "" {
			engine += "/" + e.Model
		}
		items = append(items, menuItem{strings.Join([]string{fit(n, 14), fit(hive.Clean(e.Role, 60), 24), hive.Clean(engine, 40)}, " "), itoa(i + 1),
			func(m *tuiModel) tea.Cmd { do(m, n); return nil }})
	}
	if len(items) == 0 {
		m.modal = newText(title, []string{"Nobody works here yet: a hires an agent."})
		return
	}
	m.modal = newMenu(title, items)
}

// openAccess: the connectors and office skills one agent has.
func (m *tuiModel) openAccess(name string) {
	if m.h == nil {
		return
	}
	conns, err := office.LoadConnectors(m.h)
	if err != nil {
		m.status, m.bad = err.Error(), true
		return
	}
	sk, err := skills.Load(m.h)
	if err != nil {
		m.status, m.bad = err.Error(), true
		return
	}
	var ids, dirs []string
	for id := range conns {
		ids = append(ids, id)
	}
	for d := range sk.Skills {
		dirs = append(dirs, d)
	}
	sort.Strings(ids)
	sort.Strings(dirs)
	if len(ids)+len(dirs) == 0 {
		m.modal = newText("What "+hive.Clean(name, 32)+" may use", []string{"This office has no connectors and no skills of its own yet.", "",
			"9 opens Connectors (GitHub, Slack, Notion…), 0 opens Skills. What you add there can be given to each agent here."})
		return
	}
	var fs []field
	for _, id := range ids {
		f := field{label: "⇄ " + hive.Clean(id, 40), kind: fSelect, opts: []string{office.AccessNone, office.AccessRead, office.AccessFull}, labels: []string{"No", "Read only", "Read and write"},
			hint: "connector"}
		f.pick(conns[id].Level(name))
		if conns[id].Everyone() {
			f.hint = "everyone has it, also future agents; No here gives it by name to the others only"
		}
		fs = append(fs, f)
	}
	for _, d := range dirs {
		fs = append(fs, toggleField("✦ "+hive.Clean(sk.Skills[d].Name, 40), sk.Skills[d].Reaches(name), "skill"))
	}
	h := m.h
	m.modal = newForm("What "+hive.Clean(name, 32)+" may use", fs, func(m *tuiModel, v []string) tea.Cmd {
		return m.run(func() statusMsg {
			members := h.Members()
			for i, id := range ids {
				c := conns[id]
				if c.Level(name) == v[i] {
					continue
				}
				c.GrantTo(name, v[i], members)
				if err := saveConnector(h, id, &c); err != nil {
					return failed("connector " + id + ": " + err.Error())
				}
			}
			for i, d := range dirs {
				if err := office.SkillTo(h, d, name, v[len(ids)+i] == "y", members); err != nil {
					return failed("skill " + d + ": " + err.Error())
				}
			}
			return statusMsg{text: "saved: " + name + " has it on its next start (r restarts it)", reload: true}
		})
	})
	m.modal.ok = "Save"
}

// ---- The office's settings ----

// openSettings edits the office itself: its project and its limits.
func (m *tuiModel) openSettings() {
	if m.h == nil {
		return
	}
	o := m.h.Office()
	num := func(v float64) string {
		if v == 0 {
			return ""
		}
		return strconv.FormatFloat(v, 'f', -1, 64)
	}
	pw := o.Powers()
	m.modal = newForm("Settings of office "+hive.Clean(m.h.Name(), 32), append([]field{
		withHint(textField("Project folder", tilde(o.Project), "none"), "where new agents work unless you say otherwise"),
		withHint(textField("More project folders", tildeList(o.Projects), "none"), "other repositories of the product (comma separated): the orchestrator may hire there too"),
		toggleField("Hire without asking", o.AutoApproveHires, "the orchestrator's hires start without your approval"),
		withHint(textField("Daily cap, agent", num(o.CostCapUSD), "no cap"), "USD one agent may spend a day; it stops there"),
		withHint(textField("Daily cap, office", num(o.OfficeCapUSD), "no cap"), "USD the whole office may spend a day"),
		toggleField("God: start and stop", pw.Start, "the orchestrator starts, stops and restarts agents by itself"),
		toggleField("God: edit agents", pw.Edit, "role, goal, instructions, engine, model and effort"),
		toggleField("God: pause", pw.Pause, "pause and resume an agent or the whole office"),
		toggleField("God: fire", pw.Fire, "fire an agent (its folder is archived)"),
		toggleField("God: folders", pw.Folders, "change an agent's folder and the folders it may write in"),
		toggleField("God: permissions", pw.Perms, "change an agent's permission mode (never an agent's sandbox: only you)"),
		toggleField("God: Docker", pw.Docker, "give an agent Docker through the office (read or manage), when hiring it and after"),
		toggleField("God: git over SSH", pw.Git, "give an agent git over SSH to its project's remotes, read or write (never main, master or deletes), and read to the other project folders' remotes, when hiring it and after"),
		withHint(selectField("Breaker ladder", []string{"steer", "halt", "stop"}, orDefaultStr(o.BreakerLadder, "steer")), "a breaker signal (error storm, token velocity, no progress) warns, steers, then halts or stops the agent"),
		toggleField("Graceful close", o.GracefulClose, "closing and stop-all run closing time first: agents save their work and ACK"),
		withHint(textField("Usage alerts at", o.UsageAlerts, "80,95"), "a toast when a plan's 5-hour or weekly window passes these percentages; off for none"),
	}, roleModelFields(o)...), func(m *tuiModel, v []string) tea.Cmd {
		moreIn := v[1]
		v = append(v[:1:1], v[2:]...) // the rest as before
		project := o.Project
		if strings.TrimSpace(v[0]) == "" {
			project = ""
		} else if v[0] != tilde(o.Project) {
			base, _ := os.UserHomeDir()
			project = expandPath(v[0], base)
			if !isDir(project) {
				return m.modal.fail("Project folder", project+" is not a folder")
			}
			if err := office.CheckCwd(m.h, project, ""); err != nil {
				return m.modal.fail("Project folder", err.Error())
			}
		}
		var caps [2]float64
		for i := range caps {
			t := strings.TrimPrefix(strings.TrimSpace(v[2+i]), "$")
			if t == "" {
				continue
			}
			f, err := strconv.ParseFloat(strings.Replace(t, ",", ".", 1), 64)
			if err != nil || !(f >= 0 && f < 1e6) {
				m.modal.err = "a cap is an amount in USD, or empty for none"
				m.modal.focusField(3 + i)
				return nil
			}
			caps[i] = f
		}
		alerts := strings.TrimSpace(v[14])
		if _, err := hive.ParseUsageAlerts(alerts); alerts != "" && err != nil {
			return m.modal.fail("Usage alerts at", err.Error())
		}
		base, _ := os.UserHomeDir()
		var more []string
		for _, d := range strings.Split(moreIn, ",") {
			if d = strings.TrimSpace(d); d == "" {
				continue
			}
			d = expandPath(d, base)
			if !isDir(d) {
				return m.modal.fail("More project folders", d+" is not a folder")
			}
			if err := office.CheckCwd(m.h, d, ""); err != nil {
				return m.modal.fail("More project folders", err.Error())
			}
			more = append(more, d)
		}
		auto := v[1] == "y"
		p := hive.GodPowers{Start: v[4] == "y", Edit: v[5] == "y", Pause: v[6] == "y", Fire: v[7] == "y", Folders: v[8] == "y", Perms: v[9] == "y", Docker: v[10] == "y", Git: v[11] == "y"}
		roles, bad, err := roleModelValues(v[15:])
		if err != nil {
			return m.modal.fail(bad, err.Error())
		}
		return m.saveOffice("office settings saved", func(o *hive.Office) {
			o.Project, o.AutoApproveHires, o.CostCapUSD, o.OfficeCapUSD = project, auto, caps[0], caps[1]
			o.Projects = more
			o.BreakerLadder, o.GracefulClose = v[12], v[13] == "y"
			o.RoleModels = roles
			o.UsageAlerts = alerts
			if p != o.Powers() {
				o.GodPowers = &p
			}
		})
	})
	m.modal.ok = "Save"
}

// openRules edits the house rules, part of every agent's role prompt.
func (m *tuiModel) openRules() {
	if m.h == nil {
		return
	}
	m.modal = newForm("House rules", []field{withHint(areaField("For every agent", m.h.Office().Instructions, "e.g. answer in Spanish; never push to main…"),
		"in the role prompt of every agent from its next start")}, func(m *tuiModel, v []string) tea.Cmd {
		rules := office.CleanText(v[0], 8000)
		return m.saveOffice("house rules saved: agents take them on their next start", func(o *hive.Office) { o.Instructions = rules })
	})
	m.modal.ok = "Save"
}

func (m *tuiModel) saveOffice(done string, fn func(o *hive.Office)) tea.Cmd {
	return tea.Sequence(m.run(func() statusMsg {
		if err := m.h.UpdateOffice(fn); err != nil {
			return failed("settings: " + err.Error())
		}
		return statusMsg{text: done, reload: true}
	}), m.checkSetup())
}

// tildeList: folders as the human typed them, comma separated.
func tildeList(dirs []string) string {
	out := make([]string, len(dirs))
	for i, d := range dirs {
		out[i] = tilde(d)
	}
	return strings.Join(out, ", ")
}
