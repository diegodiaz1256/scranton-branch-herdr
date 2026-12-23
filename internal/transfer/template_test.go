package transfer

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
	"scranton-branch-herdr/internal/policy"
)

func TestTemplate(t *testing.T) {
	t.Setenv("SB_HOME", t.TempDir())
	open := func(name string) *hive.Hive {
		h, err := hive.Open(filepath.Join(t.TempDir(), name, "hive"))
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	a, b := open("a"), open("b")
	if err := a.UpdateOffice(func(o *hive.Office) {
		o.Project, o.Workspace, o.Instructions, o.CostCapUSD = "/home/u/a", "w1", "Answer in Spanish.", 5
		o.GodPowers = &hive.GodPowers{Start: true, Fire: true}
		o.RoleModels = map[string]map[string]hive.RoleModel{"hire": {"claude": {Model: "sonnet"}}}
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := policy.Save(a, policy.Template(), "test"); err != nil {
		t.Fatal(err)
	}
	conn := func(agents ...string) office.Connector {
		c := office.Connector{Preset: "github", Command: "npx", Args: []string{"-y", "@modelcontextprotocol/server-github@1.0.0"}, Env: map[string]string{"GITHUB_PERSONAL_ACCESS_TOKEN": "ghp_supersecretvalue"}}
		c.SetAgents(agents)
		return c
	}
	ref := conn("jim")
	ref.Env = map[string]string{"GITHUB_PERSONAL_ACCESS_TOKEN": "op://Dev/gh/token"}
	if err := office.SaveConnectors(a, map[string]office.Connector{"all": conn("*"), "jims": ref, "gods": conn("god")}); err != nil {
		t.Fatal(err)
	}
	if err := a.UpdateOffice(func(o *hive.Office) { o.Orchestrator = "god" }); err != nil {
		t.Fatal(err)
	}
	if err := office.SetGitRules(a, "jim", []office.GitRule{{Host: "git.example.com", Repo: "team/app", Mode: "write", Refs: []string{"sb/jim/*"}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := SaveTemplate(a, "Bad Name", "", "", false); err == nil {
		t.Fatal("name")
	}
	if _, err := SaveTemplate(a, "web", "our web projects", "jim", false); err != nil {
		t.Fatal(err)
	}
	if _, err := SaveTemplate(a, "web", "", "", false); err == nil {
		t.Fatal("replaced without force")
	}
	raw, _ := os.ReadFile(filepath.Join(templatesDir(), "web.json"))
	if strings.Contains(string(raw), "supersecret") || strings.Contains(string(raw), "/home/u/a") {
		t.Fatal("a secret or the project went in")
	}
	if st, _ := os.Stat(filepath.Join(templatesDir(), "web.json")); st.Mode().Perm() != 0o600 {
		t.Fatal(st.Mode())
	}

	tm, err := LoadTemplate("web")
	if err != nil {
		t.Fatal(err)
	}
	if err := b.UpdateOffice(func(o *hive.Office) { o.Project, o.Workspace, o.Orchestrator = "/home/u/b", "w9", "boss" }); err != nil {
		t.Fatal(err)
	}
	if err := office.SaveConnectors(b, map[string]office.Connector{"all": {Command: "mine"}}); err != nil {
		t.Fatal(err)
	}
	notes, err := ApplyTemplate(b, tm, "test")
	if err != nil {
		t.Fatal(err)
	}
	o := b.Office()
	if o.Project != "/home/u/b" || o.Workspace != "w9" || o.Orchestrator != "boss" || o.Instructions != "Answer in Spanish." || o.CostCapUSD != 5 || !o.Powers().Fire || o.RoleModels["hire"]["claude"].Model != "sonnet" {
		t.Fatalf("%+v", o)
	}
	if !policy.Active(b) {
		t.Fatal("no policy")
	}
	m, _ := office.LoadConnectors(b)
	if m["all"].Command != "mine" {
		t.Fatal("its own connector was replaced")
	}
	// jim's grant is not another jim's; the orchestrator's follows its name.
	if m["jims"].Allowed("jim") || m["jims"].Allowed("boss") || m["jims"].Env["GITHUB_PERSONAL_ACCESS_TOKEN"] != "op://Dev/gh/token" {
		t.Fatalf("%+v", m["jims"])
	}
	if !m["gods"].Allowed("boss") || m["gods"].Allowed("god") || m["gods"].Allowed("jim") {
		t.Fatalf("%+v", m["gods"])
	}
	if s := strings.Join(notes, "\n"); !strings.Contains(s, "gods needs secrets") || !strings.Contains(s, "all: this office has one already") {
		t.Fatal(s)
	}
	if g := office.LoadAccess(b).GitNew; len(g) != 1 || g[0].Refs[0] != "sb/<agent>/*" {
		t.Fatalf("%+v", g)
	}
	if s := strings.Join(tm.Lines(), "\n"); !strings.Contains(s, "git.example.com:team/app write") && !strings.Contains(s, "team/app") {
		t.Fatal(s)
	}
	if err := RemoveTemplate("web"); err != nil || len(Templates()) != 0 {
		t.Fatal(err)
	}
}
