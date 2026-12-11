package skills

// Per-agent sync: on every start, hive/.skills/<agent>/ is made to hold the
// bundled skills plus the office skills that reach the agent, as a Claude
// Code plugin folder:
//
//	hive/.skills/<agent>/.claude-plugin/plugin.json   {"name":"office"}
//	hive/.skills/<agent>/skills/<dir>/SKILL.md ...
//	hive/.skills/<agent>/.sb-skills.json               sha256 of what sb wrote
//
// Idempotent: a file already holding the wanted bytes is not touched. A file
// whose bytes are no longer what sb wrote was changed by the human: that
// skill is left exactly as it is (never overwritten, never removed) and
// reported as kept. The folder is outside every agent's writable set, so an
// agent cannot plant a skill (or a plugin hook) for its next session.
//
// Placement per engine (the original's skillReach: only Claude Code reads
// SKILL.md folders natively there; Codex now does too):
//   - claude: --plugin-dir hive/.skills/<agent> (skills load as office:<name>);
//   - codex:  a copy in its own CODEX_HOME/skills (rewritten every start);
//   - others: a short skills index in the role prompt, pointing at the files.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"

	"scranton-branch-herdr/internal/hive"
)

// PluginName is the plugin the agent's skills load under in Claude Code.
const PluginName = "office"

const manifestName = ".sb-skills.json"

// AgentRoot is hive/.skills/<agent> (the Claude Code plugin folder).
func AgentRoot(h *hive.Hive, agent string) string { return filepath.Join(h.Root, ".skills", agent) }

// AgentSkillsDir is hive/.skills/<agent>/skills.
func AgentSkillsDir(h *hive.Hive, agent string) string {
	return filepath.Join(AgentRoot(h, agent), "skills")
}

// Synced is what one sync did.
type Synced struct {
	Root    string
	Dir     string // the skills folder
	Skills  []Info // what the agent has now
	Kept    []string
	Wrote   int
	Removed int
}

type manifest struct {
	Files map[string]string `json:"files"` // "<dir>/<rel>" -> sha256
}

type wantFile struct {
	data []byte
	perm os.FileMode
}

func sum(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

// bundledRewrite: the bundled skills name their helper under the original
// app's layout; here they live in $SB_SKILLS_DIR.
func bundledRewrite(b []byte) []byte {
	s := strings.ReplaceAll(string(b), "$AGENT_DIR/.claude/skills/", "$SB_SKILLS_DIR/")
	return []byte(s)
}

// wanted: every file the agent should have, by "<dir>/<rel>".
func wanted(h *hive.Hive, agent string) (map[string]wantFile, []Info, error) {
	out := map[string]wantFile{}
	var infos []Info
	o, err := Load(h)
	if err != nil {
		return nil, nil, err
	}
	for _, b := range Bundled() {
		if _, shadow := o.Skills[b.Dir]; shadow {
			continue
		}
		base := "bundled/" + b.Dir
		_ = fs.WalkDir(bundledFS, base, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			data, rerr := fs.ReadFile(bundledFS, p)
			if rerr != nil {
				return nil
			}
			perm := os.FileMode(0o644)
			if strings.HasPrefix(string(data), "#!") {
				perm = 0o755
			}
			out[b.Dir+"/"+strings.TrimPrefix(p, base+"/")] = wantFile{bundledRewrite(data), perm}
			return nil
		})
		infos = append(infos, b)
	}
	keys := make([]string, 0, len(o.Skills))
	for k := range o.Skills {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		e := o.Skills[k]
		if !e.Reaches(agent) {
			continue
		}
		src := filepath.Join(StoreDir(h), k)
		files, err := readTree(h.Root, src)
		if err != nil {
			continue // a broken store copy must not block a start
		}
		md, ok := files["SKILL.md"]
		if !ok {
			continue
		}
		for rel, f := range files {
			out[k+"/"+rel] = f
		}
		_, desc := Frontmatter(string(md.data))
		infos = append(infos, Info{Name: orStr(e.Name, k), Dir: k, Description: desc, Scope: "office", Agents: e.Agents, Source: e.Source})
	}
	return out, infos, nil
}

