package main

// Setup (","): the office's settings, and what this machine has or lacks
// (sandbox, meaning search, shortcuts, engines), each with what it is for
// and the command that gets it. Enter edits a setting, or opens a tab that
// runs the command: it is seen, and a password is typed there.

import (
	"fmt"
	"os"
	"os/exec"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/memory"
	"scranton-branch-herdr/internal/office"
	"scranton-branch-herdr/internal/phone"
	"scranton-branch-herdr/internal/sandbox"
)

type setupItem struct {
	name, value string
	state       string // "ok", "missing" (needed), "optional" (could be had), "" (a setting)
	help        string
	cmd         string // gets it
	edit        func(m *tuiModel)
}

// machineMsg is what checkMachine found.
type machineMsg struct{ items []setupItem }

const sidebarRows = `[ui.sidebar.agents]
rows = [["state_icon", "agent", "$sb_inbox", "$sb_cost"], ["$sb_role", "$sb_limit", "$sb_task"]]`

// engineInstall: each engine's own install command (the app's
// agentProvider.ts installCommand; claude's native installer).
var engineInstall = map[string]string{
	"claude": "curl -fsSL https://claude.ai/install.sh | bash", "codex": "npm install -g @openai/codex", "gemini": "npm install -g @google/gemini-cli",
	"opencode": "npm install -g opencode-ai@latest", "crush": "npm install -g @charmland/crush",
	"pi": "npm install -g --ignore-scripts @earendil-works/pi-coding-agent", "copilot": "npm install -g @github/copilot",
}

// osPackages is the command that installs system packages here.
func osPackages(apt, dnf, pacman, brew string) string {
	for _, p := range []struct{ bin, cmd, pk string }{
		{"apt-get", "sudo apt-get update && sudo apt-get install -y ", apt}, {"dnf", "sudo dnf install -y ", dnf},
		{"pacman", "sudo pacman -S --needed ", pacman}, {"brew", "brew install ", brew}} {
		if _, err := exec.LookPath(p.bin); err == nil && p.pk != "" {
			return p.cmd + p.pk
		}
	}
	return ""
}

func has(bin string) bool { _, err := exec.LookPath(bin); return err == nil }

