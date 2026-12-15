package cost

// Subscription usage windows: how much of the 5-hour window and of the week
// a provider's plan has used, and when each resets. No credentials are read:
//
//   - Claude Code hands them to its status line, `rate_limits.five_hour`,
//     `.seven_day`, `.seven_day_opus`, `.seven_day_sonnet`, each
//     {used_percentage, resets_at} (ISO 8601; older builds epoch seconds).
//     Scranton Branch src/shared/rateLimits.ts. An agent's status line is
//     `sb statusline`, which saves them office-wide (SaveRateLimits).
//   - Codex writes them in its rollouts: an `event_msg` of type
//     `token_count` carries `rate_limits` {primary, secondary}, each
//     {used_percent, window_minutes, resets_at (epoch s) | resets_in_seconds}
//     (codex-rs/protocol RateLimitSnapshot). Read from the agents' own
//     CODEX_HOME (CodexRateLimits).
//
// Gemini CLI and the others expose no plan window without an API call.
// Absent for API-key users: everything is optional.

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"scranton-branch-herdr/internal/hive"
)

// Window is one usage window.
type Window struct {
	Pct      float64   `json:"pct"`                // 0..100 used
	ResetsAt time.Time `json:"resets_at,omitzero"` // zero: unknown
	Minutes  int       `json:"minutes,omitempty"`  // its length; 0: unknown
}

// RateLimits are one provider's windows as last seen.
type RateLimits struct {
	Provider string    `json:"provider"`
	FiveHour *Window   `json:"five_hour,omitempty"`
	Week     *Window   `json:"week,omitempty"`
	Opus     *Window   `json:"week_opus,omitempty"`   // per-model weekly caps
	Sonnet   *Window   `json:"week_sonnet,omitempty"` // when the plan has them
	At       time.Time `json:"at"`                    // when it was seen
	Agent    string    `json:"agent,omitempty"`       // who reported it
	Model    string    `json:"model,omitempty"`
	// Account: the account they were seen under (account.go); "" unknown.
	Account string `json:"account,omitempty"`
	// Stale: seen under the account used before the last switch; no
	// window is kept ("—" until new ones are seen).
	Stale bool `json:"stale,omitempty"`
}

// Empty: no window at all.
func (r *RateLimits) Empty() bool {
	return r == nil || (r.FiveHour == nil && r.Week == nil && r.Opus == nil && r.Sonnet == nil)
}

// resetTime reads `resets_at`: epoch seconds or milliseconds, or ISO 8601.
func resetTime(v any) time.Time {
	switch x := v.(type) {
	case float64:
		if x <= 0 || math.IsNaN(x) || math.IsInf(x, 0) {
			return time.Time{}
		}
		if x < 1e12 {
			return time.Unix(int64(x), 0)
		}
		return time.UnixMilli(int64(x))
	case string:
		if t, err := time.Parse(time.RFC3339Nano, x); err == nil {
			return t
		}
	}
	return time.Time{}
}

func pctOf(v any) (float64, bool) {
	p, ok := v.(float64)
	if !ok || math.IsNaN(p) || math.IsInf(p, 0) {
		return 0, false
	}
	return min(max(p, 0), 100), true
}

func claudeWindow(v any, minutes int) *Window {
	o, ok := v.(map[string]any)
	if !ok {
		return nil
	}
	p, ok := pctOf(o["used_percentage"])
	if !ok {
		return nil
	}
	return &Window{Pct: p, ResetsAt: resetTime(o["resets_at"]), Minutes: minutes}
}

// ParseClaudeRateLimits reads a status-line payload's `rate_limits`; nil
// when it has none.
func ParseClaudeRateLimits(raw any, now time.Time) *RateLimits {
	r, ok := raw.(map[string]any)
	if !ok {
		return nil
	}
	out := &RateLimits{Provider: "claude", At: now,
		FiveHour: claudeWindow(r["five_hour"], 300),
		Week:     claudeWindow(r["seven_day"], 7*24*60),
		Opus:     claudeWindow(r["seven_day_opus"], 7*24*60),
		Sonnet:   claudeWindow(r["seven_day_sonnet"], 7*24*60),
	}
	if out.Empty() {
		return nil
	}
	return out
}

