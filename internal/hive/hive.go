// Package hive is the on-disk multi-agent layer, compatible with Scranton
// Branch's layout (HIVE.md):
//
//	hive/
//	  PROTOCOL.md, protocol/*.md   agent-facing contract
//	  office.json                  who the orchestrator is
//	  board.md, tasks.json         shared plan (god is the scribe)
//	  log.jsonl                    append-only event feed
//	  research/                    deliverables
//	  agents/<name>/
//	    identity.md memory.md role.json guard.json settings.json mcp.json
//	    inbox/ inbox/.done/ outbox/ outbox/.sent/
//
// Agent ids are herdr agent names ([a-z][a-z0-9_-]{0,31}); herdr's agent
// list is the live roster. Each agent writes only in its own folder; the
// router (outside every sandbox) moves outbox files into inboxes.
package hive

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// NameRe is herdr's agent name rule.
var NameRe = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

// SafeMsgID: a message id usable as a file name.
var SafeMsgID = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)

// HopCap: past this many bounces a message is dropped.
const HopCap = 12

// Hive is one hive directory.
type Hive struct{ Root string }

// DefaultRoot: SB_HIVE, else the "default" office of the session
// (<state>/scranton-branch-herdr/<session>/hive, see offices.go).
func DefaultRoot(session string) string {
	if r := os.Getenv("SB_HIVE"); r != "" {
		return r
	}
	return OfficeRoot(session, DefaultOffice)
}

// Open returns a hive at root, creating its skeleton.
func Open(root string) (*Hive, error) {
	h := &Hive{Root: root}
	for _, d := range []string{"agents", "protocol", "research", "bin"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			return nil, err
		}
	}
	seed := map[string]string{
		"board.md":   "# Board\n\nThe shared plan. The orchestrator is its only scribe; others propose edits to it.\n",
		"tasks.json": "[]\n",
		"log.jsonl":  "",
	}
	for f, body := range seed {
		p := filepath.Join(root, f)
		if _, err := os.Stat(p); errors.Is(err, os.ErrNotExist) {
			_ = os.WriteFile(p, []byte(body), 0o644)
		}
	}
	h.writeProtocol()
	return h, nil
}

// AgentDir is agents/<name>.
func (h *Hive) AgentDir(name string) string { return filepath.Join(h.Root, "agents", name) }

// Condense is when and how long memory.md files are condensed; zero values
// mean the default (internal/memory/settings.go).
type Condense struct {
	Model    string `json:"model,omitempty"`
	OverKB   int    `json:"over_kb,omitempty"`
	Sections int    `json:"sections,omitempty"`
	Keep     int    `json:"keep,omitempty"`
	Every    int    `json:"every_minutes,omitempty"`
}

