package main

// The edit form's office-access rows (office/officeaccess.go): SSH through
// the office, the office web tools and Docker through the office, per agent.

import (
	"fmt"
	"strconv"
	"strings"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

const (
	fGitSSH   = "Git over SSH through the office"
	fGitRules = "Git rules"
	fSSH      = "Raw SSH through the office"
	fWeb      = "Office web tools"
	fDocker   = "Docker through the office"
)

// accessSet is what the access rows of the edit form hold.
type accessSet struct {
	SSH, GitSSH bool
	GitRules    []office.GitRule
	Web, Docker string
}

func accessFields(h *hive.Hive, name string, e office.AgentEdit) []field {
	web := field{label: fWeb, kind: fSelect, opts: []string{office.WebDefault, office.WebOn, office.WebOff},
		labels: []string{"By engine (" + map[bool]string{true: "on", false: "off"}[office.WebToolsOn(e.Kind, office.WebDefault)] + " for " + e.Kind + ")", "On", "Off"},
		hint:   "web_fetch and web_search, run by the office outside its sandbox"}
	web.pick(e.Web)
	dock := field{label: fDocker, kind: fSelect, opts: []string{office.DockerOff, office.DockerRead, office.DockerManage},
		labels: []string{"Off", "Read (list, inspect, logs of its own)", "Manage (run, build, stop its own)"},
		hint:   "a filtered Docker socket: never the real one; its containers get no host access, only its folders mounted"}
	dock.pick(e.Docker)
	var lines []string
	for _, r := range office.GitRules(h, name) {
		lines = append(lines, r.String())
	}
	if len(lines) == 0 { // suggested: its project's remotes, to read; saved only with the form
		for _, r := range office.GitDefaultRules(office.GitCwd(h, name)) {
			lines = append(lines, r.String())
		}
	}
	rules := withHint(areaField(fGitRules, strings.Join(lines, "\n"), "host:repo read|write [refs=sb/<agent>/*] [+default-branch] [+delete] [port=N]"),
		"one rule per line, nothing else is allowed (new ones start with its project's remotes, to read); a write rule keeps main and master unless +default-branch; an unknown repo is asked in Secrets (V)")
	return []field{
		toggleField(fGitSSH, e.GitSSH, "git over SSH: only git's own services, per repository, your keys never seen by it"),
		rules,
		toggleField(fSSH, e.SSH, "raw SSH: signs any login with any of your ssh-agent's keys and sees nothing after it; prefer git over SSH (off by default)"),
		web,
		dock,
	}
}

func accessValues(md *modal, e office.AgentEdit) (accessSet, error) {
	v := accessSet{SSH: e.SSH, GitSSH: e.GitSSH, Web: e.Web, Docker: e.Docker}
	if f := md.named(fSSH); f != nil {
		v.SSH = f.on
	}
	if f := md.named(fGitSSH); f != nil {
		v.GitSSH = f.on
	}
	if f := md.named(fWeb); f != nil {
		v.Web = f.value()
	}
	if f := md.named(fDocker); f != nil {
		v.Docker = f.value()
	}
	if md.named(fGitRules) != nil {
		for i, l := range strings.Split(md.val(fGitRules), "\n") {
			if l = strings.TrimSpace(l); l == "" || strings.HasPrefix(l, "#") {
				continue
			}
			r, err := office.ParseGitRuleLine(l)
			if err != nil {
				return v, fmt.Errorf("line %d: %v", i+1, err)
			}
			v.GitRules = append(v.GitRules, r)
		}
	}
	return v, nil
}

// gitAskText describes a git question (Secrets view, sb runner asks).
func gitAskText(a office.RunnerAsk) []string {
	port := 0
	fmt.Sscan(a.Fingerprint, &port)
	t := office.GitTarget(a.Host, port, a.Why)
	what := map[string]string{office.GitRead: "read (fetch, clone, pull)", office.GitWrite: "write (push)"}[a.Key]
	return []string{
		a.Agent + " wants git over SSH on " + t + ": " + what,
		"Once: this call only. Always: a rule for exactly this repository" + map[bool]string{true: ", for the branches this push updates (main and master stay protected; a later push elsewhere asks again)", false: ""}[a.Key == office.GitWrite] + ", until you remove it (sb access git deny " + a.Agent + " " + a.Host + ":" + a.Why + map[bool]string{true: " --port " + strconv.Itoa(port), false: ""}[port != 0 && port != 22] + ").",
		"Only git's own services run, with your keys outside its sandbox; the agent never sees a key.",
	}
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
