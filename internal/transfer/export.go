package transfer

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"scranton-branch-herdr/internal/cost"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/memory"
	"scranton-branch-herdr/internal/office"
)

// member is one archive file: its bytes, or a file on disk to read.
type member struct {
	path string
	data []byte
	src  string
}

// bundle is what an export writes: the manifest, then the members.
type bundle struct {
	m        Manifest
	members  []member
	memory   []MemoryRow
	red      Redactor
	warnings []string
}

func (b *bundle) warn(format string, a ...any) {
	b.warnings = append(b.warnings, fmt.Sprintf(format, a...))
}

// addFile adds a file from disk when it exists (a link is skipped).
func (b *bundle) addFile(archPath, src string) {
	st, err := os.Lstat(src)
	if err != nil {
		return
	}
	if !st.Mode().IsRegular() {
		b.warn("%s skipped: not a regular file", archPath)
		return
	}
	if !SafeRel(archPath) {
		b.warn("%s skipped: a name another system cannot hold", archPath)
		return
	}
	if st.Size() > MaxFileBytes {
		b.warn("%s skipped: over %d MiB", archPath, MaxFileBytes>>20)
		return
	}
	b.members = append(b.members, member{path: archPath, src: src})
}

// addTree adds every regular file below dir under archDir.
func (b *bundle) addTree(archDir, dir string) {
	files, skipped := walkFiles(dir)
	for _, s := range skipped {
		b.warn("%s/%s skipped", archDir, s)
	}
	for _, f := range files {
		b.addFile(archDir+"/"+f, filepath.Join(dir, filepath.FromSlash(f)))
	}
}

// addMail adds an agent's mail folders (inbox/, inbox/.done/, outbox/.sent/).
func (b *bundle) addMail(id, agentDir string) {
	for _, box := range []string{"pending", "read", "sent"} {
		dir := filepath.Join(agentDir, filepath.FromSlash(mailBoxes[box]))
		ents, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range ents {
			if e.Type().IsRegular() && msgFileRe.MatchString(e.Name()) {
				b.addFile(path.Join("hive/agents", id, "mail", box, e.Name()), filepath.Join(dir, e.Name()))
			}
		}
	}
}

// addAgentFiles adds an agent's identity, memory, handoff and activity.
func (b *bundle) addAgentFiles(id, agentDir string) {
	names := make([]string, 0, len(agentFiles))
	for f := range agentFiles {
		names = append(names, f)
	}
	sort.Strings(names)
	for _, f := range names {
		b.addFile(path.Join("hive/agents", id, f), filepath.Join(agentDir, f))
	}
	b.addMail(id, agentDir)
}

// tasksCanonical turns a tasks.json (sb's [..] or the app's {"tasks":[..]})
// into {"tasks":[..]}; unparseable text is kept as it is.
func tasksCanonical(raw []byte) []byte {
	var arr []any
	if json.Unmarshal(raw, &arr) == nil {
		out, _ := json.MarshalIndent(map[string]any{"tasks": nonNil(arr)}, "", "  ")
		return append(out, '\n')
	}
	return raw
}

func nonNil(a []any) []any {
	if a == nil {
		return []any{}
	}
	return a
}

// write writes the archive: manifest.json first, memory.jsonl, then the
// members, every text file scrubbed of secrets.
func (b *bundle) write(w io.Writer) error {
	sort.Strings(b.m.RequiredSecrets)
	b.m.Memory.Rows = len(b.memory)
	if b.m.Memory.Kind == "" {
		b.m.Memory.Kind = "none"
	}
	mb, err := json.MarshalIndent(b.m, "", "  ")
	if err != nil {
		return err
	}
	aw := newWriter(w)
	if err := aw.file("manifest.json", []byte(b.red.Text(string(mb))+"\n")); err != nil {
		return err
	}
	if len(b.memory) > 0 {
		var buf bytes.Buffer
		for _, r := range b.memory {
			line, _ := json.Marshal(r)
			buf.Write(line)
			buf.WriteByte('\n')
		}
		if err := aw.file("memory.jsonl", []byte(b.red.Text(buf.String()))); err != nil {
			return err
		}
	}
	for _, m := range b.members {
		data := m.data
		if data == nil {
			d, err := readRegular(m.src)
			if err != nil {
				b.warn("%s skipped: %v", m.path, err)
				continue
			}
			data = d
			if m.path == "hive/tasks.json" {
				data = tasksCanonical(data)
			}
		}
		if utf8.Valid(data) && !bytes.Contains(data, []byte{0}) {
			data = []byte(b.red.Text(string(data)))
		} else if b.red.Holds(data) {
			b.warn("%s skipped: it holds a secret value", m.path)
			continue
		}
		if err := aw.file(m.path, data); err != nil {
			return err
		}
	}
	return aw.close()
}

