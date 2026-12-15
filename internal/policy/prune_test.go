package policy

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPruneRetention(t *testing.T) {
	h, p := setup(t)
	p.Levels[2].Retention.MailDays = 30
	p.Levels[3].Retention.AuditDays = 10
	if _, err := Save(h, p, "t"); err != nil {
		t.Fatal(err)
	}
	p, _ = Load(h)
	done := filepath.Join(h.AgentDir("conf"), "inbox", ".done")
	_ = os.MkdirAll(done, 0o755)
	old, fresh := filepath.Join(done, "old.json"), filepath.Join(done, "new.json")
	_ = os.WriteFile(old, []byte("{}"), 0o644)
	_ = os.WriteFile(fresh, []byte("{}"), 0o644)
	past := time.Now().Add(-40 * 24 * time.Hour)
	_ = os.Chtimes(old, past, past)
	// an old restricted audit line, and an old level-less one (kept: other levels keep forever)
	f, _ := os.OpenFile(filepath.Join(Dir(h), "audit.jsonl"), os.O_APPEND|os.O_WRONLY, 0o600)
	f.WriteString(`{"ts":"2020-01-01T00:00:00Z","kind":"mail-down","from_level":"restricted"}` + "\n")
	f.WriteString(`{"ts":"2020-01-01T00:00:00Z","kind":"x"}` + "\n")
	f.Close()
	rep := Prune(h, p, time.Now())
	if rep.Mail != 1 || rep.AuditLines != 1 {
		t.Fatalf("%+v", rep)
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Fatal("fresh mail removed")
	}
}
