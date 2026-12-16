package office

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/sandbox"
)

// RunnerPlace is where and how a runner runs for an agent: its folder
// (the agent's own, from its role: never a path the agent names) and the
// sandbox around it.
type RunnerPlace struct {
	Cwd  string
	Wrap []string // the sandbox's argv before the command (nil: none)
	Mode string   // bwrap | seatbelt | none
}

// RunnerSandbox is the place of agent's runs. The command runs in a
// sandbox like the agent's own: it writes only where the agent may (its
// folder, its hive folder, research/, its worktree's git refs), the
// office's control files stay read-only, and every office's secrets, the
// human's keys and cloud logins and herdr's sockets are hidden. Its secrets
// reach it in its environment only. An agent the human runs without a
// sandbox gets runs without one; for a sandboxed agent no sandbox here
// means no run (fail closed).
func RunnerSandbox(h *hive.Hive, agent string) (RunnerPlace, error) {
	role, err := h.Role(agent)
	if err != nil {
		return RunnerPlace{}, fmt.Errorf("no agent %s", hive.Clean(agent, 40))
	}
	cwd := role.Cwd
	if st, err := os.Stat(cwd); err != nil || !st.IsDir() {
		return RunnerPlace{}, fmt.Errorf("%s's folder %s is not there", agent, cwd)
	}
	if role.Sandbox == "none" || role.Sandbox == SandboxOff {
		return RunnerPlace{Cwd: cwd, Mode: "none"}, nil
	}
	k, bin := sandbox.Available()
	if k == sandbox.None {
		return RunnerPlace{}, errors.New("no OS sandbox on this machine: runners of sandboxed agents do not run")
	}
	if err := sandbox.Probe(); err != nil {
		return RunnerPlace{}, err
	}
	home, _ := os.UserHomeDir()
	dir := h.AgentDir(agent)
	writable := uniq([]string{cwd, dir, filepath.Join(h.Root, "research")})
	gitWritable, gitReadOnly := worktreeGitScope(h, agent, cwd)
	writable = uniq(append(writable, gitWritable...))
	_, hiddenFiles := hiddenHomePaths(home, nil)
	herdrDirs, herdrFiles := herdr.Hidden()
	hiddenFiles = append(hiddenFiles, herdrFiles...)
	for _, other := range otherAgentDirs(h, agent) {
		hiddenFiles = append(hiddenFiles, filepath.Join(other, "mcp.json"))
	}
	hiddenFiles = append(hiddenFiles, RealDockerSockets()...) // dockeraccess.go
	hiddenFiles = append(hiddenFiles, legacyConnectorsPath(h))
	prof := sandbox.Profile{
		Writable:    writable,
		ReadOnly:    []string{filepath.Join(h.Root, "agents")},
		Controls:    append(controlsNow(h, cwd, agent), gitReadOnly...),
		Home:        home,
		Hide:        append([]string{filepath.Dir(SecretsDir(h)), DockerDesktopWSLDir}, herdrDirs...),
		HideFiles:   existing(hiddenFiles),
		DenySockets: DeniedDockerSockets(),
	}
	switch k {
	case sandbox.Bwrap:
		return RunnerPlace{Cwd: cwd, Mode: "bwrap", Wrap: append(append([]string{bin}, sandbox.BwrapArgs(prof, sandbox.Exists)...), "--chdir", cwd, "--")}, nil
	case sandbox.Seatbelt:
		if runtime.GOOS != "darwin" {
			break
		}
		// The profile lives with the secrets: no agent reads or changes it.
		p := filepath.Join(SecretsDir(h), "runner-"+agent+".sb")
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			return RunnerPlace{}, err
		}
		if err := os.WriteFile(p, []byte(sandbox.SeatbeltProfile(prof)), 0o600); err != nil {
			return RunnerPlace{}, err
		}
		return RunnerPlace{Cwd: cwd, Mode: "seatbelt", Wrap: []string{bin, "-f", p}}, nil
	}
	return RunnerPlace{}, errors.New("no OS sandbox on this machine: runners of sandboxed agents do not run")
}
