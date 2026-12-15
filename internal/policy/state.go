package policy

import (
	"encoding/json"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"scranton-branch-herdr/internal/hive"
)

// GatewayState is what an agent's gateway reports: where it listens, and
// counts (never values) of what it did.
type GatewayState struct {
	Agent    string         `json:"agent"`
	Level    string         `json:"level"`
	Addr     string         `json:"addr,omitempty"`
	PID      int            `json:"pid"`
	Started  string         `json:"started"`
	Updated  string         `json:"updated"`
	Requests int            `json:"requests"`
	Blocked  int            `json:"blocked"`
	Errors   int            `json:"errors"`
	Entities map[string]int `json:"entities,omitempty"`
	Upstream string         `json:"upstream,omitempty"` // host only
}

func statePath(h *hive.Hive, agent string) string {
	return filepath.Join(Dir(h), "gateway", agent+".json")
}

// WriteGatewayState stores the gateway's report.
func WriteGatewayState(h *hive.Hive, s GatewayState) {
	s.Updated = time.Now().UTC().Format(time.RFC3339)
	_ = writeJSON(statePath(h, s.Agent), s)
}

// ReadGatewayState returns the report and whether its process is alive.
func ReadGatewayState(h *hive.Hive, agent string) (GatewayState, bool) {
	var s GatewayState
	b, err := os.ReadFile(statePath(h, agent))
	if err != nil || json.Unmarshal(b, &s) != nil {
		return s, false
	}
	if s.PID <= 0 {
		return s, false
	}
	p, err := os.FindProcess(s.PID)
	return s, err == nil && p.Signal(syscall.Signal(0)) == nil
}

// ClearGatewayState removes a stopped gateway's report.
func ClearGatewayState(h *hive.Hive, agent string) { _ = os.Remove(statePath(h, agent)) }

// MapPath is where an agent's reversible mapping lives: real values, so in
// the secrets folder only.
func MapPath(h *hive.Hive, agent string) string {
	return filepath.Join(Dir(h), "map-"+agent+".json")
}