// readTree reads every regular file under dir (inside root), no-follow:
// links and special files are skipped.
func readTree(root, dir string) (map[string]wantFile, error) {
	out := map[string]wantFile{}
	var walk func(abs, rel string, depth int) error
	walk = func(abs, rel string, depth int) error {
		if depth > maxFolderDepth {
			return nil
		}
		ents, err := hive.ReadDirNoFollow(root, abs)
		if err != nil {
			return err
		}
		for _, e := range ents {
			r := e.Name()
			if rel != "" {
				r = rel + "/" + e.Name()
			}
			if SafeRelPath(r) != r {
				continue
			}
			p := filepath.Join(abs, e.Name())
			st, err := os.Lstat(p)
			if err != nil {
				continue
			}
			switch {
			case st.IsDir():
				if err := walk(p, r, depth+1); err != nil {
					return err
				}
			case st.Mode().IsRegular():
				b, err := hive.ReadNoFollow(root, p)
				if err != nil {
					continue
				}
				out[r] = wantFile{b, st.Mode().Perm() & 0o755}
			}
		}
		return nil
	}
	return out, walk(dir, "", 0)
}

func (s Synced) has(dir string) bool {
	for _, k := range s.Kept {
		if k == dir {
			return true
		}
	}
	return false
}

// Sync brings hive/.skills/<agent> up to date (see the file comment).
func Sync(h *hive.Hive, agent string) (*Synced, error) {
	if !hive.NameRe.MatchString(agent) {
		return nil, fmt.Errorf("bad agent name %q", agent)
	}
	root := AgentRoot(h, agent)
	dir := AgentSkillsDir(h, agent)
	if err := hive.SafeDir(h.Root, dir, true); err != nil {
		return nil, err
	}
	want, infos, err := wanted(h, agent)
	if err != nil {
		return nil, err
	}
	var man manifest
	if b, err := hive.ReadNoFollow(h.Root, filepath.Join(root, manifestName)); err == nil {
		_ = json.Unmarshal(b, &man)
	}
	if man.Files == nil {
		man.Files = map[string]string{}
	}
	cur := func(key string) (string, bool) {
		b, err := hive.ReadNoFollow(h.Root, filepath.Join(dir, filepath.FromSlash(key)))
		if err != nil {
			return "", false
		}
		return sum(b), true
	}
	skillOf := func(key string) string { d, _, _ := strings.Cut(key, "/"); return d }

	// A skill is the human's once any file of it differs from what sb
	// wrote, or a file sb is about to write is there with other bytes.
	modified := map[string]bool{}
	for key, old := range man.Files {
		if got, ok := cur(key); ok && got != old {
			modified[skillOf(key)] = true
		}
	}
	for key, f := range want {
		if _, known := man.Files[key]; known {
			continue
		}
		if got, ok := cur(key); ok && got != sum(f.data) {
			modified[skillOf(key)] = true
		}
	}
	res := &Synced{Root: root, Dir: dir}
	next := manifest{Files: map[string]string{}}
	for key, old := range man.Files {
		if modified[skillOf(key)] {
			next.Files[key] = old // still sb's record, the human's bytes stay
		}
	}
	keys := make([]string, 0, len(want))
	for k := range want {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if modified[skillOf(key)] {
			continue
		}
		f := want[key]
		hs := sum(f.data)
		if got, ok := cur(key); !ok || got != hs {
			if err := hive.WriteNoFollow(h.Root, filepath.Join(dir, filepath.FromSlash(key)), f.data, f.perm); err != nil {
				return nil, err
			}
			res.Wrote++
		}
		next.Files[key] = hs
	}
	// Taken away: delete what sb wrote (unchanged), then empty folders.
	gone := map[string]bool{}
	for key := range man.Files {
		if _, keep := want[key]; keep || modified[skillOf(key)] {
			continue
		}
		p := filepath.Join(dir, filepath.FromSlash(key))
		if err := hive.SafeDir(h.Root, filepath.Dir(p), false); err == nil {
			if st, err := os.Lstat(p); err == nil && st.Mode().IsRegular() {
				_ = os.Remove(p)
				res.Removed++
			}
		}
		gone[skillOf(key)] = true
	}
	for d := range gone {
		removeEmptyDirs(filepath.Join(dir, d))
	}
	for d := range modified {
		res.Kept = append(res.Kept, d)
	}
	sort.Strings(res.Kept)
	for _, in := range infos {
		if !res.has(in.Dir) {
			res.Skills = append(res.Skills, in)
		}
	}
	// A kept skill is still the agent's (the human's version of it).
	for _, d := range res.Kept {
		if _, err := os.Lstat(filepath.Join(dir, d, "SKILL.md")); err == nil {
			b, _ := hive.ReadNoFollow(h.Root, filepath.Join(dir, d, "SKILL.md"))
			n, desc := Frontmatter(string(b))
			res.Skills = append(res.Skills, Info{Name: orStr(n, d), Dir: d, Description: desc, Scope: "kept"})
		}
	}
	plugin, _ := json.MarshalIndent(map[string]string{"name": PluginName, "description": "Scranton Branch office skills (written by sb on every start)"}, "", "  ")
	if err := hive.WriteNoFollow(h.Root, filepath.Join(root, ".claude-plugin", "plugin.json"), append(plugin, '\n'), 0o644); err != nil {
		return nil, err
	}
	mb, _ := json.MarshalIndent(next, "", "  ")
	if err := hive.WriteNoFollow(h.Root, filepath.Join(root, manifestName), append(mb, '\n'), 0o644); err != nil {
		return nil, err
	}
	return res, nil
}