// osName is the source OS in the app's words.
func osName() string {
	if runtime.GOOS == "windows" {
		return "win32"
	}
	return runtime.GOOS
}

// ExportPlugin writes sb's office h to w. Warnings say what was left out.
func ExportPlugin(h *hive.Hive, w io.Writer, version string) (*Manifest, []string, error) {
	b, err := pluginBundle(h, version)
	if err != nil {
		return nil, nil, err
	}
	if err := b.write(w); err != nil {
		return nil, b.warnings, err
	}
	return &b.m, b.warnings, nil
}

func pluginBundle(h *hive.Hive, version string) (*bundle, error) {
	if _, err := os.Stat(filepath.Join(h.Root, "office.json")); err != nil && len(h.Members()) == 0 {
		return nil, fmt.Errorf("%s is not an office", h.Root)
	}
	o := h.Office()
	name := o.Name
	if name == "" {
		name = h.Name()
	}
	b := &bundle{}
	b.m = Manifest{
		Spec:       Spec,
		ExportedAt: time.Now().UTC().Format(time.RFC3339),
		Source:     Source{App: "plugin", Version: version, OS: osName()},
		Office: Office{Name: name, Project: o.Project, Orchestrator: o.Orchestrator, Model: o.Model,
			Caps: Caps{CostCapUSD: o.CostCapUSD, OfficeCapUSD: o.OfficeCapUSD, TokenCap: o.TokenCap}},
		Agents: []Agent{},
	}
	// Connectors first: their secret values seed the redactor.
	conns, err := office.LoadConnectors(h)
	if err != nil {
		b.warn("connectors not read: %v", err)
	}
	ids := office.ConnectorIDs(conns)
	for _, id := range ids {
		c := conns[id]
		for _, v := range c.Env {
			b.red.Add(v)
		}
		for _, v := range c.Headers {
			b.red.Add(v)
		}
	}
	need := map[string]bool{}
	pending := map[string]Connector{}
	if raw, err := readRegular(filepath.Join(h.Root, "imported", "manifest.json")); err == nil {
		var im Manifest
		if json.Unmarshal(raw, &im) == nil {
			for _, c := range im.Connectors {
				pending[c.ID] = c
			}
			for _, k := range im.RequiredSecrets {
				need[k] = true // office secrets the source had (its env vars)
			}
		}
	}
	for _, id := range ids {
		c := conns[id]
		e := Connector{ID: id, Type: c.Type, Command: c.Command, Args: SafeArgs(c.Args, &b.red), URL: SafeURL(c.URL), Agents: c.Agents, Note: b.red.Text(c.Note)}
		for k, v := range c.Env {
			e.EnvNames = append(e.EnvNames, k)
			if strings.HasPrefix(v, "op://") {
				if e.Refs == nil {
					e.Refs = map[string]string{}
				}
				e.Refs[k] = v
			} else {
				need[k] = true
			}
		}
		for k := range c.Headers {
			e.HeaderNames = append(e.HeaderNames, k)
			need[k] = true
		}
		// Names an import asked for and nobody set yet are still needed.
		if prev, ok := pending[id]; ok {
			for _, k := range prev.EnvNames {
				if _, set := c.Env[k]; !set {
					e.EnvNames = append(e.EnvNames, k)
					need[k] = true
				}
			}
			for _, k := range prev.HeaderNames {
				if _, set := c.Headers[k]; !set {
					e.HeaderNames = append(e.HeaderNames, k)
					need[k] = true
				}
			}
		}
		sort.Strings(e.EnvNames)
		sort.Strings(e.HeaderNames)
		b.m.Connectors = append(b.m.Connectors, e)
	}
	for k := range need {
		b.m.RequiredSecrets = append(b.m.RequiredSecrets, k)
	}
	for _, n := range h.Members() {
		r, err := h.Role(n)
		if err != nil {
			b.warn("agent %s skipped: %v", n, err)
			continue
		}
		a := Agent{ID: n, Name: n, Role: r.Role, Goal: r.Goal, Provider: ProviderFor(r.Kind), Orchestrator: r.Orchestrator || n == o.Orchestrator, Sandbox: "default"}
		if r.Sandbox == "none" {
			a.Sandbox = "none"
		}
		cwd := r.Cwd
		if s, err := office.LoadSpec(h, n); err == nil {
			a.Model, a.Worktree = s.Opts.Model, s.Opts.Worktree
			if s.Cwd != "" && !s.Opts.Worktree {
				cwd = s.Cwd
			}
		}
		if a.Orchestrator && a.Model == "" {
			a.Model = o.Model
		}
		if a.Orchestrator {
			a.Cwd = PhAgent
		} else {
			a.Cwd = ToPlaceholder(cwd, o.Project, h.AgentDir(n), "")
		}
		b.m.Agents = append(b.m.Agents, a)
		b.addAgentFiles(n, h.AgentDir(n))
	}
	b.addFile("hive/board.md", filepath.Join(h.Root, "board.md"))
	b.addFile("hive/tasks.json", filepath.Join(h.Root, "tasks.json"))
	b.addTree("hive/research", filepath.Join(h.Root, "research"))
	b.m.Skills = readSkills(filepath.Join(h.Root, "skills", "office.json"))
	if _, err := os.Stat(cost.DBPath(h.Root)); err == nil {
		if st, err := cost.OpenStore(h.Root); err == nil {
			rows, _ := st.ByAgent("")
			st.Close()
			c := &Cost{}
			for _, r := range rows {
				c.TotalUSD += r.USD
				c.Agents = append(c.Agents, CostRow{ID: r.Agent, USD: r.USD, Input: r.Usage.Input, Output: r.Usage.Output,
					CacheRead: r.Usage.CacheRead, CacheWrite: r.Usage.CacheWrite, Models: r.Models})
			}
			if len(c.Agents) > 0 {
				b.m.Cost = c
			}
		}
	}
	if rows, err := readMemoryRows(memory.Path(h.Root)); err != nil {
		b.warn("office memory not read: %v", err)
	} else if len(rows) > 0 {
		b.memory = rows
		b.m.Memory.Kind = "fts"
	}
	b.m.Notes = append(b.m.Notes, "Session ids are not carried: every agent starts a fresh session with its memory, identity and mail.")
	return b, nil
}