// UntilReset is "2h 05m", "3d 4h", "12m" until at; "now" once passed.
func UntilReset(at, now time.Time) string {
	m := int(math.Round(at.Sub(now).Minutes()))
	switch {
	case m <= 0:
		return "now"
	case m < 60:
		return fmt.Sprintf("%dm", m)
	case m < 24*60:
		return fmt.Sprintf("%dh %02dm", m/60, m%60)
	}
	return fmt.Sprintf("%dd %dh", m/(24*60), m/60%24)
}

// Current is the window as of now: one whose reset has passed starts again
// at 0 (nothing newer was seen).
func (w Window) Current(now time.Time) (Window, bool) {
	if !w.ResetsAt.IsZero() && !w.ResetsAt.After(now) {
		return Window{Minutes: w.Minutes}, true
	}
	return w, false
}

// rateLimitsPath is hive/.cost/ratelimits.json: outside every agent's
// writable set, like the rest of .cost.
func rateLimitsPath(h *hive.Hive) string { return filepath.Join(stateDir(h), "ratelimits.json") }

// LoadRateLimits is the Claude windows saved last; nil if none.
func LoadRateLimits(h *hive.Hive) *RateLimits {
	b, err := os.ReadFile(rateLimitsPath(h))
	if err != nil {
		return nil
	}
	var r RateLimits
	if json.Unmarshal(b, &r) != nil || r.Empty() {
		return nil
	}
	return &r
}

// saveEvery: a status line runs often; an unchanged reading is written
// again only this often (for "last seen").
const saveEvery = 30 * time.Second

// SaveRateLimits stores r office-wide (an atomic write). Unchanged windows
// seen within saveEvery are not written again.
func SaveRateLimits(h *hive.Hive, r *RateLimits) error {
	if r.Empty() {
		return nil
	}
	if r.Account == "" {
		r.Account = CurrentAccount(r.Provider)
	}
	if old := LoadRateLimits(h); old != nil && r.At.Sub(old.At) < saveEvery && r.At.After(old.At.Add(-time.Minute)) {
		a, b := *old, *r
		a.At, b.At, a.Agent, b.Agent = time.Time{}, time.Time{}, "", ""
		ja, _ := json.Marshal(a)
		jb, _ := json.Marshal(b)
		if bytes.Equal(ja, jb) {
			return nil
		}
	}
	if err := os.MkdirAll(stateDir(h), 0o755); err != nil {
		return err
	}
	return hive.WriteJSONAtomic(rateLimitsPath(h), r)
}

// ---- Codex ----

type codexWindow struct {
	Used     *float64 `json:"used_percent"`
	Minutes  *int     `json:"window_minutes"`
	ResetsAt *float64 `json:"resets_at"`
	ResetsIn *float64 `json:"resets_in_seconds"`
}

func (c *codexWindow) window(at time.Time) *Window {
	if c == nil || c.Used == nil {
		return nil
	}
	p, ok := pctOf(*c.Used)
	if !ok {
		return nil
	}
	w := &Window{Pct: p}
	if c.Minutes != nil && *c.Minutes > 0 {
		w.Minutes = *c.Minutes
	}
	switch {
	case c.ResetsAt != nil:
		w.ResetsAt = resetTime(*c.ResetsAt)
	case c.ResetsIn != nil && *c.ResetsIn >= 0 && !at.IsZero():
		w.ResetsAt = at.Add(time.Duration(*c.ResetsIn * float64(time.Second)))
	}
	return w
}

// place files a Codex window as the short or the weekly one by its length
// (primary is the 5-hour one, secondary the weekly, when unsaid).
func (r *RateLimits) place(w *Window, primary bool) {
	if w == nil {
		return
	}
	short := primary
	if w.Minutes > 0 {
		short = w.Minutes < 24*60
	}
	if short && r.FiveHour == nil {
		r.FiveHour = w
	} else if !short && r.Week == nil {
		r.Week = w
	}
}

