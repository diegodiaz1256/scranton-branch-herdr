package main

// Setup → Secrets & runners (office/vault.go): secret variables (a value
// typed once, never shown again, or a 1Password reference), the runners
// that use them, and what agents wait for: a run to approve, a runner they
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

// openVault lists everything; Enter on a row acts on it.
func (m *tuiModel) openVault() {
	if m.h == nil {
		return
	}
	h := m.h
	var items []menuItem
	for _, a := range office.RunnerAsks(h) {
		a := a
		t := "WAITING  " + a.Agent + " wants to run " + a.Runner.Name
		if a.Kind == "propose" {
			t = "WAITING  " + a.Agent + " proposes runner " + a.Runner.Name
		}
		items = append(items, menuItem{t, "", func(m *tuiModel) tea.Cmd { m.openRunnerAsk(a); return nil }})
	}
	for _, v := range office.LoadSecrets(h) {
		v := v
		items = append(items, menuItem{"secret   " + v.Name + " · " + secretState(h, v) + " · " + whoFor(v.Agents), "", func(m *tuiModel) tea.Cmd { m.openSecretMenu(v); return nil }})
	}
	items = append(items, menuItem{"+ Add a secret", "", func(m *tuiModel) tea.Cmd { m.openSecretForm(nil); return nil }})
	for _, r := range office.LoadRunners(h) {
		r := r
		t := "runner   " + r.Name + " · " + r.Approval + " · " + r.Command
		if len(r.Secrets) > 0 {
			t += " [" + strings.Join(r.Secrets, ", ") + "]"
		}
		items = append(items, menuItem{t, "", func(m *tuiModel) tea.Cmd { m.openRunnerMenu(r); return nil }})
	}
	items = append(items, menuItem{"+ Add a runner", "", func(m *tuiModel) tea.Cmd { m.openRunnerForm(nil, nil); return nil }})
	m.modal = newMenu("Secrets & runners of office "+hive.Clean(h.Name(), 32), items)
}

func backToVault(m *tuiModel) { m.openVault() }

func (m *tuiModel) openSecretMenu(v office.SecretVar) {
	m.modal = newMenu("Secret "+v.Name, []menuItem{
		{"Change its value or who may use it", "e", func(m *tuiModel) tea.Cmd { m.openSecretForm(&v); return nil }},
		{"Remove it (runners that use it stop working)", "d", func(m *tuiModel) tea.Cmd {
			m.modal = newConfirm("Remove secret "+v.Name, "Its value is forgotten. Runners that use it stop working until it is set again.", func(m *tuiModel) tea.Cmd {
				if err := office.RemoveSecret(m.h, v.Name); err != nil {
					return m.run(func() statusMsg { return failed(err.Error()) })
				}
				m.status = "secret " + v.Name + " removed"
				m.openVault()
				return nil
			})
			m.modal.ok = "Remove"
			return nil
		}},
	})
	m.modal.back = backToVault
}

