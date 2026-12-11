package transfer

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/memory"
	"scranton-branch-herdr/internal/office"
)

// ImportOpts says where an office lands.
type ImportOpts struct {
	Session string // herdr session whose offices it joins
	Name    string // office name (default: the file's, made a valid name)
	Project string // project folder here (default: the file's, mapped to this machine)
}

// ImportResult says what was made.
type ImportResult struct {
	Office          string
	Root            string
	Project         string
	Agents          map[string]string // id in the file -> agent name here
	Warnings        []string
	RequiredSecrets []string
	Skills          []Skill
}

// ReadManifest reads and checks manifest.json of an unpacked file.
func ReadManifest(dir string) (*Manifest, error) {
	raw, err := readRegular(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return nil, errors.New("not a .sboffice file: no manifest.json")
	}
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("manifest.json: %w", err)
	}
	if m.Spec != Spec {
		return nil, fmt.Errorf("unsupported file (spec %q, this sb reads %s)", m.Spec, Spec)
	}
	if len(m.Agents) > 500 {
		return nil, errors.New("too many agents")
	}
	seen := map[string]bool{}
	for _, a := range m.Agents {
		if !agentIDRe.MatchString(a.ID) || seen[a.ID] {
			return nil, fmt.Errorf("bad or repeated agent id %q", a.ID)
		}
		seen[a.ID] = true
	}
	return &m, nil
}

var slugBad = regexp.MustCompile(`[^a-z0-9_-]+`)

// Slug makes s a valid office or agent name ([a-z][a-z0-9_-]{0,31}).
func Slug(s string) string {
	s = slugBad.ReplaceAllString(strings.ToLower(strings.TrimSpace(s)), "-")
	s = strings.Trim(s, "-_")
	if s == "" {
		s = "office"
	}
	if s[0] < 'a' || s[0] > 'z' {
		s = "a-" + s
	}
	if len(s) > 32 {
		s = strings.TrimRight(s[:32], "-_")
	}
	return s
}

// localPath maps a path written on another machine to this one.
func localPath(p string) string {
	if p == "" {
		return ""
	}
	if runtime.GOOS != "windows" && IsWindowsPath(p) {
		return WinToWSL(p)
	}
	if runtime.GOOS == "windows" && strings.HasPrefix(p, "/") {
		return WSLToWin(p, "")
	}
	return p
}

// agentNames gives every agent in m a unique sb name, the orchestrator first.
func agentNames(m *Manifest) map[string]string {
	out := map[string]string{}
	used := map[string]bool{}
	order := append([]Agent{}, m.Agents...)
	sort.SliceStable(order, func(i, j int) bool { return order[i].Orchestrator && !order[j].Orchestrator })
	for _, a := range order {
		base := a.ID
		if !hive.NameRe.MatchString(base) {
			if a.Name != "" {
				base = Slug(a.Name)
			} else {
				base = Slug(a.ID)
			}
		}
		n := base
		for i := 2; used[n]; i++ {
			suf := "-" + strconv.Itoa(i)
			n = strings.TrimRight(base[:min(len(base), 32-len(suf))], "-_") + suf
		}
		used[n] = true
		out[a.ID] = n
	}
	return out
}

// ImportFile imports a .sboffice file.
func ImportFile(file string, o ImportOpts) (*ImportResult, error) {
	st, err := os.Stat(file)
	if err != nil {
		return nil, err
	}
	if st.Size() > MaxArchiveBytes {
		return nil, fmt.Errorf("%s is over %d MiB", file, MaxArchiveBytes>>20)
	}
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return ImportReader(f, o)
}

// ImportReader imports a .sboffice stream as a new office of the session.
// Nothing starts: every agent is offline until the human opens the office.
func ImportReader(r io.Reader, o ImportOpts) (*ImportResult, error) {
	base := filepath.Join(hive.SessionBase(o.Session), "offices")
	if err := os.MkdirAll(base, 0o755); err != nil {
		return nil, err
	}
	rb := make([]byte, 6)
	_, _ = rand.Read(rb)
	stage := filepath.Join(base, ".import-"+hex.EncodeToString(rb))
	defer os.RemoveAll(stage)
	skipped, err := Unpack(r, stage)
	if err != nil {
		return nil, err
	}
	m, err := ReadManifest(stage)
	if err != nil {
		return nil, err
	}
	res := &ImportResult{Agents: agentNames(m), Skills: m.Skills, RequiredSecrets: m.RequiredSecrets}
	for _, s := range skipped {
		res.Warnings = append(res.Warnings, "skipped "+s)
	}
	name := o.Name
	if name == "" {
		name = Slug(m.Office.Name)
	}
	if !hive.NameRe.MatchString(name) {
		return nil, fmt.Errorf("office name %q must match [a-z][a-z0-9_-]{0,31}", name)
	}
	if name == hive.DefaultOffice {
		return nil, fmt.Errorf("office name %q is taken by the session's first office: --name", name)
	}
	if hive.OfficeExists(o.Session, name) {
		return nil, fmt.Errorf("office %q exists: import it under another name (--name)", name)
	}
	project := o.Project
	if project == "" {
		project = localPath(m.Office.Project)
	}
	if project != "" {
		if abs, err := filepath.Abs(project); err == nil {
			project = abs
		}
		if st, err := os.Stat(project); err != nil || !st.IsDir() {
			res.Warnings = append(res.Warnings, fmt.Sprintf("project %s is not a folder here: give --project, or create it before opening the office", project))
		}
	}
	h, err := hive.CreateOffice(o.Session, name, project)
	if err != nil {
		return nil, err
	}
	ok := false
	defer func() {
		if !ok {
			_ = os.RemoveAll(filepath.Dir(h.Root))
		}
	}()
	res.Office, res.Root, res.Project = name, h.Root, project
	if err := fillOffice(h, stage, m, res); err != nil {
		return nil, err
	}
	h.Log(map[string]any{"kind": "office-import", "office": name, "source": m.Source.App, "agents": len(m.Agents)})
	ok = true
	return res, nil
}

