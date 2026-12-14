// Package phone shows an office in Herdr Mobile. The app talks to
// herdr-core, not to the herdr TUI our agents run in, so each agent gets a
// terminal there that runs `sb phone mirror <agent>`: it reports the
// agent's state (OSC 7501) and, while someone looks at it, shows its pane.
// One more, "office", lists what waits for the human (`sb phone desk`).
package phone

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

// Desk is the name of the office's own entry.
const Desk = "office"

// The states of the Program Status Protocol.
const (
	Idle    = "idle"
	Working = "working"
	Done    = "done"
	Blocked = "blocked"
)

// Status is one report.
type Status struct {
	State string
	Kind  string // blocked: permission | question | auth
	App   string // the engine: the app picks its icon
	Title string
	Msg   string
}

// Encode is the report as OSC 7501.
func (s Status) Encode() string {
	b64 := func(t string, n int) string { return base64.StdEncoding.EncodeToString([]byte(hive.Clean(t, n))) }
	f := []string{"state=" + s.State}
	if s.Kind != "" && s.State == Blocked {
		f = append(f, "kind="+s.Kind)
	}
	if hive.NameRe.MatchString(s.App) {
		f = append(f, "app="+s.App)
	}
	if s.Title != "" {
		f = append(f, "title="+b64(s.Title, 80))
	}
	if s.Msg != "" {
		f = append(f, "msg="+b64(s.Msg, 200))
	}
	return "\x1b]7501;" + strings.Join(f, ":") + "\x1b\\"
}

// Clear withdraws the reports.
const Clear = "\x1b]7501;state=clear\x1b\\"

// AgentStatus is what the app says about an agent. herdrState is herdr's
// own word for it; acts its activity, oldest first.
func AgentStatus(herdrState, kind, title string, acts []hive.Activity) Status {
	s := Status{State: Idle, App: kind, Title: title}
	var tool, reply string
	inTurn := false
	for _, a := range acts {
		switch a.Kind {
		case "prompt", "start":
			tool, inTurn = "", a.Kind == "prompt"
		case "tool":
			tool, inTurn = strings.TrimSpace(a.Tool+" "+a.Target), true
		case "stop":
			tool, reply, inTurn = "", a.Text, false
		}
	}
	switch herdrState {
	case "blocked":
		s.State, s.Kind, s.Msg = Blocked, "question", "Waits for your answer"
		if inTurn && tool != "" {
			s.Kind, s.Msg = "permission", "May I? "+tool
		}
	case "working":
		s.State, s.Msg = Working, tool
	default:
		s.Msg = reply
	}
	return s
}

// Bin finds herdr-core. Never plain `hc`: other programs have that name.
func Bin() string {
	if p := os.Getenv("SB_HERDR_CORE"); p != "" {
		return p
	}
	if p, err := exec.LookPath("herdr-core"); err == nil {
		return p
	}
	if home, err := os.UserHomeDir(); err == nil {
		p := filepath.Join(home, ".local", "bin", "herdr-core")
		if st, err := os.Stat(p); err == nil && st.Mode()&0o111 != 0 {
			return p
		}
	}
	return ""
}

// ErrNoCore: herdr-core is not installed.
var ErrNoCore = errors.New("herdr-core is not installed")

// Command is a herdr-core command, with the environment an SSH login has.
// The app reaches the core through one, and the core finds its socket by
// XDG_RUNTIME_DIR: WSL's terminals have another than SSH, and the app
// would see an empty core.
func Command(ctx context.Context, args ...string) (*exec.Cmd, error) {
	bin := Bin()
	if bin == "" {
		return nil, ErrNoCore
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	for _, e := range os.Environ() {
		drop := false
		for _, p := range []string{"XDG_RUNTIME_DIR=", "HC_", "HERDR_", "SB_", "CLAUDE"} {
			drop = drop || strings.HasPrefix(e, p) && !strings.HasPrefix(e, "SB_HERDR_CORE=")
		}
		if !drop {
			cmd.Env = append(cmd.Env, e)
		}
	}
	return cmd, nil
}

func lockPath(h *hive.Hive, name string) string {
	return filepath.Join(filepath.Dir(office.PidPath(h, "x")), name+".phone")
}

// Lock makes this process the one mirror of name; nil when there is one.
func Lock(h *hive.Hive, name string) *os.File {
	f, err := os.OpenFile(lockPath(h, name), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0o600)
	if err != nil {
		return nil
	}
	if syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		f.Close()
		return nil
	}
	return f
}

