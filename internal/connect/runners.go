package connect

// Runners (office/vault.go) run here, in the office's gateway, outside
// every sandbox: an agent's runner tools (runner_list, runner_run,
// runner_propose in `sb mcp`) send one request over the gateway socket
// with the agent's token, and get one answer back. The gateway decides the
// folder (the agent's own), the sandbox (like the agent's) and the secrets
// (the runner's, resolved now, in the command's environment only); the
// answer has every secret value masked. A run the human must approve is
// asked in the dashboard's Secrets view (and `sb runner approve`), with a herdr
// toast; the gateway waits for the answer a little, then tells the agent to
// call again when the human answered.

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
	"scranton-branch-herdr/internal/policy"
)

// RunnerAskWait is how long a run waits for the human's answer before the
// agent is told to call again later.
var RunnerAskWait = 45 * time.Second

// RunnerNotify shows the human a toast (set by the binary; nil in tests).
var RunnerNotify func(h *hive.Hive, title, body string)

// maxRunnerOutput: what a run returns at most.
const maxRunnerOutput = 200 << 10

// RunnerRequest is what an agent's runner tool sends.
type RunnerRequest struct {
	Op          string   `json:"op"` // list | run | propose | connectors
	Name        string   `json:"name,omitempty"`
	Command     string   `json:"command,omitempty"`
	Secrets     []string `json:"secrets,omitempty"`
	Why         string   `json:"why,omitempty"`
	Description string   `json:"description,omitempty"`
}

type runnerReply struct {
	Text  string `json:"text,omitempty"`
	Error string `json:"error,omitempty"`
}

// RunResult is one run's outcome.
type RunResult struct {
	Exit     int
	Output   string // masked
	Duration time.Duration
	Mode     string
}

// resolveSecrets reads the runner's secrets now (op:// with `op read`).
// agent "" is the human: every secret; else only the ones for agent.
func resolveSecrets(h *hive.Hive, r office.Runner, agent string) (map[string]string, error) {
	if err := office.RunnerUsable(h, r, agent); err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, n := range r.Secrets {
		v, _ := office.SecretByName(h, n)
		switch v.Kind {
		case "op":
			s, err := Resolve(v.Ref)
			if err != nil {
				return nil, fmt.Errorf("1Password could not read %s: %v", n, err)
			}
			out[n] = s
			continue
		case "env":
			s, err := Resolve(v.Ref)
			if err != nil {
				return nil, fmt.Errorf("%s: %v", n, err)
			}
			out[n] = s
			continue
		}
		out[n] = office.SecretValue(h, n)
	}
	return out, nil
}

// TestSecret checks that a secret can be read now (a stored value is
// there, a 1Password reference resolves, an env:NAME is set) and says how
// long it is: never the value, never a part of it.
func TestSecret(h *hive.Hive, name string) (string, error) {
	v, ok := office.SecretByName(h, name)
	if !ok {
		return "", fmt.Errorf("no secret named %s", hive.Clean(name, 40))
	}
	if v.Kind == "secret" {
		s := office.SecretValue(h, name)
		if s == "" {
			return "", fmt.Errorf("%s has no value stored", name)
		}
		return fmt.Sprintf("%s: stored, %d characters", name, len(s)), nil
	}
	s, err := Resolve(v.Ref)
	if err != nil {
		return "", fmt.Errorf("%s does not resolve: %s", name, Mask(err.Error(), []string{s}))
	}
	return fmt.Sprintf("%s: %s resolves, %d characters", name, v.Ref, len(s)), nil
}

// runnerEnv: a clean environment (no SB_ or HERDR_ handles), the plain
// variables of the agent, then the runner's secrets.
func runnerEnv(h *hive.Hive, agent string, secrets map[string]string) []string {
	var env []string
	for _, kv := range office.CleanEnv(os.Environ(), "") {
		if !strings.HasPrefix(kv, "SB_") && !strings.HasPrefix(kv, "HERDR_") {
			env = append(env, kv)
		}
	}
	for _, v := range office.LoadEnv(h) {
		if agent == "" || len(v.Agents) == 0 || containsStr(v.Agents, agent) {
			if s, err := Resolve(v.Value); err == nil {
				env = append(env, v.Name+"="+s)
			}
		}
	}
	for k, v := range secrets {
		env = append(env, k+"="+v)
	}
	return append(env, "SB_RUNNER=1")
}

func containsStr(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

// capped keeps the first max bytes written.
type capped struct {
	mu  sync.Mutex
	b   bytes.Buffer
	cut bool
}

func (c *capped) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if room := maxRunnerOutput - c.b.Len(); room < len(p) {
		c.cut = true
		if room > 0 {
			c.b.Write(p[:room])
		}
		return len(p), nil
	}
	c.b.Write(p)
	return len(p), nil
}

