// Package transfer moves an office between this plugin (sb) and the
// original Scranton Branch app, both ways, as one `.sboffice` file.
//
// The interchange format, spec "scranton-office@1" (the app's
// src/shared/officeTransfer.ts is the same contract, field for field):
//
//	<name>.sboffice           a gzip-compressed POSIX tar (ustar or pax);
//	                          regular files and folders only, no links
//	  manifest.json           what the office is (Manifest below)
//	  memory.jsonl            office memory rows {agent,text,tags,created}
//	  hive/board.md           the shared plan
//	  hive/tasks.json         the task cards, always {"tasks":[...]}
//	  hive/research/**        deliverables
//	  hive/agents/<id>/identity.md, memory.md, handoff.md, activity.jsonl
//	  hive/agents/<id>/mail/pending/<msg>.json   unread (inbox/)
//	  hive/agents/<id>/mail/read/<msg>.json      handled (inbox/.done/)
//	  hive/agents/<id>/mail/sent/<msg>.json      sent (outbox/.sent/)
//
// <id> is the agent's id in the source office; manifest.agents maps it to a
// name, role, engine and folder. Paths inside the office are written with
// placeholders, so they mean the same thing on another machine:
// {{PROJECT}} (the office's project folder, "{{PROJECT}}/sub" below it),
// {{AGENT}} (the agent's own hive folder) and {{OFFICE}} (the app's office
// folder). Anything else stays absolute as it was on the source.
//
// NEVER IN A FILE: a secret value (connector env and header values, API
// keys, tokens), Claude or other CLI session ids, launch specs, per-agent
// CLI configs (settings.json, mcp.json, .codex, ...), the secrets folder,
// or anything reached through a link. Connectors carry the NAMES of the
// env vars and headers they need (requiredSecrets lists them); an op://
// reference is not a secret and is kept. Text files are also scrubbed of
// the office's known secret values and of anything shaped like a
// credential.
//
// Reading one is untrusted input: every path is checked (relative, no
// "..", no backslash or drive colon, only the folders above), links and
// devices are refused, and sizes are capped before anything lands; files
// are staged in a fresh folder and the office is created only when all of
// it was read.
package transfer

import (
	"fmt"
	"path"
	"regexp"
	"strings"
)

// Spec is the manifest's spec string; Ext the file extension.
const (
	Spec = "scranton-office@1"
	Ext  = ".sboffice"
)

// Limits (the app uses the same numbers).
const (
	MaxArchiveBytes  = 64 << 20  // the .sboffice file as stored
	MaxTotalBytes    = 256 << 20 // every member, unpacked
	MaxFileBytes     = 32 << 20  // one member
	MaxEntries       = 20000
	MaxManifestBytes = 4 << 20
	maxPathLen       = 400
)

// limits are the size limits one transfer runs with: the format's own
// (defaultLimits) or, when the human asks for everything (--include-large),
// practically none.
type limits struct {
	file    int64 // one member
	total   int64 // every member, unpacked
	archive int64 // the stored file
	entries int
}

var (
	defaultLimits = limits{file: MaxFileBytes, total: MaxTotalBytes, archive: MaxArchiveBytes, entries: MaxEntries}
	largeLimits   = limits{file: 1 << 40, total: 1 << 40, archive: 1 << 40, entries: 1 << 22}
)

// Skipped is a file left out of a transfer for its size.
type Skipped struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
	Why  string `json:"why"`
}

// String: "hive/research/x.bin (300.0 MiB, over 32 MiB for one file)".
func (s Skipped) String() string { return fmt.Sprintf("%s (%s, %s)", s.Path, HumanSize(s.Size), s.Why) }

// HumanSize spells n bytes for people.
func HumanSize(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GiB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KiB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}

func whyFile(l limits) string { return fmt.Sprintf("over %s for one file", HumanSize(l.file)) }
func whyTotal(l limits) string {
	return fmt.Sprintf("the office would pass %s in all", HumanSize(l.total))
}