// openSecretForm adds (nil) or changes a secret. The value box is masked
// and starts empty: an existing value is never shown, empty keeps it.
func (m *tuiModel) openSecretForm(v *office.SecretVar) {
	name, kind, agents, note, ph := "", "secret", "", "", "the value (never shown again)"
	if v != nil {
		name, kind, agents, note = v.Name, v.Kind, strings.Join(v.Agents, ","), v.Note
		ph = "set · empty keeps it"
		if v.Kind == "op" {
			ph = v.Ref
		}
	}
	title := "Add a secret"
	if v != nil {
		title = "Secret " + v.Name
	}
	m.modal = newForm(title, []field{
		withHint(textField("Name", name, "STRIPE_KEY"), "the environment variable a runner gets"),
		withHint(selectField("Kind", []string{"secret", "op"}, kind), "secret: a value stored on this computer (0600, no agent can read it) · op: a 1Password reference, read when used"),
		withHint(secretField("Value", "", ph), "secret: the value · op: op://vault/item/field"),
		withHint(textField("Agents", agents, "every agent"), "whose runners may use it: names, comma separated (empty: every agent)"),
		textField("Note", note, "optional"),
	}, func(m *tuiModel, vals []string) tea.Cmd {
		md := m.modal
		n, val := strings.TrimSpace(md.val("Name")), md.named("Value").value()
		if v != nil && n != v.Name {
			if _, taken := office.SecretByName(m.h, n); taken {
				return md.fail("Name", n+" exists already")
			}
		}
		var err error
		if md.val("Kind") == "op" {
			if strings.TrimSpace(val) == "" && v != nil && v.Kind == "op" {
				val = v.Ref
			}
			err = office.SetOpSecret(m.h, n, val, splitNames(md.val("Agents")), md.val("Note"))
		} else {
			if val == "" && v != nil && n != v.Name { // renamed: carry the value over
				val = office.SecretValue(m.h, v.Name)
			}
			err = office.SetSecret(m.h, n, val, splitNames(md.val("Agents")), md.val("Note"))
		}
		if err != nil {
			label := "Value"
			if strings.Contains(err.Error(), "letters") || strings.Contains(err.Error(), "plain variable") || strings.Contains(err.Error(), "sb's") {
				label = "Name"
			}
			return md.fail(label, err.Error())
		}
		if v != nil && n != v.Name {
			_ = office.RemoveSecret(m.h, v.Name)
		}
		m.status = "secret " + n + " saved: no agent ever sees it"
		m.openVault()
		return nil
	})
	m.modal.ok = "Save"
	m.modal.back = backToVault
}

func (m *tuiModel) openRunnerMenu(r office.Runner) {
	m.modal = newMenu("Runner "+r.Name, []menuItem{
		{"Run it now (in the office's project folder, output masked)", "r", func(m *tuiModel) tea.Cmd { return m.runRunnerNow(r) }},
		{"Edit it", "e", func(m *tuiModel) tea.Cmd { m.openRunnerForm(&r, nil); return nil }},
		{"Remove it", "d", func(m *tuiModel) tea.Cmd {
			m.modal = newConfirm("Remove runner "+r.Name, "Agents can no longer run it. Its secrets stay.", func(m *tuiModel) tea.Cmd {
				if err := office.RemoveRunner(m.h, r.Name); err != nil {
					return m.run(func() statusMsg { return failed(err.Error()) })
				}
				m.status = "runner " + r.Name + " removed"
				m.openVault()
				return nil
			})
			m.modal.ok = "Remove"
			return nil
		}},
	})
	m.modal.back = backToVault
}

// runRunnerNow runs it for the human and shows the masked output.
func (m *tuiModel) runRunnerNow(r office.Runner) tea.Cmd {
	h := m.h
	m.modal = nil
	m.status = "running " + r.Name + "…"
	return m.run(func() statusMsg {
		res, err := connect.ExecRunner(h, r, connect.HumanPlace(h), "")
		if err != nil {
			return failed("runner " + r.Name + ": " + err.Error())
		}
		title := fmt.Sprintf("Runner %s · exit %d · %s", r.Name, res.Exit, res.Duration.Round(time.Millisecond))
		return statusMsg{text: fmt.Sprintf("runner %s: exit %d", r.Name, res.Exit), report: newText(title, strings.Split(strings.TrimRight(res.Output, "\n"), "\n"))}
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
		withHint(textField("Secrets", strings.Join(cur.Secrets, ","), "STRIPE_KEY,DATABASE_URL"), "the secrets it gets in its environment"),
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
			Secrets: splitNames(md.val("Secrets")), Approval: md.val("Approval")}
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
			m.status = "runner " + nr.Name + " added: " + ask.Agent + " hears of it"
			m.openVault()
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
		m.status = "runner " + nr.Name + " saved"
		m.openVault()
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
	lines := askText(a)
	if code := runnerCode(a.Cwd, a.Runner.Command); len(code) > 0 {
		lines = append(append(lines, "", "The code it runs:"), code...)
	}
	title := "Approve a run"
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
			} else {
				m.status = map[bool]string{true: "approved", false: "declined"}[allow] + ": " + a.Agent + " hears of it"
			}
			m.openVault()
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
		{"y", "Run it", true, answer(true, false)},
		{"a", "Always for " + a.Agent, false, answer(true, true)},
		{"n", "Decline", false, answer(false, false)},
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
