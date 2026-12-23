package office

// Everything that waits for the human, in one list: workers' permission
// requests (asks.go), what the gateway asks (a run, git or SSH access,
// Docker: vault.go), hire requests (hires.go) and agents that keep crashing
// (approvals.go). In every open office of this herdr server. The indicator,
// the reminders (attend.go), the approvals popup and `sb waiting` read it.

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
)

// What a WaitItem is.
const (
	WaitPermission = "permission" // a CLI's permission prompt
	WaitGit        = "git"
	WaitDocker     = "docker"
	WaitSSH        = "ssh"
	WaitRun        = "run"     // a runner to allow
	WaitPropose    = "propose" // a runner an agent proposes
	WaitHire       = "hire"
	WaitArchive    = "archive"
	WaitCrash      = "crash"
)

// WaitItem is one thing that waits for the human.
type WaitItem struct {
	Office string    `json:"office"`
	Kind   string    `json:"kind"`
	ID     string    `json:"id"` // unique in its office and kind
	Agent  string    `json:"agent"`
	What   string    `json:"what"`          // the command, the access or the role asked for
	Why    string    `json:"why,omitempty"` // the agent's reason, "" when it gave none
	At     time.Time `json:"at"`
	Always bool      `json:"always"` // it can be allowed for good

	H    *hive.Hive   `json:"-"`
	Ask  *PermAskReq  `json:"-"`
	Run  *RunnerAsk   `json:"-"`
	Hire *PendingHire `json:"-"`
}

// Key names it across offices.
func (w WaitItem) Key() string { return w.Office + "/" + w.Kind + "/" + w.ID }

// Waiting is what waits in one office, oldest first.
func Waiting(h *hive.Hive) []WaitItem {
	var out []WaitItem
	add := func(w WaitItem) {
		w.Office, w.H = h.Name(), h
		out = append(out, w)
	}
	for _, r := range WaitingAsks(h) {
		r := r
		why := ""
		if s, ok := r.Input["description"].(string); ok && r.Input["command"] != nil {
			why = hive.Clean(s, 200)
		}
		add(WaitItem{Kind: WaitPermission, ID: r.ID, Agent: r.Agent, What: r.Summary(400), Why: why, At: r.At, Always: len(r.Rules) > 0, Ask: &r})
	}
	for _, a := range RunnerAsks(h) {
		a := a
		w := WaitItem{Kind: a.Kind, ID: a.ID, Agent: a.Agent, At: a.At, Always: a.Kind != WaitPropose, Run: &a}
		switch a.Kind {
		case WaitGit: // Why holds the repository, Key the mode
			w.What = "git (" + a.Key + ") on " + a.Host + " " + a.Why
		case WaitDocker:
			w.What = "docker " + a.Key + " " + a.Host
		case WaitSSH:
			w.What = "sign in to " + a.Host + " over SSH"
		default:
			w.What, w.Why = "run "+a.Runner.Name+": "+a.Runner.Command, a.Why
		}
		w.What, w.Why = hive.Clean(w.What, 400), hive.Clean(w.Why, 200)
		add(w)
	}
	for _, p := range PendingHires(h) {
		p := p
		at, _ := time.Parse(time.RFC3339Nano, p.RequestedAt)
		w := WaitItem{Kind: WaitHire, ID: p.Name, Agent: p.From, At: at, Hire: &p,
			What: "hire " + p.Name + " (" + orDefault(p.Role, "agent") + ")", Why: p.Goal}
		if p.Archive {
			w.Kind, w.What, w.Why = WaitArchive, "archive "+p.Name, p.Role
		} else if p.Temp != nil {
			w.What, w.Why = "start temp "+p.Name+" ("+orDefault(p.Role, "agent")+")", p.Temp.Objective
		}
		if t := p.AccessText(); t != "" {
			w.What += " with " + t
		}
		w.What, w.Why = hive.Clean(w.What, 400), hive.Clean(strings.ReplaceAll(w.Why, "\n", " "), 200)
		add(w)
	}
	for _, n := range h.Members() {
		if ci, ok := Crashed(h, n); ok {
			add(WaitItem{Kind: WaitCrash, ID: n, Agent: n, At: ci.At, What: fmt.Sprintf("crashed %d times in a row: it waits to be started again", ci.Exits)})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At.Before(out[j].At) })
	return out
}