// Placeholders for folders in agent cwds.
const (
	PhProject = "{{PROJECT}}"
	PhAgent   = "{{AGENT}}"
	PhOffice  = "{{OFFICE}}"
)

// Manifest is manifest.json.
type Manifest struct {
	Spec            string      `json:"spec"`
	ExportedAt      string      `json:"exportedAt"`
	Source          Source      `json:"source"`
	Office          Office      `json:"office"`
	Agents          []Agent     `json:"agents"`
	Connectors      []Connector `json:"connectors,omitempty"`
	Skills          []Skill     `json:"skills,omitempty"`
	RequiredSecrets []string    `json:"requiredSecrets,omitempty"`
	Cost            *Cost       `json:"cost,omitempty"`
	Memory          MemoryInfo  `json:"memory"`
	Notes           []string    `json:"notes,omitempty"`
}

// Source says who wrote the file.
type Source struct {
	App     string `json:"app"` // "plugin" | "app"
	Version string `json:"version,omitempty"`
	OS      string `json:"os,omitempty"` // linux | win32 | darwin
}

// Office is the office itself.
type Office struct {
	Name string `json:"name"`
	// Project is the office's project folder as it was on the source
	// machine (absolute, that machine's spelling).
	Project      string `json:"project,omitempty"`
	Orchestrator string `json:"orchestrator,omitempty"` // an agent id
	Model        string `json:"model,omitempty"`        // the orchestrator's model
	Caps         Caps   `json:"caps"`
}

// Caps is the spend breaker (0: off).
type Caps struct {
	CostCapUSD   float64 `json:"costCapUsd,omitempty"`   // per agent per day
	OfficeCapUSD float64 `json:"officeCapUsd,omitempty"` // the office per day
	TokenCap     int64   `json:"tokenCap,omitempty"`     // per agent per day
}

// Agent is one agent.
type Agent struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Role         string `json:"role,omitempty"`
	Goal         string `json:"goal,omitempty"`
	Provider     string `json:"provider"` // the app's provider id: claude, codex, gemini...
	Model        string `json:"model,omitempty"`
	Cwd          string `json:"cwd,omitempty"` // placeholders, see the package doc
	Worktree     bool   `json:"worktree,omitempty"`
	Sandbox      string `json:"sandbox,omitempty"` // "default" | "none" (shown only: an import always sandboxes)
	TokenCap     int64  `json:"tokenCap,omitempty"`
	Orchestrator bool   `json:"orchestrator,omitempty"`
	Character    string `json:"character,omitempty"`
	Accent       string `json:"accent,omitempty"`
	Archived     bool   `json:"archived,omitempty"`
}

// Connector is an MCP server the office offers, without secret values.
type Connector struct {
	ID          string            `json:"id"`
	Type        string            `json:"type,omitempty"` // stdio | http | sse
	Command     string            `json:"command,omitempty"`
	Args        []string          `json:"args,omitempty"`
	URL         string            `json:"url,omitempty"`
	EnvNames    []string          `json:"envNames,omitempty"`
	HeaderNames []string          `json:"headerNames,omitempty"`
	Refs        map[string]string `json:"refs,omitempty"`   // env name -> reference (op://, env:)
	Agents      []string          `json:"agents,omitempty"` // agent ids; empty or "*" = everyone
	Note        string            `json:"note,omitempty"`
	// What sb also keeps (the app ignores it): the catalog preset, env and
	// header values that are not secret, header references, the names whose
	// values are secret, uv overrides and a REST integration's settings.
	Preset       string            `json:"preset,omitempty"`
	Values       map[string]string `json:"values,omitempty"`
	HeaderValues map[string]string `json:"headerValues,omitempty"`
	HeaderRefs   map[string]string `json:"headerRefs,omitempty"`
	Secret       []string          `json:"secret,omitempty"`
	UVOverrides  []string          `json:"uvOverrides,omitempty"`
	Rest         *Rest             `json:"rest,omitempty"`
	// Access: the level of each grant, agent id (or "*") to read | readwrite.
	Access map[string]string `json:"access,omitempty"`
}

