package main

// sb phone: the office in Herdr Mobile (internal/phone). `mirror` and
// `desk` are what runs in the app's terminals.

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/term"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
	"scranton-branch-herdr/internal/phone"
)

func registerPhoneCmds() {
	register("phone", "your agents in herdr's phone app: sb phone on|off|status", cmdPhone)
}

func cmdPhone(args []string) error {
	sub := "status"
	if len(args) > 0 {
		sub = args[0]
	}
	c, h, err := openHive()
	if err != nil {
		return err
	}
	switch sub {
	case "on":
		msg, err := phoneOn(c, h)
		if err != nil {
			return err
		}
		fmt.Println(msg)
		return nil
	case "off":
		if err := h.UpdateOffice(func(o *hive.Office) { o.Phone = false }); err != nil {
			return err
		}
		fmt.Println("phone off: its entries close in a few seconds; the agents go on")
		return nil
	case "status":
		fmt.Println("phone:      ", map[bool]string{true: "on", false: "off (sb phone on)"}[h.Office().Phone])
		fmt.Println("herdr-core: ", orDefaultStr(phone.Bin(), "not installed: "+coreInstall))
		for _, n := range append([]string{phone.Desk}, h.Members()...) {
			if phone.Shown(h, n) {
				fmt.Println("in the app: ", phone.TermName(h, n))
			}
		}
		return nil
	case "mirror":
		if len(args) != 2 || !hive.NameRe.MatchString(args[1]) {
			return errors.New("usage: sb phone mirror <agent>")
		}
		return runMirror(c, h, args[1])
	case "desk":
		return runDesk(c, h)
	}
	return errors.New("usage: sb phone on|off|status")
}

const coreInstall = "curl -fsSL https://releases.herdr.dev/core/install.sh | sh"

func phoneOn(c *herdr.Client, h *hive.Hive) (string, error) {
	if phone.Bin() == "" {
		return "", fmt.Errorf("%w. It is the part the app talks to: %s", phone.ErrNoCore, coreInstall)
	}
	if err := h.UpdateOffice(func(o *hive.Office) { o.Phone = true }); err != nil {
		return "", err
	}
	if !office.IsActive(c, h) {
		return "phone on: the agents appear in the app when this office is open", nil
	}
	opened, err := phone.Sync(c, h, sbBin())
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("phone on: %d more in the app (%s)", len(opened), strings.Join(opened, ", ")), nil
}

// phoneWanted: should an entry of this office go on?
func phoneWanted(c *herdr.Client, h *hive.Hive) bool {
	return h.Office().Phone && office.IsActive(c, h)
}

// mirrorGone: how long an agent may be away (a restart) before its entry ends.
const mirrorGone = 20 * time.Second

// runMirror is one agent's entry. Nobody looking: it only reports the
// state. Someone looking (herdr-core then gives the terminal the phone's
// size instead of its own): it takes the agent's pane at that size, and
// lets go of it when they leave, so the pane at the desk is its own again.
func runMirror(c *herdr.Client, h *hive.Hive, name string) error {
	lock := phone.Lock(h, name)
	if lock == nil {
		return nil
	}
	defer lock.Close()
	var mu sync.Mutex // one writer at a time: a report never splits a frame
	out := func(b []byte) { mu.Lock(); defer mu.Unlock(); _, _ = os.Stdout.Write(b) }
	if old, err := term.MakeRaw(0); err == nil {
		defer term.Restore(0, old)
	}
	// Pasted text stays one piece; the wheel scrolls the agent's history.
	out([]byte("\x1b[?2004h\x1b[?1000h\x1b[?1006h"))
	defer out([]byte("\x1b[?1006l\x1b[?1000l\x1b[?2004l" + phone.Clear))

	size := func() [2]int { w, ht, _ := term.GetSize(1); return [2]int{w, ht} }
	home := size()
	winch, quit, gone := make(chan os.Signal, 1), make(chan os.Signal, 1), make(chan struct{})
	signal.Notify(winch, syscall.SIGWINCH)
	signal.Notify(quit, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGINT)
	keys := make(chan []byte)
	go func() {
		for {
			b := make([]byte, 4096)
			n, err := os.Stdin.Read(b)
			if err != nil {
				close(gone)
				return
			}
			keys <- b[:n]
		}
	}()

	var v *paneView
	defer func() { v.close() }()
	var ended chan struct{}
	pane, sent, lastState, unseen, looked := "", "", "", false, false
	god := h.Office().Orchestrator == name
	seen := time.Now()
	report := func() bool {
		if !phoneWanted(c, h) {
			return false
		}
		a, err := office.LiveAgent(c, h, name)
		if err != nil || a == nil {
			pane = ""
			return time.Since(seen) < mirrorGone
		}
		seen, pane = time.Now(), a.PaneID
		title := name
		if r, err := h.Role(name); err == nil && r.Role != "" {
			title += " · " + r.Role
		}
		s := phone.AgentStatus(a.Status, a.Agent, title, h.ReadActivity(name, 60))
		// A worker's permission: the worker's own entry calls (its pane has
		// the CLI's dialog), or the orchestrator's with approvals there.
		toGod := office.ApprovalsMode(h) == office.ApprovalsOrchestrator
		for _, q := range office.WaitingAsks(h) {
			switch {
			case toGod && god:
				s.State, s.Kind, s.Msg = phone.Blocked, "permission", "May "+q.Agent+" use "+q.Tool+"?"
			case toGod && q.Agent == name:
				s.State, s.Kind, s.Msg = phone.Working, "", "Waits for your answer to "+h.Office().Orchestrator
			case !toGod && q.Agent == name:
				s.State, s.Kind, s.Msg = phone.Blocked, "permission", "May I use "+q.Tool+"?"
			default:
				continue
			}
			break
		}
		// The orchestrator's answer is for the human: done until seen. The
		// others report to it, and would only fill the inbox.
		// (herdr's own "done" catches a turn shorter than our tick; it is
		// not enough alone: a pane left open at the desk counts as seen.)
		if god && s.State == phone.Idle && (lastState == phone.Working || a.Status == "done" && !looked) {
			unseen = true
		}
		switch {
		case s.State != phone.Idle:
			unseen, looked = false, false
		case v != nil:
			unseen, looked = false, true
		}
		lastState = s.State
		if unseen {
			s.State = phone.Done
		}
		if e := s.Encode(); e != sent {
			out([]byte(e))
			sent = e
		}
		return true
	}
	look := func() {
		sz := size()
		switch watched := sz != home && sz[0] > 0; {
		case !watched || pane == "":
			v.close()
			v, ended = nil, nil
		case v == nil:
			out([]byte("\x1b[2J\x1b[H"))
			v = openPane(c, pane, sz, out)
			if v == nil {
				out([]byte("sb: cannot show " + name + "'s pane\r\n"))
				return
			}
			ended = v.done
		default:
			v.send(map[string]any{"type": "terminal.resize", "cols": sz[0], "rows": sz[1]})
		}
	}
	if !report() {
		return nil
	}
	look()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for n := 0; ; {
		select {
		case <-quit:
			return nil
		case <-gone:
			return nil
		case <-winch:
			look()
			report()
		case b := <-keys:
			if v != nil {
				v.input(b)
			}
		case <-ended: // the pane went away (a restart), or another took it
			v.close()
			v, ended = nil, nil
		case <-tick.C:
			if n++; n%2 == 0 || v != nil {
				if !report() {
					return nil
				}
			}
			if v == nil {
				look()
			}
		}
	}
}

