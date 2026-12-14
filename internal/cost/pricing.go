// Package cost is the office's spend layer: the session files of Claude
// Code, Codex and Gemini CLI read incrementally into a per agent/day/model ledger (hive/cost.db), the
// breaker (per-agent and per-office caps, runaway detection: steer first,
// then halt) and the provider usage-limit state of each agent. Ported from
// Scranton Branch (src/main/transcript.ts, pricing.ts, usage.ts, db.ts,
// breaker.ts, src/shared/ptySubmit.ts showsUsageLimit).
package cost

import (
	_ "embed"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Price is USD per million tokens for one model family.
type Price struct {
	Name       string  `json:"name"`
	Match      string  `json:"match,omitempty"`
	Input      float64 `json:"input"`
	Output     float64 `json:"output"`
	CacheRead  float64 `json:"cache_read"`
	CacheWrite float64 `json:"cache_write"`
	// LongAbove: a request with more input tokens than this (cached ones
	// included) costs twice the input and cache prices and 1.5 times the
	// output price, as OpenAI and Google publish it. 0: no such tier.
	LongAbove int64 `json:"long_above,omitempty"`
	// Until: the rule holds for usage before this day (a promotional price).
	Until string `json:"until,omitempty"`
	re    *regexp.Regexp
}

// Table is an ordered list of rules (first match wins) and a default.
type Table struct {
	Rules   []Price `json:"rules"`
	Default Price   `json:"default"`
}

//go:embed pricing.json
var builtinPricing []byte

var (
	builtinOnce  sync.Once
	builtinTable *Table
)

// Builtin is the table shipped in the binary (pricing.json).
func Builtin() *Table {
	builtinOnce.Do(func() {
		t, err := ParseTable(builtinPricing)
		if err != nil {
			panic("cost: bad builtin pricing.json: " + err.Error())
		}
		builtinTable = t
	})
	return builtinTable
}

// ParseTable reads a pricing table (pricing.json's shape). A rule whose
// regexp does not compile is dropped.
func ParseTable(b []byte) (*Table, error) {
	var t Table
	if err := json.Unmarshal(b, &t); err != nil {
		return nil, err
	}
	rules := t.Rules[:0]
	for _, r := range t.Rules {
		re, err := regexp.Compile(r.Match)
		if err != nil || r.Match == "" {
			continue
		}
		r.re = re
		rules = append(rules, r)
	}
	t.Rules = rules
	return &t, nil
}

// TableFor is the builtin table with the hive's own rules (hive/pricing.json,
// written by the human: agents cannot write the hive root) tried first.
func TableFor(hiveRoot string) *Table {
	b := Builtin()
	if hiveRoot == "" {
		return b
	}
	raw, err := os.ReadFile(filepath.Join(hiveRoot, "pricing.json"))
	if err != nil {
		return b
	}
	own, err := ParseTable(raw)
	if err != nil {
		return b
	}
	out := &Table{Rules: append(append([]Price{}, own.Rules...), b.Rules...), Default: b.Default}
	if own.Default.Input+own.Default.Output > 0 {
		out.Default = own.Default
	}
	return out
}

var variant = regexp.MustCompile(`\[[^\]]*\]\s*$`)

// NormalizeModel drops Claude Code's variant suffix (`claude-opus-4-8[1m]`).
func NormalizeModel(m string) string {
	return strings.TrimSpace(variant.ReplaceAllString(strings.TrimSpace(m), ""))
}

// For returns the price row of a model id.
func (t *Table) For(model string) Price {
	if p, ok := t.rule(model, time.Now()); ok {
		return p
	}
	return t.Default
}

func (t *Table) rule(model string, at time.Time) (Price, bool) {
	m := strings.ToLower(NormalizeModel(model))
	for _, r := range t.Rules {
		if r.re.MatchString(m) && (r.Until == "" || Day(at) < r.Until) {
			return r, true
		}
	}
	return Price{}, false
}

// price is what one request cost.
func (t *Table) price(r Record, at time.Time) float64 {
	p, ok := t.rule(r.Model, at)
	if !ok && !r.Strict {
		p = t.Default
	}
	if in := r.Usage.Input + r.Usage.CacheRead + r.Usage.CacheWrite; p.LongAbove > 0 && in > p.LongAbove {
		p.Input, p.CacheRead, p.CacheWrite, p.Output = 2*p.Input, 2*p.CacheRead, 2*p.CacheWrite, 1.5*p.Output
	}
	return p.of(r.Usage)
}

// Cost prices a token split for a model.
func (t *Table) Cost(model string, u Usage) float64 {
	return t.For(model).of(u)
}

func (p Price) of(u Usage) float64 {
	return (float64(u.Input)*p.Input + float64(u.Output)*p.Output +
		float64(u.CacheRead)*p.CacheRead + float64(u.CacheWrite)*p.CacheWrite) / 1e6
}