// Skill is an office skill by reference (reinstall it by name).
type Skill struct {
	Name   string   `json:"name"`
	Owner  string   `json:"owner,omitempty"`
	Source string   `json:"source,omitempty"`
	Agents []string `json:"agents,omitempty"`
}

// Cost is what the office spent (a summary: never re-counted as spend).
type Cost struct {
	TotalUSD float64   `json:"totalUsd"`
	Agents   []CostRow `json:"agents,omitempty"`
}

// CostRow is one agent's lifetime totals.
type CostRow struct {
	ID         string   `json:"id"`
	USD        float64  `json:"usd"`
	Input      int64    `json:"input"`
	Output     int64    `json:"output"`
	CacheRead  int64    `json:"cacheRead"`
	CacheWrite int64    `json:"cacheWrite"`
	Models     []string `json:"models,omitempty"`
}

// MemoryInfo describes memory.jsonl.
type MemoryInfo struct {
	Kind string `json:"kind"` // "fts" (sb's memory.db rows) | "none"
	Rows int    `json:"rows"`
}

// MemoryRow is one line of memory.jsonl.
type MemoryRow struct {
	Agent   string `json:"agent"`
	Text    string `json:"text"`
	Tags    string `json:"tags,omitempty"`
	Created string `json:"created,omitempty"`
}

// engines herdr knows (sb's engine kinds) — the app's provider ids are the
// same words, plus antigravity and custom, which sb cannot run.
var engines = map[string]bool{"claude": true, "codex": true, "gemini": true, "opencode": true, "qwen": true,
	"kimi": true, "grok": true, "crush": true, "pi": true, "copilot": true, "cursor": true}

// EngineFor maps an app provider id to an sb engine kind; unknown ones run
// on claude, with a warning.
func EngineFor(provider string) (kind, warn string) {
	p := strings.ToLower(strings.TrimSpace(provider))
	if p == "" || p == "claude-code" {
		return "claude", ""
	}
	if engines[p] {
		return p, ""
	}
	return "claude", fmt.Sprintf("engine %q has no sb equivalent: it runs on claude", provider)
}

// ProviderFor maps an sb engine kind to the app's provider id.
func ProviderFor(kind string) string {
	k := strings.ToLower(strings.TrimSpace(kind))
	if k == "" || k == "claude-code" {
		return "claude"
	}
	return k
}

var segRe = regexp.MustCompile(`^[^/\\:*?"<>|\x00-\x1f\x7f]{1,255}$`)

// SafeRel checks a member path: relative, "/"-separated, no "." or ".."
// segment, nothing a Windows or Linux folder cannot hold, and one of the
// format's own places.
func SafeRel(p string) bool {
	if p == "" || len(p) > maxPathLen || strings.HasPrefix(p, "/") || strings.Contains(p, "\\") {
		return false
	}
	if path.Clean(p) != p {
		return false
	}
	for _, s := range strings.Split(p, "/") {
		if s == "." || s == ".." || !segRe.MatchString(s) || strings.HasSuffix(s, " ") || strings.HasSuffix(s, ".") {
			return false
		}
	}
	switch {
	case p == "manifest.json", p == "memory.jsonl", p == "hive", p == "hive/board.md", p == "hive/tasks.json",
		p == "hive/research", strings.HasPrefix(p, "hive/research/"), p == "hive/agents":
		return true
	case strings.HasPrefix(p, "hive/agents/"):
		parts := strings.Split(p, "/")
		if !agentIDRe.MatchString(parts[2]) {
			return false
		}
		switch len(parts) {
		case 3:
			return true
		case 4:
			return agentFiles[parts[3]] || parts[3] == "mail"
		case 5:
			return parts[3] == "mail" && mailBoxes[parts[4]] != ""
		case 6:
			return parts[3] == "mail" && mailBoxes[parts[4]] != "" && msgFileRe.MatchString(parts[5])
		}
	}
	return false
}

// agentIDRe: an agent id in either program (sb names, app ids).
var agentIDRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,80}$`)

var msgFileRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,160}\.json$`)