// checkMachine looks at what is installed. It runs no CLI but the sandbox
// probe.
func checkMachine(hiveRoot string) []setupItem {
	office.ForgetEngines()
	var out []setupItem
	add := func(it setupItem) { out = append(out, it) }

	k, _ := sandbox.Available()
	sb := setupItem{name: "Sandbox", value: string(k), state: "ok", help: "Keeps each agent inside its folder. Without it sb refuses to start agents."}
	if k == sandbox.None {
		sb.value, sb.state, sb.cmd = "not installed", "missing", osPackages("bubblewrap socat", "bubblewrap socat", "bubblewrap socat", "")
	} else if err := sandbox.Probe(); err != nil {
		sb.value, sb.state, sb.help = "installed, blocked by the system", "missing", sb.help+" "+err.Error()
	}
	add(sb)

	p := memory.OpenPalace(hiveRoot)
	mp := setupItem{name: "Search by meaning", value: "MemPalace", state: "ok",
		help: "MemPalace finds memories by what they mean, not only by their words. It runs on this machine, sends nothing out, and takes about a minute to install. Optional: without it, search goes by words."}
	if !p.Installed() {
		mp.value, mp.state = "MemPalace not installed: search by words", "optional"
		switch {
		case has("uv"):
			mp.cmd = "uv tool install mempalace"
		case has("pipx"):
			mp.cmd = "pipx install mempalace"
		default:
			if c := osPackages("pipx", "pipx", "python-pipx", "pipx"); c != "" {
				mp.cmd = c + " && pipx install mempalace"
			}
		}
		if mp.cmd != "" {
			mp.cmd += " && " + shellSB() + " memory download-model"
		}
	} else if !p.ModelReady() {
		mp.value, mp.state, mp.cmd = "MemPalace without its language model", "optional", shellSB()+" memory download-model"
		mp.help += " Its model is downloaded once."
	}
	add(mp)

	cfg, _ := os.ReadFile(herdrConfigPath(nil))
	keys := setupItem{name: "Alt shortcuts", value: "installed", state: "ok", help: "Alt+1..9 goes to an agent, Alt+d here, Alt+e edits the agent in front of you. Kept in herdr's config.toml, with a backup of it."}
	if !strings.Contains(string(cfg), keysBegin) {
		keys.value, keys.state, keys.cmd = "not installed", "optional", shellSB()+" keys install"
	} else if !strings.Contains(string(cfg), strings.TrimSpace(keysBlock(true))) && !strings.Contains(string(cfg), strings.TrimSpace(keysBlock(false))) {
		keys.value, keys.state, keys.cmd = "from an older sb", "optional", shellSB()+" keys install"
	}
	add(keys)

	side := setupItem{name: "Sidebar details", value: "on", state: "ok", help: "herdr's sidebar shows each agent's role, task, mail and cost."}
	if !strings.Contains(string(cfg), "$sb_role") {
		side.value, side.state = "off", "optional"
		side.help += " Add this to " + tilde(herdrConfigPath(nil)) + " and run herdr server reload-config:\n" + sidebarRows
	}
	add(side)

	core := setupItem{name: "Phone: herdr-core", value: "installed", state: "ok", help: "The part of herdr its phone app talks to. Turn Phone app on, above, once it is here."}
	if phone.Bin() == "" {
		core.value, core.state, core.cmd = "not installed", "optional", coreInstall
	}
	add(core)

	for _, kind := range engineKinds {
		it := setupItem{name: "Engine " + kind, value: "installed", state: "ok", help: "Sign in once: run it in a shell of yours, outside an agent."}
		if !office.EngineInstalled(kind) {
			it.value, it.state, it.cmd = "not installed", "optional", engineInstall[kind]
			if kind == "claude" {
				it.state = "missing"
			}
			if strings.HasPrefix(it.cmd, "npm ") && !has("npm") {
				it.help = "It needs Node.js (npm) first. " + it.help
			}
			if it.cmd == "" {
				it.help = "Its own site says how to install it. " + it.help
			}
		}
		add(it)
	}
	// What sb doctor checks beyond these (herdr, the plugin link, sb's
	// build, gateways, stale supervisors).
	out = append(out, doctorSetupItems()...)
	return out
}

// shellSB is this sb, quoted for a shell line.
func shellSB() string { return "'" + strings.ReplaceAll(sbBin(), "'", `'\''`) + "'" }

// togglePhone turns the phone app's entries on or off.
func (m *tuiModel) togglePhone() {
	c, h := m.c, m.h
	if h.Office().Phone {
		if err := h.UpdateOffice(func(o *hive.Office) { o.Phone = false }); err != nil {
			m.status, m.bad = "phone: "+err.Error(), true
			return
		}
		m.status = "phone off: its entries close; the agents go on"
		return
	}
	if phone.Bin() == "" {
		m.status, m.bad = "herdr-core is missing: \"Phone: herdr-core\" below gets it", true
		return
	}
	m.modal = newConfirm("Phone app", "Show this office in herdr's phone app? It keeps a terminal per agent in herdr-core. Nothing new listens on the network: the phone gets in over your own SSH.", func(m *tuiModel) tea.Cmd {
		return m.run(func() statusMsg {
			msg, err := phoneOn(c, h)
			if err != nil {
				return failed("phone: " + err.Error())
			}
			return statusMsg{text: msg, reload: true}
		})
	})
	m.modal.ok = "Turn on"
}

func (m *tuiModel) checkSetup() tea.Cmd {
	root := ""
	if m.h != nil {
		root = m.h.Root
	}
	return func() tea.Msg { return machineMsg{checkMachine(root)} }
}

