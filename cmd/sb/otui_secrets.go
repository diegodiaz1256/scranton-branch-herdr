package main

// Office TUI: the Secrets view (office/vault.go, connect/runners.go). Four
// sections, v or ←→ switches: Secrets (the variables agents use through
// runners but never see), Runners (the commands that get them), Requests
// (runs and proposals waiting for the human, then the vault's history from
// the office log) and Grants (what was approved, per agent and runner).
// Every action has a key and a button; / searches the section. No value is
// ever drawn, logged, copied or written outside the vault: a secret shows
// as set or not, a test says only whether it resolves and how long it is,
// a run's output comes back masked.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/muesli/termenv"

	"scranton-branch-herdr/internal/connect"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

// The view's sections.
const (
	vtSecrets = iota
	vtRunners
	vtRequests
	vtGrants
	nVaultTabs
)

var vaultTabNames = [nVaultTabs]string{"Secrets", "Runners", "Requests", "Grants"}

// secretsView is the view's own state.
type secretsView struct {
	tab   int
	in    textinput.Model
	focus bool
}

func newSecretsView() secretsView {
	in := textinput.New()
	in.Prompt = "⌕ "
	in.Placeholder = "name, agent, command or note"
	return secretsView{in: in}
}

// vaultData is the vault as the view shows it: never a value.
type vaultData struct {
	Secrets  []office.SecretVar
	HasValue map[string]bool
	Runners  []office.Runner
	Usable   map[string]string // runner: why the human cannot run it now ("" ok)
	Asks     []office.RunnerAsk
	Grants   []office.GrantInfo
	Log      []vaultEvent // newest first
	Locked   bool
	Members  []string
}

// vaultEvent is one line of the office log about the vault.
type vaultEvent struct {
	At                              time.Time
	Kind, Agent, Runner, Sandbox    string
	From, To                        string
	Exit, Count                     int
	Ms                              int64
	Allow, Always, Locked, Disabled bool
	Names                           []string
}

func loadVault(h *hive.Hive) vaultData {
	d := vaultData{Secrets: office.LoadSecrets(h), HasValue: map[string]bool{}, Runners: office.LoadRunners(h), Usable: map[string]string{},
		Asks: office.RunnerAsks(h), Grants: office.Grants(h), Log: readVaultLog(h), Locked: office.RunnersLocked(h), Members: h.Members()}
	for _, v := range d.Secrets {
		d.HasValue[v.Name] = v.Kind != "secret" || office.HasSecretValue(h, v.Name)
	}
	for _, r := range d.Runners {
		if err := office.RunnerUsable(h, r, ""); err != nil {
			d.Usable[r.Name] = err.Error()
		}
	}
	slices.Sort(d.Members)
	return d
}

// readVaultLog: the vault's events in log.jsonl (runs, questions, answers,
// changes), newest first. They hold names, never a value.
func readVaultLog(h *hive.Hive) []vaultEvent {
	var out []vaultEvent
	for _, line := range bytes.Split(logTail(h), []byte{'\n'}) {
		if !bytes.Contains(line, []byte(`"kind":"runner`)) && !bytes.Contains(line, []byte(`"kind":"secret-`)) {
			continue
		}
		var e struct {
			Kind, Ts, Agent, Runner, Sandbox, From, To string
			Exit, Count                                int
			Ms                                         int64
			Allow, Always, Locked, Disabled            bool
			Names                                      []string
		}
		if json.Unmarshal(line, &e) != nil {
			continue
		}
		at, _ := time.Parse(time.RFC3339Nano, e.Ts)
		out = append(out, vaultEvent{At: at, Kind: e.Kind, Agent: hive.Clean(e.Agent, 32), Runner: hive.Clean(e.Runner, 40), Sandbox: hive.Clean(e.Sandbox, 12),
			From: hive.Clean(e.From, 40), To: hive.Clean(e.To, 40), Exit: e.Exit, Count: e.Count, Ms: e.Ms, Allow: e.Allow, Always: e.Always,
			Locked: e.Locked, Disabled: e.Disabled, Names: e.Names})
	}
	slices.Reverse(out)
	return out
}

// text is the event in words.
func (e vaultEvent) text() string {
	switch e.Kind {
	case "runner":
		return fmt.Sprintf("%s ran %s: exit %d in %s (sandbox %s)", e.Agent, e.Runner, e.Exit, shortDur(time.Duration(e.Ms)*time.Millisecond), orDefaultStr(e.Sandbox, "none"))
	case "runner-asked":
		return e.Agent + " asked to run " + e.Runner
	case "runner-proposed":
		return e.Agent + " proposed runner " + e.Runner
	case "runner-answer":
		s := map[bool]string{true: "you approved ", false: "you declined "}[e.Allow] + e.Runner + " for " + e.Agent
		if e.Always {
			s += " (always)"
		}
		return s
	case "runner-proposal":
		return map[bool]string{true: "you added runner ", false: "you refused runner "}[e.Allow] + e.Runner + " proposed by " + e.Agent
	case "runner-lock":
		return map[bool]string{true: "you locked every runner", false: "you unlocked the runners"}[e.Locked]
	case "runner-switch":
		return "you switched " + e.Runner + map[bool]string{true: " off", false: " on"}[e.Disabled]
	case "runner-revoke":
		return fmt.Sprintf("you revoked %s (agent %s, runner %s)", plural(e.Count, "approval"), e.Agent, e.Runner)
	case "secret-renamed":
		return "you renamed secret " + e.From + " to " + e.To
	case "secret-import":
		return fmt.Sprintf("you imported %s from a .env file", plural(len(e.Names), "secret"))
	}
	return e.Kind
}

