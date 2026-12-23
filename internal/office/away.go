package office

// What happened while the human was away: the last visit is kept outside the
// hive (no agent writes it), and the office's log says the rest.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"scranton-branch-herdr/internal/cost"
	"scranton-branch-herdr/internal/hive"
)

// AwayAfter without a key in the dashboard is an absence.
const AwayAfter = time.Hour

// Visit is when the human was last at the office, and what each agent had
// cost by then.
type Visit struct {
	Last time.Time          `json:"last"`
	Cost map[string]float64 `json:"cost,omitempty"`
	// The end of the visit before this one: where the last absence began.
	Since     time.Time          `json:"since,omitzero"`
	SinceCost map[string]float64 `json:"since_cost,omitempty"`
}

func visitPath(h *hive.Hive) string { return filepath.Join(SecretsDir(h), "visit.json") }

// LoadVisit reads it (zero when there was none).
func LoadVisit(h *hive.Hive) Visit {
	var v Visit
	if b, err := os.ReadFile(visitPath(h)); err == nil {
		_ = json.Unmarshal(b, &v)
	}
	return v
}

func costNow(h *hive.Hive) map[string]float64 {
	m := map[string]float64{}
	for _, n := range h.Members() {
		if v := cost.LoadState(h, n).TotalUSD; v > 0 {
			m[n] = v
		}
	}
	return m
}

// Visited marks the human here now. back is set when an absence just ended.
func Visited(h *hive.Hive, now time.Time) (v Visit, back bool, err error) {
	defer h.Lock("visit")()
	v = LoadVisit(h)
	if back = !v.Last.IsZero() && now.Sub(v.Last) >= AwayAfter; back {
		v.Since, v.SinceCost = v.Last, v.Cost
	}
	v.Last, v.Cost = now.UTC(), costNow(h)
	if err = os.MkdirAll(SecretsDir(h), 0o700); err != nil {
		return v, back, err
	}
	b, err := json.Marshal(v)
	if err != nil {
		return v, back, err
	}
	tmp := visitPath(h) + ".tmp"
	if err = os.WriteFile(tmp, b, 0o600); err != nil {
		return v, back, err
	}
	return v, back, os.Rename(tmp, visitPath(h))
}

// AwayItem is one thing that happened.
type AwayItem struct {
	At    time.Time `json:"at"`
	Agent string    `json:"agent"`
	Text  string    `json:"text"`
}

// AwayReport is what happened in an office since a moment.
type AwayReport struct {
	Office    string     `json:"office"`
	Since     time.Time  `json:"since"`
	Until     time.Time  `json:"until"`
	Finished  []AwayItem `json:"finished"`
	Blocked   []AwayItem `json:"blocked"`
	Decisions []WaitItem `json:"decisions"`
	Pushes    []AwayItem `json:"pushes"`
	Team      []AwayItem `json:"team"`
	Mail      int        `json:"mail_for_you"`            // unread now
	Subjects  []string   `json:"mail_subjects,omitempty"` // of the last ones
	// Cost of the agents still here. Unknown without a visit to count from.
	CostKnown bool               `json:"cost_known"`
	CostUSD   float64            `json:"cost_usd"`
	CostBy    map[string]float64 `json:"cost_by,omitempty"`
	// Partial: the log kept does not reach back to Since.
	Partial bool `json:"partial,omitempty"`
}

type awayEvent struct {
	ID, Tool, Kind, From, Agent, Act, Subject, Repo, Branch, Base, URL, Action, Reason, Limit, Until, Why, Ts string
	Refs                                                                                                      []string
	Allowed                                                                                                   bool
	Delivered                                                                                                 []string
}

const awayLogMax = 16 << 20

