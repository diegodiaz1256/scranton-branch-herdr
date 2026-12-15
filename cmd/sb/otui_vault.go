package main

// The vault's dialogs (office/vault.go), opened from the Secrets view
// (otui_secrets.go): a secret variable (a value typed once, never shown
// again, a 1Password reference or a variable of sb's own environment), a
// runner, and what agents wait for: a run to approve, a runner they
// propose.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"scranton-branch-herdr/internal/connect"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

// vaultSummary is the Setup row's value.
func vaultSummary(h *hive.Hive) string {
	s := plural(len(office.LoadSecrets(h)), "secret") + " · " + plural(len(office.LoadRunners(h)), "runner")
	if n := len(office.RunnerAsks(h)); n > 0 {
		s += " · " + strconv.Itoa(n) + " WAITING FOR YOU"
	}
	return s
}

func splitNames(s string) []string {
	var out []string
	for _, x := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' }) {
		if x = strings.TrimSpace(x); x != "" {
			out = append(out, x)
		}
	}
	return out
}

// openVault: the Secrets view (Setup's row and older shortcuts land here).
func (m *tuiModel) openVault() {
	if m.h == nil {
		return
	}
	m.modal = nil
	m.setNav(navSecrets)
}

// backToVault: Esc in a vault dialog goes back to the view.
func backToVault(m *tuiModel) { m.refreshVault() }

// vaultDone: a vault dialog saved; the view shows the outcome.
func (m *tuiModel) vaultDone(status string) {
	m.status, m.bad = status, false
	m.modal = nil
	m.refreshVault()
}

// openSecretForm adds (nil) or changes a secret. The value box is masked
// and starts empty: an existing value is never shown, empty keeps it.
func (m *tuiModel) openSecretForm(v *office.SecretVar) {
	name, kind, agents, note, ph := "", "secret", "", "", "the value (never shown again)"
	if v != nil {
		name, kind, agents, note = v.Name, v.Kind, strings.Join(v.Agents, ","), v.Note
		ph = "set · empty keeps it"
		if v.Kind != "secret" {
			ph = v.Ref
		}
	}
	title := "Add a secret"
	if v != nil {
		title = "Secret " + v.Name
	}
	m.modal = newForm(title, []field{
		withHint(textField("Name", name, "STRIPE_KEY"), "the environment variable a runner gets"),
		withHint(selectField("Kind", []string{"secret", "op", "env"}, kind), "secret: a value stored on this computer (0600, no agent can read it) · op: a 1Password reference · env: a variable of the shell sb runs in; both read when used"),
		withHint(secretField("Value", "", ph), "secret: the value · op: op://vault/item/field · env: env:NAME"),
		withHint(textField("Agents", agents, "every agent"), "whose runners may use it: names, comma separated (empty: every agent)"),
		textField("Note", note, "optional"),
	}, func(m *tuiModel, vals []string) tea.Cmd {
		md := m.modal
		n, val := strings.TrimSpace(md.val("Name")), md.named("Value").value()
		if v != nil && n != v.Name { // renamed: its value and runners follow
			if err := office.RenameSecret(m.h, v.Name, n); err != nil {
				return md.fail("Name", err.Error())
			}
		}
		var err error
		switch md.val("Kind") {
		case "op":
			if strings.TrimSpace(val) == "" && v != nil && v.Kind == "op" {
				val = v.Ref
			}
			err = office.SetOpSecret(m.h, n, val, splitNames(md.val("Agents")), md.val("Note"))
		case "env":
			if strings.TrimSpace(val) == "" && v != nil && v.Kind == "env" {
				val = v.Ref
			}
			err = office.SetEnvRefSecret(m.h, n, strings.TrimPrefix(strings.TrimSpace(val), "env:"), splitNames(md.val("Agents")), md.val("Note"))
		default:
			err = office.SetSecret(m.h, n, val, splitNames(md.val("Agents")), md.val("Note"))
		}
		if err != nil {
			label := "Value"
			if strings.Contains(err.Error(), "letters") || strings.Contains(err.Error(), "plain variable") || strings.Contains(err.Error(), "sb's") {
				label = "Name"
			}
			return md.fail(label, err.Error())
		}
		m.vaultDone("secret " + n + " saved: no agent ever sees it")
		return nil
	})
	m.modal.ok = "Save"
	m.modal.back = backToVault
}