// OpenHives are the offices open in this herdr server.
func OpenHives(c *herdr.Client) []*hive.Hive {
	var out []*hive.Hive
	s := Session(c)
	for _, n := range hive.OpenOffices(s, c.ServerID()) {
		out = append(out, &hive.Hive{Root: hive.OfficeRoot(s, n)})
	}
	return out
}

// WaitingAll is what waits in every open office, oldest first.
func WaitingAll(c *herdr.Client) []WaitItem {
	var out []WaitItem
	for _, h := range OpenHives(c) {
		out = append(out, Waiting(h)...)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At.Before(out[j].At) })
	return out
}

// WaitLine is the indicator: "2 approvals, oldest 12 min"; "" when nothing
// waits.
func WaitLine(l []WaitItem, now time.Time) string {
	n, crashed := 0, 0
	var oldest time.Time
	for _, w := range l {
		if w.Kind == WaitCrash {
			crashed++
		} else {
			n++
		}
		if !w.At.IsZero() && (oldest.IsZero() || w.At.Before(oldest)) {
			oldest = w.At
		}
	}
	var parts []string
	if n > 0 {
		parts = append(parts, plural(n, "approval"))
	}
	if crashed > 0 {
		parts = append(parts, fmt.Sprintf("%d crashed", crashed))
	}
	if len(parts) == 0 {
		return ""
	}
	s := strings.Join(parts, ", ")
	if len(l) == 1 {
		return s + ", " + WaitTime(oldest, now)
	}
	return s + ", oldest " + WaitTime(oldest, now)
}

func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return fmt.Sprintf("%d %ss", n, word)
}

// WaitTime is how long something waits: "now", "12 min", "3 h 5 min".
func WaitTime(at, now time.Time) string {
	d := now.Sub(at)
	switch {
	case at.IsZero() || d < time.Minute:
		return "now"
	case d < time.Hour:
		return fmt.Sprintf("%d min", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%d h %d min", int(d.Hours()), int(d.Minutes())%60)
	}
	return fmt.Sprintf("%d days", int(d.Hours())/24)
}

// ErrNeedsReview: a proposed runner needs the human to fill something in.
var ErrNeedsReview = errors.New("this runner needs secrets that do not exist yet: review it in the dashboard's Secrets view (V)")

// Answer gives the human's answer; note goes to the agent with a no (a
// permission or a hire). via says where it was given. For a crash, allow
// starts the agent again and a no is an error.
func (w WaitItem) Answer(c *herdr.Client, allow, always bool, note, via, sbBin string) error {
	h := w.H
	switch w.Kind {
	case WaitPermission:
		_, err := AnswerAskVia(h, w.ID, allow, always, note, via)
		return err
	case WaitPropose:
		if allow && w.Run != nil && len(w.Run.Missing) > 0 {
			return ErrNeedsReview
		}
		return AnswerProposal(h, w.ID, allow, nil, nil)
	case WaitHire, WaitArchive:
		if !allow {
			if err := RejectHire(h, w.ID, note); err != nil {
				return err
			}
			_, _ = RouteAndWake(c, h)
			return nil
		}
		_, err := ApproveHire(c, h, w.ID, sbBin)
		if err == nil {
			_, _ = RouteAndWake(c, h)
		}
		return err
	case WaitCrash:
		if !allow {
			return errors.New("nothing to deny: start it again, or close its pane")
		}
		return WriteGo(c, h, w.Agent)
	}
	return AnswerRun(h, w.ID, allow, always)
}
