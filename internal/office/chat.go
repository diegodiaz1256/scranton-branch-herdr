package office

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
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
	// Attached: the message was long or had several lines; its full text
	// is this file in the agent's own inbox, and a pointer was typed.
	Attached string `json:"attached,omitempty"`
}

// ChatMax is the most a chat turn types into a pane, in characters.
const ChatMax = 4000

// attachKeep: how long the human's attached messages stay.
const attachKeep = 30 * 24 * time.Hour

// ChatAttachDir is agents/<name>/inbox/attachments: the agent's own folder,
// readable inside its sandbox. The router only reads inbox/*.json.
func ChatAttachDir(h *hive.Hive, name string) string {
	return filepath.Join(h.AgentDir(name), "inbox", "attachments")
}

// needsAttach: the text does not fit one typed line.
func needsAttach(text string) bool {
	t := strings.TrimSpace(strings.ReplaceAll(text, "\r", ""))
	return strings.Contains(t, "\n") || len([]rune(hive.Clean(t, 0))) > ChatMax
}

// attachChat writes the human's whole message (controls removed, lines
// kept) into the agent's inbox/attachments and returns its path and the
// short turn to type instead.
func attachChat(h *hive.Hive, name, text string) (string, string, error) {
	dir := ChatAttachDir(h, name)
	if err := hive.SafeDir(h.Root, dir, true); err != nil {
		return "", "", err
	}
	full := CleanText(text, 1<<20)
	var id [4]byte
	_, _ = rand.Read(id[:])
	p := filepath.Join(dir, "human-"+time.Now().UTC().Format("20060102-150405")+"-"+hex.EncodeToString(id[:])+".md")
	if err := hive.WriteNoFollow(h.Root, p, []byte(full+"\n"), 0o644); err != nil {
		return "", "", err
	}
	pruneAttachments(h, dir, time.Now())
	lines := strings.Count(full, "\n") + 1
	first := hive.Clean(strings.SplitN(full, "\n", 2)[0], 160)
	turn := fmt.Sprintf("The human sent you a message of %d lines (%d characters). Read it whole before you act: read %s . It begins: \"%s\"",
		lines, len([]rune(full)), p, first)
	return p, hive.Clean(turn, ChatMax), nil
}

// pruneAttachments drops attached messages older than attachKeep.
func pruneAttachments(h *hive.Hive, dir string, now time.Time) {
	ents, _ := hive.ReadDirNoFollow(h.Root, dir)
	for _, e := range ents {
		if !e.Type().IsRegular() || !strings.HasPrefix(e.Name(), "human-") {
			continue
		}
		if info, err := e.Info(); err == nil && now.Sub(info.ModTime()) > attachKeep {
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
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
	clean := hive.Clean(text, ChatMax)
	if clean == "" {
		return res, fmt.Errorf("empty message")
	}
	if needsAttach(text) {
		// Long or several lines: the whole text goes to a file the agent
		// reads; the typed turn points at it (one line, never cut).
		if p, turn, err := attachChat(h, name, text); err == nil {
			clean, res.Attached = turn, p
		}
	}
	res.Truncated = res.Attached == "" && clean != hive.Clean(text, 0)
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
