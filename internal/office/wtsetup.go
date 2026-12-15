package office

// A worktree's own setup and teardown, and what keeps parallel agents from
// colliding at run time. The setup command (install dependencies, build,
// seed a database…) runs once in a new worktree, before the agent starts,
// in a sandbox like the agent's; the teardown when the worktree is removed.
// Each agent with a worktree gets its own block of ports (PORT,
// SB_PORT_BASE, SB_PORT_COUNT) and SB_AGENT, so two dev servers never take
// the same port, and optionally a .env made from a template with them.
//
// The commands come from, last wins: the repository's .sb/worktree.json
// (committed with the project), the office's settings (sb worktree config),
// the agent's own (the hire and edit forms). All three are the human's:
// an agent cannot change them (the repository file is read from the
// human's checkout, not the agent's worktree).

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"scranton-branch-herdr/internal/hive"
)

// Ports: the first port handed out and the last block's end.
const (
	portFirst    = 20000
	portLast     = 40000
	defaultPorts = 10
)

// WorktreeSettings is hive.WorktreeSettings (the office's), here too.
type WorktreeSettings = hive.WorktreeSettings

// repoWorktreeFile is the repository's own settings, in its root.
const repoWorktreeFile = ".sb/worktree.json"

func agentWTPath(h *hive.Hive, name string) string {
	return filepath.Join(WorktreeRoot(h), "."+name+".setup.json")
}

func setupDonePath(h *hive.Hive, name string) string {
	return filepath.Join(WorktreeRoot(h), "."+name+".setup-done")
}

func portsPath(h *hive.Hive) string { return filepath.Join(WorktreeRoot(h), ".ports.json") }

// AgentWorktreeSettings are the agent's own (the hire and edit forms).
func AgentWorktreeSettings(h *hive.Hive, name string) WorktreeSettings {
	var s WorktreeSettings
	if b, err := os.ReadFile(agentWTPath(h, name)); err == nil {
		_ = json.Unmarshal(b, &s)
	}
	return s
}

// SetAgentWorktreeSettings saves the agent's own setup and teardown
// (empty: the office's or the repository's).
func SetAgentWorktreeSettings(h *hive.Hive, name, setup, teardown string) error {
	if !hive.NameRe.MatchString(name) {
		return fmt.Errorf("bad agent name %q", name)
	}
	if err := os.MkdirAll(WorktreeRoot(h), 0o755); err != nil {
		return err
	}
	s := WorktreeSettings{Setup: strings.TrimSpace(setup), Teardown: strings.TrimSpace(teardown)}
	if s.Setup == "" && s.Teardown == "" {
		err := os.Remove(agentWTPath(h, name))
		if os.IsNotExist(err) {
			err = nil
		}
		return err
	}
	return hive.WriteJSONAtomic(agentWTPath(h, name), s)
}

// SetOfficeWorktreeSettings changes the office's settings (fn edits them).
func SetOfficeWorktreeSettings(h *hive.Hive, fn func(*WorktreeSettings)) error {
	return h.UpdateOffice(func(o *hive.Office) {
		s := WorktreeSettings{}
		if o.Worktree != nil {
			s = *o.Worktree
		}
		fn(&s)
		if s == (WorktreeSettings{}) {
			o.Worktree = nil
		} else {
			o.Worktree = &s
		}
	})
}

// repoWorktreeSettings reads the repository's .sb/worktree.json from the
// human's checkout.
func repoWorktreeSettings(repo string) WorktreeSettings {
	var s WorktreeSettings
	if repo == "" {
		return s
	}
	if b, err := readCapped(filepath.Join(repo, repoWorktreeFile), 64<<10); err == nil {
		_ = json.Unmarshal(b, &s)
	}
	return s
}

// WorktreeConfig is what applies to agent name: repository, then office,
// then the agent's own.
func WorktreeConfig(h *hive.Hive, name string) WorktreeSettings {
	repo := ""
	if m, err := ReadWorktreeMeta(h, name); err == nil {
		repo = m.Repo
	}
	s := repoWorktreeSettings(repo)
	over := func(o WorktreeSettings) {
		if o.Setup != "" {
			s.Setup = o.Setup
		}
		if o.Teardown != "" {
			s.Teardown = o.Teardown
		}
		if o.EnvTemplate != "" {
			s.EnvTemplate = o.EnvTemplate
		}
		if o.Ports != 0 {
			s.Ports = o.Ports
		}
	}
	if o := h.Office().Worktree; o != nil {
		over(*o)
	}
	over(AgentWorktreeSettings(h, name))
	return s
}

