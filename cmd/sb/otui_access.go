package main

// The edit form's office-access rows (office/officeaccess.go): SSH through
// the office, the office web tools and Docker through the office, per agent.

import "scranton-branch-herdr/internal/office"

const (
	fSSH    = "SSH through the office"
	fWeb    = "Office web tools"
	fDocker = "Docker through the office"
)

func accessFields(e office.AgentEdit) []field {
	web := field{label: fWeb, kind: fSelect, opts: []string{office.WebDefault, office.WebOn, office.WebOff},
		labels: []string{"By engine (" + map[bool]string{true: "on", false: "off"}[office.WebToolsOn(e.Kind, office.WebDefault)] + " for " + e.Kind + ")", "On", "Off"},
		hint:   "web_fetch and web_search, run by the office outside its sandbox"}
	web.pick(e.Web)
	dock := field{label: fDocker, kind: fSelect, opts: []string{office.DockerOff, office.DockerRead, office.DockerManage},
		labels: []string{"Off", "Read (list, inspect, logs of its own)", "Manage (run, build, stop its own)"},
		hint:   "a filtered Docker socket: never the real one; its containers get no host access, only its folders mounted"}
	dock.pick(e.Docker)
	return []field{
		toggleField(fSSH, e.SSH, "git over SSH with your ssh-agent's keys, never seen by it; each host asked in Secrets (V)"),
		web,
		dock,
	}
}

func accessValues(md *modal, e office.AgentEdit) (bool, string, string) {
	ssh, web, dock := e.SSH, e.Web, e.Docker
	if f := md.named(fSSH); f != nil {
		ssh = f.on
	}
	if f := md.named(fWeb); f != nil {
		web = f.value()
	}
	if f := md.named(fDocker); f != nil {
		dock = f.value()
	}
	return ssh, web, dock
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

// dockerAskText describes a Docker question (Secrets view, sb runner asks).
func dockerAskText(a office.RunnerAsk) []string {
	what := "run a container of image " + a.Host
	if a.Key == "build" {
		what = "build an image"
	}
	l := []string{a.Agent + " wants to " + what + " through the office's Docker proxy", "call: " + a.Runner.Command}
	if a.Why == office.DockerApproveEvery {
		l = append(l, "The office asks for every run and build (sb access docker approval): only this one is allowed.")
	} else {
		l = append(l, "Once: this one only. Always: every "+a.Key+" of "+map[bool]string{true: "images", false: a.Host}[a.Key == "build"]+" by "+a.Agent+" until you revoke it (sb access docker revoke "+a.Agent+").")
	}
	return append(l, "Its containers get no privileges, host namespaces or devices, and mount only its own folders; the real Docker socket never reaches it.")
}