// setupItems: the office's settings, then the machine.
func (m *tuiModel) setupItems() []setupItem {
	var out []setupItem
	if m.h != nil {
		o := m.h.Office()
		usd := func(v float64) string {
			if v <= 0 {
				return "no cap"
			}
			return fmt.Sprintf("$%.2f a day", v)
		}
		settings := func(m *tuiModel) { m.openSettings() }
		out = append(out,
			setupItem{name: "House rules", value: orDefaultStr(strings.ReplaceAll(o.Instructions, "\n", " · "), "none"), edit: func(m *tuiModel) { m.openRules() },
				help: "Your words in the role prompt of every agent: language, style, what never to do."},
			setupItem{name: "Project folder", value: orDefaultStr(tilde(o.Project), "none"), edit: settings, help: "Where new agents work unless you say otherwise."},
			setupItem{name: "More project folders", value: orDefaultStr(tildeList(o.Projects), "none"), edit: settings, help: "Other repositories of the product (a backend beside the frontend): the orchestrator may hire there too. sb office project add DIR."},
			setupItem{name: "Hires", value: map[bool]string{true: "start without asking", false: "wait for your approval"}[o.AutoApproveHires], edit: settings,
				help: "What happens when the orchestrator asks for a new agent."},
			setupItem{name: "Cap per agent", value: usd(o.CostCapUSD), edit: settings, help: "An agent that reaches it stops until tomorrow, or until you reset it in Cost."},
			setupItem{name: "Cap for the office", value: usd(o.OfficeCapUSD), edit: settings, help: "All agents together."},
			setupItem{name: "Long notes", value: map[bool]string{true: "summarized when they grow", false: "left as they are"}[memory.Settings(m.h).On], edit: func(m *tuiModel) { m.openCondense() },
				help: "A long memory.md is summarized by a small model. It spends your tokens and can be turned off."},
			setupItem{name: "API keys", value: keysSummary(), edit: func(m *tuiModel) { m.openKeys() },
				help: "Keys of the model providers, for engines that read them (OpenCode, Crush, pi, Qwen). This computer's, for every office; never shown again, never in a file agents can read."},
			setupItem{name: "Variables", value: envSummary(m.h), edit: func(m *tuiModel) { m.openEnv() },
				help: "Environment variables of the agents (not secret), at their next start. NAME=value, one per line; @agent,agent at the end limits one to them."},
			setupItem{name: "Secrets & runners", value: vaultSummary(m.h), edit: func(m *tuiModel) { m.openVault() },
				help: "Secrets agents can use but never see. A runner is a command you define (tests against a database, a deploy) with the secrets it gets: an agent runs it by name and gets the output with every secret masked. The Secrets view (V) has them all: Enter goes there."},
			setupItem{name: "Sensitivity zones", value: policySummary(m.d.Policy), edit: func(m *tuiModel) { m.openPolicy() },
				help: "Confidentiality levels from your company AI policy: which agent is cleared for which, what each level may run on, the AI gateway that swaps PII for placeholders, and mail held for your sign-off. Enter opens it; sb policy is the command."},
			setupItem{name: "Phone app", value: map[bool]string{true: "on: the agents are in Herdr Mobile", false: "off"}[o.Phone], edit: func(m *tuiModel) { m.togglePhone() },
				help: "Shows this office in herdr's phone app. The phone gets in over SSH: whoever can do that controls this computer as you do. Use a key and a private network such as Tailscale, never an open port."})
	}
	return append(out, m.machine...)
}

// setupMissing counts what is needed and lacking.
func (m *tuiModel) setupMissing() int {
	n := 0
	for _, it := range m.machine {
		if it.state == "missing" {
			n++
		}
	}
	return n
}

func (m *tuiModel) setupKey(k string) (tea.Cmd, bool) {
	its := m.setupItems()
	i := m.sel[navSetup]
	switch k {
	case "R":
		m.status = "looking again…"
		return m.checkSetup(), true
	case "enter", "e":
		if i >= len(its) {
			return nil, true
		}
		it := its[i]
		switch {
		case it.edit != nil:
			it.edit(m)
		case it.cmd != "":
			m.modal = newConfirm("Get it: "+it.name, "This opens a tab that runs:\n\n"+it.cmd, func(m *tuiModel) tea.Cmd { return m.runInTab(it.name, it.cmd) })
			m.modal.ok = "Run it"
		case it.state == "ok":
			m.status = it.name + " is there: nothing to do"
		default:
			m.status = "nothing to run: see below"
		}
		return nil, true
	}
	return nil, false
}