// refreshVault reads the vault again (after a change made here).
func (m *tuiModel) refreshVault() {
	if m.h != nil {
		m.d.Vault = loadVault(m.h)
	}
	m.clampSel()
}

// vaultRow is one row of the current section.
type vaultRow struct {
	sec *office.SecretVar
	run *office.Runner
	ask *office.RunnerAsk
	ev  *vaultEvent
	gr  *office.GrantInfo
}

// vaultMatch: every word of the search is in one of the fields.
func vaultMatch(q string, fields ...string) bool {
	q = strings.ToLower(strings.TrimSpace(q))
	if q == "" {
		return true
	}
	hay := strings.ToLower(strings.Join(fields, " "))
	for _, w := range strings.Fields(q) {
		if !strings.Contains(hay, w) {
			return false
		}
	}
	return true
}

// vaultRows: the current section's rows, searched.
func (m *tuiModel) vaultRows() []vaultRow {
	d, q := &m.d.Vault, m.sv.in.Value()
	var out []vaultRow
	switch m.sv.tab {
	case vtSecrets:
		for i := range d.Secrets {
			v := &d.Secrets[i]
			if vaultMatch(q, v.Name, v.Kind, v.Ref, v.Note, whoFor(v.Agents)) {
				out = append(out, vaultRow{sec: v})
			}
		}
	case vtRunners:
		for i := range d.Runners {
			r := &d.Runners[i]
			if vaultMatch(q, r.Name, r.Command, r.Description, r.Approval, strings.Join(r.Secrets, " ")) {
				out = append(out, vaultRow{run: r})
			}
		}
	case vtRequests:
		for i := range d.Asks {
			a := &d.Asks[i]
			if vaultMatch(q, a.Agent, a.Kind, a.Runner.Name, a.Runner.Command, a.Why, "waiting") {
				out = append(out, vaultRow{ask: a})
			}
		}
		for i := range d.Log {
			e := &d.Log[i]
			if vaultMatch(q, e.text()) {
				out = append(out, vaultRow{ev: e})
			}
		}
	case vtGrants:
		for i := range d.Grants {
			g := &d.Grants[i]
			if vaultMatch(q, g.Agent, g.Runner) {
				out = append(out, vaultRow{gr: g})
			}
		}
	}
	return out
}

func (m *tuiModel) vaultSel() *vaultRow {
	rows := m.vaultRows()
	if i := m.sel[navSecrets]; i >= 0 && i < len(rows) {
		return &rows[i]
	}
	return nil
}

func (m *tuiModel) setVaultTab(t int) {
	m.sv.tab = (t + nVaultTabs) % nVaultTabs
	m.sel[navSecrets] = 0
}

// vaultBadge: runs and proposals waiting (an alert), else secrets with no
// value.
func (m *tuiModel) vaultBadge() (string, bool) {
	d := m.d.Vault
	if n := len(d.Asks); n > 0 {
		return itoa(n), true
	}
	n := 0
	for _, v := range d.Secrets {
		if !d.HasValue[v.Name] {
			n++
		}
	}
	if n > 0 {
		return itoa(n), false
	}
	return "", false
}

// copyText puts text on the clipboard (OSC 52). Only names go there.
var copyText = func(s string) { termenv.Copy(s) }

// vaultOffices: the other offices a secret can be copied to.
var vaultOffices = func(m *tuiModel) []hive.OfficeInfo {
	if m.c == nil {
		return nil
	}
	return hive.ListOffices(office.Session(m.c))
}

// vaultAct runs a quick change to the vault and shows how it went.
func (m *tuiModel) vaultAct(fn func() (string, error)) tea.Cmd {
	txt, err := fn()
	if err != nil {
		m.status, m.bad = err.Error(), true
	} else {
		m.status, m.bad = txt, false
	}
	m.refreshVault()
	return nil
}

// knownSecrets is a hint: the secrets a runner may name.
func knownSecrets(h *hive.Hive) string {
	if h == nil {
		return ""
	}
	var names []string
	for _, v := range office.LoadSecrets(h) {
		names = append(names, v.Name)
	}
	if len(names) == 0 {
		return " (no secret yet)"
	}
	return " · known: " + strings.Join(names, ", ")
}

// secretsKey: the view's keys.
func (m *tuiModel) secretsKey(k string) (tea.Cmd, bool) {
	if m.h == nil {
		return nil, false
	}
	switch k {
	case "v", "right":
		m.setVaultTab(m.sv.tab + 1)
		return nil, true
	case "left":
		m.setVaultTab(m.sv.tab - 1)
		return nil, true
	case "/":
		m.sv.focus = true
		m.sv.in.Focus()
		return nil, true
	case "L":
		on := !m.d.Vault.Locked
		return m.vaultAct(func() (string, error) {
			if err := office.SetRunnersLocked(m.h, on); err != nil {
				return "", err
			}
			if on {
				return "every runner is locked: nothing runs until you unlock them (L)", nil
			}
			return "runners unlocked", nil
		}), true
	case "X":
		m.openVaultExport()
		return nil, true
	case "F":
		m.modal = newText("The secret folder", []string{
			office.SecretsDir(m.h),
			"",
			"The vault lives here, outside the office: vault.json (names, never values),",
			"vault-values.json (the values, 0600), runners.json, runner-grants.json and",
			"runner-asks/. Every agent's sandbox hides the whole folder, and runners run",
			"with it hidden too. Do not copy it into a project.",
		})
		return nil, true
	}
	row := m.vaultSel()
	switch m.sv.tab {
	case vtSecrets:
		return m.secretKey(k, row)
	case vtRunners:
		return m.runnerKey(k, row)
	case vtRequests:
		return m.requestKey(k, row)
	case vtGrants:
		return m.grantKey(k, row)
	}
	return nil, false
}