// AgentPorts is agent name's block of ports: its first port and how many
// (0, 0: the office gives none). The first call hands out the lowest free
// block; it stays the agent's until its worktree is removed.
func AgentPorts(h *hive.Hive, name string) (int, int) {
	n := WorktreeConfig(h, name).Ports
	if n < 0 {
		return 0, 0
	}
	if n == 0 {
		n = defaultPorts
	}
	n = min(n, 1000)
	defer h.Lock("ports")()
	blocks := map[string][2]int{}
	if b, err := os.ReadFile(portsPath(h)); err == nil {
		_ = json.Unmarshal(b, &blocks)
	}
	if b, ok := blocks[name]; ok && b[1] == n {
		return b[0], b[1]
	}
	delete(blocks, name)
	var used [][2]int
	for _, b := range blocks {
		used = append(used, b)
	}
	sort.Slice(used, func(i, j int) bool { return used[i][0] < used[j][0] })
	start := portFirst
	for _, b := range used {
		if start+n <= b[0] {
			break
		}
		start = max(start, b[0]+b[1])
	}
	if start+n > portLast {
		return 0, 0
	}
	blocks[name] = [2]int{start, n}
	if os.MkdirAll(WorktreeRoot(h), 0o755) == nil {
		_ = hive.WriteJSONAtomic(portsPath(h), blocks)
	}
	return start, n
}

// releasePorts gives the agent's block back.
func releasePorts(h *hive.Hive, name string) {
	defer h.Lock("ports")()
	blocks := map[string][2]int{}
	b, err := os.ReadFile(portsPath(h))
	if err != nil || json.Unmarshal(b, &blocks) != nil {
		return
	}
	if _, ok := blocks[name]; ok {
		delete(blocks, name)
		_ = hive.WriteJSONAtomic(portsPath(h), blocks)
	}
}

// WorktreeEnv is what an agent working in its worktree gets in its
// environment (and its setup and teardown): SB_AGENT, SB_WORKTREE, and its
// ports. nil when it has no worktree.
func WorktreeEnv(h *hive.Hive, name string) map[string]string {
	wt := Worktree(h, name)
	if wt == "" {
		return nil
	}
	env := map[string]string{"SB_AGENT": name, "SB_WORKTREE": wt}
	if base, n := AgentPorts(h, name); n > 0 {
		env["PORT"], env["SB_PORT_BASE"], env["SB_PORT_COUNT"] = strconv.Itoa(base), strconv.Itoa(base), strconv.Itoa(n)
	}
	return env
}

// envDest: where a template is copied in the worktree (.env.example → .env).
func envDest(tmpl string) string {
	b := filepath.Base(tmpl)
	for _, suf := range []string{".example", ".template", ".sample", ".tmpl", ".dist"} {
		b = strings.TrimSuffix(b, suf)
	}
	return filepath.Join(filepath.Dir(tmpl), b)
}

// copyEnvTemplate makes the worktree's .env from the template in the
// human's checkout, with ${PORT}, ${SB_PORT_BASE}, ${SB_PORT_COUNT},
// ${SB_AGENT} filled in. A file already there is kept.
func copyEnvTemplate(repo, wt, tmpl string, env map[string]string) (string, error) {
	tmpl = filepath.Clean(tmpl)
	if filepath.IsAbs(tmpl) || tmpl == "." || strings.HasPrefix(tmpl, "..") {
		return "", fmt.Errorf("env template %q: a file inside the repository", tmpl)
	}
	b, err := readCapped(filepath.Join(repo, tmpl), 1<<20)
	if err != nil {
		return "", fmt.Errorf("env template: %w", err)
	}
	dest := filepath.Join(wt, envDest(tmpl))
	if _, err := os.Lstat(dest); err == nil {
		return "", nil // the agent's own (or an earlier copy): kept
	}
	s := string(b)
	for _, k := range []string{"PORT", "SB_PORT_BASE", "SB_PORT_COUNT", "SB_AGENT"} {
		s = strings.ReplaceAll(s, "${"+k+"}", env[k])
	}
	f, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	defer f.Close()
	_, err = f.WriteString(s)
	return dest, err
}

