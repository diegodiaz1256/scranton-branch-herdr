package office

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
)

// twoOffices are open in the same herdr server.
func twoOffices(t *testing.T) (*herdr.Client, *fakeHerdr, *hive.Hive, *hive.Hive) {
	t.Helper()
	t.Setenv("SB_HOME", t.TempDir())
	c, f := startFake(t, map[string]string{})
	var hs []*hive.Hive
	for _, n := range []string{"acme", "beta"} {
		h, err := hive.Open(hive.OfficeRoot(Session(c), n))
		if err != nil {
			t.Fatal(err)
		}
		_ = h.UpdateOffice(func(o *hive.Office) { o.Orchestrator, o.Workspace = "god", "w-"+n })
		Activate(c, h)
		hs = append(hs, h)
	}
	return c, f, hs[0], hs[1]
}

func putAsk(t *testing.T, h *hive.Hive, id string, at time.Time) {
	t.Helper()
	_ = os.MkdirAll(asksDir(h), 0o700)
	r := PermAskReq{ID: id, Agent: "jim", Tool: "Bash", Input: map[string]any{"command": "npm test", "description": "check it"}, Pid: os.Getpid(), At: at}
	if err := hive.WriteJSONAtomic(askPath(h, id, ".json"), r); err != nil {
		t.Fatal(err)
	}
}

func toasts(f *fakeHerdr) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, c := range f.calls {
		if s, ok := strings.CutPrefix(c, "notification.show "); ok {
			out = append(out, s)
		}
	}
	return out
}

// A permission in one office, a git question and a hire in another: one
// list, one line, and each is answered where it was asked.
func TestWaitingAcrossOffices(t *testing.T) {
	c, _, acme, beta := twoOffices(t)
	now := time.Now()
	putAsk(t, acme, "perm-000000000001", now.Add(-12*time.Minute))
	git, err := FileGitAsk(beta, "pam", "git.example.com", 22, "team/app", "read")
	if err != nil {
		t.Fatal(err)
	}
	_ = os.MkdirAll(pendingDir(beta), 0o755)
	_ = hive.WriteJSONAtomic(pendingPath(beta, "kev"), PendingHire{HireRequest: HireRequest{Name: "kev", Role: "tester", Goal: "write tests"}, From: "god", RequestedAt: now.Format(time.RFC3339Nano)})
	l := WaitingAll(c)
	if len(l) != 3 || l[0].Office != "acme" || l[0].What != "Bash: npm test" || l[0].Why != "check it" {
		t.Fatalf("%+v", l)
	}
	if got := WaitLine(l, now); got != "3 approvals, oldest 12 min" {
		t.Fatalf("%q", got)
	}
	for _, w := range l[1:] {
		if w.Office != "beta" || w.Kind != WaitGit && w.Kind != WaitHire {
			t.Fatalf("%+v", w)
		}
		if err := w.Answer(c, false, false, "not now", "test", ""); err != nil {
			t.Fatal(w.Kind, err)
		}
	}
	if err := l[0].Answer(c, true, false, "", "test", ""); err != nil {
		t.Fatal(err)
	}
	if a, ok := askAnswerOf(acme, l[0].ID); !ok || !a.Allow || a.Via != "test" {
		t.Fatalf("answer %+v %v", a, ok)
	}
	if _, ok := RunnerAskByID(beta, git.ID); ok || len(WaitingAll(c)) != 0 {
		t.Fatalf("left: %+v", WaitingAll(c))
	}
}

// It is told again after 2, 5 and 15 minutes, then every 15, once each;
// not while do-not-disturb is on, and at once when that ends.
func TestApprovalReminders(t *testing.T) {
	c, f, acme, _ := twoOffices(t)
	at := time.Now()
	putAsk(t, acme, "perm-000000000001", at)
	for _, s := range []struct{ min, want int }{{0, 0}, {1, 0}, {2, 1}, {3, 1}, {5, 2}, {14, 2}, {15, 3}, {29, 3}, {30, 4}, {45, 5}} {
		left, _ := AttendCheck(c, at.Add(time.Duration(s.min)*time.Minute))
		if n := len(toasts(f)); left != 1 || n != s.want {
			t.Fatalf("minute %d: %d told, want %d", s.min, n, s.want)
		}
	}
	if s := toasts(f)[0]; !strings.HasPrefix(s, "1 approval, 2 min waiting | jim (acme): Bash: npm test") {
		t.Fatalf("%q", s)
	}
	_ = SaveNotify(NotifyPref{DND: true})
	AttendCheck(c, at.Add(61*time.Minute))
	if len(toasts(f)) != 5 {
		t.Fatal("told while in do-not-disturb")
	}
	_ = SaveNotify(NotifyPref{})
	AttendCheck(c, at.Add(62*time.Minute))
	if len(toasts(f)) != 6 {
		t.Fatal("not told when do-not-disturb ended")
	}
	_ = SaveNotify(NotifyPref{Remind: &[]int{}})
	AttendCheck(c, at.Add(500*time.Minute))
	if len(toasts(f)) != 6 {
		t.Fatal("told with reminders off")
	}
	_ = os.Remove(askPath(acme, "perm-000000000001", ".json"))
	if left, line := AttendCheck(c, at); left != 0 || line != "" {
		t.Fatalf("%d %q", left, line)
	}
}