// removeEmptyDirs removes dir and its subfolders when they hold nothing.
func removeEmptyDirs(dir string) {
	st, err := os.Lstat(dir)
	if err != nil || !st.IsDir() {
		return
	}
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		if e.IsDir() {
			removeEmptyDirs(filepath.Join(dir, e.Name()))
		}
	}
	_ = os.Remove(dir) // fails while not empty: that is the point
}

// CopyTo copies the agent's synced skills into dst (inside the hive), for
// an engine that reads skills from its own folder (codex: CODEX_HOME/skills).
func CopyTo(h *hive.Hive, s *Synced, dst string) error {
	files, err := readTree(h.Root, s.Dir)
	if err != nil {
		return err
	}
	for rel, f := range files {
		if err := hive.WriteNoFollow(h.Root, filepath.Join(dst, filepath.FromSlash(rel)), f.data, f.perm); err != nil {
			return err
		}
	}
	return nil
}

// Index is the prompt line about the agent's skills. native: the CLI
// loads them itself (one line); else a short list to read on demand.
func Index(s *Synced, native bool) string {
	if s == nil || len(s.Skills) == 0 {
		return ""
	}
	names := make([]string, 0, len(s.Skills))
	for _, in := range s.Skills {
		names = append(names, in.Dir)
	}
	if native {
		return fmt.Sprintf("SKILLS: %d office skills are loaded (%s); their files are in %s.", len(names), clipList(names, 12), s.Dir)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "SKILLS: before a task one of these fits, read its SKILL.md in %s/<name>/ and follow it:", s.Dir)
	for i, in := range s.Skills {
		if i == 30 {
			fmt.Fprintf(&b, " (+%d more)", len(s.Skills)-30)
			break
		}
		fmt.Fprintf(&b, " %s (%s);", in.Dir, hive.Clean(orStr(in.Description, in.Name), 90))
	}
	return strings.TrimSuffix(b.String(), ";") + "."
}

func clipList(xs []string, n int) string {
	if len(xs) <= n {
		return strings.Join(xs, ", ")
	}
	return strings.Join(xs[:n], ", ") + fmt.Sprintf(", +%d more", len(xs)-n)
}

// openNoFollow opens a regular file without following a link.
func openNoFollow(p string) (*os.File, error) {
	f, err := os.OpenFile(p, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		f.Close()
		return nil, errors.New("not a regular file")
	}
	return f, nil
}