func fillOffice(h *hive.Hive, stage string, m *Manifest, res *ImportResult) error {
	names := res.Agents
	god := ""
	for _, a := range m.Agents {
		if a.Orchestrator || a.ID == m.Office.Orchestrator {
			god = names[a.ID]
			break
		}
	}
	rename := func(id string) string {
		if n, ok := names[id]; ok {
			return n
		}
		if id == "god" && god != "" {
			return god
		}
		return id
	}
	warn := func(format string, a ...any) { res.Warnings = append(res.Warnings, fmt.Sprintf(format, a...)) }
	for _, a := range m.Agents {
		n := names[a.ID]
		kind, w := EngineFor(a.Provider)
		if w != "" {
			warn("%s: %s", n, w)
		}
		orch := n == god
		cwd := FromPlaceholder(localPath(a.Cwd), res.Project, h.AgentDir(n), "")
		if orch {
			cwd = h.AgentDir(n)
		}
		if a.Sandbox == "none" {
			warn("%s ran without a sandbox there; here it is sandboxed (sb hire --unsafe-no-sandbox to change it)", n)
		}
		role := hive.Role{Name: n, Kind: kind, Role: a.Role, Goal: a.Goal, Cwd: cwd, Orchestrator: orch}
		if err := h.EnsureAgent(role); err != nil {
			return fmt.Errorf("agent %s: %w", n, err)
		}
		src := filepath.Join(stage, "hive", "agents", a.ID)
		for f := range agentFiles {
			if b, err := readRegular(filepath.Join(src, f)); err == nil {
				if err := hive.WriteNoFollow(h.Root, filepath.Join(h.AgentDir(n), f), b, 0o644); err != nil {
					return err
				}
			}
		}
		for box, dir := range mailBoxes {
			ents, _ := os.ReadDir(filepath.Join(src, "mail", box))
			for _, e := range ents {
				if !e.Type().IsRegular() || !msgFileRe.MatchString(e.Name()) {
					continue
				}
				b, err := readRegular(filepath.Join(src, "mail", box, e.Name()))
				if err != nil {
					continue
				}
				b = rewriteMessage(b, rename)
				if err := hive.WriteNoFollow(h.Root, filepath.Join(h.AgentDir(n), filepath.FromSlash(dir), e.Name()), b, 0o644); err != nil {
					return err
				}
			}
		}
		// A seed launch spec carries the model and worktree choice; it has no
		// session id, so the first start is a fresh session.
		spec := &office.LaunchSpec{Name: n, Kind: kind, Opts: office.HireOpts{Name: n, Kind: kind, Role: a.Role, Goal: a.Goal,
			Cwd: cwd, Orchestrator: orch, Model: a.Model, Worktree: a.Worktree && !orch}}
		if err := office.SaveSpec(h, spec); err != nil {
			return err
		}
		office.MarkStopped(h, n)
		if a.TokenCap > 0 {
			warn("%s had its own token cap (%d/day); sb has one cap for every agent (sb limits set token_cap)", n, a.TokenCap)
		}
	}
	if err := h.UpdateOffice(func(of *hive.Office) {
		if god != "" {
			of.Orchestrator = god
		}
		of.Model = m.Office.Model
		of.CostCapUSD, of.OfficeCapUSD, of.TokenCap = m.Office.Caps.CostCapUSD, m.Office.Caps.OfficeCapUSD, m.Office.Caps.TokenCap
	}); err != nil {
		return err
	}
	if b, err := readRegular(filepath.Join(stage, "hive", "board.md")); err == nil {
		if err := hive.WriteNoFollow(h.Root, filepath.Join(h.Root, "board.md"), b, 0o644); err != nil {
			return err
		}
	}
	if b, err := readRegular(filepath.Join(stage, "hive", "tasks.json")); err == nil {
		if err := hive.WriteNoFollow(h.Root, filepath.Join(h.Root, "tasks.json"), tasksForPlugin(b, rename), 0o644); err != nil {
			return err
		}
	}
	rs := filepath.Join(stage, "hive", "research")
	files, _ := walkFiles(rs)
	for _, f := range files {
		b, err := readRegular(filepath.Join(rs, filepath.FromSlash(f)))
		if err != nil {
			continue
		}
		if err := hive.WriteNoFollow(h.Root, filepath.Join(h.Root, "research", filepath.FromSlash(f)), b, 0o644); err != nil {
			return err
		}
	}
	if err := importMemory(h, stage, rename); err != nil {
		warn("office memory not imported: %v", err)
	}
	conns := map[string]office.Connector{}
	for _, c := range m.Connectors {
		if !hive.NameRe.MatchString(c.ID) && !regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`).MatchString(c.ID) {
			warn("connector %q skipped: bad id", c.ID)
			continue
		}
		oc := office.Connector{Command: c.Command, Args: c.Args, URL: c.URL, Type: c.Type, Note: c.Note}
		for _, a := range c.Agents {
			oc.Agents = append(oc.Agents, rename(a))
		}
		var missing []string
		for _, k := range c.EnvNames {
			if ref := c.Refs[k]; strings.HasPrefix(ref, "op://") {
				if oc.Env == nil {
					oc.Env = map[string]string{}
				}
				oc.Env[k] = ref
			} else {
				missing = append(missing, k)
			}
		}
		missing = append(missing, c.HeaderNames...)
		if len(missing) > 0 {
			warn("connector %s needs secrets set here: %s (sb connector add %s ... again with them)", c.ID, strings.Join(missing, ", "), c.ID)
		}
		conns[c.ID] = oc
	}
	if len(conns) > 0 {
		if err := office.SaveConnectors(h, conns); err != nil {
			return err
		}
	}
	// What the source said, kept for reference (cost is a summary: never
	// counted against this office's caps).
	imp := filepath.Join(h.Root, "imported")
	mb, _ := json.MarshalIndent(m, "", "  ")
	if err := hive.WriteNoFollow(h.Root, filepath.Join(imp, "manifest.json"), append(mb, '\n'), 0o644); err != nil {
		return err
	}
	if m.Cost != nil {
		cb, _ := json.MarshalIndent(m.Cost, "", "  ")
		if err := hive.WriteNoFollow(h.Root, filepath.Join(imp, "cost.json"), append(cb, '\n'), 0o644); err != nil {
			return err
		}
	}
	if len(m.Skills) > 0 {
		var ns []string
		for _, s := range m.Skills {
			ns = append(ns, s.Name)
		}
		warn("skills to install again (by name): %s", strings.Join(ns, ", "))
	}
	return nil
}

// rewriteMessage renames the agents a hive message names.
func rewriteMessage(b []byte, rename func(string) string) []byte {
	var msg map[string]any
	if json.Unmarshal(b, &msg) != nil {
		return b
	}
	for _, k := range []string{"from", "to"} {
		if s, ok := msg[k].(string); ok {
			msg[k] = rename(s)
		}
	}
	if cc, ok := msg["cc"].([]any); ok {
		for i, v := range cc {
			if s, ok := v.(string); ok {
				cc[i] = rename(s)
			}
		}
	}
	out, err := json.MarshalIndent(msg, "", "  ")
	if err != nil {
		return b
	}
	return append(out, '\n')
}

// tasksForPlugin turns {"tasks":[..]} into sb's [..], assignees renamed.
func tasksForPlugin(b []byte, rename func(string) string) []byte {
	var doc struct {
		Tasks []map[string]any `json:"tasks"`
	}
	if json.Unmarshal(b, &doc) != nil {
		return b
	}
	for _, t := range doc.Tasks {
		if s, ok := t["assignee"].(string); ok && s != "" {
			t["assignee"] = rename(s)
		}
	}
	if doc.Tasks == nil {
		doc.Tasks = []map[string]any{}
	}
	out, err := json.MarshalIndent(doc.Tasks, "", "  ")
	if err != nil {
		return b
	}
	return append(out, '\n')
}

// importMemory loads memory.jsonl into the office's memory.db, keeping
// each row's agent (renamed), tags and time.
func importMemory(h *hive.Hive, stage string, rename func(string) string) error {
	raw, err := readRegular(filepath.Join(stage, "memory.jsonl"))
	if err != nil {
		return nil
	}
	mdb, err := memory.Open(memory.Path(h.Root))
	if err != nil {
		return err
	}
	mdb.Close()
	db, err := sql.Open("sqlite", "file:"+memory.Path(h.Root)+"?_pragma=busy_timeout(5000)")
	if err != nil {
		return err
	}
	defer db.Close()
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var r MemoryRow
		if json.Unmarshal([]byte(line), &r) != nil || strings.TrimSpace(r.Text) == "" {
			continue
		}
		if r.Created == "" {
			r.Created = time.Now().UTC().Format(time.RFC3339)
		}
		if _, err := tx.Exec(`INSERT INTO memories(agent, text, tags, created) VALUES (?,?,?,?)`, rename(r.Agent), r.Text, r.Tags, r.Created); err != nil {
			tx.Rollback()
			return err
		}
	}
	return tx.Commit()
}