// ExecRunner runs r at place with its secrets (agent "": the human ran
// it). The secrets are in the command's environment only, never on a
// command line; the output comes back masked. Every run is logged (who,
// which, exit code, duration; never a value).
func ExecRunner(h *hive.Hive, r office.Runner, place office.RunnerPlace, agent string) (RunResult, error) {
	secrets, err := resolveSecrets(h, r, agent)
	if err != nil {
		return RunResult{}, err
	}
	values := make([]string, 0, len(secrets))
	for _, v := range secrets {
		values = append(values, v)
	}
	argv := append(append([]string{}, place.Wrap...), "/bin/sh", "-c", r.Command)
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = place.Cwd
	cmd.Env = runnerEnv(h, agent, secrets)
	cmd.Stdin = nil
	out := &capped{}
	cmd.Stdout, cmd.Stderr = out, out
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	start := time.Now()
	res := RunResult{Exit: -1, Mode: place.Mode}
	if err := cmd.Start(); err != nil {
		return res, errors.New(Mask(err.Error(), values))
	}
	done := make(chan struct{})
	var timedOut atomic.Bool
	go func() {
		select {
		case <-done:
		case <-time.After(r.Timeout()):
			timedOut.Store(true)
			killGroup(cmd)
		}
	}()
	werr := cmd.Wait()
	close(done)
	res.Duration = time.Since(start)
	if cmd.ProcessState != nil {
		res.Exit = cmd.ProcessState.ExitCode()
	}
	text := out.b.String()
	if out.cut {
		text += "\n[output cut at 200 KB]"
	}
	if timedOut.Load() {
		text += fmt.Sprintf("\n[stopped after %s]", r.Timeout())
	} else if werr != nil && cmd.ProcessState == nil {
		text += "\n[" + werr.Error() + "]"
	}
	res.Output = Mask(text, values)
	who := agent
	if who == "" {
		who = "human"
	}
	h.Log(map[string]any{"kind": "runner", "agent": who, "runner": r.Name, "exit": res.Exit, "ms": res.Duration.Milliseconds(), "sandbox": place.Mode})
	return res, nil
}

// HumanPlace: where the human's own runs go (Setup's run-now and
// `sb runner run` without --agent): the office's project folder, else
// here, without a sandbox (the human runs it, as they would in a shell).
func HumanPlace(h *hive.Hive) office.RunnerPlace {
	dir := h.Office().Project
	if st, err := os.Stat(dir); dir == "" || err != nil || !st.IsDir() {
		dir, _ = os.Getwd()
	}
	return office.RunnerPlace{Cwd: dir, Mode: "none"}
}

func notifyHuman(h *hive.Hive, title, body string) {
	if RunnerNotify != nil {
		RunnerNotify(h, title, body)
	}
}

// RunnerList is runner_list's answer for agent: names, descriptions and
// the secrets each uses (never values), and the secret names it may name
// in a proposal.
func RunnerList(h *hive.Hive, agent string) string {
	var b strings.Builder
	rs := office.LoadRunners(h)
	if len(rs) == 0 {
		b.WriteString("No runners yet. When a task needs a secret, propose one with runner_propose.\n")
	}
	for _, r := range rs {
		fmt.Fprintf(&b, "- %s", r.Name)
		if r.Description != "" {
			fmt.Fprintf(&b, ": %s", r.Description)
		}
		if len(r.Secrets) > 0 {
			fmt.Fprintf(&b, " [uses %s]", strings.Join(r.Secrets, ", "))
		}
		switch r.Approval {
		case office.ApproveAlways:
			b.WriteString(" (the human approves every run)")
		case office.ApproveOnChange:
			b.WriteString(" (the human approves it again after files change)")
		}
		if err := office.RunnerUsable(h, r, agent); err != nil {
			fmt.Fprintf(&b, " (not usable now: %v)", err)
		}
		b.WriteString("\n")
	}
	var names []string
	for _, v := range office.LoadSecrets(h) {
		if v.For(agent) && policy.SecretOK(h, agent, v.Name) == "" {
			names = append(names, v.Name)
		}
	}
	if len(names) > 0 {
		fmt.Fprintf(&b, "Secrets you may name in a proposal (values are never shown): %s\n", strings.Join(names, ", "))
	}
	return b.String()
}