// paneView is a herdr pane held at the phone's size.
type paneView struct {
	cmd  *exec.Cmd
	in   io.WriteCloser
	done chan struct{}
	once sync.Once
	up   int // lines scrolled up in its history
}

func openPane(c *herdr.Client, pane string, sz [2]int, out func([]byte)) *paneView {
	cmd := exec.Command(phone.HerdrBin(), "terminal", "session", "control", pane, "--takeover", "--cols", itoa(sz[0]), "--rows", itoa(sz[1]))
	cmd.Env = append(os.Environ(), "HERDR_SOCKET_PATH="+c.Socket)
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil
	}
	o, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		return nil
	}
	v := &paneView{cmd: cmd, in: in, done: make(chan struct{})}
	go func() {
		defer close(v.done)
		defer cmd.Wait()
		r := bufio.NewReaderSize(o, 1<<20)
		for {
			l, err := r.ReadBytes('\n')
			var f struct{ Type, Bytes, Data string }
			if json.Unmarshal(l, &f) == nil {
				if f.Type == "terminal.closed" {
					return
				}
				if b, err := base64.StdEncoding.DecodeString(f.Bytes + f.Data); err == nil && f.Type == "terminal.frame" {
					out(b)
				}
			}
			if err != nil {
				return
			}
		}
	}()
	return v
}

func (v *paneView) send(m map[string]any) {
	if b, err := json.Marshal(m); err == nil {
		_, _ = v.in.Write(append(b, '\n'))
	}
}

// input types b into the pane; the wheel scrolls it instead, and other
// mouse reports are dropped.
func (v *paneView) input(b []byte) {
	text, wheel := splitWheel(string(b))
	if wheel != 0 {
		v.up = max(v.up-wheel*3, 0)
		dir := "down"
		if wheel < 0 {
			dir, wheel = "up", -wheel
		}
		v.send(map[string]any{"type": "terminal.scroll", "direction": dir, "lines": wheel * 3})
	}
	if text != "" {
		v.bottom()
		v.send(map[string]any{"type": "terminal.input", "bytes": base64.StdEncoding.EncodeToString([]byte(text))})
	}
}

// bottom goes back to the end of the history: the pane at the desk must not
// stay scrolled.
func (v *paneView) bottom() {
	if v.up > 0 {
		v.send(map[string]any{"type": "terminal.scroll", "direction": "down", "lines": v.up})
		v.up = 0
	}
}

func (v *paneView) close() {
	if v == nil {
		return
	}
	v.once.Do(func() {
		v.bottom()
		v.send(map[string]any{"type": "terminal.release"})
		v.in.Close()
		select {
		case <-v.done:
		case <-time.After(time.Second):
			_ = v.cmd.Process.Kill()
		}
	})
}

// splitWheel takes the SGR mouse reports out of typed bytes: what is left,
// and the wheel's steps (negative: up).
func splitWheel(s string) (text string, wheel int) {
	for {
		i := strings.Index(s, "\x1b[<")
		if i < 0 {
			return text + s, wheel
		}
		j := strings.IndexAny(s[i+3:], "Mm")
		if j < 0 || strings.Trim(s[i+3:i+3+j], "0123456789;") != "" {
			text, s = text+s[:i+3], s[i+3:]
			continue
		}
		switch strings.SplitN(s[i+3:], ";", 2)[0] {
		case "64":
			wheel--
		case "65":
			wheel++
		}
		text, s = text+s[:i], s[i+3+j+1:]
	}
}
