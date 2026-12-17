package policy

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"scranton-branch-herdr/internal/anon"
	"scranton-branch-herdr/internal/hive"
)

var mailTok = regexp.MustCompile(`«MAIL-[A-Z_]+_[0-9]+»`)

func TestMailDownPseudonymize(t *testing.T) {
	h, p := setup(t)
	for _, a := range []string{"conf2", "pub2"} {
		if err := h.EnsureAgent(hive.Role{Name: a, Kind: "claude", Cwd: t.TempDir()}); err != nil {
			t.Fatal(err)
		}
	}
	_ = SetClearance(h, p, "conf2", "confidential", "t")
	p.Levels[2].MailDown = MailPseudonymize
	if _, err := Save(h, p, "t"); err != nil {
		t.Fatal(err)
	}
	send := func(from, to, subj, body string) {
		h.Send(map[string]any{"to": to, "act": "inform", "subject": subj, "body": body}, from, nil)
	}
	last := func(a string) hive.Message { m := inbox(h, a); return m[len(m)-1] }

	// Down: tokens only, stable, in the subject too.
	send("conf", "pub", "about ana@corp.es", "write to ana@corp.es and bob@corp.es about Acme Corp; ana@corp.es again")
	got := last("pub")
	for _, v := range []string{"ana@corp.es", "bob@corp.es", "Acme"} {
		if strings.Contains(got.Body+got.Subject, v) {
			t.Fatalf("%s went down: %+v", v, got)
		}
	}
	toks := mailTok.FindAllString(got.Body, -1)
	if len(toks) < 4 || toks[0] != toks[3] || toks[0] == toks[1] || !strings.Contains(got.Subject, toks[0]) {
		t.Fatalf("tokens %q in %q / %q", toks, got.Subject, got.Body)
	}
	ana := toks[0]
	send("conf", "pub", "again", "ana@corp.es")
	if b := last("pub").Body; !strings.Contains(b, ana) {
		t.Fatalf("same value, another token: %q", b)
	}

	// Up: the low agent's reply gets the real values back for the cleared.
	send("pub", "conf", "re", "I wrote to "+ana+" today")
	if b := last("conf").Body; !strings.Contains(b, "I wrote to ana@corp.es today") {
		t.Fatalf("not restored upward: %q", b)
	}
	// Another cleared agent (a forward) too; a public one keeps the token.
	send("pub", "conf2", "fwd", ana)
	if b := last("conf2").Body; b != "ana@corp.es" {
		t.Fatalf("conf2: %q", b)
	}
	send("pub", "pub2", "side", ana)
	if b := last("pub2").Body; b != ana {
		t.Fatalf("pub2 got %q", b)
	}
	// The human's copy has the value.
	send("pub", "human", "fyi", ana)
	hb, _ := os.ReadDir(filepath.Join(h.HumanDir(), "inbox"))
	found := false
	for _, e := range hb {
		b, _ := os.ReadFile(filepath.Join(h.HumanDir(), "inbox", e.Name()))
		if strings.Contains(string(b), "ana@corp.es") {
			found = true
		}
	}
	if !found {
		t.Fatal("human copy not restored")
	}

	// A token labelled restricted is not put back for confidential.
	p.Levels[3].MailDown = MailPseudonymize
	_, _ = Save(h, p, "t")
	send("rest", "pub", "r", "carol@corp.es")
	carol := mailTok.FindString(last("pub").Body)
	send("pub", "conf", "r?", carol)
	if b := last("conf").Body; b != carol {
		t.Fatalf("restricted value reached confidential: %q", b)
	}
	send("pub", "rest", "r?", carol)
	if b := last("rest").Body; b != "carol@corp.es" {
		t.Fatalf("rest: %q", b)
	}
	// ana's token, later sent down from restricted too, is now restricted.
	send("rest", "pub", "a", "ana@corp.es")
	send("pub", "conf", "a?", ana)
	if b := last("conf").Body; b != ana {
		t.Fatalf("label not raised: %q", b)
	}

	// Audit: counts, never values; the map lives in the secrets folder.
	b, _ := os.ReadFile(filepath.Join(Dir(h), "audit.jsonl"))
	if !strings.Contains(string(b), `"mail-restore"`) || !strings.Contains(string(b), `"pseudonymized"`) {
		t.Fatalf("audit: %s", b)
	}
	if strings.Contains(string(b), "corp.es") {
		t.Fatal("a value in the audit")
	}
	if _, err := os.Stat(mailMapPath(h)); err != nil || !strings.HasPrefix(mailMapPath(h), SecretsDir(h)) {
		t.Fatal(mailMapPath(h), err)
	}
}

// An agent's gateway leaves the mail placeholders alone: it detects nothing
// in them and never restores them, even with a token of the same number.
func TestMailTokensPassTheGateway(t *testing.T) {
	h, p := setup(t)
	e, err := anon.NewEngine(p.AnonRules("restricted", nil))
	if err != nil {
		t.Fatal(err)
	}
	gw, _ := anon.NewSession(e, "")
	gtok, _ := gw.Anonymize("zed@other.org")
	if gtok != "«EMAIL_1»" {
		t.Fatal(gtok)
	}
	mt, _, err := Pseudonymize(h, p, "confidential", "ana@corp.es")
	if err != nil || mt[0] != "«MAIL-EMAIL_1»" {
		t.Fatal(mt, err)
	}
	out, r := gw.Anonymize("reply to " + mt[0])
	if out != "reply to «MAIL-EMAIL_1»" || r.Total() != 0 {
		t.Fatalf("gateway changed it: %q %+v", out, r)
	}
	if s := gw.Restore("ok, " + mt[0] + " and " + gtok); s != "ok, «MAIL-EMAIL_1» and zed@other.org" {
		t.Fatalf("gateway restored a mail token: %q", s)
	}
}

func TestHiddenMailDirs(t *testing.T) {
	h, _ := setup(t)
	has := func(ds []string, d string) bool {
		for _, x := range ds {
			if x == d {
				return true
			}
		}
		return false
	}
	pub := HiddenMailDirs(h, "pub")
	for _, d := range []string{filepath.Join(h.AgentDir("conf"), "inbox"), filepath.Join(h.AgentDir("rest"), "outbox"), filepath.Join(h.HumanDir(), "inbox")} {
		if !has(pub, d) {
			t.Errorf("pub can read %s", d)
		}
		if _, err := os.Stat(d); err != nil {
			t.Errorf("%s not made: %v", d, err)
		}
	}
	if has(pub, filepath.Join(h.AgentDir("pub"), "inbox")) {
		t.Error("its own inbox hidden")
	}
	rest := HiddenMailDirs(h, "rest")
	if len(rest) != 0 {
		t.Errorf("top zone: %q", rest)
	}
}