// RunnerRun is runner_run for agent: approval, then the run.
func RunnerRun(h *hive.Hive, agent, name string) (string, error) {
	r, ok := office.RunnerByName(h, strings.TrimSpace(name))
	if !ok {
		return "", fmt.Errorf("no runner named %q (runner_list shows them; runner_propose asks for a new one)", hive.Clean(name, 40))
	}
	if err := office.RunnerUsable(h, r, agent); err != nil {
		return "", fmt.Errorf("runner %s cannot run: %v (ask the human)", r.Name, err)
	}
	place, err := office.RunnerSandbox(h, agent)
	if err != nil {
		return "", fmt.Errorf("runner %s cannot run: %v", r.Name, err)
	}
	fp := ""
	if r.Approval != office.ApproveNever {
		fp = office.Fingerprint(place.Cwd)
	}
	if !office.RunAllowed(h, r, agent, fp) {
		ask, err := office.FileRunnerAsk(h, office.RunnerAsk{Kind: "run", Agent: agent, Runner: r, Fingerprint: fp, Changed: office.RunnerChanged(h, r, agent), Cwd: place.Cwd})
		if err != nil {
			return "", err
		}
		h.Log(map[string]any{"kind": "runner-asked", "agent": agent, "runner": r.Name, "id": ask.ID})
		notifyHuman(h, "sb: "+agent+" wants to run "+r.Name, "Alt+Y answers (Office: approvals), or sb runner approve "+ask.ID)
		ans, ok := office.WaitRunnerAnswer(h, ask.ID, RunnerAskWait)
		switch {
		case !ok:
			return "The human was asked to approve runner " + r.Name + " (" + ask.ID + "). Their answer comes to your inbox; when it says approved, call runner_run again. Do something else meanwhile, or end your turn.", nil
		case !ans.Allow:
			return "", fmt.Errorf("the human declined to run %s", r.Name)
		case !office.RunAllowed(h, r, agent, fp):
			return "", fmt.Errorf("runner %s changed while the human answered: call it again", r.Name)
		}
	}
	res, err := ExecRunner(h, r, place, agent)
	if err != nil {
		return "", fmt.Errorf("runner %s: %v", r.Name, err)
	}
	return fmt.Sprintf("runner %s: exit %d in %s (secrets masked as ***)\n%s", r.Name, res.Exit, res.Duration.Round(time.Millisecond), res.Output), nil
}

// RunnerPropose is runner_propose for agent: the human reviews it later.
func RunnerPropose(h *hive.Hive, agent string, req RunnerRequest) (string, error) {
	r := office.Runner{Name: strings.TrimSpace(req.Name), Command: req.Command, Secrets: req.Secrets, Description: req.Description}
	missing, err := office.CheckProposal(h, &r)
	if err != nil {
		return "", err
	}
	role, err := h.Role(agent)
	if err != nil {
		return "", err
	}
	ask, err := office.FileRunnerAsk(h, office.RunnerAsk{Kind: "propose", Agent: agent, Runner: r, Why: hive.Clean(req.Why, 500), Missing: missing, Cwd: role.Cwd})
	if err != nil {
		return "", err
	}
	h.Log(map[string]any{"kind": "runner-proposed", "agent": agent, "runner": r.Name, "id": ask.ID})
	notifyHuman(h, "sb: "+agent+" proposes runner "+r.Name, "Review it in the dashboard's Secrets view (V), or sb runner proposals")
	msg := "Proposed runner " + r.Name + " (" + ask.ID + "). The human reviews the exact command"
	if len(missing) > 0 {
		msg += " and enters " + strings.Join(missing, ", ")
	}
	return msg + "; the answer comes to your inbox. Do not ask for any value. End your turn or go on with something else.", nil
}

// serveRunners answers one request on a gateway connection.
func (g *Gateway) serveRunners(agent string, in *bufio.Reader, out io.Writer) {
	line, err := in.ReadBytes('\n')
	if err != nil && len(line) == 0 {
		return
	}
	var req RunnerRequest
	if json.Unmarshal(line, &req) != nil {
		writeLine(out, runnerReply{Error: "bad request"})
		return
	}
	var text string
	switch req.Op {
	case "list":
		text = RunnerList(g.H, agent)
	case "run":
		text, err = RunnerRun(g.H, agent, req.Name)
	case "connectors": // seen.go
		text, err = ConnectorTools(g.H, agent)
	case "propose":
		text, err = RunnerPropose(g.H, agent, req)
	default:
		err = errors.New("unknown runner request")
	}
	if err != nil {
		writeLine(out, runnerReply{Error: err.Error()})
		return
	}
	writeLine(out, runnerReply{Text: text})
}

// RunnerCall sends one request to the gateway as agent (the MCP tools).
func RunnerCall(h *hive.Hive, agent string, req RunnerRequest) (string, error) {
	conn, r, err := dialGateway(h, agent, office.RunnersID)
	if err != nil {
		return "", err
	}
	defer conn.Close()
	writeLine(conn, req)
	_ = conn.SetReadDeadline(time.Now().Add(RunnerAskWait + 3700*time.Second))
	line, err := r.ReadBytes('\n')
	if err != nil {
		return "", fmt.Errorf("the gateway did not answer: %v", err)
	}
	var rep runnerReply
	if json.Unmarshal(line, &rep) != nil {
		return "", errors.New("the gateway answered something unreadable")
	}
	if rep.Error != "" {
		return "", errors.New(rep.Error)
	}
	return rep.Text, nil
}