// ParseCodexRateLimits is the newest `rate_limits` in a rollout's lines;
// nil when none has one. A window's age is the line's timestamp.
func ParseCodexRateLimits(rd io.Reader) *RateLimits {
	var last *RateLimits
	sc := bufio.NewScanner(rd)
	sc.Buffer(make([]byte, 64*1024), 8*1024*1024)
	model := ""
	for sc.Scan() {
		line := sc.Bytes()
		if bytes.Contains(line, []byte(`"turn_context"`)) {
			var l struct {
				Type    string `json:"type"`
				Payload struct {
					Model string `json:"model"`
				} `json:"payload"`
			}
			if json.Unmarshal(line, &l) == nil && l.Type == "turn_context" && l.Payload.Model != "" {
				model = l.Payload.Model
			}
			continue
		}
		if !bytes.Contains(line, []byte(`"rate_limits"`)) {
			continue
		}
		var l struct {
			Timestamp string `json:"timestamp"`
			Type      string `json:"type"`
			Payload   struct {
				Type   string `json:"type"`
				Limits *struct {
					Primary   *codexWindow `json:"primary"`
					Secondary *codexWindow `json:"secondary"`
				} `json:"rate_limits"`
			} `json:"payload"`
		}
		if json.Unmarshal(line, &l) != nil || l.Type != "event_msg" || l.Payload.Type != "token_count" || l.Payload.Limits == nil {
			continue
		}
		at, _ := time.Parse(time.RFC3339Nano, l.Timestamp)
		r := &RateLimits{Provider: "codex", At: at, Model: model}
		r.place(l.Payload.Limits.Primary.window(at), true)
		r.place(l.Payload.Limits.Secondary.window(at), false)
		if !r.Empty() {
			last = r
		}
	}
	return last
}

// codexTail is how much of a rollout's end is read.
const codexTail = 512 * 1024

// CodexRateLimits reads the newest rollout among the agents' CODEX_HOMEs
// (agents/<name>/.codex/sessions) and returns its newest windows. No link
// is followed: the agents can write there.
func CodexRateLimits(h *hive.Hive, agents []string) *RateLimits {
	type cand struct {
		path, agent string
		mod         time.Time
	}
	var files []cand
	for _, a := range agents {
		if !hive.NameRe.MatchString(a) {
			continue
		}
		home := filepath.Join(h.AgentDir(a), ".codex")
		root := filepath.Join(home, "sessions")
		if st, err := os.Lstat(home); err != nil || !st.IsDir() {
			continue
		}
		if st, err := os.Lstat(root); err != nil || !st.IsDir() {
			continue
		}
		_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil || !d.Type().IsRegular() || !strings.HasPrefix(d.Name(), "rollout-") || !strings.HasSuffix(p, ".jsonl") {
				return nil
			}
			if st, err := d.Info(); err == nil {
				files = append(files, cand{p, a, st.ModTime()})
			}
			return nil
		})
	}
	// Newest first; the first with windows wins (a fresh session may have
	// none yet).
	for range min(len(files), 5) {
		bi := 0
		for i := range files {
			if files[i].mod.After(files[bi].mod) {
				bi = i
			}
		}
		c := files[bi]
		files = append(files[:bi], files[bi+1:]...)
		if r := readCodexTail(c.path); r != nil {
			r.Agent = c.agent
			if r.At.IsZero() {
				r.At = c.mod
			}
			return r
		}
	}
	return nil
}

func readCodexTail(path string) *RateLimits {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return nil
	}
	if off := st.Size() - codexTail; off > 0 {
		if _, err := f.Seek(off, io.SeekStart); err != nil {
			return nil
		}
		// Skip the partial first line.
		br := bufio.NewReader(f)
		if _, err := br.ReadBytes('\n'); err != nil {
			return nil
		}
		return ParseCodexRateLimits(br)
	}
	return ParseCodexRateLimits(f)
}

// AllRateLimits are the office's known windows, Claude first. Windows of
// the account used before the last switch come back Stale, without
// windows.
func AllRateLimits(h *hive.Hive, agents []string) []RateLimits {
	var out []RateLimits
	recs := loadAccounts(h)
	for _, r := range []*RateLimits{LoadRateLimits(h), CodexRateLimits(h, agents)} {
		switch {
		case r == nil:
		case windowsStale(r, recs):
			out = append(out, staleWindows(r))
		default:
			out = append(out, *r)
		}
	}
	return out
}
