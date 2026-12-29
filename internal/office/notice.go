package office

// Notices to the human, by how much they matter. Approvals and crashes
// insist: a sound, a desktop notification when the human turned them on, and
// the notice again until it is answered (attend.go). Finished work and mail
// are quiet: a toast without a sound. The human changes it with `sb notify`;
// the choice is theirs, not an office's (notify.json beside sidebar.json).

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
)

// Kinds of notice.
const (
	NoticeApproval = "approval" // permissions, git, Docker, runs, hires
	NoticeCrash    = "crash"
	NoticeLimit    = "limit" // usage limits, the breaker, a stalled office
	NoticeMail     = "mail"
	NoticeDone     = "done"
)

// NoticeKinds, as `sb notify` lists them.
var NoticeKinds = []string{NoticeApproval, NoticeCrash, NoticeLimit, NoticeMail, NoticeDone}

// Levels, loudest first.
const (
	LevelInsist = "insist" // sound, desktop, again until answered
	LevelNotify = "notify" // sound, once
	LevelQuiet  = "quiet"  // a toast, no sound
	LevelOff    = "off"
)

// NoticeLevels, loudest first.
var NoticeLevels = []string{LevelInsist, LevelNotify, LevelQuiet, LevelOff}

var defaultLevels = map[string]string{NoticeApproval: LevelInsist, NoticeCrash: LevelInsist, NoticeLimit: LevelNotify, NoticeMail: LevelQuiet, NoticeDone: LevelQuiet}

// DefaultRemind: minutes after which an unanswered approval is told again;
// after the last one it goes on every that many minutes.
var DefaultRemind = []int{2, 5, 15}

// NotifyPref is the human's choice.
type NotifyPref struct {
	Remind  *[]int            `json:"remind,omitempty"` // minutes; nil: DefaultRemind; empty: never
	Desktop bool              `json:"desktop,omitempty"`
	Levels  map[string]string `json:"levels,omitempty"`
	// Do not disturb: on until told otherwise, or until a time.
	DND      bool      `json:"dnd,omitempty"`
	DNDUntil time.Time `json:"dnd_until,omitempty"`
}

func notifyPath() string { return filepath.Join(hive.StateBase(), "notify.json") }

// LoadNotify is the saved choice.
func LoadNotify() NotifyPref {
	var p NotifyPref
	if b, err := os.ReadFile(notifyPath()); err == nil {
		_ = json.Unmarshal(b, &p)
	}
	return p
}

// SaveNotify keeps it.
func SaveNotify(p NotifyPref) error {
	if err := os.MkdirAll(filepath.Dir(notifyPath()), 0o755); err != nil {
		return err
	}
	return hive.WriteJSONAtomic(notifyPath(), p)
}

// Level is a kind's level.
func (p NotifyPref) Level(kind string) string {
	if l := p.Levels[kind]; slices.Contains(NoticeLevels, l) {
		return l
	}
	return orDefault(defaultLevels[kind], LevelQuiet)
}

// Quiet: do-not-disturb is on now.
func (p NotifyPref) Quiet(now time.Time) bool { return p.DND || now.Before(p.DNDUntil) }

// Reminders are the minutes of the repeats.
func (p NotifyPref) Reminders() []int {
	if p.Remind == nil {
		return DefaultRemind
	}
	return *p.Remind
}

// ParseRemind reads "2,5,15" or "off".
func ParseRemind(s string) ([]int, error) {
	if s == "off" || s == "never" {
		return []int{}, nil
	}
	var out []int
	for _, f := range strings.Split(s, ",") {
		n, err := strconv.Atoi(strings.TrimSpace(f))
		if err != nil || n < 1 || n > 24*60 || len(out) > 0 && n <= out[len(out)-1] {
			return nil, errors.New("minutes, growing: 2,5,15 (or off)")
		}
		out = append(out, n)
	}
	return out, nil
}

// remindersDue is how many reminders something that waits for d should have
// had: one per step, then one more each time the last step passes again.
func remindersDue(steps []int, d time.Duration) int {
	n := 0
	for _, m := range steps {
		if d >= time.Duration(m)*time.Minute {
			n++
		}
	}
	if n == 0 || n < len(steps) {
		return n
	}
	last := time.Duration(steps[len(steps)-1]) * time.Minute
	return n + int((d-last)/last)
}

// Announce shows a notice at its kind's level. It says whether herdr or the
// desktop showed it: a toast can be refused (another one is up, no client is
// attached, toasts are off in herdr).
func Announce(c *herdr.Client, kind, title, body string) bool {
	p := LoadNotify()
	level := p.Level(kind)
	if level == LevelOff || p.Quiet(time.Now()) {
		return false
	}
	shown := false
	if c != nil {
		q := map[string]any{"title": title, "body": body, "sound": "none"}
		if level == LevelInsist || level == LevelNotify {
			q["sound"] = "request"
		}
		shown, _ = showToast(c, q)
	}
	if level == LevelInsist && p.Desktop {
		shown = DesktopNotify(title, body) == nil || shown
	}
	return shown
}