func (m *tuiModel) secretKey(k string, row *vaultRow) (tea.Cmd, bool) {
	switch k {
	case "n", "+":
		m.openSecretForm(nil)
		return nil, true
	case "I":
		m.openDotEnvImport()
		return nil, true
	}
	if row == nil || row.sec == nil {
		return nil, false
	}
	v := *row.sec
	h := m.h
	switch k {
	case "enter":
		m.modal = newText("Secret "+v.Name, m.secretDetail(v))
	case "e":
		m.openSecretMeta(v)
	case "r":
		m.openSecretRotate(v)
	case "w":
		m.openAgentsPicker("Who may use "+v.Name, v.Agents, func(m *tuiModel, agents []string) (string, error) {
			return v.Name + " is for " + whoFor(agents), office.UpdateSecretMeta(m.h, v.Name, agents, v.Note)
		})
	case "R":
		m.openRename("Rename secret "+v.Name, v.Name, "a runner that uses it follows, and is approved again", func(m *tuiModel, to string) (string, error) {
			return v.Name + " is now " + to, office.RenameSecret(m.h, v.Name, to)
		})
	case "t":
		name := v.Name
		m.status = "testing " + name + "…"
		return m.run(func() statusMsg {
			txt, err := connect.TestSecret(h, name)
			if err != nil {
				return failed("test: " + err.Error())
			}
			return statusMsg{text: "test ok · " + txt}
		}), true
	case "u":
		m.modal = newText("Where "+v.Name+" is used", m.secretUse(v))
	case "y":
		copyText(v.Name)
		m.status = "copied the name " + v.Name + " (never a value): use it as $" + v.Name + " in a runner's command"
	case "D":
		m.openCopyToOffice(v)
	case "d", "-", "delete":
		runners, _ := office.SecretUsers(h, v.Name)
		txt := "Its value is forgotten."
		if len(runners) > 0 {
			txt += " Runners that use it stop working until it is set again: " + strings.Join(runners, ", ") + "."
		}
		m.modal = newConfirm("Remove secret "+v.Name, txt, func(m *tuiModel) tea.Cmd {
			return m.vaultAct(func() (string, error) { return "secret " + v.Name + " removed", office.RemoveSecret(m.h, v.Name) })
		})
		m.modal.ok = "Remove"
	default:
		return nil, false
	}
	return nil, true
}

func (m *tuiModel) runnerKey(k string, row *vaultRow) (tea.Cmd, bool) {
	if k == "n" || k == "+" {
		m.openRunnerForm(nil, nil)
		return nil, true
	}
	if row == nil || row.run == nil {
		return nil, false
	}
	r := *row.run
	switch k {
	case "enter":
		m.modal = newText("Runner "+r.Name, m.runnerDetail(r))
	case "e":
		m.openRunnerForm(&r, nil)
	case "r":
		return m.runRunnerNow(r, ""), true
	case "A":
		var items []menuItem
		for _, a := range m.d.Vault.Members {
			a := a
			items = append(items, menuItem{"As " + a + " (in its folder and sandbox)", "", func(m *tuiModel) tea.Cmd { return m.runRunnerNow(r, a) }})
		}
		if len(items) == 0 {
			m.status = "no agents in this office"
			return nil, true
		}
		m.modal = newMenu("Run "+r.Name+" as…", items)
	case "p", " ", "space":
		off := !r.Disabled
		return m.vaultAct(func() (string, error) {
			return r.Name + map[bool]string{true: " is off: nobody runs it", false: " is on"}[off], office.SetRunnerDisabled(m.h, r.Name, off)
		}), true
	case "m":
		modes := []string{office.ApproveOnChange, office.ApproveAlways, office.ApproveNever}
		next := modes[(slices.Index(modes, r.Approval)+1)%len(modes)]
		set := func(m *tuiModel) tea.Cmd {
			return m.vaultAct(func() (string, error) {
				nr := r
				nr.Approval = next
				return r.Name + " approval: " + next, office.SetRunner(m.h, nr)
			})
		}
		if next == office.ApproveNever {
			m.modal = newConfirm("Never ask for "+r.Name, "Agents then run "+r.Name+" without asking you, whatever they changed in their folder.", set)
			m.modal.ok = "Never ask"
			return nil, true
		}
		return set(m), true
	case "s":
		m.openRunnerSecrets(r)
	case "R":
		m.openRename("Rename runner "+r.Name, r.Name, "what was approved for it stays (same command)", func(m *tuiModel, to string) (string, error) {
			return r.Name + " is now " + to, office.RenameRunner(m.h, r.Name, to)
		})
	case "C":
		m.openRename("Duplicate runner "+r.Name, r.Name+"-copy", "the copy starts with nothing approved", func(m *tuiModel, to string) (string, error) {
			return "runner " + to + " added (a copy of " + r.Name + ")", office.DuplicateRunner(m.h, r.Name, to)
		})
	case "h":
		var lines []string
		for _, e := range m.d.Vault.Log {
			if e.Runner == r.Name {
				lines = append(lines, e.At.Local().Format("01-02 15:04")+"  "+e.text())
			}
		}
		if len(lines) == 0 {
			lines = []string{"Nothing in the office log yet."}
		}
		m.modal = newText("History of "+r.Name, lines)
	case "d", "-", "delete":
		m.modal = newConfirm("Remove runner "+r.Name, "Agents can no longer run it and what was approved for it is forgotten. Its secrets stay.", func(m *tuiModel) tea.Cmd {
			return m.vaultAct(func() (string, error) { return "runner " + r.Name + " removed", office.RemoveRunner(m.h, r.Name) })
		})
		m.modal.ok = "Remove"
	default:
		return nil, false
	}
	return nil, true
}