// runRunnerNow runs it for the human and shows the masked output.
func (m *tuiModel) runRunnerNow(r office.Runner, agent string) tea.Cmd {
	h := m.h
	m.modal = nil
	m.status = "running " + r.Name + "…"
	return m.run(func() statusMsg {
		place := connect.HumanPlace(h)
		if agent != "" {
			var err error
			if place, err = office.RunnerSandbox(h, agent); err != nil {
				return failed("runner " + r.Name + ": " + err.Error())
			}
		}
		res, err := connect.ExecRunner(h, r, place, agent)
		if err != nil {
			return failed("runner " + r.Name + ": " + err.Error())
		}
		title := fmt.Sprintf("Runner %s · exit %d · %s · sandbox %s", r.Name, res.Exit, res.Duration.Round(time.Millisecond), res.Mode)
		if agent != "" {
			title += " · as " + agent
		}
		lines := []string{"in " + place.Cwd + " · secrets masked as ***", ""}
		lines = append(lines, strings.Split(strings.TrimRight(res.Output, "\n"), "\n")...)
		return statusMsg{text: fmt.Sprintf("runner %s: exit %d", r.Name, res.Exit), reload: true, report: newText(title, lines)}
	})
}

// openRunnerForm adds (nil) or edits a runner. ask: a proposal being
// approved (its missing secrets get a masked box each).
func (m *tuiModel) openRunnerForm(r *office.Runner, ask *office.RunnerAsk) {
	cur := office.Runner{Approval: office.ApproveOnChange}
	if r != nil {
		cur = *r
	}
	timeout := ""
	if cur.TimeoutSec > 0 {
		timeout = strconv.Itoa(cur.TimeoutSec)
	}
	fs := []field{
		withHint(textField("Name", cur.Name, "test-db"), "what agents call: runner_run(name)"),
		withHint(textField("Command", cur.Command, "npm run migrate"), "a shell line, run in the agent's folder inside its sandbox"),
		textField("Description", cur.Description, "optional: one line agents see"),
		withHint(textField("Secrets", strings.Join(cur.Secrets, ","), "STRIPE_KEY,DATABASE_URL"), "the secrets it gets in its environment"+knownSecrets(m.h)),
		withHint(selectField("Approval", []string{office.ApproveOnChange, office.ApproveAlways, office.ApproveNever}, cur.Approval), "on-change: ask again after the agent changed files · always: every run · never"),
		withHint(textField("Timeout", timeout, "600"), "seconds (default 600, at most 3600)"),
	}
	if ask != nil {
		for _, s := range ask.Missing {
			fs = append(fs, withHint(secretField("Value of "+s, "", "the value, or op://vault/item/field"), s+" does not exist yet: the agent never sees what you type"))
		}
	}
	title := "Add a runner"
	switch {
	case ask != nil:
		title = "Add runner proposed by " + ask.Agent
	case r != nil:
		title = "Runner " + r.Name
	}
	m.modal = newForm(title, fs, func(m *tuiModel, vals []string) tea.Cmd {
		md := m.modal
		nr := office.Runner{Name: md.val("Name"), Command: md.val("Command"), Description: md.val("Description"),
			Secrets: splitNames(md.val("Secrets")), Approval: md.val("Approval"), Disabled: cur.Disabled}
		if t := md.val("Timeout"); t != "" {
			n, err := strconv.Atoi(t)
			if err != nil {
				return md.fail("Timeout", "seconds, a number")
			}
			nr.TimeoutSec = n
		}
		if ask != nil {
			values := map[string]string{}
			for _, s := range ask.Missing {
				values[s] = md.named("Value of " + s).value()
			}
			if err := office.AnswerProposal(m.h, ask.ID, true, &nr, values); err != nil {
				return md.fail("Command", err.Error())
			}
			m.vaultDone("runner " + nr.Name + " added: " + ask.Agent + " hears of it")
			return nil
		}
		if r != nil && nr.Name != r.Name {
			if _, taken := office.RunnerByName(m.h, nr.Name); taken {
				return md.fail("Name", nr.Name+" exists already")
			}
		}
		if err := office.SetRunner(m.h, nr); err != nil {
			return md.fail("Command", err.Error())
		}
		if r != nil && nr.Name != r.Name {
			_ = office.RemoveRunner(m.h, r.Name)
		}
		m.vaultDone("runner " + nr.Name + " saved")
		return nil
	})
	m.modal.ok = "Save"
	if ask != nil {
		m.modal.ok = "Add runner"
	}
	m.modal.back = backToVault
}

