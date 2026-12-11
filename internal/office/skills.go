package office

// Skills at launch (internal/skills): every start syncs the agent's skills
// folder (bundled office skills plus the office skills that reach it) and
// hands it to the engine its own way. A failed sync never blocks a start.

import (
	"path/filepath"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/skills"
)

// syncSkills: the agent's skills, synced now (nil when the sync failed).
func syncSkills(h *hive.Hive, name string) *skills.Synced {
	s, err := skills.Sync(h, name)
	if err != nil {
		h.Log(map[string]any{"kind": "skills-sync-failed", "agent": name, "error": err.Error()})
		return nil
	}
	if len(s.Kept) > 0 {
		h.Log(map[string]any{"kind": "skills-kept", "agent": name, "skills": s.Kept, "note": "changed by the human: not overwritten"})
	}
	return s
}

// skillsNative: engines that load SKILL.md folders by themselves.
func skillsNative(kind string) bool { return kind == "claude" || kind == "codex" }

// placeSkills puts the synced skills where the engine reads them and
// returns the extra command-line args (claude: --plugin-dir).
func placeSkills(h *hive.Hive, kind, name string, s *skills.Synced, env map[string]string) []string {
	if s == nil {
		return nil
	}
	env["SB_SKILLS_DIR"] = s.Dir
	env["AGENT_DIR"] = h.AgentDir(name) // what the bundled skills call the agent's folder
	switch kind {
	case "claude":
		return []string{"--plugin-dir", s.Root}
	case "codex":
		// Its own CODEX_HOME (agents/<name>/.codex) is wiped on every
		// start: a fresh copy each time.
		dst := filepath.Join(h.AgentDir(name), ".codex", "skills")
		if err := skills.CopyTo(h, s, dst); err != nil {
			h.Log(map[string]any{"kind": "skills-copy-failed", "agent": name, "error": err.Error()})
		}
	}
	return nil
}

// skillsPrompt is the role prompt's skills line.
func skillsPrompt(kind string, s *skills.Synced) string {
	if line := skills.Index(s, skillsNative(kind)); line != "" {
		return "\n" + line
	}
	return ""
}
