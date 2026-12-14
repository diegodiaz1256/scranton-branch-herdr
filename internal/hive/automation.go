package hive

// Automation is what the human allows around temps, in office.json
// (embedded in Office). `sb temp` edits it.
type Automation struct {
	// MaxTemps: how many temps may run at once in the office (0: 4, at
	// most 16), the original's "Max temps at once".
	MaxTemps int `json:"max_temps,omitempty"`
	// TempQuota: how many temps each agent may have at once (0-4, default
	// 0: it may not ask for any), the original's "Temps per agent". The
	// orchestrator does not need one.
	TempQuota map[string]int `json:"temp_quota,omitempty"`
	// TempIdleMinutes: a temp idle this long without its done is archived
	// (0: 20).
	TempIdleMinutes int `json:"temp_idle_minutes,omitempty"`
	// TempTokenCap: work tokens a temp may use (0: no cap).
	TempTokenCap int64 `json:"temp_token_cap,omitempty"`
}

// Limits of the original app (agentTemps.ts).
const (
	MaxTempQuota   = 4
	MaxTempsAtOnce = 16
)

// TempsAtOnce is the office's cap, clamped.
func (a Automation) TempsAtOnce() int {
	if a.MaxTemps <= 0 {
		return 4
	}
	return min(a.MaxTemps, MaxTempsAtOnce)
}

// QuotaOf is how many temps agent may have at once.
func (a Automation) QuotaOf(agent string) int {
	return max(0, min(a.TempQuota[agent], MaxTempQuota))
}

// Scheduler is the sender of scheduled messages. An answer to one goes to
// the orchestrator.
const Scheduler = "scheduler"

// Reserved: names that are addresses or senders, never agents.
func Reserved(name string) bool {
	switch name {
	case "human", "broadcast", "system", Scheduler:
		return true
	}
	return false
}