// Away reads it. costFrom is what each agent had cost at since (nil: not
// known).
func Away(h *hive.Hive, since, now time.Time, costFrom map[string]float64) AwayReport {
	r := AwayReport{Office: h.Name(), Since: since, Until: now, Finished: []AwayItem{}, Blocked: []AwayItem{}, Decisions: []WaitItem{}, Pushes: []AwayItem{}, Team: []AwayItem{}}
	log := h.LogTail(awayLogMax)
	first := true
	// One line per agent and problem, the last one: a retry is not news.
	blocked := map[string]AwayItem{}
	asked, reported := map[string]AwayItem{}, map[string]bool{}
	for _, l := range bytes.Split(log, []byte("\n")) {
		var e awayEvent
		// An unknown shape in one field must not hide the event: only what
		// parsed is used.
		if json.Unmarshal(l, &e) != nil && e.Kind == "" {
			continue
		}
		at, err := time.Parse(time.RFC3339Nano, e.Ts)
		if err != nil {
			continue
		}
		if first {
			first = false
			r.Partial = at.After(since) && len(log) >= awayLogMax/2
		}
		if at.Before(since) || at.After(now) {
			continue
		}
		who := hive.Clean(orStr(e.Agent, e.From), 32)
		it := func(format string, a ...any) AwayItem {
			return AwayItem{At: at, Agent: who, Text: hive.Clean(fmt.Sprintf(format, a...), 200)}
		}
		block := func(key string, i AwayItem) { blocked[who+"/"+key] = i }
		switch e.Kind {
		case "msg":
			switch {
			case len(e.Delivered) == 0:
			case e.Act == "done":
				reported[who] = true
				r.Finished = append(r.Finished, it("%s", orStr(e.Subject, "(no subject)")))
			case e.Act == "refuse":
				block("refuse/"+e.Subject, it("could not: %s", e.Subject))
			}
		case "permission-asked":
			asked[e.ID] = it("%s", e.Tool)
		case "permission-answered", "permission-answered-human", "permission-expired":
			if a, ok := asked[e.ID]; ok && at.Sub(a.At) >= time.Minute {
				a.Text = fmt.Sprintf("waited %d min for a permission: %s", int(at.Sub(a.At).Minutes()), a.Text)
				blocked[a.Agent+"/ask/"+e.ID] = a
			}
			delete(asked, e.ID)
		case "merged":
			r.Pushes = append(r.Pushes, it("merged %s into %s", e.Branch, e.Base))
		case "pr-opened":
			r.Pushes = append(r.Pushes, it("opened %s", e.URL))
		case "git-push":
			refs := strings.ReplaceAll(strings.Join(e.Refs, ", "), "refs/heads/", "")
			if e.Allowed {
				r.Pushes = append(r.Pushes, it("pushed %s to %s", refs, e.Repo))
			} else {
				block("push/"+e.Repo+refs, it("push of %s to %s refused: %s", refs, e.Repo, e.Why))
			}
		case "turn-failed":
			block("turn", it("a turn ended in an API error"))
		case "crash-loop":
			block("crash", it("kept crashing, so it was not started again"))
		case "start-failed":
			block("start", it("did not start"))
		case "limited":
			until := ""
			if t, err := time.Parse(time.RFC3339, e.Until); err == nil {
				until = " until " + t.Local().Format("Mon 15:04")
			}
			block("limit", it("usage limit%s", until))
		case "breaker-trip":
			if e.Action == "stop" {
				block("breaker", it("stopped by the breaker: %s", e.Reason))
			}
		case "hire-approved":
			r.Team = append(r.Team, it("hired"))
		case "temp-started":
			r.Team = append(r.Team, it("temp started"))
		case "temp-archived":
			r.Team = append(r.Team, it("temp done and archived (%s)", e.Why))
		}
	}
	// Work asked for in an agent's own pane, or at its hire, ends without mail.
	god := h.Office().Orchestrator
	for _, n := range h.Members() {
		if t := h.LastTurn(n); n != god && !reported[n] && t.Background == 0 && t.Ended.After(since) && !t.Ended.After(now) {
			r.Finished = append(r.Finished, AwayItem{At: t.Ended, Agent: n, Text: "ended its turn, with no report"})
		}
	}
	slices.SortStableFunc(r.Finished, func(a, b AwayItem) int { return a.At.Compare(b.At) })
	r.Blocked = append(r.Blocked, slices.Collect(maps.Values(blocked))...)
	slices.SortFunc(r.Blocked, func(a, b AwayItem) int {
		if c := a.At.Compare(b.At); c != 0 {
			return c
		}
		return strings.Compare(a.Agent+a.Text, b.Agent+b.Text)
	})
	r.Decisions = append(r.Decisions, Waiting(h)...)
	mail := h.Pending("human")
	r.Mail = len(mail)
	for _, m := range mail[max(0, len(mail)-10):] {
		r.Subjects = append(r.Subjects, hive.Clean(m.From, 32)+": "+hive.Clean(m.Subject, 160))
	}
	if costFrom != nil {
		r.CostKnown, r.CostBy = true, map[string]float64{}
		for n, v := range costNow(h) {
			if d := v - costFrom[n]; d >= 0.005 {
				r.CostBy[n] = d
				r.CostUSD += d
			}
		}
	}
	return r
}

// Short is the report in one line ("" when nothing happened).
func (r AwayReport) Short() string {
	var out []string
	add := func(n int, one, many string) {
		if n == 1 {
			out = append(out, "1 "+one)
		} else if n > 1 {
			out = append(out, fmt.Sprintf("%d %s", n, many))
		}
	}
	add(len(r.Decisions), "decision waits", "decisions wait")
	add(len(r.Blocked), "blocked", "blocked")
	add(len(r.Finished), "finished", "finished")
	add(len(r.Pushes), "push or merge", "pushes and merges")
	add(r.Mail, "mail for you", "mails for you")
	if r.CostUSD >= 0.005 {
		out = append(out, fmtUSD(r.CostUSD))
	}
	return strings.Join(out, " · ")
}
