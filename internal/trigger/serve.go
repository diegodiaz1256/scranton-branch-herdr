package trigger

// `sb trigger serve`: one process per open office that has triggers on.
// It serves the webhooks, keeps the Slack sockets, polls GitHub and Linear
// and sends the outcomes back (Sweep). Like the office clock it is no
// daemon: the router starts it (office.TriggerStarter) and the commands
// that add or switch on a trigger; it holds a flock so two never run; it
// ends by itself when the office closes or has no trigger on, and
// continues as the new sb when one is installed over it.

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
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

func lockPath(h *hive.Hive) string { return filepath.Join(h.Root, ".trigger.lock") }

func takeLock(h *hive.Hive) *os.File {
	f, err := os.OpenFile(lockPath(h), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0o644)
	if err != nil {
		return nil
	}
	if syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		f.Close()
		return nil
	}
	return f
}

// Running: does a `sb trigger serve` hold the office's lock?
func Running(h *hive.Hive) bool {
	f := takeLock(h)
	if f == nil {
		return true
	}
	f.Close()
	return false
}

// Ensure starts the listener when the office is open, has a trigger on and
// none runs.
func Ensure(c *herdr.Client, h *hive.Hive, bin string) {
	if bin == "" || !Load(h).NeedsServer() || !h.CanRoute() || !office.IsActive(c, h) || Running(h) {
		return
	}
	cmd := exec.Command(bin, "trigger", "serve")
	cmd.Dir = "/"
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	for _, e := range os.Environ() {
		if !strings.HasPrefix(e, "SB_AGENT") && !strings.HasPrefix(e, "SB_HIVE=") && !strings.HasPrefix(e, "SB_BIN=") {
			cmd.Env = append(cmd.Env, e)
		}
	}
	cmd.Env = append(cmd.Env, "SB_HIVE="+h.Root, "SB_BIN="+bin)
	if logf, err := os.OpenFile(filepath.Join(dir(h), "trigger.err"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
		cmd.Stdout, cmd.Stderr = logf, logf
		defer logf.Close()
	}
	if cmd.Start() == nil {
		_ = cmd.Process.Release()
	}
}

// Server is one office's listener.
type Server struct {
	C      *herdr.Client
	H      *hive.Hive
	Tick   time.Duration
	Now    func() time.Time
	Active func() bool                             // the office is open (nil: office.IsActive)
	Slack  func(Trigger) (SlackAPI, error)         // nil: NewSlack
	Listen func(addr string) (net.Listener, error) // nil: TCP
	Reexec func(lock *os.File)                     // nil: office.Reexec
	// Ready hears the webhook listener's address once it listens (tests).
	Ready func(addr string)
}

type slackRun struct {
	key    string
	cancel context.CancelFunc
}

func (s *Server) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Server) slackFor(t Trigger) (SlackAPI, error) {
	if s.Slack != nil {
		return s.Slack(t)
	}
	return NewSlack(s.H, t)
}