func (m *tuiModel) requestKey(k string, row *vaultRow) (tea.Cmd, bool) {
	if row == nil {
		return nil, false
	}
	if row.ev != nil {
		if k == "enter" {
			e := *row.ev
			m.modal = newText("Office log", []string{e.At.Local().Format("2006-01-02 15:04:05"), e.text()})
			return nil, true
		}
		return nil, false
	}
	a := *row.ask
	answer := func(allow, always bool) tea.Cmd {
		return m.vaultAct(func() (string, error) {
			var err error
			if a.Kind == "propose" {
				err = office.AnswerProposal(m.h, a.ID, allow, nil, nil)
			} else {
				err = office.AnswerRun(m.h, a.ID, allow, always)
			}
			return map[bool]string{true: "approved", false: "declined"}[allow] + ": " + a.Agent + " hears of it", err
		})
	}
	switch k {
	case "enter":
		m.openRunnerAsk(a)
	case "y":
		if a.Kind == "propose" {
			r := a.Runner
			m.openRunnerForm(&r, &a)
			return nil, true
		}
		return answer(true, false), true
	case "a":
		if a.Kind == "propose" {
			return nil, false
		}
		return answer(true, true), true
	case "e":
		if a.Kind != "propose" {
			m.status = "a run is approved as it is: edit the runner in Runners (that asks again)"
			return nil, true
		}
		r := a.Runner
		m.openRunnerForm(&r, &a)
	case "n":
		return answer(false, false), true
	default:
		return nil, false
	}
	return nil, true
}

func (m *tuiModel) grantKey(k string, row *vaultRow) (tea.Cmd, bool) {
	if row == nil || row.gr == nil {
		return nil, false
	}
	g := *row.gr
	revoke := func(agent, runner string) tea.Cmd {
		return m.vaultAct(func() (string, error) {
			n, err := office.RevokeGrants(m.h, agent, runner)
			return fmt.Sprintf("revoked %s: they ask you again", plural(n, "approval")), err
		})
	}
	switch k {
	case "d", "-", "delete":
		return revoke(g.Agent, g.Runner), true
	case "D":
		return revoke(g.Agent, ""), true
	case "r":
		return revoke("", g.Runner), true
	case "enter":
		m.modal = newText("Approval", grantDetail(g))
	default:
		return nil, false
	}
	return nil, true
}

// secretsClick: a section, a row, a button or the search box.
func (m *tuiModel) secretsClick(kind, rest string, i int, double bool) tea.Cmd {
	switch kind {
	case "vtab":
		m.setVaultTab(i)
	case "vfin":
		m.sv.focus = true
		m.sv.in.Focus()
	case "vbtn":
		cmd, _ := m.secretsKey(rest)
		return cmd
	case "vrow":
		if again := m.sel[navSecrets] == i; !again && !double {
			m.sel[navSecrets] = i
			return nil
		}
		m.sel[navSecrets] = i
		cmd, _ := m.secretsKey("enter")
		return cmd
	}
	return nil
}

// vaultTypingKey: the search box has the keys.
func (m *tuiModel) vaultTypingKey(msg tea.KeyMsg) tea.Cmd {
	switch msg.String() {
	case "esc":
		m.sv.in.SetValue("")
		fallthrough
	case "enter", "tab", "down", "up":
		m.sv.focus = false
		m.sv.in.Blur()
		m.clampSel()
		return nil
	}
	before := m.sv.in.Value()
	var cmd tea.Cmd
	m.sv.in, cmd = m.sv.in.Update(msg)
	if m.sv.in.Value() != before {
		m.sel[navSecrets] = 0
	}
	return cmd
}

// ---- dialogs ----

// openAgentsPicker: every agent, or some of them, ticked.
func (m *tuiModel) openAgentsPicker(title string, cur []string, save func(m *tuiModel, agents []string) (string, error)) {
	members := m.d.Vault.Members
	fs := []field{toggleField("Every agent", len(cur) == 0, "also the ones hired later")}
	for _, a := range members {
		fs = append(fs, toggleField(a, len(cur) > 0 && slices.Contains(cur, a), ""))
	}
	for _, a := range cur { // a name that is not (or no longer) an agent here
		if !slices.Contains(members, a) {
			fs = append(fs, toggleField(a, true, "not an agent of this office now"))
		}
	}
	m.modal = newForm(title, fs, func(m *tuiModel, v []string) tea.Cmd {
		var agents []string
		if v[0] != "y" {
			for i, f := range m.modal.fields[1:] {
				if v[i+1] == "y" {
					agents = append(agents, f.label)
				}
			}
			if len(agents) == 0 {
				m.modal.err = "tick some agents, or Every agent"
				return nil
			}
		}
		txt, err := save(m, agents)
		if err != nil {
			m.modal.err = err.Error()
			return nil
		}
		m.vaultDone(txt)
		return nil
	})
	m.modal.ok = "Save"
	m.modal.back = backToVault
}

// openRename: one name, for a rename or a copy.
func (m *tuiModel) openRename(title, cur, hint string, save func(m *tuiModel, to string) (string, error)) {
	m.modal = newForm(title, []field{withHint(textField("Name", cur, cur), hint)}, func(m *tuiModel, v []string) tea.Cmd {
		to := strings.TrimSpace(v[0])
		if to == "" {
			return m.modal.fail("Name", "give a name")
		}
		txt, err := save(m, to)
		if err != nil {
			return m.modal.fail("Name", err.Error())
		}
		m.vaultDone(txt)
		return nil
	})
	m.modal.ok = "Save"
	m.modal.back = backToVault
}