// hookTimeout bounds a setup or teardown.
var hookTimeout = 20 * time.Minute

// HookLog is where the last setup or teardown wrote its output.
func HookLog(h *hive.Hive, name, which string) string {
	return filepath.Join(h.AgentDir(name), "worktree-"+which+".log")
}

// SetupDone: the setup ran for this command already.
func SetupDone(h *hive.Hive, name string) bool {
	c := WorktreeConfig(h, name)
	if Worktree(h, name) == "" || c.Setup == "" && c.EnvTemplate == "" {
		return true
	}
	b, err := os.ReadFile(setupDonePath(h, name))
	return err == nil && strings.TrimSpace(string(b)) == setupKey(c)
}

// setupKey: what a setup that ran was (another command, or template, runs again).
func setupKey(c WorktreeSettings) string { return cmdSum(c.Setup + "\x00" + c.EnvTemplate) }

func cmdSum(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:8])
}

// RunWorktreeHook runs the agent's setup or teardown in its worktree, in
// a sandbox like the agent's (RunnerSandbox), with WorktreeEnv. A setup runs
// once per command (force: again); it also makes the .env from the
// template. The output goes to the agent's folder (HookLog). "" and nil
// when there is nothing to run.
func RunWorktreeHook(h *hive.Hive, name, which string, force bool) (string, error) {
	wt := Worktree(h, name)
	if wt == "" {
		return "", fmt.Errorf("%s has no worktree", name)
	}
	cfg := WorktreeConfig(h, name)
	command := map[string]string{"setup": cfg.Setup, "teardown": cfg.Teardown}[which]
	if which != "setup" && which != "teardown" {
		return "", fmt.Errorf("%q: setup or teardown", which)
	}
	if command == "" && (which != "setup" || cfg.EnvTemplate == "") {
		return "", nil
	}
	env := WorktreeEnv(h, name)
	var notes []string
	if which == "setup" && cfg.EnvTemplate != "" {
		if m, err := ReadWorktreeMeta(h, name); err == nil {
			if dest, err := copyEnvTemplate(m.Repo, wt, cfg.EnvTemplate, env); err != nil {
				notes = append(notes, err.Error())
			} else if dest != "" {
				notes = append(notes, "made "+dest+" from "+cfg.EnvTemplate)
			}
		}
	}
	if which == "setup" && (command == "" || !force && SetupDone(h, name)) {
		_ = os.WriteFile(setupDonePath(h, name), []byte(setupKey(cfg)+"\n"), 0o644)
		return strings.Join(notes, "; "), nil
	}
	place, err := RunnerSandbox(h, name)
	if err != nil {
		return "", fmt.Errorf("%s: no sandbox to run it in: %w", which, err)
	}
	role, _ := h.Role(name)
	kind := ""
	if role != nil {
		kind = role.Kind
	}
	ctx, cancel := context.WithTimeout(context.Background(), hookTimeout)
	defer cancel()
	argv := append(append([]string{}, place.Wrap...), "/bin/sh", "-c", command)
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = wt
	cmd.Env = CleanEnv(os.Environ(), kind)
	for k, v := range env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	start := time.Now()
	out, runErr := cmd.CombinedOutput()
	exit := 0
	var ee *exec.ExitError
	if errors.As(runErr, &ee) {
		exit = ee.ExitCode()
	} else if runErr != nil {
		exit = -1
	}
	log := fmt.Sprintf("# %s of %s, %s, in %s (%s)\n$ %s\n%s\n# exit %d after %s\n", which, name, start.Format(time.RFC3339), wt, place.Mode, command, out, exit, time.Since(start).Round(time.Millisecond))
	_ = hive.WriteNoFollow(h.Root, HookLog(h, name, which), []byte(log), 0o644)
	h.Log(map[string]any{"kind": "worktree-" + which, "agent": name, "exit": exit})
	if runErr != nil {
		return "", fmt.Errorf("%s exited %d (log: %s)", which, exit, HookLog(h, name, which))
	}
	if which == "setup" {
		_ = os.WriteFile(setupDonePath(h, name), []byte(setupKey(cfg)+"\n"), 0o644)
	}
	return strings.Join(append(notes, which+" ok (log: "+HookLog(h, name, which)+")"), "; "), nil
}