func showToast(c *herdr.Client, params map[string]any) (bool, string) {
	var r struct {
		Shown  *bool  `json:"shown"`
		Reason string `json:"reason"`
	}
	if err := c.Call("notification.show", params, &r); err != nil {
		return false, err.Error()
	}
	return r.Shown == nil || *r.Shown, r.Reason
}

// TestNotice shows a sample both ways, whatever the levels say, and tells
// how each went.
func TestNotice(c *herdr.Client) (toast, desktop string) {
	const title, body = "Scranton Branch", "This is what an approval looks like."
	toast, desktop = "shown", "sent"
	if ok, why := showToast(c, map[string]any{"title": title, "body": body, "sound": "request"}); !ok {
		toast = "not shown: " + why
		if why == "disabled" {
			toast += " (herdr's own toasts are off: [ui.toast] delivery = \"herdr\" in its config.toml)"
		}
	}
	if err := DesktopNotify(title, body); err != nil {
		desktop = "failed: " + err.Error()
	}
	return toast, desktop
}

// DesktopNotify asks the system for a notification: a Windows toast on WSL,
// notify-send on Linux, terminal-notifier or osascript on macOS. A variable
// so tests show none.
var DesktopNotify = func(title, body string) error {
	cmd, err := desktopCmd(title, body)
	if err != nil {
		return err
	}
	return runBriefly(cmd, 8*time.Second)
}

// isWSL: Linux inside Windows.
var isWSL = func() bool {
	b, _ := os.ReadFile("/proc/sys/kernel/osrelease")
	return strings.Contains(strings.ToLower(string(b)), "microsoft")
}

var lookPath = exec.LookPath

const winPowershell = "/mnt/c/Windows/System32/WindowsPowerShell/v1.0/powershell.exe"

// desktopCmd is the command that shows it. Title and body come from agents:
// they are arguments, or data in base64, never part of a script.
func desktopCmd(title, body string) (*exec.Cmd, error) {
	title, body = hive.Clean(title, 80), hive.Clean(body, 240)
	switch {
	case runtime.GOOS == "darwin":
		if p, err := lookPath("terminal-notifier"); err == nil {
			return exec.Command(p, "-title", title, "-message", body, "-sound", "default"), nil
		}
		return exec.Command("/usr/bin/osascript", "-e", "on run argv", "-e",
			"display notification (item 2 of argv) with title (item 1 of argv) sound name \"default\"", "-e", "end run",
			"--", title, body), nil // --: a title such as -e… is no option (it would run as a script)
	case isWSL():
		p, err := lookPath("powershell.exe")
		if err != nil {
			if p, err = lookPath(winPowershell); err != nil {
				return nil, errors.New("powershell.exe not found (is Windows interop on in this WSL?)")
			}
		}
		cmd := exec.Command(p, "-NoProfile", "-NonInteractive", "-EncodedCommand", utf16b64(winToast(title, body)))
		if st, err := os.Stat("/mnt/c"); err == nil && st.IsDir() {
			cmd.Dir = "/mnt/c" // a Linux folder has no Windows path everywhere
		}
		return cmd, nil
	}
	p, err := lookPath("notify-send")
	if err != nil {
		return nil, errors.New("notify-send not found (Debian, Ubuntu: apt install libnotify-bin)")
	}
	return exec.Command(p, "--app-name=Scranton Branch", "--urgency=critical", "--", title, body), nil
}

// winToast is the PowerShell that shows a Windows toast. PowerShell's own
// app id: a toast needs a registered one.
func winToast(title, body string) string {
	b := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
	return fmt.Sprintf(`$ErrorActionPreference='Stop'
$d={param($s)[Text.Encoding]::UTF8.GetString([Convert]::FromBase64String($s))}
[void][Windows.UI.Notifications.ToastNotificationManager,Windows.UI.Notifications,ContentType=WindowsRuntime]
$x=[Windows.UI.Notifications.ToastNotificationManager]::GetTemplateContent([Windows.UI.Notifications.ToastTemplateType]::ToastText02)
$t=$x.GetElementsByTagName('text')
[void]$t.Item(0).AppendChild($x.CreateTextNode((& $d '%s')))
[void]$t.Item(1).AppendChild($x.CreateTextNode((& $d '%s')))
$n=[Windows.UI.Notifications.ToastNotification]::new($x)
[Windows.UI.Notifications.ToastNotificationManager]::CreateToastNotifier('{1AC14E77-02E7-4E5D-B744-2EB1AE5198B7}\WindowsPowerShell\v1.0\powershell.exe').Show($n)`, b(title), b(body))
}

// utf16b64 is what -EncodedCommand takes: UTF-16LE in base64 (the script
// is ASCII).
func utf16b64(s string) string {
	b := make([]byte, 0, 2*len(s))
	for i := 0; i < len(s); i++ {
		b = append(b, s[i], 0)
	}
	return base64.StdEncoding.EncodeToString(b)
}

// runBriefly runs cmd, at most for d.
func runBriefly(cmd *exec.Cmd, d time.Duration) error {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		return err
	case <-time.After(d):
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		return fmt.Errorf("%s did not end in %s", filepath.Base(cmd.Path), d)
	}
}