// Run serves until the office closes, it has no trigger on, or ctx ends.
func (s *Server) Run(ctx context.Context) error {
	lock := takeLock(s.H)
	if lock == nil {
		return errors.New("a trigger listener already runs for this office")
	}
	defer lock.Close()
	tick := s.Tick
	if tick <= 0 {
		tick = 5 * time.Second
	}
	active := s.Active
	if active == nil {
		active = func() bool { return office.IsActive(s.C, s.H) }
	}
	listen := s.Listen
	if listen == nil {
		listen = func(addr string) (net.Listener, error) { return net.Listen("tcp", addr) }
	}
	var srv *http.Server
	addr, lastListenErr := "", ""
	stopHTTP := func() {
		if srv != nil {
			sctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			_ = srv.Shutdown(sctx)
			cancel()
			srv, addr = nil, ""
		}
	}
	slacks := map[string]slackRun{}
	stopSlack := func(id string) {
		if r, ok := slacks[id]; ok {
			r.cancel()
			delete(slacks, id)
		}
	}
	defer func() {
		stopHTTP()
		for id := range slacks {
			stopSlack(id)
		}
		s.H.Log(map[string]any{"kind": "trigger-serve-stop"})
	}()
	s.H.Log(map[string]any{"kind": "trigger-serve-start", "pid": os.Getpid()})
	for ctx.Err() == nil {
		f := Load(s.H)
		if !f.NeedsServer() || !active() {
			return nil
		}
		now := s.now()
		// Webhooks.
		wantHTTP := false
		for _, t := range f.Triggers {
			wantHTTP = wantHTTP || t.Enabled && t.Kind == KindWebhook
		}
		switch {
		case !wantHTTP:
			stopHTTP()
		case srv == nil || addr != f.ListenAddr():
			stopHTTP()
			ln, err := listen(f.ListenAddr())
			if err != nil {
				if msg := err.Error(); msg != lastListenErr {
					lastListenErr = msg
					s.H.Log(map[string]any{"kind": "trigger-listen-failed", "addr": f.ListenAddr(), "error": msg})
					if s.C != nil {
						_ = s.C.Notify("Triggers: webhooks not served", hive.Clean(msg, 160))
					}
				}
				break
			}
			lastListenErr = ""
			addr = f.ListenAddr()
			srv = &http.Server{Handler: &Handler{H: s.H, C: s.C, Now: s.Now}, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second, WriteTimeout: 60 * time.Second, MaxHeaderBytes: 64 << 10}
			go func(srv *http.Server, ln net.Listener) { _ = srv.Serve(ln) }(srv, ln)
			s.H.Log(map[string]any{"kind": "trigger-listen", "addr": ln.Addr().String()})
			if s.Ready != nil {
				s.Ready(ln.Addr().String())
			}
		}
		// Slack sockets: one per trigger on; a changed trigger reconnects.
		want := map[string]bool{}
		for _, t := range f.Triggers {
			if !t.Enabled || t.Kind != KindSlack {
				continue
			}
			want[t.ID] = true
			key := fmt.Sprintf("%s|%s|%s|%s|%v|%s", t.AppSecret, t.BotSecret, t.To, t.Make, t.Channels, t.Template)
			if r, ok := slacks[t.ID]; ok && r.key == key {
				continue
			}
			stopSlack(t.ID)
			api, err := s.slackFor(t)
			if err != nil {
				if t.LastResult != "not connected: "+err.Error() {
					Record(s.H, Entry{At: now, ID: t.ID, Kind: t.Kind, Source: "slack", Result: "not connected: " + err.Error()})
				}
				continue
			}
			sctx, cancel := context.WithCancel(ctx)
			slacks[t.ID] = slackRun{key: key, cancel: cancel}
			go RunSlack(sctx, s.C, s.H, t, api, s.now)
		}
		for id := range slacks {
			if !want[id] {
				stopSlack(id)
			}
		}
		// Polls.
		st := LoadState(s.H)
		for _, t := range f.Triggers {
			if !t.Enabled || t.Kind != KindGitHub && t.Kind != KindGitLab && t.Kind != KindLinear {
				continue
			}
			if last, ok := st.Polls[t.ID]; ok && now.Sub(last) < t.EveryDur() {
				continue
			}
			EditState(s.H, now, func(x *State) { x.Polls[t.ID] = now })
			var err error
			switch t.Kind {
			case KindGitHub:
				_, err = PollGitHub(s.C, s.H, t, now)
			case KindGitLab:
				_, err = PollGitLab(s.C, s.H, t, now)
			default:
				_, err = PollLinear(s.C, s.H, t, now)
			}
			if err != nil && t.LastResult != "poll: "+err.Error() {
				Record(s.H, Entry{At: now, ID: t.ID, Kind: t.Kind, Source: t.Kind, Result: "poll: " + err.Error()})
			}
		}
		Sweep(s.H, now, s.slackFor)
		if s.Reexec != nil {
			s.Reexec(lock)
		} else {
			office.Reexec(lock)
		}
		select {
		case <-ctx.Done():
		case <-time.After(tick):
		}
	}
	return nil
}