// The attendant shows the line on every open office's workspace, clears it
// and ends when nothing waits; a second one does not start.
func TestAttendShowsAndClearsIndicator(t *testing.T) {
	c, f, acme, _ := twoOffices(t)
	old := attendEvery
	attendEvery = 10 * time.Millisecond
	defer func() { attendEvery = old }()
	putAsk(t, acme, "perm-000000000001", time.Now().Add(-65*time.Second))
	done := make(chan bool)
	go func() { Attend(c, time.Minute); close(done) }()
	token := func(ws string) string { f.mu.Lock(); defer f.mu.Unlock(); return f.tokens[ws]["sb_waiting"] }
	wait := func(what string, ok func() bool) {
		for i := 0; !ok(); i++ {
			if i > 300 {
				t.Fatal("no: " + what)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	wait("shown in both", func() bool { return token("w-acme") == "⚑ 1 approval, 1 min" && token("w-beta") == token("w-acme") })
	if !attended(c) {
		t.Fatal("a second one would start")
	}
	_ = os.Remove(askPath(acme, "perm-000000000001", ".json"))
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("it did not end")
	}
	if token("w-acme") != "" || attended(c) {
		t.Fatal("not cleared")
	}
}

func TestNoticeLevels(t *testing.T) {
	t.Setenv("SB_HOME", t.TempDir())
	c, f := startFake(t, nil)
	var desk []string
	old := DesktopNotify
	DesktopNotify = func(title, _ string) error { desk = append(desk, title); return nil }
	defer func() { DesktopNotify = old }()
	_ = SaveNotify(NotifyPref{Desktop: true, Levels: map[string]string{NoticeDone: LevelOff}})
	for _, k := range NoticeKinds {
		Announce(c, k, k, "b")
	}
	if !slices.Equal(desk, []string{NoticeApproval, NoticeCrash}) || len(toasts(f)) != 4 {
		t.Fatalf("desktop %v, toasts %v", desk, toasts(f))
	}
	if _, err := ParseRemind("5,2"); err == nil {
		t.Fatal("5,2 taken")
	}
}

// An agent's words never become part of a command: on WSL they travel in
// base64 inside the script, on Linux after "--".
func TestDesktopCommandCarriesTextAsData(t *testing.T) {
	oldW, oldL := isWSL, lookPath
	defer func() { isWSL, lookPath = oldW, oldL }()
	lookPath = func(s string) (string, error) { return filepath.Join("/x", s), nil }
	const evil = `'); Remove-Item C:\ -Recurse #`
	if runtime.GOOS == "darwin" {
		// terminal-notifier, then osascript: text only as arguments of its own.
		cmd, err := desktopCmd("t", evil)
		if err != nil || !slices.Contains(cmd.Args, evil) {
			t.Fatalf("%v %v", cmd, err)
		}
		lookPath = func(string) (string, error) { return "", os.ErrNotExist }
		cmd, err = desktopCmd("-e x", evil)
		if n := len(cmd.Args); err != nil || !slices.Equal(cmd.Args[n-3:], []string{"--", "-e x", evil}) {
			t.Fatalf("%v %v", cmd, err)
		}
		return
	}
	isWSL = func() bool { return true }
	cmd, err := desktopCmd("t", evil)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := base64.StdEncoding.DecodeString(cmd.Args[len(cmd.Args)-1])
	script := strings.ReplaceAll(string(raw), "\x00", "")
	if strings.Contains(script, "Remove-Item") || !strings.Contains(script, base64.StdEncoding.EncodeToString([]byte(evil))) {
		t.Fatalf("%s", script)
	}
	isWSL = func() bool { return false }
	cmd, _ = desktopCmd("--help", evil)
	if i := slices.Index(cmd.Args, "--"); i < 0 || cmd.Args[i+1] != "--help" || cmd.Args[i+2] != evil {
		t.Fatalf("%q", cmd.Args)
	}
}