// Shown: does name have its entry?
func Shown(h *hive.Hive, name string) bool {
	if _, err := os.Stat(lockPath(h, name)); err != nil {
		return false
	}
	f := Lock(h, name)
	if f == nil {
		return true
	}
	f.Close()
	return false
}

// TermName is an entry's name in herdr-core: the agent's, with its office
// in front when that is not the default one.
func TermName(h *hive.Hive, name string) string {
	if o := h.Name(); o != hive.DefaultOffice {
		name = o + "-" + name
	}
	if len(name) > 32 {
		name = strings.TrimRight(name[:32], "-_")
	}
	return name
}

// Sync opens the entries that are missing: the office's first, then the
// orchestrator's, then the others in their order. Entries end by
// themselves (the agent stopped, the phone was turned off).
func Sync(c *herdr.Client, h *hive.Hive, sbBin string) (opened []string, err error) {
	if !h.Office().Phone || !office.IsActive(c, h) {
		return nil, nil
	}
	if Bin() == "" {
		return nil, ErrNoCore
	}
	live, err := office.LiveAgents(c, h)
	if err != nil {
		return nil, err
	}
	names := []string{Desk}
	if g := h.Office().Orchestrator; g != "" {
		names = append(names, g)
	}
	for _, n := range h.Members() {
		if n != h.Office().Orchestrator {
			names = append(names, n)
		}
	}
	var errs []error
	for i, n := range names {
		if _, ok := live[n]; i > 0 && !ok || Shown(h, n) {
			continue
		}
		if err := open(c, h, n, i == 0, sbBin); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", n, err))
			continue
		}
		opened = append(opened, n)
	}
	return opened, errors.Join(errs...)
}

func open(c *herdr.Client, h *hive.Hive, name string, desk bool, sbBin string) error {
	cwd := h.Root
	if p := h.Office().Project; p != "" {
		cwd = p
	}
	what := []string{"phone", "desk"}
	if !desk {
		what = []string{"phone", "mirror", name}
		if s, err := office.LoadSpec(h, name); err == nil && s.Cwd != "" {
			cwd = s.Cwd
		}
	}
	term := TermName(h, name)
	var last error
	for _, t := range []string{term, strings.TrimRight(term[:min(len(term), 29)], "-_") + "-sb"} { // the name may be taken
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		args := append([]string{"run", "--bg", "--rm", "--no-parent", "--name", t, "--cwd", cwd, "--label", "sb=" + h.Name(), "--",
			"env", "SB_HIVE=" + h.Root, "HERDR_SOCKET_PATH=" + c.Socket, "SB_BIN=" + sbBin, "HERDR_BIN_PATH=" + HerdrBin(), sbBin}, what...)
		cmd, err := Command(ctx, args...)
		if err != nil {
			cancel()
			return err
		}
		out, err := cmd.CombinedOutput()
		cancel()
		if err == nil {
			return nil
		}
		last = fmt.Errorf("%s", hive.Clean(strings.TrimSpace(string(out))+" "+err.Error(), 300))
	}
	return last
}

// HerdrBin is the herdr that serves the panes.
func HerdrBin() string {
	if p := os.Getenv("HERDR_BIN_PATH"); p != "" {
		return p
	}
	if p, err := exec.LookPath("herdr"); err == nil {
		return p
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "bin", "herdr")
}