// runInTab runs a shell line in a new tab, in front of the human.
func (m *tuiModel) runInTab(label, line string) tea.Cmd {
	c, ws := m.c, m.ctx.WorkspaceID
	return m.run(func() statusMsg {
		home, _ := os.UserHomeDir()
		script := line + "\nrc=$?\necho\nif [ $rc = 0 ]; then echo \"Done. Enter closes this tab.\"; else echo \"It failed (exit $rc). Enter closes this tab.\"; fi\nread -r _"
		pane, err := c.NewTabWithPane(ws, label, herdr.LayoutPane{Command: []string{"bash", "-lc", script}, Cwd: home})
		if err != nil {
			return failed(label + ": " + err.Error())
		}
		if ps, err := c.Panes(""); err == nil {
			for _, p := range ps {
				if p.PaneID == pane {
					_ = c.Call("tab.focus", map[string]any{"tab_id": p.TabID}, nil)
				}
			}
		}
		return statusMsg{text: label + ": running in its own tab; R here looks again"}
	})
}

func (m *tuiModel) viewSetup(x0, y0, w, h int) []string {
	its := m.setupItems()
	cw := w - 4
	sel := m.sel[navSetup]
	var help []string
	if sel < len(its) {
		it := its[sel]
		for _, p := range strings.Split(it.help, "\n") {
			for _, l := range wrapText(p, cw, 0) {
				help = append(help, stDim.Render(l))
			}
		}
		if it.cmd != "" {
			for _, l := range wrapText("$ "+it.cmd, cw, 0) {
				help = append(help, stGold.Render(l))
			}
		}
	}
	label := "Edit"
	if sel < len(its) && its[sel].edit == nil {
		label = "Install"
	}
	btns, zs := flowButtons([]btnSpec{{"⏎", label, "vk:enter", true}, {"R", "Look again", "vk:R", false}}, cw)
	dh := min(len(help)+len(btns)+3, max(h/2, 5))
	lh := h - dh
	var body []string
	var ids []int // the item of each line (-1: a heading)
	group := ""
	for i, it := range its {
		g := "This office"
		if it.edit == nil {
			g = "This machine"
		}
		if g != group {
			if group != "" {
				body, ids = append(body, ""), append(ids, -1)
			}
			body, ids, group = append(body, stGold.Render(g)), append(ids, -1), g
		}
		mark := "  "
		val := it.value
		switch it.state {
		case "ok":
			mark = fg(colSuccess).Render("✓ ")
		case "missing":
			mark, val = fg(colBlocked).Bold(true).Render("✗ "), fg(colBlocked).Render(val)
		case "optional":
			mark, val = stGold.Render("○ "), stDim.Render(val)
		}
		line := "  " + mark + fit(it.name, 20) + val
		if i == sel {
			line = selLine(line, cw)
		}
		body, ids = append(body, line), append(ids, i)
	}
	if m.machine == nil {
		body, ids = append(body, "", stFaint.Render("  looking at what is installed…")), append(ids, -1, -1)
	}
	room := max(lh-2, 1)
	at := 0
	for l, i := range ids {
		if i == sel {
			at = l
		}
	}
	top := listTop(at, len(body), room)
	if at <= 2 {
		top = 0
	}
	for l := top; l < min(top+room, len(ids)); l++ {
		if ids[l] >= 0 {
			m.z.add(x0+1, y0+1+l-top, w-2, 1, "setup:"+itoa(ids[l]))
		}
	}
	m.z.add(x0, y0, w, lh, "scroll:list")
	out := panel("Setup", w, lh, body[top:min(top+room, len(body))], true, 1)
	keep := dh - 2 - len(btns) - 1
	if len(help) > keep {
		help = help[:max(keep, 0)]
	}
	for len(help) < keep {
		help = append(help, "")
	}
	help = append(help, "")
	m.addZones(x0+2, y0+lh+1+len(help), zs)
	name := "Detail"
	if sel < len(its) {
		name = its[sel].name
	}
	return append(out, panel(name, w, dh, append(help, btns...), false, 1)...)
}