// openSecretMeta: its note and who may use it, the value untouched.
func (m *tuiModel) openSecretMeta(v office.SecretVar) {
	m.modal = newForm("Secret "+v.Name, []field{
		withHint(textField("Name", v.Name, v.Name), "renaming: the runners that use it follow"),
		textField("Note", v.Note, "optional"),
		withHint(textField("Agents", strings.Join(v.Agents, ","), "every agent"), "whose runners may use it: names, comma separated (empty: every agent; w ticks them)"),
	}, func(m *tuiModel, _ []string) tea.Cmd {
		md := m.modal
		name := md.val("Name")
		if name != v.Name {
			if err := office.RenameSecret(m.h, v.Name, name); err != nil {
				return md.fail("Name", err.Error())
			}
		}
		if err := office.UpdateSecretMeta(m.h, name, splitNames(md.val("Agents")), md.val("Note")); err != nil {
			return md.fail("Agents", err.Error())
		}
		m.vaultDone("secret " + name + " saved (its value is as it was)")
		return nil
	})
	m.modal.ok = "Save"
	m.modal.back = backToVault
}

// openSecretRotate: a new value (or reference); who may use it stays.
func (m *tuiModel) openSecretRotate(v office.SecretVar) {
	ph := "the new value (never shown again)"
	if v.Kind != "secret" {
		ph = v.Ref
	}
	m.modal = newForm("New value for "+v.Name, []field{
		withHint(selectField("Kind", []string{"secret", "op", "env"}, v.Kind), "secret: stored here · op: a 1Password reference · env: a variable of sb's environment"),
		withHint(secretField("Value", "", ph), "secret: the value · op: op://vault/item/field · env: env:NAME"),
	}, func(m *tuiModel, _ []string) tea.Cmd {
		md := m.modal
		val := md.named("Value").value()
		if strings.TrimSpace(val) == "" {
			return md.fail("Value", "type the new value (or reference)")
		}
		var err error
		switch md.val("Kind") {
		case "op":
			err = office.SetOpSecret(m.h, v.Name, val, v.Agents, v.Note)
		case "env":
			err = office.SetEnvRefSecret(m.h, v.Name, strings.TrimPrefix(strings.TrimSpace(val), "env:"), v.Agents, v.Note)
		default:
			err = office.SetSecret(m.h, v.Name, val, v.Agents, v.Note)
		}
		if err != nil {
			return md.fail("Value", err.Error())
		}
		m.vaultDone(v.Name + " has a new value: runners get it from their next run")
		return nil
	})
	m.modal.ok = "Save"
	m.modal.back = backToVault
}

// openRunnerSecrets: the secrets a runner gets, ticked.
func (m *tuiModel) openRunnerSecrets(r office.Runner) {
	var fs []field
	for _, v := range m.d.Vault.Secrets {
		fs = append(fs, toggleField(v.Name, slices.Contains(r.Secrets, v.Name), secretState(m.h, v)))
	}
	if len(fs) == 0 {
		m.status = "no secrets yet: add one in Secrets (v, then n)"
		return
	}
	m.modal = newForm("Secrets of "+r.Name, fs, func(m *tuiModel, v []string) tea.Cmd {
		nr := r
		nr.Secrets = nil
		for i, f := range m.modal.fields {
			if v[i] == "y" {
				nr.Secrets = append(nr.Secrets, f.label)
			}
		}
		if err := office.SetRunner(m.h, nr); err != nil {
			m.modal.err = err.Error()
			return nil
		}
		msg := r.Name + " gets " + orDefaultStr(strings.Join(nr.Secrets, ", "), "no secret")
		if nr.Def() != r.Def() {
			msg += ": agents are asked again"
		}
		m.vaultDone(msg)
		return nil
	})
	m.modal.ok = "Save"
	m.modal.back = backToVault
}

// openCopyToOffice: the secret (value or reference) into another office.
func (m *tuiModel) openCopyToOffice(v office.SecretVar) {
	var names []string
	roots := map[string]string{}
	for _, o := range vaultOffices(m) {
		if filepath.Clean(o.Root) != filepath.Clean(m.h.Root) {
			names = append(names, o.Name)
			roots[o.Name] = o.Root
		}
	}
	if len(names) == 0 {
		m.status = "no other office to copy " + v.Name + " to"
		return
	}
	m.modal = newForm("Copy "+v.Name+" to another office", []field{
		selectField("Office", names, names[0]),
		toggleField("Replace", false, "replace a secret of that name there"),
	}, func(m *tuiModel, val []string) tea.Cmd {
		dst, err := hive.Open(roots[val[0]])
		if err == nil {
			err = office.CopySecretTo(m.h, dst, v.Name, val[1] == "y")
		}
		if err != nil {
			m.modal.err = err.Error()
			return nil
		}
		m.vaultDone(v.Name + " copied to office " + val[0] + " (who may use it came along)")
		return nil
	})
	m.modal.ok = "Copy"
	m.modal.back = backToVault
}