// readSkills reads a skills/office.json in either program's shape.
func readSkills(p string) []Skill {
	raw, err := readRegular(p)
	if err != nil {
		return nil
	}
	var f struct {
		Skills map[string]struct {
			Name   string   `json:"name"`
			Owner  string   `json:"owner"`
			Source string   `json:"source"`
			URL    string   `json:"url"`
			Agents []string `json:"agents"`
		} `json:"skills"`
	}
	if json.Unmarshal(raw, &f) != nil {
		return nil
	}
	var out []Skill
	for key, s := range f.Skills {
		n := s.Name
		if n == "" {
			n = key
		}
		src := s.Source
		if src == "" {
			src = s.URL
		}
		out = append(out, Skill{Name: n, Owner: s.Owner, Source: SafeURL(src), Agents: s.Agents})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// readMemoryRows reads sb's memory.db rows, oldest first (none: nil).
func readMemoryRows(p string) ([]MemoryRow, error) {
	if _, err := os.Stat(p); err != nil {
		return nil, nil
	}
	db, err := sql.Open("sqlite", "file:"+p+"?_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	defer db.Close()
	rows, err := db.Query(`SELECT agent, text, tags, created FROM memories ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MemoryRow
	for rows.Next() {
		var r MemoryRow
		if err := rows.Scan(&r.Agent, &r.Text, &r.Tags, &r.Created); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
