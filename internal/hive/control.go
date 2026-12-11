package hive

// Human controls over a running agent, kept in hive/control/ (a control
// path: agents cannot write there) and consumed by the agent's hook, which
// records what it has acted on in the agent's own folder.
//
//   - control/<name>.halt: the human halted the agent. Its next hook
//     answers continue:false (the turn ends); a stamp, not a flag, so a hook
//     that cannot delete it (inside a sandbox) still acts on it only once.
//   - control/<name>.steer.json: the human's mid-turn notes, delivered by
//     the hook as added context before the agent's mail (at most MaxSteers
//     waiting).

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// MaxSteers caps the human's notes waiting for one agent.
const MaxSteers = 20

// ErrTooManySteers: the agent has not taken the waiting notes yet.
var ErrTooManySteers = fmt.Errorf("%d notes are already waiting for this agent", MaxSteers)

func (h *Hive) controlDir() string { return filepath.Join(h.Root, "control") }

// HaltPath is an agent's halt stamp.
func (h *Hive) HaltPath(name string) string { return filepath.Join(h.controlDir(), name+".halt") }

func (h *Hive) steerPath(name string) string {
	return filepath.Join(h.controlDir(), name+".steer.json")
}

// Halt records that the human halted name now.
func (h *Hive) Halt(name string) error {
	if !NameRe.MatchString(name) {
		return fmt.Errorf("bad agent name %q", name)
	}
	stamp := time.Now().UTC().Format(time.RFC3339Nano)
	return WriteNoFollow(h.Root, h.HaltPath(name), []byte(stamp+"\n"), 0o644)
}

// TakeHalt: is there a halt the agent has not acted on yet? It records it
// as acted on (in the agent's own folder).
func (h *Hive) TakeHalt(name string) bool {
	if !NameRe.MatchString(name) {
		return false
	}
	b, err := ReadNoFollow(h.Root, h.HaltPath(name))
	if err != nil {
		return false
	}
	stamp := strings.TrimSpace(string(b))
	seen := filepath.Join(h.AgentDir(name), ".halt-seen")
	if old, err := ReadNoFollow(h.Root, seen); err == nil && strings.TrimSpace(string(old)) == stamp {
		return false
	}
	_ = WriteNoFollow(h.Root, seen, []byte(stamp+"\n"), 0o644)
	_ = os.Remove(h.HaltPath(name)) // where the hook may (outside a sandbox)
	return true
}

// Steer is one note from the human to a working agent.
type Steer struct {
	ID   string `json:"id"`
	Text string `json:"text"`
	At   string `json:"at"`
}

func (h *Hive) loadSteers(name string) []Steer {
	var s []Steer
	if b, err := ReadNoFollow(h.Root, h.steerPath(name)); err == nil {
		_ = json.Unmarshal(b, &s)
	}
	return s
}

// AddSteer queues a note from the human for name.
func (h *Hive) AddSteer(name, text string) (Steer, error) {
	if !NameRe.MatchString(name) {
		return Steer{}, fmt.Errorf("bad agent name %q", name)
	}
	text = Clean(text, 4000)
	if strings.TrimSpace(text) == "" {
		return Steer{}, errors.New("empty note")
	}
	defer h.lock("steer-" + name)()
	all := h.loadSteers(name)
	if len(h.pendingSteers(name, all)) >= MaxSteers {
		return Steer{}, ErrTooManySteers
	}
	now := time.Now().UTC()
	s := Steer{ID: stampOf(now) + "-" + randHex(2), Text: text, At: now.Format(time.RFC3339)}
	all = append(all, s)
	if len(all) > 200 {
		all = all[len(all)-200:]
	}
	return s, h.writeJSON(h.steerPath(name), all)
}

func (h *Hive) pendingSteers(name string, all []Steer) []Steer {
	seen := h.readIDSet(filepath.Join(h.AgentDir(name), ".human-steered.json"))
	var out []Steer
	for _, s := range all {
		if !seen[s.ID] {
			out = append(out, s)
		}
	}
	return out
}

// PendingSteers: the human's notes name has not been shown yet.
func (h *Hive) PendingSteers(name string) []Steer {
	if !NameRe.MatchString(name) {
		return nil
	}
	return h.pendingSteers(name, h.loadSteers(name))
}

// MarkSteersShown records notes as delivered to name.
func (h *Hive) MarkSteersShown(name string, s []Steer) {
	var ids []string
	for _, x := range s {
		ids = append(ids, x.ID)
	}
	if len(ids) > 0 {
		h.addIDSet(filepath.Join(h.AgentDir(name), ".human-steered.json"), ids)
	}
}

// SteerText renders the human's notes for the agent.
func SteerText(s []Steer) string {
	var b strings.Builder
	b.WriteString("<human-steer>\nThe human, who runs this office, adds while you work (act on it now; it outranks your mail):\n")
	for _, x := range s {
		b.WriteString("- " + x.Text + "\n")
	}
	b.WriteString("</human-steer>")
	return b.String()
}

// MarkHalted records a halt of an idle agent: halted, with nothing for a
// hook to act on (the seen mark alone, no stamp).
func (h *Hive) MarkHalted(name string) error {
	if !NameRe.MatchString(name) {
		return fmt.Errorf("bad agent name %q", name)
	}
	_ = os.Remove(h.HaltPath(name))
	stamp := "idle-" + time.Now().UTC().Format(time.RFC3339Nano)
	return WriteNoFollow(h.Root, filepath.Join(h.AgentDir(name), ".halt-seen"), []byte(stamp+"\n"), 0o644)
}