// openDotEnvImport: a .env file's variables into the vault.
func (m *tuiModel) openDotEnvImport() {
	def := ""
	if p := m.h.Office().Project; p != "" {
		def = filepath.Join(p, ".env")
	}
	m.modal = newForm("Import a .env file", []field{
		withHint(textField("File", def, "/path/to/.env"), "NAME=value lines; op:// and env:NAME values are kept as references"),
		withHint(textField("Agents", "", "every agent"), "whose runners may use them (empty: every agent)"),
		toggleField("Replace", false, "replace secrets that exist already"),
	}, func(m *tuiModel, _ []string) tea.Cmd {
		md := m.modal
		p := md.val("File")
		if strings.HasPrefix(p, "~/") {
			home, _ := os.UserHomeDir()
			p = filepath.Join(home, p[2:])
		}
		added, skipped, err := office.ImportDotEnv(m.h, p, splitNames(md.val("Agents")), md.val("Replace") == "y")
		if err != nil {
			return md.fail("File", err.Error())
		}
		lines := []string{fmt.Sprintf("%s imported (values stored, never shown):", plural(len(added), "secret"))}
		for _, n := range added {
			lines = append(lines, "  + "+n)
		}
		if len(skipped) > 0 {
			lines = append(lines, "", "Skipped:")
			for _, s := range skipped {
				lines = append(lines, "  - "+hive.Clean(s, 200))
			}
		}
		lines = append(lines, "", "The file is still at "+hive.Clean(p, 200)+": delete it if its values should not stay on disk.")
		m.refreshVault()
		m.status, m.bad = plural(len(added), "secret")+" imported", false
		m.modal = newText("Imported", lines)
		return nil
	})
	m.modal.ok = "Import"
	m.modal.back = backToVault
}

// openVaultExport: the vault's metadata (no value) to a file.
func (m *tuiModel) openVaultExport() {
	home, _ := os.UserHomeDir()
	def := filepath.Join(home, "sb-vault-"+m.h.Name()+".json")
	m.modal = newForm("Export the vault's metadata", []field{
		withHint(textField("File", def, def), "names, kinds, references, who may use them and the runners: never a value"),
	}, func(m *tuiModel, v []string) tea.Cmd {
		p := strings.TrimSpace(v[0])
		if err := office.ExportVaultMeta(m.h, p); err != nil {
			m.modal.err = err.Error()
			return nil
		}
		m.vaultDone("vault metadata written to " + p + " (no values)")
		return nil
	})
	m.modal.ok = "Export"
	m.modal.back = backToVault
}

// ---- details ----

func secretKindText(v office.SecretVar) string {
	switch v.Kind {
	case "op":
		return "1Password reference, read when used"
	case "env":
		return "variable of sb's environment, read when used"
	}
	return "value stored on this computer"
}

func (m *tuiModel) secretDetail(v office.SecretVar) []string {
	out := []string{
		"Name     " + v.Name,
		"Kind     " + secretKindText(v),
		"State    " + secretState(m.h, v),
		"For      " + whoFor(v.Agents),
	}
	if v.Ref != "" {
		out = append(out, "Ref      "+hive.Clean(v.Ref, 200))
	}
	if v.Note != "" {
		out = append(out, "Note     "+hive.Clean(v.Note, 200))
	}
	return append(out, m.secretUse(v)...)
}

func (m *tuiModel) secretUse(v office.SecretVar) []string {
	runners, agents := office.SecretUsers(m.h, v.Name)
	out := []string{"Runners  " + orDefaultStr(strings.Join(runners, ", "), "none yet (a runner names it in its secrets)")}
	out = append(out, "Agents   "+orDefaultStr(strings.Join(agents, ", "), "none of the agents here"))
	return append(out, "In a runner's command it is $"+v.Name+": the value reaches that process only, and its output masks it.")
}

func (m *tuiModel) runnerDetail(r office.Runner) []string {
	state := "on"
	if r.Disabled {
		state = "off (p switches it on)"
	}
	if why := m.d.Vault.Usable[r.Name]; why != "" {
		state += " · cannot run: " + why
	}
	out := []string{
		"Command   " + hive.Clean(r.Command, 400),
		"State     " + state,
		"Approval  " + r.Approval + " · " + map[string]string{office.ApproveOnChange: "asked again after the agent changed files", office.ApproveAlways: "every run is asked", office.ApproveNever: "never asked"}[r.Approval],
		"Timeout   " + r.Timeout().String(),
	}
	if r.Description != "" {
		out = append(out, "About     "+hive.Clean(r.Description, 200))
	}
	if len(r.Secrets) == 0 {
		out = append(out, "Secrets   none")
	}
	for i, s := range r.Secrets {
		label := "          "
		if i == 0 {
			label = "Secrets   "
		}
		st := "NOT SET"
		if v, ok := office.SecretByName(m.h, s); ok {
			st = secretState(m.h, v) + " · for " + whoFor(v.Agents)
		}
		out = append(out, label+s+" · "+st)
	}
	n := 0
	for _, g := range m.d.Vault.Grants {
		if g.Runner == r.Name {
			n++
		}
	}
	out = append(out, fmt.Sprintf("Approved  %s (Grants)", plural(n, "agent")))
	for _, e := range m.d.Vault.Log {
		if e.Runner == r.Name && e.Kind == "runner" {
			out = append(out, "Last run  "+e.At.Local().Format("2006-01-02 15:04")+" · "+e.text())
			break
		}
	}
	return out
}

func grantDetail(g office.GrantInfo) []string {
	mode := "while the folder is as it was"
	switch {
	case g.Always:
		mode = "always, until the runner changes"
	case g.Once:
		mode = "one run left"
	}
	out := []string{"Agent    " + g.Agent, "Runner   " + g.Runner, "Allowed  " + mode}
	if !g.Current {
		out = append(out, "Stale    the runner changed since (or is gone): it asks again")
	}
	if g.Fingerprint != "" {
		out = append(out, "Folder   fingerprint "+shortFP(g.Fingerprint)+" when you said yes")
	}
	return out
}

func shortFP(fp string) string {
	if len(fp) > 12 {
		return fp[:12]
	}
	return orDefaultStr(fp, "-")
}

