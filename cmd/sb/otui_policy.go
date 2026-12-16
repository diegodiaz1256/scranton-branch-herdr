package main

// Office TUI: sensitivity zones (internal/policy). The Agents view shows each
// agent's clearance and AI gateway state as a pill; Setup's "Sensitivity
// zones" row (and the `policy` action) opens the policy dialog: agents and
// clearances, levels, labels, mail held for sign-off, gateway stats and the
// audit trail. All of it is the human's.

import (
	"fmt"
	"sort"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
	"scranton-branch-herdr/internal/policy"
)

// policyData is what the views need of the policy, read with the rest of
// the office's data (never a dictionary term).
type policyData struct {
	On      bool
	Name    string
	Version int
	Levels  []string
	Clear   map[string]string // agent -> level
	Gate    map[string]string // agent -> "" (none), "on", "down"
	Held    int
}

func loadPolicyData(h *hive.Hive) policyData {
	p, err := policy.Load(h)
	if err != nil || p == nil {
		return policyData{}
	}
	d := policyData{On: true, Name: p.Name, Version: p.Version, Clear: map[string]string{}, Gate: map[string]string{}, Held: policy.PendingSignoffs(h)}
	for _, l := range p.Levels {
		d.Levels = append(d.Levels, l.Name)
	}
	for _, n := range h.Members() {
		d.Clear[n] = policy.ClearanceOf(h, p, n)
		if _, _, req := policy.GatewayLevel(h, n); req {
			d.Gate[n] = "down"
			if _, up := policy.ReadGatewayState(h, n); up {
				d.Gate[n] = "on"
			}
		}
	}
	return d
}

// policySummary is the Setup row's value.
func policySummary(d policyData) string {
	if !d.On {
		return "off: no policy (sb policy init)"
	}
	s := fmt.Sprintf("%s v%d · %s", orDefaultStr(d.Name, "policy"), d.Version, strings.Join(d.Levels, " < "))
	if d.Held > 0 {
		s += fmt.Sprintf(" · %d WAITING FOR YOU", d.Held)
	}
	return s
}

// clearancePill: "◆ confidential ⛨" (gateway on) or "⛨✗" (required, down).
func (d policyData) clearancePill(agent string) string {
	if !d.On {
		return ""
	}
	lv := d.Clear[agent]
	s := "◆" + clip(lv, 6)
	switch d.Gate[agent] {
	case "on":
		s += " ⛨"
	case "down":
		s += " ⛨✗"
	}
	return s
}

// openPolicy is the policy dialog.
func (m *tuiModel) openPolicy() {
	if m.h == nil {
		return
	}
	m.d.Policy = loadPolicyData(m.h)
	d := m.d.Policy
	if !d.On {
		m.modal = newText("Sensitivity zones", []string{
			"This office has no sensitivity policy.", "",
			"A policy defines confidentiality levels (public < internal < confidential < restricted),",
			"what each allows, and which agents may see what. Start one from a template or import",
			"your company's file (YAML or JSON):", "",
			"    sb policy init", "    sb policy import company-policy.yaml", "",
			"Then give each agent a clearance here or with: sb policy clear AGENT LEVEL"})
		return
	}
	p, err := policy.Load(m.h)
	if err != nil || p == nil {
		m.status, m.bad = fmt.Sprint("policy: ", err), true
		return
	}
	var items []menuItem
	if d.Held > 0 {
		items = append(items, menuItem{fmt.Sprintf("Held for your sign-off (%d): mail, incoming work, connector results", d.Held), "", func(m *tuiModel) tea.Cmd { m.openSignoffs(); return nil }})
	}
	for _, n := range office.Order(m.h) {
		n := n
		gw := ""
		switch d.Gate[n] {
		case "on":
			gw = "  gateway on"
		case "down":
			gw = "  gateway DOWN"
		}
		items = append(items, menuItem{fmt.Sprintf("%-16s %-13s%s", hive.Clean(n, 16), d.Clear[n], gw), "", func(m *tuiModel) tea.Cmd { m.openClearance(n); return nil }})
	}
	items = append(items,
		menuItem{"Levels: what each one allows", "", func(m *tuiModel) tea.Cmd { m.openLevels(p); return nil }},
		menuItem{"Labels: folders, connectors, secrets, runners", "", func(m *tuiModel) tea.Cmd { m.openLabels(p); return nil }},
		menuItem{"Intake review: what is held on the way in", "", func(m *tuiModel) tea.Cmd { m.openIntakeRules(p); return nil }},
		menuItem{"AI gateway: what it did (counts, never values)", "", func(m *tuiModel) tea.Cmd { m.openGatewayStats(); return nil }},
		menuItem{"Audit trail and history", "", func(m *tuiModel) tea.Cmd { m.openPolicyAudit(); return nil }})
	m.modal = newMenu(fmt.Sprintf("Sensitivity zones · %s v%d", orDefaultStr(d.Name, "policy"), d.Version), items)
}

