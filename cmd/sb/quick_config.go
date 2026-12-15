package main

// The quick menu's user config (quick.json, beside sb's other per-user
// files in hive.StateBase()) and its usage counts (quick-usage.json): the
// human's, not an office's. The config hides, pins and renames items by
// id and adds custom ones; a broken file is reported in the menu, never
// fatal.

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"scranton-branch-herdr/internal/hive"
)

// quickCustom is one item the human added. Exactly one of Prompt, Shell,
// View and Action says what it does.
type quickCustom struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Section string `json:"section,omitempty"` // default "Custom"
	Key     string `json:"key,omitempty"`     // a hint shown at the right
	// Prompt is typed into an agent's session as a chat turn (To, else the
	// focused agent, else god). {agent} {office} {selection} {cwd}.
	Prompt string `json:"prompt,omitempty"`
	To     string `json:"to,omitempty"`
	// Shell runs in a new herdr pane beside the focused one, in the focused
	// agent's folder. Placeholders become "$SB_AGENT", "$SB_OFFICE",
	// "$SB_SELECTION", "$SB_CWD": the values travel in the environment and
	// are never part of the command line.
	Shell string `json:"shell,omitempty"`
	// View opens a dashboard view (tasks, cost, ...) in the manage popup;
	// with "{agent}" in Filter it is narrowed to the focused agent.
	View   string `json:"view,omitempty"`
	Filter string `json:"filter,omitempty"`
	// Action runs a plugin action (sb action <id>).
	Action string `json:"action,omitempty"`
}

// quickConfig is quick.json.
type quickConfig struct {
	Pin    []string          `json:"pin,omitempty"`    // ids, in this order, first
	Hide   []string          `json:"hide,omitempty"`   // ids; "agent.*" hides a prefix
	Rename map[string]string `json:"rename,omitempty"` // id -> title ({agent} allowed)
	Recent *int              `json:"recent,omitempty"` // most-used items on top (default 5, 0 none)
	Custom []quickCustom     `json:"custom,omitempty"`
}

func quickConfigPath() string { return filepath.Join(hive.StateBase(), "quick.json") }
func quickUsagePath() string  { return filepath.Join(hive.StateBase(), "quick-usage.json") }

var quickIDRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,47}$`)

// quickExample is what sb quick edit writes when there is no file yet.
const quickExample = `{
  "pin": ["agent.model", "agent.message"],
  "hide": [],
  "rename": {"agent.restart": "Reboot {agent} (resumed)"},
  "recent": 5,
  "custom": [
    {"id": "review", "title": "Ask {agent} to review the selection",
     "prompt": "Review this and say what is wrong with it:\n\n{selection}"},
    {"id": "tests", "title": "Run the tests in its folder", "shell": "go test ./... 2>&1 | tail -n 40"},
    {"id": "my-tasks", "title": "Its tasks", "view": "tasks", "filter": "{agent}"},
    {"id": "update", "title": "Apply the sb update", "action": "apply-update"}
  ]
}
`

// loadQuickConfig reads quick.json. A missing file is an empty config; a
// file that does not parse is ignored whole; a bad item is left out. The
// problems come back to be shown.
func loadQuickConfig() (quickConfig, []string) {
	var cfg quickConfig
	b, err := os.ReadFile(quickConfigPath())
	if errors.Is(err, os.ErrNotExist) {
		return cfg, nil
	}
	if err != nil {
		return cfg, []string{err.Error()}
	}
	return parseQuickConfig(b)
}

func parseQuickConfig(b []byte) (quickConfig, []string) {
	var cfg quickConfig
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return quickConfig{}, []string{"quick.json does not parse, so it is ignored: " + err.Error()}
	}
	var probs []string
	ok := cfg.Custom[:0]
	seen := map[string]bool{}
	for i, c := range cfg.Custom {
		if err := c.check(seen); err != nil {
			probs = append(probs, fmt.Sprintf("custom item %d (%s): %v", i+1, orDefaultStr(hive.Clean(c.ID, 48), "no id"), err))
			continue
		}
		seen[c.ID] = true
		ok = append(ok, c)
	}
	cfg.Custom = ok
	for _, id := range append(append([]string{}, cfg.Pin...), cfg.Hide...) {
		if !quickIDRe.MatchString(strings.TrimSuffix(id, "*")) {
			probs = append(probs, fmt.Sprintf("%q is not an item id (sb quick list shows them)", hive.Clean(id, 60)))
		}
	}
	if cfg.Recent != nil && (*cfg.Recent < 0 || *cfg.Recent > 20) {
		probs = append(probs, "recent: a number from 0 to 20")
		cfg.Recent = nil
	}
	return cfg, probs
}

func (c quickCustom) check(seen map[string]bool) error {
	switch {
	case !quickIDRe.MatchString(c.ID):
		return errors.New("id: a-z, 0-9, . _ - (48 at most)")
	case seen[c.ID]:
		return errors.New("the id is used twice")
	case strings.TrimSpace(c.Title) == "":
		return errors.New("give it a title")
	}
	n := 0
	for _, s := range []string{c.Prompt, c.Shell, c.View, c.Action} {
		if strings.TrimSpace(s) != "" {
			n++
		}
	}
	if n != 1 {
		return errors.New("give it exactly one of prompt, shell, view or action")
	}
	if c.To != "" && c.To != "{agent}" && !hive.NameRe.MatchString(c.To) {
		return fmt.Errorf("to %q: an agent's name, or {agent}", hive.Clean(c.To, 40))
	}
	if c.View != "" {
		if _, ok := viewNav[c.View]; !ok && c.View != "wall" {
			return fmt.Errorf("view %q: one of %s", hive.Clean(c.View, 40), strings.Join(quickViewIDs(), ", "))
		}
	}
	if c.Action != "" && !slices.Contains(actionIDs, c.Action) {
		return fmt.Errorf("action %q is not one of sb's (sb action lists them)", hive.Clean(c.Action, 40))
	}
	return nil
}

func quickViewIDs() []string {
	var out []string
	for v := range viewNav {
		out = append(out, v)
	}
	sort.Strings(out)
	return append(out, "wall")
}

// hidden: id is in the hide list (an entry ending in * hides a prefix).
func (cfg quickConfig) hidden(id string) bool {
	for _, h := range cfg.Hide {
		if h == id || (strings.HasSuffix(h, "*") && strings.HasPrefix(id, strings.TrimSuffix(h, "*"))) {
			return true
		}
	}
	return false
}

func (cfg quickConfig) recentN() int {
	if cfg.Recent == nil {
		return 5
	}
	return *cfg.Recent
}

// ---- Usage ----

type quickUse struct {
	N  int   `json:"n"`
	At int64 `json:"at"` // unix seconds of the last use
}

func loadQuickUsage() map[string]quickUse {
	u := map[string]quickUse{}
	if b, err := os.ReadFile(quickUsagePath()); err == nil {
		_ = json.Unmarshal(b, &u)
	}
	return u
}

// countQuickUse records one use of id. The file keeps the 200 most recent.
func countQuickUse(id string, now time.Time) {
	if id == "" {
		return
	}
	u := loadQuickUsage()
	e := u[id]
	e.N++
	e.At = now.Unix()
	u[id] = e
	if len(u) > 200 {
		ids := make([]string, 0, len(u))
		for k := range u {
			ids = append(ids, k)
		}
		sort.Slice(ids, func(i, j int) bool { return u[ids[i]].At > u[ids[j]].At })
		for _, k := range ids[200:] {
			delete(u, k)
		}
	}
	b, _ := json.Marshal(u)
	_ = os.MkdirAll(filepath.Dir(quickUsagePath()), 0o755)
	_ = hive.WriteAtomic(quickUsagePath(), b)
}

// mostUsed is the ids in u, most used first (a use this week counts
// double), at most n.
func mostUsed(u map[string]quickUse, now time.Time, n int) []string {
	score := func(e quickUse) float64 {
		s := float64(e.N)
		if now.Sub(time.Unix(e.At, 0)) < 7*24*time.Hour {
			s *= 2
		}
		return s
	}
	ids := make([]string, 0, len(u))
	for k := range u {
		ids = append(ids, k)
	}
	sort.Slice(ids, func(i, j int) bool {
		a, b := score(u[ids[i]]), score(u[ids[j]])
		if a != b {
			return a > b
		}
		if u[ids[i]].At != u[ids[j]].At {
			return u[ids[i]].At > u[ids[j]].At
		}
		return ids[i] < ids[j]
	})
	return ids
}

// ---- Placeholders ----

// quickVars are the values a custom item's placeholders stand for.
type quickVars struct {
	Agent, Office, Selection, Cwd string
}

func (v quickVars) env() map[string]string {
	return map[string]string{"SB_AGENT": v.Agent, "SB_OFFICE": v.Office, "SB_SELECTION": v.Selection, "SB_CWD": v.Cwd}
}

// expandPrompt fills a prompt template with the values themselves: it is
// typed into a session as text, never run.
func expandPrompt(t string, v quickVars) string {
	return strings.NewReplacer("{agent}", v.Agent, "{office}", v.Office, "{selection}", v.Selection, "{cwd}", v.Cwd).Replace(t)
}

var shellVars = map[string]string{"agent": "SB_AGENT", "office": "SB_OFFICE", "selection": "SB_SELECTION", "cwd": "SB_CWD"}

// expandShell turns a shell template's placeholders into references to
// environment variables (quickVars.env), quoted for where they stand:
// "$SB_SELECTION" outside quotes, ${SB_SELECTION} inside double quotes,
// and out of single quotes and back. A selected text that holds quotes,
// $(...) or backticks is never part of the command line, so it cannot run.
func expandShell(t string) string {
	var b strings.Builder
	sq, dq := false, false
	for i := 0; i < len(t); i++ {
		ch := t[i]
		if ch == '{' {
			if j := strings.IndexByte(t[i:], '}'); j > 0 {
				if env, ok := shellVars[t[i+1:i+j]]; ok {
					switch {
					case sq:
						b.WriteString(`'"${` + env + `}"'`)
					case dq:
						b.WriteString(`${` + env + `}`)
					default:
						b.WriteString(`"${` + env + `}"`)
					}
					i += j
					continue
				}
			}
		}
		switch {
		case ch == '\\' && !sq && i+1 < len(t):
			b.WriteByte(ch)
			i++
			b.WriteByte(t[i])
			continue
		case ch == '\'' && !dq:
			sq = !sq
		case ch == '"' && !sq:
			dq = !dq
		}
		b.WriteByte(ch)
	}
	return b.String()
}
