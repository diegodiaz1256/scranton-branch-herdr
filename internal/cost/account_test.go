package cost

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// No test looks at the real ~/.claude.json, ~/.codex or ~/.gemini: every
// provider has no account file unless a test gives it one.
func init() {
	AccountPath = func(string) string { return "" }
}

// fakeAccounts points the providers' account files into a temp dir.
func fakeAccounts(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	old, oldEvery := AccountPath, AccountCheckEvery
	AccountPath = func(p string) string { return filepath.Join(dir, p+".json") }
	AccountCheckEvery = 0
	t.Cleanup(func() { AccountPath, AccountCheckEvery = old, oldEvery })
	return dir
}

// writeAccount writes a file and moves its mtime, so its identity changes
// even when the size does not.
func writeAccount(t *testing.T, path, body string, at time.Time) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(path, at, at)
}

func claudeJSON(uuid string) string {
	return `{"numStartups":3,"oauthAccount":{"accountUuid":"` + uuid + `","emailAddress":"x@example.com"},"projects":{}}`
}

// The default paths honour CLAUDE_CONFIG_DIR, CODEX_HOME and the home dir
// (a temp HOME here); only the account uuid's hash is the fingerprint.
func TestDefaultAccountPathAndClaudeFingerprint(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CODEX_HOME", "")
	t.Setenv("GEMINI_CLI_HOME", "")
	if p := DefaultAccountPath("claude"); p != filepath.Join(home, ".claude.json") {
		t.Fatalf("claude path %s", p)
	}
	if p := DefaultAccountPath("codex"); p != filepath.Join(home, ".codex", "auth.json") {
		t.Fatalf("codex path %s", p)
	}
	cfg := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", cfg)
	t.Setenv("CODEX_HOME", filepath.Join(cfg, "cx"))
	if p := DefaultAccountPath("claude"); p != filepath.Join(cfg, ".claude.json") {
		t.Fatalf("claude path with CLAUDE_CONFIG_DIR %s", p)
	}
	if p := DefaultAccountPath("codex"); p != filepath.Join(cfg, "cx", "auth.json") {
		t.Fatalf("codex path with CODEX_HOME %s", p)
	}
	old := AccountPath
	AccountPath = DefaultAccountPath
	t.Cleanup(func() { AccountPath = old })
	if CurrentAccount("claude") != "" {
		t.Fatal("fingerprint without a file")
	}
	now := time.Now()
	writeAccount(t, filepath.Join(cfg, ".claude.json"), claudeJSON("uuid-a"), now)
	a := CurrentAccount("claude")
	if a == "" || strings.Contains(a, "uuid-a") {
		t.Fatalf("fingerprint %q", a)
	}
	writeAccount(t, filepath.Join(cfg, ".claude.json"), `{"numStartups":4,"oauthAccount":{"accountUuid":"uuid-a"}}`, now.Add(time.Second))
	if CurrentAccount("claude") != a {
		t.Fatal("same account, another fingerprint")
	}
	writeAccount(t, filepath.Join(cfg, ".claude.json"), claudeJSON("uuid-b"), now.Add(2*time.Second))
	if b := CurrentAccount("claude"); b == "" || b == a {
		t.Fatalf("another account, fingerprint %q", b)
	}
	writeAccount(t, filepath.Join(cfg, ".claude.json"), `{"primaryApiKey":"x"}`, now.Add(3*time.Second))
	if CurrentAccount("claude") != "" {
		t.Fatal("no oauth account, still a fingerprint")
	}
}