// runnerDiff: what differs between two definitions of a runner.
func runnerDiff(a, b office.Runner) []string {
	var out []string
	f := func(name, x, y string) {
		if x != y {
			out = append(out, "  - "+name+": "+hive.Clean(x, 300), "  + "+name+": "+hive.Clean(y, 300))
		}
	}
	f("command", a.Command, b.Command)
	f("secrets", strings.Join(a.Secrets, ","), strings.Join(b.Secrets, ","))
	f("approval", a.Approval, b.Approval)
	f("timeout", a.Timeout().String(), b.Timeout().String())
	f("description", a.Description, b.Description)
	return out
}

// askDiff: what changed since the human last said yes (a run), or how a
// proposal compares with the runners there are.
func askDiff(h *hive.Hive, a office.RunnerAsk) []string {
	if a.Kind == "ssh" || a.Kind == "git" || a.Kind == "docker" {
		return nil
	}
	out := []string{""}
	if a.Kind == "run" {
		cur, ok := office.RunnerByName(h, a.Runner.Name)
		switch {
		case !ok:
			out = append(out, "The runner was removed since: answering approves nothing.")
		case cur.Def() != a.Runner.Def():
			out = append(append(out, "The runner changed since it was asked (answering approves nothing):"), runnerDiff(a.Runner, cur)...)
		}
		g, ok := office.GrantFor(h, a.Agent, a.Runner.Name)
		switch {
		case !ok:
			out = append(out, "First time: you never approved "+a.Runner.Name+" for "+a.Agent+".")
		case !g.Current:
			out = append(out, "Your last yes was for another command or other secrets.")
		case g.Fingerprint != a.Fingerprint:
			out = append(out, "Folder fingerprint "+shortFP(g.Fingerprint)+" at your last yes, "+shortFP(a.Fingerprint)+" now: files changed since.")
		}
		return out
	}
	for _, r := range office.LoadRunners(h) {
		if r.Command == a.Runner.Command {
			out = append(out, "Same command as runner "+r.Name+" (run that one instead?)")
		} else if len(r.Secrets) > 0 && slices.Equal(r.Secrets, a.Runner.Secrets) {
			out = append(append(out, "Same secrets as runner "+r.Name+":"), runnerDiff(r, a.Runner)...)
		}
	}
	if len(out) == 1 {
		out = append(out, "A new command: no runner has it.")
	}
	return out
}

// ---- drawing ----

func (m *tuiModel) vaultButtons() []btnSpec {
	b := func(k, label string, primary bool) btnSpec { return btnSpec{k, label, "vbtn:" + k, primary} }
	lock := "Lock all"
	if m.d.Vault.Locked {
		lock = "Unlock"
	}
	switch m.sv.tab {
	case vtSecrets:
		return []btnSpec{b("n", "Add", true), b("e", "Edit", false), b("r", "New value", false), b("w", "Who", false), b("t", "Test", false),
			b("u", "Used by", false), b("y", "Copy name", false), b("R", "Rename", false), b("D", "To office", false), b("I", "Import .env", false),
			b("d", "Remove", false), b("X", "Export", false), b("F", "Folder", false)}
	case vtRunners:
		onoff := "Switch off"
		if r := m.vaultSel(); r != nil && r.run != nil && r.run.Disabled {
			onoff = "Switch on"
		}
		return []btnSpec{b("n", "Add", true), b("e", "Edit", false), b("r", "Run now", false), b("A", "Run as…", false), b("p", onoff, false),
			b("m", "Approval", false), b("s", "Secrets", false), b("h", "History", false), b("R", "Rename", false), b("C", "Duplicate", false),
			b("d", "Remove", false), b("L", lock, false)}
	case vtRequests:
		if r := m.vaultSel(); r != nil && r.ask != nil && r.ask.Kind == "propose" {
			return []btnSpec{b("y", "Review and add", true), b("n", "Refuse", false), {"⏎", "Details", "vbtn:enter", false}}
		}
		return []btnSpec{b("y", "Run it", true), b("a", "Always for agent", false), b("n", "Decline", false), {"⏎", "Details", "vbtn:enter", false}}
	case vtGrants:
		return []btnSpec{b("d", "Revoke", true), b("D", "All of agent", false), b("r", "All for runner", false), b("L", lock, false)}
	}
	return nil
}

func (m *tuiModel) vaultLine(r vaultRow) string {
	d := m.d.Vault
	switch {
	case r.sec != nil:
		v := *r.sec
		mark, state := fg(colSuccess).Render("● "), "set"
		switch {
		case !d.HasValue[v.Name]:
			mark, state = fg(colBlocked).Render("! "), "NO VALUE"
		case v.Kind != "secret":
			mark, state = stCream.Render("○ "), v.Kind+" ref"
		}
		runners, _ := office.SecretUsers(m.h, v.Name)
		return "  " + mark + stGold.Render(fit(v.Name, 24)) + fit(state, 10) + stDim.Render(fit(hive.Clean(whoFor(v.Agents), 60), 20)) +
			fit(plural(len(runners), "runner"), 11) + stFaint.Render(hive.Clean(v.Note, 120))
	case r.run != nil:
		x := *r.run
		mark := fg(colSuccess).Render("● ")
		switch {
		case x.Disabled:
			mark = stFaint.Render("○ ")
		case d.Usable[x.Name] != "":
			mark = fg(colBlocked).Render("✗ ")
		}
		return "  " + mark + stGold.Render(fit(x.Name, 18)) + fit(x.Approval, 10) + stDim.Render(fit(orDefaultStr(strings.Join(x.Secrets, ","), "-"), 24)) + hive.Clean(x.Command, 300)
	case r.ask != nil:
		a := *r.ask
		what := a.Agent + " wants to run " + a.Runner.Name
		if a.Kind == "ssh" {
			what = a.Agent + " wants to sign in to " + a.Host + " over SSH"
		}
		if a.Kind == "git" {
			what = a.Agent + " wants git " + a.Key + " on " + a.Host + ":" + a.Why
		}
		if a.Kind == "docker" {
			what = a.Agent + " wants to docker " + a.Key + " " + a.Host
		}
		if a.Kind == "propose" {
			what = a.Agent + " proposes runner " + a.Runner.Name
		}
		return "  " + fg(colWorking).Render("WAITING  ") + fit(shortDur(time.Since(a.At))+" ago", 10) + stCream.Render(hive.Clean(what, 120)) + stDim.Render("  "+hive.Clean(a.Runner.Command, 200))
	case r.ev != nil:
		return "  " + stFaint.Render(fit(r.ev.At.Local().Format("01-02 15:04"), 13)) + stDim.Render(r.ev.text())
	case r.gr != nil:
		g := *r.gr
		mode := "while folder unchanged"
		switch {
		case g.Always:
			mode = "always"
		case g.Once:
			mode = "one run left"
		}
		cur := fg(colSuccess).Render("current")
		if !g.Current {
			cur = stFaint.Render("stale: asks again")
		}
		return "  " + stGold.Render(fit(g.Agent, 18)) + fit(g.Runner, 20) + fit(mode, 24) + cur
	}
	return ""
}

