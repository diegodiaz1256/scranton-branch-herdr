package cost

// Which account each provider is logged in as, so a usage limit (and the
// usage windows) of one account is not kept after the human switches to
// another (`/login` in Claude Code, `codex login`). No secret is read:
//
//   - claude: oauthAccount.accountUuid in $CLAUDE_CONFIG_DIR/.claude.json,
//     else ~/.claude.json (the config every agent shares: sb gives agents no
//     CLAUDE_CONFIG_DIR of their own). Only its hash is kept; .credentials
//     .json is never opened. An identity: a change is certain.
//   - codex: the identity of $CODEX_HOME/auth.json, else ~/.codex/auth.json
//     (inode, size, modification time; the agents' own auth.json links to
//     it). Its contents are never read. A token refresh rewrites it too, so
//     a change is only a hint: the limits are re-checked from the panes.
//   - gemini: the identity of ~/.gemini/google_accounts.json (written on
//     login, not on a token refresh).
//
// hive/.cost/accounts.json keeps the last fingerprint per provider and when
// it last changed: usage windows seen before that are dropped.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"syscall"
	"time"

	"scranton-branch-herdr/internal/hive"
)

// accountProviders are the providers with a fingerprint.
var accountProviders = []string{"claude", "codex", "gemini"}

// AccountPath is the file a provider's fingerprint comes from ("" when it
// has none). A variable so tests never look at the real ones.
var AccountPath = DefaultAccountPath

// DefaultAccountPath is AccountPath outside tests.
func DefaultAccountPath(provider string) string {
	home, _ := os.UserHomeDir()
	switch provider {
	case "claude":
		if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
			return filepath.Join(d, ".claude.json")
		}
		return filepath.Join(home, ".claude.json")
	case "codex":
		if d := os.Getenv("CODEX_HOME"); d != "" {
			return filepath.Join(d, "auth.json") // the agent's links to the human's
		}
		return filepath.Join(home, ".codex", "auth.json")
	case "gemini":
		if d := os.Getenv("GEMINI_CLI_HOME"); d != "" {
			home = d
		}
		return filepath.Join(home, ".gemini", "google_accounts.json")
	}
	return ""
}

// AccountCertain: a fingerprint change of this provider is a real account
// change (an identity), not maybe a token refresh.
func AccountCertain(provider string) bool { return provider == "claude" }

// ProviderOf is the provider of an agent (its herdr kind) when it has an
// account fingerprint; "" otherwise.
func ProviderOf(h *hive.Hive, name string) string {
	r, err := h.Role(name)
	if err != nil {
		return ""
	}
	for _, p := range accountProviders {
		if r.Kind == p {
			return p
		}
	}
	return ""
}

func shortHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:8])
}

// statKey is a file's identity (no contents): inode, size, mtime.
func statKey(path string) string {
	st, err := os.Stat(path)
	if err != nil || !st.Mode().IsRegular() {
		return ""
	}
	var ino uint64
	if sys, ok := st.Sys().(*syscall.Stat_t); ok {
		ino = uint64(sys.Ino)
	}
	return fmt.Sprintf("%d:%d:%d", ino, st.Size(), st.ModTime().UnixNano())
}

// claudeAccount is the hashed oauthAccount.accountUuid of a .claude.json.
func claudeAccount(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var c struct {
		OAuth *struct {
			UUID string `json:"accountUuid"`
		} `json:"oauthAccount"`
	}
	if json.Unmarshal(b, &c) != nil || c.OAuth == nil || c.OAuth.UUID == "" {
		return "" // logged out, or an API key
	}
	return shortHash("claude:" + c.OAuth.UUID)
}

var (
	acctMu   sync.Mutex
	acctMemo = map[string][2]string{} // path: {stat key, fingerprint}
)

// currentAccount is a provider's fingerprint now ("" unknown) and the stat
// key of its file. The .claude.json is parsed again only when it changed.
func currentAccount(provider string) (fp, key string) {
	path := AccountPath(provider)
	if path == "" {
		return "", ""
	}
	key = statKey(path)
	if key == "" {
		return "", ""
	}
	if provider != "claude" {
		return shortHash(provider + ":" + key), key
	}
	acctMu.Lock()
	m, ok := acctMemo[path]
	acctMu.Unlock()
	if ok && m[0] == key {
		return m[1], key
	}
	fp = claudeAccount(path)
	acctMu.Lock()
	acctMemo[path] = [2]string{key, fp}
	acctMu.Unlock()
	return fp, key
}

// CurrentAccount is a provider's fingerprint now; "" when unknown.
func CurrentAccount(provider string) string {
	fp, _ := currentAccount(provider)
	return fp
}

// accountRec is what accounts.json keeps per provider.
type accountRec struct {
	FP      string    `json:"fp"`
	Changed time.Time `json:"changed,omitzero"` // its last change (or a manual clear)
}

func accountsPath(h *hive.Hive) string { return filepath.Join(stateDir(h), "accounts.json") }

func loadAccounts(h *hive.Hive) map[string]accountRec {
	out := map[string]accountRec{}
	if b, err := os.ReadFile(accountsPath(h)); err == nil {
		_ = json.Unmarshal(b, &out)
	}
	return out
}

func saveAccounts(h *hive.Hive, m map[string]accountRec) {
	if os.MkdirAll(stateDir(h), 0o755) == nil {
		_ = hive.WriteJSONAtomic(accountsPath(h), m)
	}
}

// AccountCheckEvery: CheckAccounts looks again at most this often per
// office and process. A variable for tests.
var AccountCheckEvery = 5 * time.Second

var (
	checkMu   sync.Mutex
	lastCheck = map[string]time.Time{}
)