// openClearance: set one agent's clearance.
func (m *tuiModel) openClearance(agent string) {
	p, err := policy.Load(m.h)
	if err != nil || p == nil {
		return
	}
	var names []string
	for _, l := range p.Levels {
		names = append(names, l.Name)
	}
	cur := policy.ClearanceOf(m.h, p, agent)
	m.modal = newForm("Clearance of "+hive.Clean(agent, 32), []field{
		withHint(selectField("Level", names, cur), "what it may read and handle: its sandbox, tools, connectors, gateway and prompt follow it at its next start. Only you change this; no agent can, god included"),
	}, func(m *tuiModel, _ []string) tea.Cmd {
		lv := m.modal.val("Level")
		return m.run(func() statusMsg {
			if err := policy.SetClearance(m.h, p, agent, lv, policyWho()); err != nil {
				return failed("clearance: " + err.Error())
			}
			return statusMsg{text: fmt.Sprintf("%s is now cleared %s; restart it to apply (sb restart %s)", agent, lv, agent), reload: true}
		})
	})
	m.modal.ok = "Save"
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

func (m *tuiModel) openLevels(p *policy.Policy) {
	var lines []string
	for i, l := range p.Levels {
		lines = append(lines, fmt.Sprintf("%d. %s  %s", i+1, strings.ToUpper(l.Name), stDim.Render(l.Description)))
		prov := "any engine and model"
		if len(l.Providers) > 0 {
			var ps []string
			for _, pr := range l.Providers {
				s := orDefaultStr(pr.Engine, "any") + "@" + orDefaultStr(pr.Endpoint, "default")
				if pr.ZeroRetention {
					s += " (zero retention)"
				}
				ps = append(ps, s)
			}
			prov = strings.Join(ps, ", ")
		}
		lines = append(lines, "   runs on: "+prov)
		gw := "not required"
		if l.Gateway.Required {
			var acts []string
			for k, v := range l.Gateway.Actions {
				acts = append(acts, k+"="+v)
			}
			sort.Strings(acts)
			gw = "REQUIRED " + strings.Join(acts, " ")
		}
		lines = append(lines, "   AI gateway: "+gw)
		lines = append(lines, fmt.Sprintf("   mail to lower levels: %s · web off: %s · connectors off: %s · outside triggers off: %s",
			orDefaultStr(l.MailDown, "block"), yesNo(l.Egress.DenyWeb), yesNo(l.Egress.DenyConnectors), yesNo(l.Egress.DenyTriggers)), "")
	}
	m.modal = newText("Levels", lines)
}

func (m *tuiModel) openLabels(p *policy.Policy) {
	var lines []string
	add := func(kind string, k, lv string) {
		lines = append(lines, fmt.Sprintf("%-12s %-44s %s", kind, clip(k, 44), lv))
	}
	lines = append(lines, stFaint.Render(fmt.Sprintf("default label %s (what is not listed) · default clearance %s", p.DefaultLab(), p.DefaultClear())), "")
	for _, l := range p.Labels.Paths {
		add("folder", l.Glob, l.Level)
	}
	for _, l := range p.Labels.Deliverables {
		add("deliverable", l.Glob, l.Level)
	}
	for _, kv := range []struct {
		n string
		m map[string]string
	}{{"connector", p.Labels.Connectors}, {"trigger", p.Labels.Triggers}, {"secret", p.Labels.Secrets}, {"runner", p.Labels.Runners}} {
		var ks []string
		for k := range kv.m {
			ks = append(ks, k)
		}
		sort.Strings(ks)
		for _, k := range ks {
			add(kv.n, k, kv.m[k])
		}
	}
	lines = append(lines, "", stFaint.Render("change: sb policy label path|deliverable|connector|secret|runner KEY LEVEL"))
	m.modal = newText("Labels", lines)
}

func (m *tuiModel) openGatewayStats() {
	var lines []string
	for _, n := range office.Order(m.h) {
		_, lv, req := policy.GatewayLevel(m.h, n)
		if !req {
			continue
		}
		s, up := policy.ReadGatewayState(m.h, n)
		if !up {
			lines = append(lines, fmt.Sprintf("%-16s %-12s DOWN (no agent running, or not started yet)", n, lv))
			continue
		}
		var ents []string
		for k, v := range s.Entities {
			ents = append(ents, fmt.Sprintf("%s %d", k, v))
		}
		sort.Strings(ents)
		lines = append(lines, fmt.Sprintf("%-16s %-12s up since %s → %s", n, lv, s.Started, s.Upstream),
			fmt.Sprintf("   %d requests · %d blocked · %d errors · replaced: %s", s.Requests, s.Blocked, s.Errors, orDefaultStr(strings.Join(ents, ", "), "nothing yet")))
	}
	if len(lines) == 0 {
		lines = []string{"No agent is cleared for a level that requires the AI gateway."}
	}
	m.modal = newText("AI gateway", lines)
}

func (m *tuiModel) openPolicyAudit() {
	lines := []string{stFaint.Render("versions: ")}
	for _, v := range policy.History(m.h) {
		lines[0] += fmt.Sprintf("v%d ", v)
	}
	lines = append(lines, "")
	tail := policy.AuditTail(m.h, 40)
	for i := len(tail) - 1; i >= 0; i-- {
		lines = append(lines, clip(tail[i], 160))
	}
	m.modal = newText("Policy audit (counts and names, never values)", lines)
}

// openSignoffs lists what is held for the human: mail going down a level,
// incoming work (intake review) and connector results.
func (m *tuiModel) openSignoffs() {
	items := policy.Signoffs(m.h, false)
	if len(items) == 0 {
		m.modal = newText("Sign-off", []string{"Nothing waits for you."})
		return
	}
	var mi []menuItem
	for _, it := range items {
		it := it
		what := redactionSummary(it.Redactions)
		if it.Kind != "" {
			what = "found: " + redactionSummary(it.Entities)
		}
		mi = append(mi, menuItem{fmt.Sprintf("%s%s → %s  %s  %s", kindTag(it), it.From, it.To, hive.Clean(it.Subject, 40), stDim.Render("("+what+")")), "",
			func(m *tuiModel) tea.Cmd { m.openSignoff(it); return nil }})
	}
	m.modal = newMenu("Held for your sign-off", mi)
}

func (m *tuiModel) openSignoff(it policy.Item) {
	m.modal = newText(fmt.Sprintf("%s%s (%s) → %s (%s)", kindTag(it), it.From, it.FromLevel, it.To, it.ToLevel), nil)
	m.modal.draw = func(m *tuiModel, w int) []string {
		var out []string
		if it.Kind == "" {
			out = []string{stFaint.Render("What goes to " + it.To + " (values already taken out: " + redactionSummary(it.Redactions) + ")"), "",
				stGold.Render("Subject: ") + hive.Clean(it.Subject, 200), ""}
			for _, l := range strings.Split(it.Body, "\n") {
				out = append(out, clip(l, w))
			}
			return out
		}
		// Incoming work: the human sees the values (they decide), then what
		// the redacted version would be.
		out = []string{stFaint.Render(fmt.Sprintf("%s · rule: %s", it.Source, it.Rule)),
			stFaint.Render(fmt.Sprintf("found: %s · looks like: %s", redactionSummary(it.Entities), it.Suggested)), "",
			stGold.Render("Subject: ") + hive.Clean(it.Original.Subject, 200), ""}
		for _, l := range strings.Split(it.Original.Body, "\n") {
			out = append(out, clip(l, w))
		}
		out = append(out, "", stFaint.Render("Redacted for "+it.To+" (d delivers this):"), "")
		for _, l := range strings.Split(it.Body, "\n") {
			out = append(out, clip(l, w))
		}
		return out
	}
	deliver := func(d policy.Decision, said string) func(m *tuiModel) tea.Cmd {
		return func(m *tuiModel) tea.Cmd {
			return m.run(func() statusMsg {
				if err := policy.Release(m.h, it.ID, d, policyWho()); err != nil {
					return failed("sign-off: " + err.Error())
				}
				return statusMsg{text: said, reload: true}
			})
		}
	}
	m.modal.btns = []modalBtn{
		{"a", "Approve and deliver", true, deliver(policy.Decision{}, "delivered to "+it.To)},
	}
	if it.Kind != "" {
		m.modal.btns = append(m.modal.btns, modalBtn{"d", "Approve redacted", false, deliver(policy.Decision{Redact: true}, "delivered redacted to "+it.To)})
	}
	if it.Kind == policy.KindIntake {
		m.modal.btns = append(m.modal.btns, modalBtn{"t", "Reroute", false, func(m *tuiModel) tea.Cmd {
			var names []string
			for _, n := range office.Order(m.h) {
				if n != it.To {
					names = append(names, n)
				}
			}
			if len(names) == 0 {
				return nil
			}
			m.modal = newForm("Reroute to", []field{withHint(selectField("Agent", names, names[0]), "delivered as written; use Approve redacted first if it must be cleaned")},
				func(m *tuiModel, _ []string) tea.Cmd {
					to := m.modal.val("Agent")
					return deliver(policy.Decision{Reroute: to}, "rerouted to "+to)(m)
				})
			m.modal.ok = "Reroute"
			return nil
		}})
	}
	m.modal.btns = append(m.modal.btns, modalBtn{"r", "Reject", false, func(m *tuiModel) tea.Cmd {
		m.modal = newForm("Reject: "+hive.Clean(it.Subject, 40), []field{withHint(areaField("Reason", "", "what the sender is told"), "")},
			func(m *tuiModel, _ []string) tea.Cmd {
				why := m.modal.val("Reason")
				return m.run(func() statusMsg {
					if err := policy.Reject(m.h, it.ID, why, policyWho()); err != nil {
						return failed("sign-off: " + err.Error())
					}
					return statusMsg{text: "rejected; " + it.From + " is told", reload: true}
				})
			})
		m.modal.ok = "Reject"
		return nil
	}})
}

// openIntakeRules shows which incoming work is held for review.
func (m *tuiModel) openIntakeRules(p *policy.Policy) {
	var lines []string
	if len(p.Intake) == 0 {
		lines = append(lines, "No intake rules: nothing incoming is held for your review.")
	}
	for i, r := range p.Intake {
		lines = append(lines, fmt.Sprintf("%d. %s", i+1, r))
	}
	lines = append(lines, "", stFaint.Render("change: sb policy intake add from connector when label>=confidential · sb policy intake rm N"),
		stFaint.Render("dry run on a text: sb policy explain TEXT"))
	m.modal = newText("Intake review", lines)
}
