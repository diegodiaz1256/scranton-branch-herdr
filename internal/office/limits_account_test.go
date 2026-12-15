package office

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"scranton-branch-herdr/internal/cost"
	"scranton-branch-herdr/internal/hive"
)

// No test looks at the real ~/.claude.json, ~/.codex or ~/.gemini.
func init() {
	cost.AccountPath = func(string) string { return "" }
}

func fakeAccountFiles(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	old, oldEvery := cost.AccountPath, cost.AccountCheckEvery
	cost.AccountPath = func(p string) string { return filepath.Join(dir, p+".json") }
	cost.AccountCheckEvery = 0
	t.Cleanup(func() { cost.AccountPath, cost.AccountCheckEvery = old, oldEvery })
	return dir
}

func touchAccount(t *testing.T, path, body string, at time.Time) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(path, at, at)
}

func accountHive(t *testing.T, kind string) *hive.Hive {
	t.Helper()
	h, err := hive.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	_ = h.EnsureAgent(hive.Role{Name: "god", Kind: "claude", Cwd: "/tmp"})
	_ = h.EnsureAgent(hive.Role{Name: "jim", Kind: kind, Cwd: "/tmp"})
	cost.Notify = nil
	return h
}

// Claude: jim is held for the old account's limit; the human logs in with
// another account. The next pass lifts the limit, ignores the old notice
// still on jim's screen and delivers the mail; the sidebar and the cost
// view stop showing "limited".
func TestClaudeAccountSwitchReleasesHeldMail(t *testing.T) {
	h := accountHive(t, "claude")
	dir := fakeAccountFiles(t)
	cfg := filepath.Join(dir, "claude.json")
	now := time.Now()
	touchAccount(t, cfg, `{"oauthAccount":{"accountUuid":"aaaa"}}`, now.Add(-time.Hour))
	screen := "  ⎿  You've hit your session limit · try again in 3 hours\n\n> \n"
	stubPane(t, &screen)
	c, f := startFake(t, map[string]string{"god": "idle", "jim": "idle"})
	h.Send(map[string]any{"to": "jim", "act": "request", "subject": "fix the build"}, "god", nil)
	RouteAndWake(c, h)
	if f.count("jim") != 0 || !cost.LoadState(h, "jim").LimitedAt(time.Now()) {
		t.Fatal("not held for the limit")
	}
	// Same account: still held.
	RouteAndWake(c, h)
	if f.count("jim") != 0 {
		t.Fatal("delivered while limited")
	}
	touchAccount(t, cfg, `{"oauthAccount":{"accountUuid":"bbbb"}}`, now)
	RouteAndWake(c, h)
	if f.count("jim") != 1 {
		t.Fatalf("held after the account switch: %v", f.prompts["jim"])
	}
	if cost.LoadState(h, "jim").Limited != nil {
		t.Fatal("still limited")
	}
	if tok := SidebarTokens(h, "jim", time.Now()); tok["sb_limit"] != nil {
		t.Fatalf("sidebar %v", tok)
	}
	if mc := ManageCost(h, time.Now())["jim"]; mc.State != "" || strings.Contains(mc.Cell, "limited") {
		t.Fatalf("cost view %+v", mc)
	}
}

// Codex: a token refresh rewrites auth.json too. The limit is lifted, but
// the notice still on jim's screen marks him again in the same pass:
// nothing is delivered.
func TestCodexAuthChangeRechecksPane(t *testing.T) {
	h := accountHive(t, "codex")
	dir := fakeAccountFiles(t)
	auth := filepath.Join(dir, "codex.json")
	now := time.Now()
	touchAccount(t, auth, "x", now.Add(-time.Hour))
	screen := "■ You've hit your usage limit. Upgrade to Pro or try again in 2 hours 5 minutes.\n> \n"
	stubPane(t, &screen)
	c, f := startFake(t, map[string]string{"god": "idle", "jim": "idle"})
	h.Send(map[string]any{"to": "jim", "act": "request", "subject": "fix the build"}, "god", nil)
	RouteAndWake(c, h)
	if f.count("jim") != 0 || cost.LoadState(h, "jim").Limited == nil {
		t.Fatal("not held")
	}
	touchAccount(t, auth, "y", now) // a refresh, or a login
	RouteAndWake(c, h)
	if f.count("jim") != 0 {
		t.Fatalf("delivered while the notice is on screen: %v", f.prompts["jim"])
	}
	s := cost.LoadState(h, "jim")
	if !s.LimitedAt(time.Now()) || s.Limited.Source != "pane" || s.Dismissed != nil {
		t.Fatalf("not marked again: %+v %+v", s.Limited, s.Dismissed)
	}
	log, _ := os.ReadFile(filepath.Join(h.Root, "log.jsonl"))
	if !strings.Contains(string(log), `"reason":"account changed"`) {
		t.Fatalf("no limit-cleared in the log: %s", log)
	}
}

// sb limits clear (and the dashboard's L, the limits-clear action): the
// human says the limit is over. The notice still on screen does not count
// again, the windows are forgotten, the mail goes out.
func TestManualLimitsClear(t *testing.T) {
	h := accountHive(t, "claude")
	fakeAccountFiles(t)
	screen := "  ⎿  You've hit your session limit · try again in 3 hours\n\n> \n"
	stubPane(t, &screen)
	c, f := startFake(t, map[string]string{"god": "idle", "jim": "idle"})
	h.Send(map[string]any{"to": "jim", "act": "request", "subject": "fix the build"}, "god", nil)
	now := time.Now()
	_ = cost.SaveRateLimits(h, &cost.RateLimits{Provider: "claude", At: now.Add(-time.Minute), FiveHour: &cost.Window{Pct: 100}})
	RouteAndWake(c, h)
	if f.count("jim") != 0 {
		t.Fatal("not held")
	}
	if got := LimitedBy(h, "claude"); strings.Join(got, ",") != "jim" {
		t.Fatalf("limited %v", got)
	}
	if n := ClearLimits(c, h, LimitedBy(h, ""), []string{"claude"}, time.Now()); n != 1 {
		t.Fatalf("cleared %d", n)
	}
	if f.count("jim") != 1 {
		t.Fatalf("not delivered after the clear: %v", f.prompts["jim"])
	}
	if all := cost.AllRateLimits(h, nil); len(all) != 1 || !all[0].Stale {
		t.Fatalf("windows %+v", all)
	}
	log, _ := os.ReadFile(filepath.Join(h.Root, "log.jsonl"))
	if !strings.Contains(string(log), `"reason":"manual"`) {
		t.Fatalf("log %s", log)
	}
}
