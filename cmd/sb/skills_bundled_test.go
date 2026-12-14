package main

// The bundled skills came from the original app, whose agents have other
// tools. An agent that follows a skill naming a command, tool or variable
// it does not have fails, so every one of them is checked here against what
// sb really gives an agent.

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/office"
	"scranton-branch-herdr/internal/skills"
)

// offered is what an agent has: its pane's variables, its MCP tools, the
// bundled skills and the programs a skill may call.
type offered struct {
	vars, tools, skills, programs map[string]bool
}

var (
	varRe   = regexp.MustCompile(`\$\{?([A-Z][A-Z0-9_]*)`)
	bareVar = regexp.MustCompile("`([A-Z]+_[A-Z0-9_]+)`")
	toolRe  = regexp.MustCompile(`\b((?:hive|memory|hire|integration)_[a-z]+)\b`)
	slashRe = regexp.MustCompile("[`\\s,(]/([A-Za-z][A-Za-z0-9-]*)[`,)]")
	inline  = regexp.MustCompile("`([a-z][a-z0-9-]*) [^`]+`")
	// What the original app's agents have and sb's do not.
	absent = regexp.MustCompile(`(?i)\bslack\b|knowledge graph|\bkg[-_]|\bmempalace\b|loopback|\bcth-|electron|slash commands\.md`)
)

// missing lists what a skill names and the agent does not have.
func missing(md, skillsDir string, o offered) []string {
	var out []string
	add := func(kind, s string) { out = append(out, kind+" "+s) }
	for _, m := range append(varRe.FindAllStringSubmatch(md, -1), bareVar.FindAllStringSubmatch(md, -1)...) {
		if !o.vars[m[1]] {
			add("variable", m[1])
		}
	}
	for _, m := range toolRe.FindAllStringSubmatch(md, -1) {
		if !o.tools[m[1]] {
			add("tool", m[1])
		}
	}
	for _, m := range slashRe.FindAllStringSubmatch(md, -1) {
		if !o.skills[m[1]] {
			add("skill", "/"+m[1])
		}
	}
	for _, m := range absent.FindAllString(md, -1) {
		add("not in sb:", m)
	}
	program := func(line string) {
		f := strings.Fields(line)
		if len(f) == 0 || strings.HasPrefix(f[0], "#") {
			return
		}
		if !o.programs[f[0]] {
			add("command", f[0])
		}
		if (f[0] == "sb" || f[0] == `"$SB_BIN"`) && len(f) > 1 && commands[f[1]].run == nil {
			add("command", "sb "+f[1])
		}
	}
	for i, block := range strings.Split(md, "```") {
		if i%2 == 1 {
			if body, ok := strings.CutPrefix(block, "bash\n"); ok {
				for _, l := range strings.Split(body, "\n") {
					program(l)
				}
			}
			continue
		}
		for _, m := range inline.FindAllStringSubmatch(block, -1) {
			program(strings.Trim(m[0], "`"))
		}
	}
	for _, m := range regexp.MustCompile(`\$SB_SKILLS_DIR/([A-Za-z0-9._/-]+)`).FindAllStringSubmatch(md, -1) {
		if _, err := os.Stat(filepath.Join(skillsDir, m[1])); err != nil {
			add("file", m[1])
		}
	}
	return out
}

func TestBundledSkillsNameOnlyWhatAgentsHave(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	h := memHive(t)
	cwd := t.TempDir()
	pr, err := office.Prepare(h, office.HireOpts{Name: "god", Kind: "claude", Cwd: cwd, SbBin: "/x/sb", Unsafe: true, Orchestrator: true})
	if err != nil {
		t.Fatal(err)
	}
	o := offered{vars: map[string]bool{}, tools: map[string]bool{"integration_list": true, "integration_request": true},
		skills: map[string]bool{}, programs: map[string]bool{`"$SB_BIN"`: true, "curl": true, "date": true, "sb": true}}
	for k := range pr.Env {
		o.vars[k] = true
	}
	for _, tl := range mcpServer(herdr.New(), h, "god").Tools {
		o.tools[tl.Name] = true
	}
	bundled := skills.Bundled()
	for _, b := range bundled {
		o.skills[b.Dir] = true
	}
	if len(bundled) < 10 || !o.tools["hive_reply"] || !o.vars["SB_SKILLS_DIR"] {
		t.Fatalf("setup: %d skills, tools %v, vars %v", len(bundled), o.tools, o.vars)
	}
	dir := skills.AgentSkillsDir(h, "god")
	err = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.Name() != "SKILL.md" {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if m := missing(string(b), dir, o); len(m) > 0 {
			t.Errorf("%s names what an agent does not have: %v", filepath.Base(filepath.Dir(p)), m)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// The check itself: what the skills said before they were adapted.
	for text, want := range map[string]string{
		"run `node \"$KG_CLI\" search x`":                         "variable KG_CLI",
		"`AGENT_ID` is your id":                                   "variable AGENT_ID",
		"reply to the Slack thread":                               "not in sb: Slack",
		"`mempalace wake-up` for a digest":                        "command mempalace",
		"use `hive_kanban`":                                       "tool hive_kanban",
		"```bash\nnode x.mjs\n```":                                "command node",
		"see `/nosuch`":                                           "skill /nosuch",
		"```bash\nsb nosuch\n```":                                 "command sb nosuch",
		"```bash\ncurl \"$SB_SKILLS_DIR/temporal/gone.mjs\"\n```": "file temporal/gone.mjs",
	} {
		if got := strings.Join(missing(text, dir, o), "; "); !strings.Contains(got, want) {
			t.Errorf("%q: got %q, want %q", text, got, want)
		}
	}
}
