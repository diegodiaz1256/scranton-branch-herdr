package office

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// pi's sessions survive the wipe on every start; its controls do not.
func TestWipeKeepsPiSessions(t *testing.T) {
	d := t.TempDir()
	sess := filepath.Join(d, ".pi-agent", "sessions", "x.jsonl")
	set := filepath.Join(d, ".pi-agent", "settings.json")
	_ = os.MkdirAll(filepath.Dir(sess), 0o755)
	_ = os.WriteFile(sess, []byte("{}"), 0o644)
	_ = os.WriteFile(set, []byte("{}"), 0o644)
	if err := WipeControls(d); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(sess); err != nil {
		t.Fatal("pi's session was wiped")
	}
	if _, err := os.Stat(set); err == nil {
		t.Fatal("pi's settings survived the wipe")
	}
}

// A failed turn forgets the nudge, waits, then the mail is due again; a
// good turn clears it.
func TestTurnFailRenudge(t *testing.T) {
	h, _ := testHive(t)
	_ = os.MkdirAll(filepath.Join(h.Root, ".wake"), 0o755)
	_ = os.WriteFile(h.SeenPath("jim", "nudged"), []byte(`["m1"]`), 0o644)
	TurnEnded(h, "jim", true)
	now := time.Now()
	if _, err := os.Stat(h.SeenPath("jim", "nudged")); err == nil {
		t.Fatal("the nudge marks stay after a failed turn")
	}
	if w := NudgeBackoff(h, "jim", now); w <= 20*time.Second || w > 30*time.Second {
		t.Fatal("first wait:", w)
	}
	if NudgeBackoff(h, "jim", now.Add(31*time.Second)) != 0 {
		t.Fatal("the wait ends")
	}
	TurnEnded(h, "jim", true)
	if w := NudgeBackoff(h, "jim", time.Now()); w <= 50*time.Second {
		t.Fatal("second wait doubles:", w)
	}
	TurnEnded(h, "jim", false)
	if NudgeBackoff(h, "jim", time.Now()) != 0 {
		t.Fatal("a good turn clears it")
	}
	if nudgeWait(20) != 10*time.Minute {
		t.Fatal("cap:", nudgeWait(20))
	}
}

// A restart forgets the nudge and waits a moment before announcing again.
func TestRestartRenudge(t *testing.T) {
	h, _ := testHive(t)
	_ = os.MkdirAll(filepath.Join(h.Root, ".wake"), 0o755)
	_ = os.WriteFile(h.SeenPath("jim", "nudged"), []byte(`["m1"]`), 0o644)
	Restarted(h, "jim")
	now := time.Now()
	if _, err := os.Stat(h.SeenPath("jim", "nudged")); err == nil {
		t.Fatal("the nudge marks stay after a restart")
	}
	if w := NudgeBackoff(h, "jim", now); w <= 0 || w > restartWait {
		t.Fatal("restart wait:", w)
	}
	if NudgeBackoff(h, "jim", now.Add(restartWait+time.Second)) != 0 {
		t.Fatal("the restart wait ends")
	}
	TurnEnded(h, "jim", true)
	if w := NudgeBackoff(h, "jim", time.Now()); w <= 20*time.Second {
		t.Fatal("a failure after a restart waits as the first failure:", w)
	}
}