// agentFiles: what an agent's folder carries.
var agentFiles = map[string]bool{"identity.md": true, "memory.md": true, "handoff.md": true, "activity.jsonl": true}

// mailBoxes: archive name -> folder under the agent's hive folder.
var mailBoxes = map[string]string{"pending": "inbox", "read": "inbox/.done", "sent": "outbox/.sent"}

// secretPatterns: credential shapes scrubbed from every text file.
var secretPatterns = []*regexp.Regexp{
	regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----[\s\S]*?-----END [A-Z ]*PRIVATE KEY-----`),
	regexp.MustCompile(`sk-ant-[A-Za-z0-9_-]{20,}`),
	regexp.MustCompile(`sk-(?:proj-)?[A-Za-z0-9_-]{20,}`),
	regexp.MustCompile(`github_pat_[A-Za-z0-9_]{20,}`),
	regexp.MustCompile(`gh[pousr]_[A-Za-z0-9]{20,}`),
	regexp.MustCompile(`xox[abprs]-[A-Za-z0-9-]{10,}`),
	regexp.MustCompile(`AKIA[0-9A-Z]{16}`),
	regexp.MustCompile(`AIza[0-9A-Za-z_-]{35}`),
	regexp.MustCompile(`glpat-[A-Za-z0-9_-]{20,}`),
}

// Redacted replaces a secret.
const Redacted = "[redacted]"

// Redactor scrubs known secret values and credential shapes.
type Redactor struct{ values []string }

// Add records a secret value (short ones are ignored: they would match
// ordinary words).
func (r *Redactor) Add(v string) {
	v = strings.TrimSpace(v)
	if len(v) >= 6 && !strings.HasPrefix(v, "op://") {
		r.values = append(r.values, v)
	}
}

// Text scrubs s.
func (r *Redactor) Text(s string) string {
	for _, v := range r.values {
		s = strings.ReplaceAll(s, v, Redacted)
	}
	for _, re := range secretPatterns {
		s = re.ReplaceAllString(s, Redacted)
	}
	return s
}

// Holds reports whether b contains a known secret value.
func (r *Redactor) Holds(b []byte) bool {
	s := string(b)
	for _, v := range r.values {
		if strings.Contains(s, v) {
			return true
		}
	}
	return false
}

// SafeURL drops credentials from a URL: user info, and query values whose
// name sounds like one.
func SafeURL(u string) string {
	if i := strings.Index(u, "://"); i >= 0 {
		rest := u[i+3:]
		host := rest
		if j := strings.IndexAny(rest, "/?#"); j >= 0 {
			host = rest[:j]
		}
		if at := strings.LastIndex(host, "@"); at >= 0 {
			u = u[:i+3] + rest[at+1:]
		}
	}
	q := strings.Index(u, "?")
	if q < 0 {
		return u
	}
	base, query := u[:q], u[q+1:]
	frag := ""
	if h := strings.Index(query, "#"); h >= 0 {
		query, frag = query[:h], query[h:]
	}
	var keep []string
	for _, kv := range strings.Split(query, "&") {
		k := strings.ToLower(strings.SplitN(kv, "=", 2)[0])
		if secretName.MatchString(k) {
			continue
		}
		keep = append(keep, kv)
	}
	if len(keep) == 0 {
		return base + frag
	}
	return base + "?" + strings.Join(keep, "&") + frag
}

var secretName = regexp.MustCompile(`(?i)(token|secret|key|password|passwd|auth|credential|sig)`)

// SafeArgs drops values that follow a secret-sounding flag (--token X,
// --api-key=X) and credential shapes.
func SafeArgs(args []string, r *Redactor) []string {
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		a := args[i]
		if strings.HasPrefix(a, "-") && secretName.MatchString(a) {
			if k, _, ok := strings.Cut(a, "="); ok {
				out = append(out, k+"="+Redacted)
				continue
			}
			out = append(out, a)
			if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				out = append(out, Redacted)
				i++
			}
			continue
		}
		out = append(out, r.Text(a))
	}
	return out
}