// Office is hive/office.json.
type Office struct {
	Orchestrator string `json:"orchestrator"`
	// AllowUnsandboxed: the human started the office with
	// --unsafe-no-sandbox, so hires asked by the orchestrator may run
	// without an OS sandbox too (their shell tool stays refused).
	AllowUnsandboxed bool `json:"allowUnsandboxed,omitempty"`
	// What hires asked by the orchestrator inherit from it.
	Model string `json:"model,omitempty"`
	Auto  bool   `json:"auto,omitempty"`
	// Instructions: the human's house rules, in every agent's role prompt.
	Instructions string `json:"instructions,omitempty"`
	// StallSeconds: how long the floor may sit quiet with work open before
	// the office nudges (0: 60s; negative: never). SB_STALL_SECS overrides.
	StallSeconds int `json:"stallSeconds,omitempty"`
	// The office's name, its project folder (workers' default folder) and
	// the herdr workspace it was last opened in.
	Name      string `json:"name,omitempty"`
	Project   string `json:"project,omitempty"`
	Workspace string `json:"workspace,omitempty"`
	// Projects: more project folders (another repository of the same
	// product, beside Project). The orchestrator hires in any of them
	// (ProjectDirs); new agents still start in Project.
	Projects []string `json:"projects,omitempty"`
	LastUsed string   `json:"lastUsed,omitempty"`
	// AutoApproveHires: hire requests from the orchestrator start at once
	// instead of waiting for the human's review (default false).
	// SB_AUTO_APPROVE_HIRES overrides it.
	AutoApproveHires bool `json:"auto_approve_hires,omitempty"`
	// GodPowers: what the orchestrator may manage by itself through its
	// MCP tools (nil: DefaultGodPowers). Never an agent's sandbox.
	GodPowers *GodPowers `json:"god_powers,omitempty"`
	// AgentOrder: the human's order of the agents (Alt+1…9, views);
	// agents not in it follow, the orchestrator first.
	AgentOrder []string `json:"agent_order,omitempty"`
	// Approvals: where a worker's permission prompts go. "" or "human":
	// the human's queue (the dashboard's approvals, a toast, sb jump, the
	// phone) and the worker's own pane; "orchestrator": also a dialog in
	// the orchestrator's session (it calls human_permission). sb config set
	// approvals.
	Approvals string `json:"approvals,omitempty"`
	// Phone: the agents are shown in herdr's phone app (internal/phone).
	Phone bool `json:"phone,omitempty"`
	// Icons: the avatar icon set, nerd (default), ascii or none
	// (internal/avatar; SB_ICONS overrides it).
	Icons string `json:"icons,omitempty"`
	// MemoryCondense: long memory.md files are summarized by a headless
	// model call, which spends the user's tokens (nil: on;
	// `sb memory condense --off`). Condense has its settings.
	MemoryCondense *bool     `json:"memory_condense,omitempty"`
	Condense       *Condense `json:"condense,omitempty"`
	// GracefulClose: closing the office (and stop-all) runs closing time
	// first: every agent saves its work and ACKs (office/closing.go).
	// ClosingTimeoutSecs: how long it waits for the ACKs (0: 300).
	GracefulClose      bool `json:"graceful_close,omitempty"`
	ClosingTimeoutSecs int  `json:"closing_timeout_secs,omitempty"`
	// UsageAlerts: the plan-window percentages that show a toast, e.g.
	// "80,95" (the default when empty); "off" for none.
	UsageAlerts string `json:"usage_alerts,omitempty"`
	// Spend caps and the runaway breaker (caps.go).
	Caps
	// Temps (automation.go).
	Automation
	// RoleModels: the default model and effort per kind of agent (god,
	// hire, temp) and engine, applied when an agent is created without one
	// (office/rolemodels.go).
	RoleModels map[string]map[string]RoleModel `json:"role_models,omitempty"`
	// Worktree: the agents' worktrees' setup, teardown and ports
	// (office/wtsetup.go; nil: the repository's .sb/worktree.json, if any).
	Worktree *WorktreeSettings `json:"worktree,omitempty"`
}

// WorktreeSettings: what runs in a new agent worktree and what it gets.
type WorktreeSettings struct {
	Setup       string `json:"setup,omitempty"`        // run once in a new worktree, before the agent starts
	Teardown    string `json:"teardown,omitempty"`     // run before the worktree is removed
	EnvTemplate string `json:"env_template,omitempty"` // a file of the repository copied to .env, ports filled in
	Ports       int    `json:"ports,omitempty"`        // ports per agent (0: 10; negative: none)
}

// GodPowers are the human's grants to the orchestrator. Its hires without
// review are AutoApproveHires.
type GodPowers struct {
	Start   bool `json:"start"`   // start, stop and restart agents
	Edit    bool `json:"edit"`    // role, goal, instructions, engine, model, effort
	Pause   bool `json:"pause"`   // pause and resume an agent or the office
	Fire    bool `json:"fire"`    // fire an agent (its folder is archived)
	Folders bool `json:"folders"` // an agent's folder and the folders it may write in
	Perms   bool `json:"perms"`   // an agent's permission mode
	Docker  bool `json:"docker"`  // Docker through the office (read or manage), at hire and after
	Git     bool `json:"git"`     // git over SSH through the office, at hire and after
}

// DefaultGodPowers: running the floor, not widening anyone's reach.
func DefaultGodPowers() GodPowers { return GodPowers{Start: true, Edit: true, Pause: true} }