// Same account: the limit and the windows stay. Another account: the
// limit is lifted (logged, a toast, its notice dismissed) and the windows
// come back stale until new ones are saved.
func TestAccountChangeClearsLimitAndWindows(t *testing.T) {
	h, _ := fixture(t)
	dir := fakeAccounts(t)
	var toasts []string
	Notify = func(a, b string) { toasts = append(toasts, a) }
	cfg := filepath.Join(dir, "claude.json")
	now := time.Now()
	writeAccount(t, cfg, claudeJSON("uuid-a"), now.Add(-time.Hour))
	if ch := CheckAccounts(h, now); len(ch) != 0 {
		t.Fatalf("first sight is not a change: %v", ch)
	}
	SetLimited(h, "jim", &Hit{Kind: KindUsage, Reset: now.Add(3 * time.Hour), Text: "You've hit your session limit · resets 3pm"}, "pane", now)
	if a := LoadState(h, "jim").Limited.Account; a == "" || a != CurrentAccount("claude") {
		t.Fatalf("limit account %q", a)
	}
	rl := &RateLimits{Provider: "claude", At: now, FiveHour: &Window{Pct: 100, ResetsAt: now.Add(3 * time.Hour)}}
	if err := SaveRateLimits(h, rl); err != nil {
		t.Fatal(err)
	}
	// Claude rewrites .claude.json all the time: same account, nothing moves.
	writeAccount(t, cfg, claudeJSON("uuid-a")+" ", now.Add(time.Minute))
	if ch := CheckAccounts(h, now.Add(time.Minute)); len(ch) != 0 {
		t.Fatalf("same account changed: %v", ch)
	}
	if !LoadState(h, "jim").LimitedAt(now) {
		t.Fatal("same account lifted the limit")
	}
	if all := AllRateLimits(h, nil); len(all) != 1 || all[0].Stale || all[0].FiveHour == nil {
		t.Fatalf("same account windows %+v", all)
	}
	// /login with another account.
	at := now.Add(2 * time.Minute)
	writeAccount(t, cfg, claudeJSON("uuid-b"), at)
	if ch := CheckAccounts(h, at); strings.Join(ch, ",") != "claude" {
		t.Fatalf("changed %v", ch)
	}
	s := LoadState(h, "jim")
	if s.Limited != nil || s.Dismissed == nil {
		t.Fatalf("limit kept: %+v %+v", s.Limited, s.Dismissed)
	}
	if !s.DismissedHit(&Hit{Kind: KindUsage, Reset: now.Add(3 * time.Hour), Text: "You've hit your session limit · resets 3pm"}, at) {
		t.Fatal("the old notice is not dismissed")
	}
	if s.DismissedHit(&Hit{Kind: KindUsage, Reset: now.Add(5 * time.Hour), Text: "You've hit your session limit · resets 5pm"}, at) {
		t.Fatal("a new notice is dismissed")
	}
	if len(toasts) != 2 || toasts[1] != "Claude account changed: limits cleared" {
		t.Fatalf("toasts %v", toasts)
	}
	log, _ := os.ReadFile(filepath.Join(h.Root, "log.jsonl"))
	if !strings.Contains(string(log), `"kind":"limit-cleared"`) || !strings.Contains(string(log), `"reason":"account changed"`) {
		t.Fatalf("log %s", log)
	}
	if all := AllRateLimits(h, nil); len(all) != 1 || !all[0].Stale || !all[0].Empty() {
		t.Fatalf("old account windows shown: %+v", all)
	}
	// Once seen again (the new account), no change and fresh windows.
	if ch := CheckAccounts(h, at.Add(time.Minute)); len(ch) != 0 {
		t.Fatalf("changed twice: %v", ch)
	}
	rl2 := &RateLimits{Provider: "claude", At: at.Add(time.Minute), FiveHour: &Window{Pct: 3}}
	_ = SaveRateLimits(h, rl2)
	if all := AllRateLimits(h, nil); len(all) != 1 || all[0].Stale || all[0].FiveHour.Pct != 3 {
		t.Fatalf("new account windows %+v", all)
	}
}

// A limit marked under another account than the current one (seen before
// this office recorded the switch) is lifted too.
func TestLimitOfOtherAccountLifted(t *testing.T) {
	h, _ := fixture(t)
	dir := fakeAccounts(t)
	now := time.Now()
	writeAccount(t, filepath.Join(dir, "claude.json"), claudeJSON("uuid-b"), now)
	SetLimited(h, "jim", &Hit{Kind: KindUsage, Reset: now.Add(time.Hour), Text: "limit"}, "pane", now)
	Update(h, "jim", func(s *State) { s.Limited.Account = "someone-else" })
	CheckAccounts(h, now)
	if LoadState(h, "jim").Limited != nil {
		t.Fatal("other account's limit kept")
	}
}

// A manual "forget the windows" hides the ones seen before it.
func TestForgetWindows(t *testing.T) {
	h, _ := fixture(t)
	fakeAccounts(t)
	now := time.Now()
	_ = SaveRateLimits(h, &RateLimits{Provider: "claude", At: now.Add(-time.Minute), Week: &Window{Pct: 80}})
	ForgetWindows(h, "claude", now)
	if all := AllRateLimits(h, nil); len(all) != 1 || !all[0].Stale {
		t.Fatalf("windows %+v", all)
	}
}
