package office

import (
	"fmt"
	"time"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
)

// ChatResult says what Chat did.
type ChatResult struct {
	Agent     string `json:"agent"`
	Delivered bool   `json:"delivered"`          // typed now; false: queued until the agent is idle
	Unhalted  bool   `json:"unhalted,omitempty"` // the message lifted the human's halt
	Started   bool   `json:"started"`            // the agent was offline and sb started it
	Pane      string `json:"pane,omitempty"`
	Truncated bool   `json:"truncated,omitempty"` // cut to 4000 characters
}

// ResolveAgent maps god/human to the orchestrator.
func ResolveAgent(h *hive.Hive, to string) string {
	if to == "god" || to == "human" || to == "" {
		return h.Office().Orchestrator
	}
	return to
}

// Chat types the human's text into an agent's session as a plain user
// turn (agent.prompt: herdr's safe submission, never into a busy pane).
// A busy agent gets it when it is idle again (the router delivers it); an
// offline one is started first, resuming its session. onStart runs before
// a (slow) start so the caller can tell the human. Chat never moves the
// human's focus: a UI caller focuses the pane, a script does not.
func Chat(c *herdr.Client, h *hive.Hive, to, text string, onStart func(name string)) (ChatResult, error) {
	name := ResolveAgent(h, to)
	res := ChatResult{Agent: name}
	if _, err := h.Role(name); err != nil {
		return res, fmt.Errorf("%s: %w", name, ErrNotMember)
	}
	clean := hive.Clean(text, 4000)
	res.Truncated = clean != hive.Clean(text, 0)
	if clean == "" {
		return res, fmt.Errorf("empty message")
	}
	// A message from the human to an agent it halted lifts its own halt (the
	// cost breaker's halt stays: `sb limits reset` lifts that one).
	if HumanHalted(h, name) {
		if _, err := Unhalt(h, name); err == nil {
			res.Unhalted = true
		}
	}
	h.LogChat(name, clean)
	if err := h.QueueChat(name, clean); err != nil {
		return res, err
	}
	a, err := LiveAgent(c, h, name)
	if err != nil {
		return res, err
	}
	if a == nil {
		if onStart != nil {
			onStart(name)
		}
		r, err := Restart(c, h, name, 60*time.Second)
		if err != nil {
			return res, err
		}
		res.Started, res.Pane = true, r.Pane
		// A fresh CLI shows idle once it is ready; wait a little for it.
		_ = c.CallTimeout("agent.wait", map[string]any{"target": r.Pane, "timeout_ms": 20000}, nil, 25*time.Second)
		a, _ = LiveAgent(c, h, name)
	}
	if a != nil {
		res.Pane = a.PaneID
		if a.Status == "idle" || a.Status == "done" {
			res.Delivered = DeliverChat(c, h, name)
		}
	}
	return res, nil
}

// DeliverChat types the oldest queued chat turn into an idle agent.
func DeliverChat(c *herdr.Client, h *hive.Hive, name string) bool {
	defer h.Lock("wake-" + name)() // one text at a time (wake, route.go)
	a, err := LiveAgent(c, h, name)
	if err != nil || a == nil || InDialog(h, name) || LineHeld(c, h, name, a.PaneID) {
		return false
	}
	text, ok := h.PopChat(name)
	if !ok {
		return false
	}
	if err := c.AgentPrompt(a.PaneID, text, 0); err != nil {
		h.UnpopChat(name, text)
		h.Log(map[string]any{"kind": "chat-failed", "agent": name, "error": err.Error()})
		return false
	}
	ClearDraftWait(h, name)
	return true
}
