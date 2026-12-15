package policy

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"scranton-branch-herdr/internal/hive"
)

// View is the term-free part of the policy that has to be readable where
// the secrets folder is not (an agent's own MCP server inside its sandbox):
// the levels, each agent's clearance and the deliverables' levels. It names
// no dictionary term, rule or value. The human's processes write it; no
// agent can (the hive root is not writable for them).
type View struct {
	Levels           []string          `json:"levels"`
	DefaultClearance string            `json:"default_clearance"`
	DefaultLabel     string            `json:"default_label"`
	Clearance        map[string]string `json:"clearance"`
	Deliverables     map[string]string `json:"deliverables"`
}

func viewPath(h *hive.Hive) string { return filepath.Join(h.Root, "policy-view.json") }

// WriteView refreshes the readable view from the policy.
func WriteView(h *hive.Hive) {
	p, err := Load(h)
	if err != nil || p == nil {
		return
	}
	v := View{Levels: p.names(), DefaultClearance: p.DefaultClear(), DefaultLabel: p.DefaultLab(),
		Clearance: map[string]string{}, Deliverables: map[string]string{}}
	for a, lv := range LoadClearance(h) {
		if p.Rank(lv) >= 0 {
			v.Clearance[a] = lv
		}
	}
	ents, _ := os.ReadDir(filepath.Join(h.Root, "research"))
	for _, e := range ents {
		v.Deliverables[e.Name()] = p.DeliverableLevel(h, e.Name())
	}
	b, _ := json.MarshalIndent(v, "", "  ")
	_ = hive.WriteAtomic(viewPath(h), append(b, '\n'))
}

// LoadView reads the view (nil: the office has no policy).
func LoadView(h *hive.Hive) *View {
	b, err := os.ReadFile(viewPath(h))
	if err != nil {
		return nil
	}
	var v View
	if json.Unmarshal(b, &v) != nil || len(v.Levels) == 0 {
		return nil
	}
	return &v
}

func (v *View) rank(lv string) int {
	for i, l := range v.Levels {
		if l == lv {
			return i
		}
	}
	return len(v.Levels) // unknown counts as above everything
}

func (v *View) clearance(agent string) string {
	if lv, ok := v.Clearance[agent]; ok {
		return lv
	}
	return v.DefaultClearance
}

// MemoryFilter says what caller may see of the shared memory: nil when the
// office has no policy. author is the agent who wrote an item, source its
// file relative to the hive ("research/<topic>/…", "agents/<id>/…") or
// "memory.db" for a remembered item.
func MemoryFilter(h *hive.Hive, caller string) func(author, source string) bool {
	v := LoadView(h)
	if v == nil {
		return nil
	}
	me := v.rank(v.clearance(caller))
	return func(author, source string) bool {
		if author != "" && v.rank(v.clearance(author)) > me {
			return false
		}
		parts := strings.Split(filepath.ToSlash(source), "/")
		switch {
		case len(parts) >= 2 && parts[0] == "research":
			lv, ok := v.Deliverables[parts[1]]
			if !ok {
				lv = v.DefaultLabel
			}
			return v.rank(lv) <= me
		case len(parts) >= 2 && parts[0] == "agents":
			return v.rank(v.clearance(parts[1])) <= me
		}
		return true
	}
}

// SeesEverything: caller is cleared for the highest level (a digest that
// cannot be filtered may be shown to it).
func SeesEverything(h *hive.Hive, caller string) bool {
	v := LoadView(h)
	return v == nil || v.rank(v.clearance(caller)) >= len(v.Levels)-1
}