// Powers is what the orchestrator may do now.
func (o Office) Powers() GodPowers {
	if o.GodPowers == nil {
		return DefaultGodPowers()
	}
	return *o.GodPowers
}

// ProjectDirs are the office's project folders: Project first, then
// Projects, cleaned, without repeats or empty ones.
func (o Office) ProjectDirs() []string {
	var out []string
	for _, p := range append([]string{o.Project}, o.Projects...) {
		if p = strings.TrimSpace(p); p == "" {
			continue
		}
		if p = filepath.Clean(p); !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	return out
}

// UsageAlertLevels are the percentages of UsageAlerts, ascending (nil: off).
func (o Office) UsageAlertLevels() []int {
	s := strings.TrimSpace(o.UsageAlerts)
	if s == "" {
		return []int{80, 95}
	}
	levels, err := ParseUsageAlerts(s)
	if err != nil {
		return []int{80, 95}
	}
	return levels
}

// ParseUsageAlerts reads "80,95" (or "80 95"); "off" or "none" is nil.
func ParseUsageAlerts(s string) ([]int, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "off" || s == "none" || s == "0" {
		return nil, nil
	}
	var out []int
	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' || r == '%' || r == ';' }) {
		n, err := strconv.Atoi(f)
		if err != nil || n < 1 || n > 100 {
			return nil, fmt.Errorf("%q: percentages from 1 to 100, like 80,95 (or off)", f)
		}
		if !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("percentages from 1 to 100, like 80,95 (or off)")
	}
	slices.Sort(out)
	return out, nil
}

func (h *Hive) officePath() string { return filepath.Join(h.Root, "office.json") }

// readOffice is office.json, or the last good copy sb kept when the file
// does not parse (people edit it by hand, caps and all): a stray comma must
// not turn the caps off and forget the project. bad is the broken text.
func (h *Hive) readOffice() (o Office, bad []byte) {
	b, err := os.ReadFile(h.officePath())
	if err == nil {
		if json.Unmarshal(b, &o) != nil {
			o, bad = Office{}, b
			if g, err := os.ReadFile(h.officePath() + ".good"); err != nil || json.Unmarshal(g, &o) != nil {
				o = Office{}
			}
		}
	}
	if o.Orchestrator == "" {
		o.Orchestrator = "god"
	}
	return o, bad
}

func (h *Hive) Office() Office { o, _ := h.readOffice(); return o }

// OfficeBroken: office.json does not parse, so the last good copy rules.
func (h *Hive) OfficeBroken() bool { _, bad := h.readOffice(); return bad != nil }

func (h *Hive) SetOffice(o Office) error {
	if err := WriteJSONAtomic(h.officePath(), o); err != nil {
		return err
	}
	return WriteJSONAtomic(h.officePath()+".good", o)
}

// UpdateOffice changes office.json in place, keeping every other field. A
// file that does not parse is set aside as office.json.broken first.
func (h *Hive) UpdateOffice(fn func(*Office)) error {
	defer h.lock("office")()
	o, bad := h.readOffice()
	if bad != nil {
		if err := WriteAtomic(h.officePath()+".broken", bad); err != nil {
			return err
		}
		h.Log(map[string]any{"kind": "office-json-broken", "note": "not valid JSON: kept as office.json.broken, the last good settings are back"})
	}
	fn(&o)
	return h.SetOffice(o)
}

// Role is agents/<name>/role.json: what herdr cannot hold for an agent.
type Role struct {
	Name         string   `json:"name"`
	Kind         string   `json:"kind"` // herdr agent kind: claude, codex...
	Role         string   `json:"role"`
	Goal         string   `json:"goal,omitempty"`
	Cwd          string   `json:"cwd"`
	Orchestrator bool     `json:"orchestrator,omitempty"`
	Sandbox      string   `json:"sandbox"` // claude-native | bwrap | seatbelt | none
	Auto         bool     `json:"auto,omitempty"`
	Args         []string `json:"args,omitempty"`
	// Instructions: the human's own words, added to the role prompt.
	Instructions string `json:"instructions,omitempty"`
	// Display: the name the human sees (sidebar, views); Name stays its
	// folder, mail address and branch.
	Display   string `json:"display,omitempty"`
	CreatedAt string `json:"created_at"`
}

