package main

// The edit form's office-access rows (office/officeaccess.go): SSH through
// the office and the office web tools, per agent.

import "scranton-branch-herdr/internal/office"

const (
	fSSH = "SSH through the office"
	fWeb = "Office web tools"
)

func accessFields(e office.AgentEdit) []field {
	web := field{label: fWeb, kind: fSelect, opts: []string{office.WebDefault, office.WebOn, office.WebOff},
		labels: []string{"By engine (" + map[bool]string{true: "on", false: "off"}[office.WebToolsOn(e.Kind, office.WebDefault)] + " for " + e.Kind + ")", "On", "Off"},
		hint:   "web_fetch and web_search, run by the office outside its sandbox"}
	web.pick(e.Web)
	return []field{
		toggleField(fSSH, e.SSH, "git over SSH with your ssh-agent's keys, never seen by it; each host asked in Secrets (V)"),
		web,
	}
}

func accessValues(md *modal, e office.AgentEdit) (bool, string) {
	ssh, web := e.SSH, e.Web
	if f := md.named(fSSH); f != nil {
		ssh = f.on
	}
	if f := md.named(fWeb); f != nil {
		web = f.value()
	}
	return ssh, web
}

// sshAskText describes an SSH question (Secrets view, sb runner asks).
func sshAskText(a office.RunnerAsk) []string {
	return []string{
		a.Agent + " wants to sign in to " + a.Host + " over SSH (git push, pull or fetch)",
		"key: " + a.Key,
		"Once: this sign-in only. Always: every sign-in of " + a.Agent + " to " + a.Host + " until you revoke it (sb access revoke " + a.Agent + ").",
		"The key never reaches the agent: your ssh-agent signs, outside its sandbox.",
	}
}
