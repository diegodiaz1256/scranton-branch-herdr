package policy

// mail_down: pseudonymize. A message going down a level gets its sensitive
// values swapped for placeholders kept in one office-wide map (the secrets
// folder, like the gateway's): «MAIL-EMAIL_1». The same value always gets
// the same placeholder, and each one is labelled with the highest zone it
// came down from. When mail reaches an agent cleared for that zone (an
// answer that quotes it, a forward), the office puts the value back; for
// anyone else it stays a placeholder. The namespace keeps them apart from
// the gateway's own «EMAIL_1»: an agent's gateway neither confuses them with
// its tokens nor restores them, so its model sees them as they are.

import (
	"os"
	"path/filepath"
	"strings"

	"scranton-branch-herdr/internal/anon"
	"scranton-branch-herdr/internal/hive"
)

// MailTokenNS is the namespace of the mail placeholders.
const MailTokenNS = "MAIL"

const mailTokenMark = "«" + MailTokenNS + "-"

func mailMapPath(h *hive.Hive) string { return filepath.Join(Dir(h), "mailmap.json") }

// pseudoRules are level's gateway rules as they are: what it pseudonymizes
// becomes a mail placeholder, what it masks or generalizes stays so.
func pseudoRules(h *hive.Hive, p *Policy, level string) anon.Rules {
	return p.AnonRules(level, secrets(h))
}

// withMailMap runs fn on the office's mail map, under its lock (several
// senders' processes write it).
func withMailMap(h *hive.Hive, rules anon.Rules, fn func(*anon.Session) error) error {
	e, err := anon.NewEngine(rules)
	if err != nil {
		return err
	}
	defer h.Lock("policy-mailmap")()
	s, err := anon.NewSessionNS(e, mailMapPath(h), MailTokenNS)
	if err != nil {
		return err
	}
	if err := fn(s); err != nil {
		return err
	}
	return s.Save()
}

// Pseudonymize swaps the sensitive values of a message going down from
// level for mail placeholders, labelled level (the highest wins).
func Pseudonymize(h *hive.Hive, p *Policy, level string, texts ...string) ([]string, anon.Result, error) {
	out := make([]string, len(texts))
	var res anon.Result
	keep := func(old, cur string) string {
		if p.Rank(old) >= p.Rank(cur) {
			return old
		}
		return cur
	}
	err := withMailMap(h, pseudoRules(h, p, level), func(s *anon.Session) error {
		for i, t := range texts {
			o, r := s.AnonymizeLabeled(t, level, keep)
			out[i] = o
			res.Merge(r)
		}
		return nil
	})
	return out, res, err
}

// RestoreMail puts back the mail placeholders a recipient cleared at level
// may read (level "": all of them, for the human). How many.
func RestoreMail(h *hive.Hive, p *Policy, level string, m hive.Message) (hive.Message, int) {
	if !strings.Contains(m.Subject, mailTokenMark) && !strings.Contains(m.Body, mailTokenMark) {
		return m, 0
	}
	rank := p.Rank(level)
	ok := func(label string) bool {
		if level == "" {
			return true
		}
		lr := p.Rank(label)
		return lr >= 0 && rank >= lr
	}
	n := 0
	_ = withMailMap(h, anon.Rules{}, func(s *anon.Session) error {
		var a, b int
		m.Subject, a = s.RestoreWhere(m.Subject, ok)
		m.Body, b = s.RestoreWhere(m.Body, ok)
		n = a + b
		return nil
	})
	return m, n
}

// restoreFor is RestoreMail for one delivery, audited (counts only).
func restoreFor(h *hive.Hive, p *Policy, m hive.Message, to string) hive.Message {
	lv := ""
	if to != "human" {
		lv = ClearanceOf(h, p, to)
	}
	out, n := RestoreMail(h, p, lv, m)
	if n > 0 {
		Audit(h, map[string]any{"kind": "mail-restore", "id": m.ID, "from": m.From, "to": to, "to_level": lv, "restored": n})
	}
	return out
}

// forHuman is hive.MailForHuman: the human is cleared for everything.
func forHuman(h *hive.Hive, m hive.Message) hive.Message {
	p, err := Load(h)
	if err != nil || p == nil {
		return m
	}
	return restoreFor(h, p, m, "human")
}

// HiddenMailDirs are the mail folders agent must not read: the inbox and
// outbox of every agent cleared above it, and the human's unless it is
// cleared for the top zone. Mail there holds values (and placeholders put
// back) of a higher zone. The folders are made if missing, so that hiding
// them now covers what is written there later.
func HiddenMailDirs(h *hive.Hive, agent string) []string {
	p, err := Load(h)
	if err != nil || p == nil {
		return nil
	}
	lv := ClearanceOf(h, p, agent)
	var out []string
	add := func(base string) {
		for _, d := range []string{"inbox", "outbox"} {
			dir := filepath.Join(base, d)
			_ = os.MkdirAll(dir, 0o700)
			out = append(out, dir)
		}
	}
	for _, m := range h.Members() {
		if m != agent && p.Above(ClearanceOf(h, p, m), lv) {
			add(h.AgentDir(m))
		}
	}
	if p.Rank(lv) < len(p.Levels)-1 {
		add(h.HumanDir())
	}
	return out
}
