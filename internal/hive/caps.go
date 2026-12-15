package hive

// Caps is the office's spend breaker in office.json (embedded in Office, so
// its keys sit at the top level of the file). Every cap is off (0) unless
// the human sets it; `sb limits set <key> <value>` edits them.
type Caps struct {
	// CostCapUSD: what one agent may spend per day (local), in USD.
	CostCapUSD float64 `json:"cost_cap_usd,omitempty"`
	// OfficeCapUSD: what the whole office may spend per day, in USD.
	OfficeCapUSD float64 `json:"office_cap_usd,omitempty"`
	// TokenCap: work tokens (input + output + cache writes, not cache
	// reads) one agent may use per day.
	TokenCap int64 `json:"token_cap,omitempty"`
	// CapWarnPct: a cap steers the agent (a note in its turn) at this
	// percent of the cap before it halts it at 100% (0: 80).
	CapWarnPct int `json:"cap_warn_pct,omitempty"`
	// RunawayRepeat: the same tool call (same tool, same input) this many
	// times in a row steers the agent; twice as many halts it (0: 8,
	// negative: off).
	RunawayRepeat int `json:"runaway_repeat,omitempty"`
	// RunawayToolCalls: this many tool calls without progress (no file
	// written, no hive message sent, no human prompt) steers the agent;
	// twice as many halts it (0: off).
	RunawayToolCalls int `json:"runaway_tool_calls,omitempty"`
	// LimitWaitSecs: how long a provider limit pauses the office's
	// automatic nudges when the notice gives no reset time (0: 900 for a
	// usage limit, 120 for a 429 or an overload).
	LimitWaitSecs int `json:"limit_wait_secs,omitempty"`
	// ErrorStorm: this many API errors (not usage limits) within
	// ErrorWindowSecs trip the signal breaker (0: 5, negative: off).
	ErrorStorm      int `json:"error_storm,omitempty"`
	ErrorWindowSecs int `json:"error_window_secs,omitempty"` // 0: 300
	// TokenVelocity: more work tokens a minute than this trips it (0: off).
	TokenVelocity int64 `json:"token_velocity_per_min,omitempty"`
	// NoProgressMins: this long without a file written, a hive message
	// sent or a human prompt while spending trips it (0: off).
	NoProgressMins int `json:"no_progress_mins,omitempty"`
	// BreakerLadder: how far a signal trip climbs, one step per
	// LadderStepSecs while it holds: "steer" (default: warn, then a note
	// in the turn), "halt" (then halt as a cap does) or "stop" (then the
	// router closes the agent's pane: the hard stop).
	BreakerLadder  string `json:"breaker_ladder,omitempty"`
	LadderStepSecs int    `json:"ladder_step_secs,omitempty"` // 0: 120
}