// ProviderTitle is how a toast names a provider.
func ProviderTitle(p string) string {
	switch p {
	case "claude":
		return "Claude"
	case "codex":
		return "Codex"
	case "gemini":
		return "Gemini"
	}
	return p
}

// CheckAccounts compares each provider's account with the one recorded for
// the office. On a change it lifts the limits of that provider's agents
// (they belonged to the other account) and drops its usage windows until
// new ones are seen; it returns the providers that changed, so the caller
// can run a router pass for the mail that waited. A limit marked under
// another account than the current one is lifted too. Cheap: a few stats,
// at most every AccountCheckEvery.
func CheckAccounts(h *hive.Hive, now time.Time) []string {
	checkMu.Lock()
	if t, ok := lastCheck[h.Root]; ok && AccountCheckEvery > 0 && now.Sub(t) >= 0 && now.Sub(t) < AccountCheckEvery {
		checkMu.Unlock()
		return nil
	}
	lastCheck[h.Root] = now
	checkMu.Unlock()

	members := map[string][]string{}
	for _, n := range h.Members() {
		if p := ProviderOf(h, n); p != "" {
			members[p] = append(members[p], n)
		}
	}
	var changed []string
	unlock := h.Lock("accounts")
	recs := loadAccounts(h)
	dirty := false
	type clearing struct {
		p     string
		names []string
	}
	var todo []clearing
	for _, p := range accountProviders {
		cur := CurrentAccount(p)
		if cur == "" {
			continue // logged out or unknown: no signal
		}
		rec := recs[p]
		moved := rec.FP != "" && rec.FP != cur
		if rec.FP != cur {
			rec.FP = cur
			if moved {
				rec.Changed = now
				changed = append(changed, p)
			}
			recs[p], dirty = rec, true
		}
		var names []string
		for _, n := range members[p] {
			if l := LoadState(h, n).Limited; l != nil && l.Account != cur && (moved || l.Account != "") {
				names = append(names, n)
			}
		}
		if moved || len(names) > 0 {
			todo = append(todo, clearing{p, names})
		}
	}
	if dirty {
		saveAccounts(h, recs)
	}
	unlock()
	for _, c := range todo {
		for _, n := range c.names {
			ClearLimit(h, n, "account changed", AccountCertain(c.p), now)
		}
		if slices.Contains(changed, c.p) {
			h.Log(map[string]any{"kind": "account-changed", "provider": c.p, "cleared": len(c.names)})
			if len(c.names) > 0 {
				if AccountCertain(c.p) {
					notify(ProviderTitle(c.p)+" account changed: limits cleared", "Office nudges to its agents resume.")
				} else {
					notify(ProviderTitle(c.p)+" login changed: limits cleared", "Agents still showing a limit notice are paused again.")
				}
			}
		}
	}
	return changed
}

// ForgetWindows drops a provider's usage windows seen before now (a manual
// "I switched account"): they show "—" until new ones are seen.
func ForgetWindows(h *hive.Hive, provider string, now time.Time) {
	defer h.Lock("accounts")()
	recs := loadAccounts(h)
	rec := recs[provider]
	rec.Changed = now
	recs[provider] = rec
	saveAccounts(h, recs)
}

// windowsStale: r was seen under another account than the current one.
func windowsStale(r *RateLimits, recs map[string]accountRec) bool {
	if r == nil {
		return false
	}
	rec := recs[r.Provider]
	if !rec.Changed.IsZero() && r.At.Before(rec.Changed) {
		return true
	}
	if r.Account != "" {
		if cur := CurrentAccount(r.Provider); cur != "" && cur != r.Account {
			return true
		}
	}
	return false
}

// staleWindows is r without its windows: shown as "—" until new data.
func staleWindows(r *RateLimits) RateLimits {
	return RateLimits{Provider: r.Provider, At: r.At, Agent: r.Agent, Stale: true}
}

// ClearLimit lifts an agent's limit (logged as limit-cleared with reason).
// dismiss: the notice it came from, if still on the agent's screen, is not
// taken as a new limit (the human said the limit is over, or the account
// changed); without it, a notice still there marks the agent again.
func ClearLimit(h *hive.Hive, name, reason string, dismiss bool, now time.Time) bool {
	cleared := false
	Update(h, name, func(s *State) {
		if s.Limited == nil {
			return
		}
		if dismiss {
			until := s.Limited.Until
			if m := now.Add(time.Hour); until.Before(m) {
				until = m
			}
			s.Dismissed = &Dismissed{Text: s.Limited.Text, Reset: s.Limited.Until, Guessed: s.Limited.Guessed, Until: until}
		}
		s.Limited, cleared = nil, true
	})
	if cleared {
		h.Log(map[string]any{"kind": "limit-cleared", "agent": name, "reason": reason})
	}
	return cleared
}

// Dismissed is a limit notice the human (or an account change) cleared:
// while it stays on the agent's screen it does not mark it limited again.
type Dismissed struct {
	Text    string    `json:"text"`
	Reset   time.Time `json:"reset"`
	Guessed bool      `json:"guessed,omitempty"`
	Until   time.Time `json:"until"` // forgotten after this
}

// DismissedHit: hit is the notice that was cleared.
func (s State) DismissedHit(hit *Hit, now time.Time) bool {
	d := s.Dismissed
	if d == nil || hit == nil || !now.Before(d.Until) || hive.Clean(hit.Text, 160) != d.Text {
		return false
	}
	if hit.Reset.IsZero() {
		return d.Guessed
	}
	diff := hit.Reset.Sub(d.Reset)
	return !d.Guessed && diff < time.Minute && diff > -time.Minute
}