// openRunnerAsk shows what an agent waits for, with the code the command
// runs when it can tell (a script it names, a package.json script).
func (m *tuiModel) openRunnerAsk(a office.RunnerAsk) {
	lines := append(askText(a), askDiff(m.h, a)...)
	if code := runnerCode(a.Cwd, a.Runner.Command); len(code) > 0 {
		lines = append(append(lines, "", "The code it runs:"), code...)
	}
	title := "Approve a run"
	if a.Kind == "ssh" {
		title = "Approve SSH"
	}
	if a.Kind == "git" {
		title = "Approve git over SSH"
	}
	if a.Kind == "docker" {
		title = "Approve Docker"
	}
	if a.Kind == "propose" {
		title = "A proposed runner"
	}
	m.modal = newText(title, lines)
	m.modal.back = backToVault
	answer := func(allow, always bool) func(m *tuiModel) tea.Cmd {
		return func(m *tuiModel) tea.Cmd {
			var err error
			if a.Kind == "propose" {
				err = office.AnswerProposal(m.h, a.ID, allow, nil, nil)
			} else {
				err = office.AnswerRun(m.h, a.ID, allow, always)
			}
			if err != nil {
				m.status, m.bad = err.Error(), true
				m.modal = nil
				m.refreshVault()
				return nil
			}
			m.vaultDone(map[bool]string{true: "approved", false: "declined"}[allow] + ": " + a.Agent + " hears of it")
			return nil
		}
	}
	if a.Kind == "propose" {
		m.modal.btns = []modalBtn{
			{"y", "Review and add", true, func(m *tuiModel) tea.Cmd { r := a.Runner; m.openRunnerForm(&r, &a); return nil }},
			{"n", "Refuse", false, answer(false, false)},
		}
		return
	}
	m.modal.btns = []modalBtn{
		{"y", map[bool]string{true: "Allow once", false: "Run it"}[a.Kind == "ssh" || a.Kind == "git" || a.Kind == "docker"], true, answer(true, false)},
		{"a", "Always for " + a.Agent, false, answer(true, true)},
		{"n", "Decline", false, answer(false, false)},
	}
	if a.Kind == "docker" && a.Why == office.DockerApproveEvery { // every run is asked: no "always"
		m.modal.btns = append(m.modal.btns[:1], m.modal.btns[2])
	}
}

// runnerCode: the start of the files a command runs, read from the agent's
// folder for the human (display only): scripts it names by a relative path
// and the package.json script `npm run X` / `npm test` starts.
func runnerCode(cwd, command string) []string {
	if cwd == "" {
		return nil
	}
	read := func(rel string, max int) []string {
		if !filepath.IsLocal(rel) {
			return []string{"  " + rel + ": outside the agent's folder, not shown"}
		}
		f, err := os.OpenFile(filepath.Join(cwd, rel), os.O_RDONLY|syscall.O_NOFOLLOW, 0)
		if err != nil {
			return []string{"  " + rel + ": not readable"}
		}
		defer f.Close()
		b := make([]byte, 16<<10)
		n, _ := f.Read(b)
		ls := strings.Split(strings.TrimRight(string(b[:n]), "\n"), "\n")
		out := []string{"── " + rel}
		for i, l := range ls {
			if i == max {
				out = append(out, fmt.Sprintf("  … (%d more lines)", len(ls)-max))
				break
			}
			out = append(out, "  "+hive.Clean(l, 200))
		}
		return out
	}
	var out []string
	words := strings.Fields(strings.NewReplacer("&&", " ", "||", " ", ";", " ", "|", " ", "'", " ", `"`, " ").Replace(command))
	for i, w := range words {
		ext := strings.ToLower(filepath.Ext(w))
		switch {
		case scriptExt[ext] && !strings.HasPrefix(w, "-"):
			out = append(out, read(strings.TrimPrefix(w, "./"), 40)...)
		case (w == "npm" || w == "pnpm" || w == "yarn" || w == "bun") && i+1 < len(words):
			script := words[i+1]
			if script == "run" && i+2 < len(words) {
				script = words[i+2]
			}
			var pkg struct {
				Scripts map[string]string `json:"scripts"`
			}
			if b, err := os.ReadFile(filepath.Join(cwd, "package.json")); err == nil && json.Unmarshal(b, &pkg) == nil {
				if s, ok := pkg.Scripts[script]; ok {
					out = append(out, "── package.json script "+script, "  "+hive.Clean(s, 300))
				}
			}
		}
		if len(out) > 120 {
			break
		}
	}
	return out
}

// scriptExt: files a command runs as code.
var scriptExt = map[string]bool{".sh": true, ".bash": true, ".zsh": true, ".js": true, ".mjs": true, ".cjs": true, ".ts": true, ".py": true, ".rb": true, ".pl": true, ".php": true, ".sql": true, ".ps1": true, ".lua": true}
