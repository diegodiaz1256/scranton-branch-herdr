package policy

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"scranton-branch-herdr/internal/hive"
)

// PruneReport says what a retention pass removed.
type PruneReport struct{ AuditLines, Mail int }

// Prune applies the levels' retention: audit lines older than their level's
// audit_days (lines of no level: the longest set), and the filed mail of
// agents cleared at a level with mail_days. Nothing else is ever removed.
func Prune(h *hive.Hive, p *Policy, now time.Time) PruneReport {
	var rep PruneReport
	longest := 0
	for _, l := range p.Levels {
		if l.Retention.AuditDays == 0 {
			longest = -1 // some level keeps forever: lines of no level are kept
			break
		}
		longest = max(longest, l.Retention.AuditDays)
	}
	path := filepath.Join(Dir(h), "audit.jsonl")
	if b, err := os.ReadFile(path); err == nil {
		var keep []string
		for _, line := range strings.Split(strings.TrimRight(string(b), "\n"), "\n") {
			if line == "" {
				continue
			}
			var ev struct {
				TS        string `json:"ts"`
				Level     string `json:"level"`
				FromLevel string `json:"from_level"`
			}
			_ = json.Unmarshal([]byte(line), &ev)
			days := longest
			if lv := p.Level(strings.TrimSpace(ev.Level + ev.FromLevel)); lv != nil || ev.Level != "" || ev.FromLevel != "" {
				days = 0
				if lv = p.Level(firstNonEmpty(ev.Level, ev.FromLevel)); lv != nil {
					days = lv.Retention.AuditDays
				}
			}
			t, err := time.Parse(time.RFC3339Nano, ev.TS)
			if days > 0 && err == nil && now.Sub(t) > time.Duration(days)*24*time.Hour {
				rep.AuditLines++
				continue
			}
			keep = append(keep, line)
		}
		if rep.AuditLines > 0 {
			_ = writeFile(path, []byte(strings.Join(keep, "\n")+"\n"), 0o600)
		}
	}
	for _, a := range h.Members() {
		l := p.Level(ClearanceOf(h, p, a))
		if l == nil || l.Retention.MailDays <= 0 {
			continue
		}
		cut := now.Add(-time.Duration(l.Retention.MailDays) * 24 * time.Hour)
		for _, d := range []string{filepath.Join(h.AgentDir(a), "inbox", ".done"), filepath.Join(h.AgentDir(a), "outbox", ".sent")} {
			ents, _ := os.ReadDir(d)
			for _, e := range ents {
				if e.IsDir() || e.Type()&os.ModeSymlink != 0 {
					continue
				}
				if info, err := e.Info(); err == nil && info.ModTime().Before(cut) && os.Remove(filepath.Join(d, e.Name())) == nil {
					rep.Mail++
				}
			}
		}
	}
	if rep.AuditLines+rep.Mail > 0 {
		Audit(h, map[string]any{"kind": "prune", "audit_lines": rep.AuditLines, "mail": rep.Mail})
	}
	return rep
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