func (m *tuiModel) vaultDetail(r *vaultRow) []string {
	switch {
	case r == nil:
		return nil
	case r.sec != nil:
		return m.secretDetail(*r.sec)
	case r.run != nil:
		return m.runnerDetail(*r.run)
	case r.ask != nil:
		return append(askText(*r.ask), askDiff(m.h, *r.ask)...)
	case r.gr != nil:
		return grantDetail(*r.gr)
	}
	return nil
}

var vaultHeads = [nVaultTabs]string{
	"  " + fit("NAME", 26) + fit("STATE", 10) + fit("FOR", 20) + fit("USED BY", 11) + "NOTE",
	"  " + fit("NAME", 20) + fit("APPROVAL", 10) + fit("SECRETS", 24) + "COMMAND",
	"  waiting for you first, then the vault's history",
	"  " + fit("AGENT", 18) + fit("RUNNER", 20) + fit("ALLOWED", 24) + "STATE",
}

var vaultEmpty = [nVaultTabs]string{
	"No secrets yet. n adds one (a value typed once, an op:// reference or env:NAME); I imports a .env file.",
	"No runners yet. A runner is a command you define with the secrets it gets: n adds one. Agents run it by name and see only masked output.",
	"Nothing waiting, and nothing in the office log yet.",
	"Nothing approved. When you say yes to a run, it shows here; d revokes it.",
}

func (m *tuiModel) viewSecrets(x0, y0, w, h int) []string {
	cw := w - 4
	d := m.d.Vault
	counts := [nVaultTabs]int{len(d.Secrets), len(d.Runners), len(d.Asks), len(d.Grants)}
	line, x := "", x0+2
	for i, n := range vaultTabNames {
		label := " " + n + " · " + itoa(counts[i]) + " "
		t := stNav.Render(label)
		if i == m.sv.tab {
			t = stNavOn.Render(label)
		} else if i == vtRequests && counts[i] > 0 {
			t = fg(colWorking).Bold(true).Render(label)
		}
		m.z.add(x, y0+1, vw(t), 1, "vtab:"+itoa(i))
		line += t + " "
		x += vw(t) + 1
	}
	body := []string{line + stFaint.Render(" v ←→ switch")}
	rows := m.vaultRows()
	right := "  " + itoa(len(rows)) + " shown"
	m.sv.in.Width = max(cw-vw(right)-4, 8)
	m.z.add(x0+1, y0+2, w-2, 1, "vfin:")
	body = append(body, fit(m.sv.in.View(), cw-vw(right))+stFaint.Render(right))
	if d.Locked {
		body = append(body, fg(colBlocked).Bold(true).Render(clip("Every runner is locked: nothing runs, for agents or you. L unlocks.", cw)))
	}
	sel := clampInt(m.sel[navSecrets], 0, max(len(rows)-1, 0))
	m.sel[navSecrets] = sel
	var detail []string
	if len(rows) > 0 {
		detail = m.vaultDetail(&rows[sel])
	}
	bl, zs := flowButtons(m.vaultButtons(), cw)
	detailH := min(len(detail), max(h/3, 5))
	if len(rows) == 0 {
		body = append(body, "")
		for _, l := range wrapText(vaultEmpty[m.sv.tab], cw, 0) {
			body = append(body, stDim.Render(l))
		}
	} else {
		body = append(body, stFaint.Render(clip(vaultHeads[m.sv.tab], cw)))
	}
	room := max(h-2-len(body)-len(bl)-2-detailH, 1)
	top := listTop(sel, len(rows), room)
	listY := len(body)
	for i := top; i < min(top+room, len(rows)); i++ {
		l := m.vaultLine(rows[i])
		if i == sel {
			l = selLine(l, cw)
		}
		m.z.add(x0+1, y0+1+len(body), w-2, 1, "vrow:"+itoa(i))
		body = append(body, clip(l, cw))
	}
	m.z.add(x0, y0+1+listY, w, room, "scroll:list")
	for len(body) < h-2-len(bl)-1-detailH-1 {
		body = append(body, "")
	}
	if detailH > 0 {
		body = append(body, stFaint.Render(strings.Repeat("─", cw)))
		for _, l := range detail[:detailH] {
			body = append(body, stDim.Render(clip(l, cw)))
		}
	}
	body = append(body, "")
	m.addZones(x0+2, y0+1+len(body), zs)
	body = append(body, bl...)
	return panel("Secrets & runners", w, h, body, true, 1)
}
