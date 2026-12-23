package office

// The attendant: a process that lives while something waits for the human in
// any open office (`sb attend`, one per herdr server). It tells them again
// after 2, 5 and 15 minutes (sb notify remind) and keeps the indicator's
// token fresh on every open office's workspace. Whoever files a request
// starts it; with nothing left waiting it ends.

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
)

var attendEvery = 5 * time.Second

func attendPath(c *herdr.Client, ext string) string {
	return filepath.Join(hive.SessionBase(Session(c)), ".attend"+ext)
}

// ScheduleAttend starts the attendant unless one runs. bin "": tests.
func ScheduleAttend(c *herdr.Client, bin string) {
	if bin == "" || c == nil || attended(c) || len(WaitingAll(c)) == 0 {
		return
	}
	cmd := exec.Command(bin, "attend")
	cmd.Env = append(os.Environ(), "HERDR_SOCKET_PATH="+c.Socket)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if cmd.Start() == nil {
		_ = cmd.Process.Release()
	}
}

// attended: an attendant holds the lock.
func attended(c *herdr.Client) bool {
	f, err := os.OpenFile(attendPath(c, ".lock"), os.O_RDWR, 0)
	if err != nil {
		return false
	}
	defer f.Close()
	return syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB) != nil
}

// Attend is `sb attend`.
func Attend(c *herdr.Client, maxLife time.Duration) {
	f, err := os.OpenFile(attendPath(c, ".lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	if syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		return
	}
	server, shown, empty := c.ServerID(), "\x00", 0
	for end := time.Now().Add(maxLife); time.Now().Before(end) && c.ServerID() == server; time.Sleep(attendEvery) {
		left, line := AttendCheck(c, time.Now())
		if line != shown {
			ReportWaiting(c, line)
			shown = line
		}
		if left > 0 {
			empty = 0
		} else if empty++; empty == 2 { // one more look: a request filed just now found this one running
			return
		}
	}
}

// AttendCheck is one look: it reminds of what is due, and returns how much
// waits and the indicator's line.
func AttendCheck(c *herdr.Client, now time.Time) (int, string) {
	l := WaitingAll(c)
	path := attendPath(c, ".json")
	told := map[string]int{} // reminders each one had
	if b, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(b, &told)
	}
	p := LoadNotify()
	next := map[string]int{}
	var due []WaitItem
	insisting := l[:0:0]
	for _, w := range l {
		kind := NoticeApproval
		if w.Kind == WaitCrash {
			kind = NoticeCrash
		}
		if p.Level(kind) != LevelInsist {
			continue
		}
		insisting = append(insisting, w)
		next[w.Key()] = told[w.Key()]
		if !w.At.IsZero() && remindersDue(p.Reminders(), now.Sub(w.At)) > told[w.Key()] {
			due = append(due, w)
		}
	}
	// Refused (do not disturb, another toast up): due again at the next look.
	if len(due) > 0 && !p.Quiet(now) && Announce(c, NoticeApproval, WaitLine(insisting, now)+" waiting", remindBody(due)) {
		for _, w := range due {
			next[w.Key()] = remindersDue(p.Reminders(), now.Sub(w.At))
			w.H.Log(map[string]any{"kind": "reminded", "agent": w.Agent, "what": w.Kind, "id": w.ID, "waited": int(now.Sub(w.At).Minutes())})
		}
	}
	if len(next) > 0 || len(told) > 0 {
		_ = hive.WriteJSONAtomic(path, next)
	}
	return len(l), WaitLine(l, now)
}

// remindBody names the oldest, and how to answer.
func remindBody(due []WaitItem) string {
	w := due[0]
	return hive.Clean(w.Agent, 32) + " (" + w.Office + "): " + hive.Clean(w.What, 110) + " · Alt+Y answers"
}

// ReportWaiting puts the indicator's line on every open office's workspace
// ($sb_waiting; "" clears it).
func ReportWaiting(c *herdr.Client, line string) {
	for _, h := range OpenHives(c) {
		if ws := h.Office().Workspace; ws != "" {
			_ = c.ReportWorkspaceMetadata(ws, map[string]any{"sb_waiting": waitToken(line)})
		}
	}
}

func waitToken(line string) any {
	if line == "" {
		return nil
	}
	return "⚑ " + line
}
