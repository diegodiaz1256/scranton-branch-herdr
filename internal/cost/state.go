package cost

// Per-agent hot state, hive/.cost/<name>.json: today's spend (cached from
// the ledger, so the sidebar and the hook never open the database just to
// read it), the transcript being followed, the breaker's counters and
// level, and the provider usage limit. Outside every agent's writable set;
// changed under a per-agent flock (hooks run in parallel for parallel tool
// calls).

import (
	"encoding/json"
	"path/filepath"
	"time"

	"scranton-branch-herdr/internal/hive"
)

// LimitState: the agent hit a provider limit.
type LimitState struct {
	Kind   string    `json:"kind"`
	Until  time.Time `json:"until"`
	Text   string    `json:"text,omitempty"`
	Source string    `json:"source,omitempty"` // pane | transcript
	Since  time.Time `json:"since"`
	// Guessed: the notice gave no reset time; Until is a re-check.
	Guessed bool `json:"guessed,omitempty"`
	// Account: the provider account it was seen under (account.go); ""
	// when unknown.
	Account string `json:"account,omitempty"`
}

// State is one agent's spend and breaker state.
type State struct {
	Day       string  `json:"day,omitempty"` // the day USD/Work/OfficeUSD are for
	USD       float64 `json:"usd"`
	Work      int64   `json:"work_tokens"`
	OfficeUSD float64 `json:"office_usd"`
	TotalUSD  float64 `json:"total_usd"` // every day

	Transcript string    `json:"transcript,omitempty"`
	Off        int64     `json:"off,omitempty"` // mirror of the ledger's cursor
	LastIngest time.Time `json:"last_ingest,omitempty"`

	RepeatKey     string `json:"repeat_key,omitempty"`
	Repeat        int    `json:"repeat,omitempty"`
	SinceProgress int    `json:"since_progress,omitempty"`
	Steered       string `json:"steered,omitempty"` // what the last steer was for

	Halted   bool      `json:"halted,omitempty"`
	Reason   string    `json:"reason,omitempty"`
	HaltedAt time.Time `json:"halted_at,omitempty"`

	// A human reset grants a fresh allowance for the rest of the day: the
	// caps count from these bases.
	LiftDay    string  `json:"lift_day,omitempty"`
	LiftUSD    float64 `json:"lift_usd,omitempty"`
	LiftWork   int64   `json:"lift_work,omitempty"`
	LiftOffice float64 `json:"lift_office,omitempty"`

	Limited *LimitState `json:"limited,omitempty"`

	// The signal arms (signals.go): recent API errors, work-token samples,
	// the last progress, the ladder and its last steps.
	Errors       []time.Time `json:"errors,omitempty"`
	Samples      []Sample    `json:"samples,omitempty"`
	LastProgress time.Time   `json:"last_progress,omitempty"`
	LastScan     time.Time   `json:"last_scan,omitempty"`
	Signal       string      `json:"signal,omitempty"`
	Level        int         `json:"level,omitempty"`
	LevelAt      time.Time   `json:"level_at,omitempty"`
	StopReq      bool        `json:"stop_req,omitempty"`
	Trips        []Trip      `json:"trips,omitempty"`
	// Dismissed: a cleared limit's notice, not taken as a new one while it
	// stays on screen (account.go).
	Dismissed *Dismissed `json:"dismissed,omitempty"`
}

func stateDir(h *hive.Hive) string { return filepath.Join(h.Root, ".cost") }

// StatePath is hive/.cost/<name>.json.
func StatePath(h *hive.Hive, name string) string {
	return filepath.Join(stateDir(h), name+".json")
}

// LoadState reads an agent's state (zero when there is none).
func LoadState(h *hive.Hive, name string) State {
	var s State
	if !hive.NameRe.MatchString(name) {
		return s
	}
	if b, err := hive.ReadNoFollow(h.Root, StatePath(h, name)); err == nil {
		_ = json.Unmarshal(b, &s)
	}
	return s
}

func saveState(h *hive.Hive, name string, s State) error {
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return hive.WriteNoFollow(h.Root, StatePath(h, name), append(b, '\n'), 0o644)
}

// Update changes an agent's state under its lock.
func Update(h *hive.Hive, name string, fn func(*State)) State {
	if !hive.NameRe.MatchString(name) {
		return State{}
	}
	defer h.Lock("cost-" + name)()
	s := LoadState(h, name)
	fn(&s)
	_ = saveState(h, name, s)
	return s
}

// Today rolls the cached figures over to day.
func (s *State) Today(day string) {
	if s.Day != day {
		s.Day, s.USD, s.Work, s.OfficeUSD = day, 0, 0, 0
	}
}

// Paused: no automatic text (nudges, stall pings) goes to the agent now.
func (s State) Paused(now time.Time) bool {
	return s.Halted || s.LimitedAt(now)
}

// LimitedAt: a provider limit holds at now.
func (s State) LimitedAt(now time.Time) bool {
	return s.Limited != nil && now.Before(s.Limited.Until)
}

// Notify shows a toast (herdr notification.show); set by the binary, nil in
// tests.
var Notify func(title, body string)

func notify(title, body string) {
	if Notify != nil {
		Notify(title, body)
	}
}