func (h *Hive) Role(name string) (*Role, error) {
	if !NameRe.MatchString(name) {
		return nil, fmt.Errorf("bad agent name %q", name)
	}
	b, err := ReadNoFollow(h.Root, filepath.Join(h.AgentDir(name), "role.json"))
	if err != nil {
		return nil, err
	}
	var r Role
	return &r, json.Unmarshal(b, &r)
}

// Members lists hive agent names (folders with a role.json), sorted.
func (h *Hive) Members() []string {
	ents, _ := os.ReadDir(filepath.Join(h.Root, "agents"))
	var out []string
	for _, e := range ents {
		if e.IsDir() && NameRe.MatchString(e.Name()) {
			if _, err := os.Stat(filepath.Join(h.Root, "agents", e.Name(), "role.json")); err == nil {
				out = append(out, e.Name())
			}
		}
	}
	sort.Strings(out)
	return out
}

// EnsureAgent creates an agent's folder. Only the agent's own folder is
// touched: never a placeholder in another agent's folder.
func (h *Hive) EnsureAgent(r Role) error {
	if !NameRe.MatchString(r.Name) {
		return fmt.Errorf("agent name %q must match %s (herdr's rule)", r.Name, NameRe)
	}
	dir := h.AgentDir(r.Name)
	for _, d := range []string{"inbox/.done", "outbox/.sent"} {
		if err := SafeDir(h.Root, filepath.Join(dir, d), true); err != nil {
			return err
		}
	}
	mem := filepath.Join(dir, "memory.md")
	// Lstat: a link planted as memory.md (dangling or not) is replaced,
	// never written through.
	if st, err := os.Lstat(mem); errors.Is(err, os.ErrNotExist) || (err == nil && !st.Mode().IsRegular()) {
		_ = WriteNoFollow(h.Root, mem, []byte("# Memory of "+r.Name+"\n\nRead at the start of a task; append what you learn.\n"), 0o644)
	}
	if r.CreatedAt == "" {
		r.CreatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	if err := h.writeJSON(filepath.Join(dir, "role.json"), r); err != nil {
		return err
	}
	return WriteNoFollow(h.Root, filepath.Join(dir, "identity.md"), []byte(identityMD(r)), 0o644)
}

func identityMD(r Role) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n", r.Name)
	if r.Orchestrator {
		b.WriteString("You are the ORCHESTRATOR (god) of this office.\n\n")
	}
	if r.Role != "" {
		fmt.Fprintf(&b, "Role: %s\n\n", r.Role)
	}
	if r.Goal != "" {
		fmt.Fprintf(&b, "Standing goal: %s\n\n", r.Goal)
	}
	if r.Instructions != "" {
		fmt.Fprintf(&b, "Instructions: %s\n\n", r.Instructions)
	}
	fmt.Fprintf(&b, "Engine: %s. Works in: %s.\n", r.Kind, r.Cwd)
	return b.String()
}

// Log appends one event to log.jsonl (rotated past LogMaxBytes, logfile.go).
func (h *Hive) Log(ev map[string]any) {
	ev["ts"] = time.Now().UTC().Format(time.RFC3339Nano)
	b, err := json.Marshal(ev)
	if err != nil {
		return
	}
	h.appendLog(append(b, '\n'))
}

// WriteJSONAtomic writes v as indented JSON via temp file + rename.
func WriteJSONAtomic(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return WriteAtomic(path, append(b, '\n'))
}

// WriteAtomic writes data via temp file + rename in the same folder.
func WriteAtomic(path string, data []byte) error {
	// An exclusive, no-follow temp file: a link at path is replaced by the
	// rename, never written through.
	return writeTempRename(path, data, 0o644)
}

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// RoleModel is a default model and effort (Office.RoleModels).
type RoleModel struct {
	Model  string `json:"model,omitempty"`
	Effort string `json:"effort,omitempty"`
}
