package guard

// Ported from test/sandbox-escapes.test.cjs and test/unsandboxed.test.cjs:
// the guard and withinPattern cases, and the "office down" hook cases as
// Offline() calls. The policies there came from HiveManager.guardFor and
// HIVE_GUARD; here they are built by hand the way HiveManager builds them
// (controlPaths: every agent's control files, the hive's bin/, the project's
// .claude/settings*.json). Not ported: Claude settings / bwrap / HiveManager
// spawn checks, the hook process's retry timing, "other events go on at
// once" (Stop never reaches the guard) and "office up: its answer is relayed"
// (the hook relay, not the guard).

import (
	"strings"
	"testing"
)

const escHome = "/tmp/md-escape-x"
const escUserHome = "/home/u"

type escFloor struct {
	project, root, dir string
}

func newEscFloor() escFloor {
	return escFloor{project: escHome + "/project", root: escHome + "/hive", dir: escHome + "/hive/agents/jim"}
}

// controls is HiveManager.controlPaths(root, cwd).
func (f escFloor) controls() []string {
	var out []string
	for _, c := range AgentControlFiles {
		out = append(out, f.root+"/agents/*/"+c)
	}
	out = append(out, f.root+"/bin", f.project+"/.claude/settings.json", f.project+"/.claude/settings.local.json")
	return out
}

func (f escFloor) policy(contained bool) Policy {
	return Policy{
		Cwd:       f.project,
		Roots:     []string{f.project, f.dir, f.root, "/tmp", escUserHome + "/.claude/projects"},
		Git:       true,
		Contained: contained,
		Controls:  f.controls(),
		Vars:      map[string]string{"TMPDIR": "/tmp", "TEMP": "/tmp", "TMP": "/tmp"},
	}
}

func TestGuardRefusesControlsEvenLetOut(t *testing.T) {
	f := newEscFloor()
	g := f.policy(false)
	pam := f.root + "/agents/pam/settings.json"
	shim := f.root + "/bin/cth-hook.cjs"
	for _, c := range []struct {
		tool  string
		input map[string]any
	}{
		{"Write", m("file_path", f.dir+"/settings.json")},
		{"Edit", m("file_path", pam)},
		{"Write", m("file_path", f.project+"/.claude/settings.local.json")},
		{"Bash", cmdIn(`echo x >> "` + shim + `"`)},
		{"Bash", cmdIn(`cd "` + f.root + `" && rm -rf bin`)},
		{"Bash", cmdIn(`mv "` + f.root + `/bin" /tmp/b`)},
		{"Bash", cmdIn(`ln -s "` + shim + `" "` + f.dir + `/x.cjs"`)},
		{"Bash", cmdIn(`node -e "require('fs').writeFileSync('` + shim + `', '')"`)},
	} {
		v := Check(c.tool, c.input, g, escUserHome, f.project)
		label := c.tool + " " + jsString(c.input["file_path"]) + jsString(c.input["command"])
		wantDeny(t, v, label)
		wantMatch(t, v, `control files`, label)
	}
	for _, c := range []struct {
		tool  string
		input map[string]any
	}{
		{"Write", m("file_path", f.project+"/src/a.ts")},
		{"Write", m("file_path", f.dir+"/memory.md")},
		{"Write", m("file_path", f.project+"/.claude/skills/x/SKILL.md")},
		{"Read", m("file_path", f.dir+"/settings.json")},
		{"Bash", cmdIn(`node "` + f.root + `/bin/sb-api.cjs" github GET /user`)},
		{"Bash", cmdIn(`cp "` + f.dir + `/settings.json" /tmp/s.json`)},
		{"Bash", cmdIn(`mv "` + f.dir + `/inbox/m.md" "` + f.dir + `/inbox/.done"/`)},
	} {
		wantAllow(t, Check(c.tool, c.input, g, escUserHome, f.project), c.tool+" "+jsString(c.input["file_path"])+jsString(c.input["command"]))
	}
}

func TestPatternStarIsOneFolderName(t *testing.T) {
	if !WithinPattern("/h/hive/agents/pam/settings.json", "/h/hive/agents/*/settings.json") {
		t.Error("pam settings")
	}
	if !WithinPattern("/h/hive/agents/pam/.gemini-hive/x.cjs", "/h/hive/agents/*/.gemini-hive") {
		t.Error("inside a pattern folder")
	}
	if WithinPattern("/h/hive/agents/settings.json", "/h/hive/agents/*/settings.json") {
		t.Error("* needs a folder")
	}
	if WithinPattern("/h/hive/agents/pam/sub/settings.json", "/h/hive/agents/*/settings.json") {
		t.Error("* is one folder")
	}
	if !WithinPattern(`C:\H\hive\agents\Pam\mcp.json`, "c:/h/hive/agents/*/mcp.json") {
		t.Error("drive paths are case-insensitive")
	}
}

// unsandboxed.test.cjs: run without sandbox, its control files still refused.
func TestUnsandboxedControlFilesStillRefused(t *testing.T) {
	f := newEscFloor()
	v := Check("Write", m("file_path", f.root+"/bin/cth-hook.cjs"), f.policy(true), escUserHome, f.project)
	wantMatch(t, v, `control files`, "hive bin shim")
}

// ─── the hook when the office does not answer ───────────────────────────────

func boolp(b bool) *bool { return &b }

func TestOfflineWritesOutsideOrControlsRefused(t *testing.T) {
	f := newEscFloor()
	p := f.policy(true)
	g := OfflinePolicy{Roots: p.Roots, Controls: p.Controls, Contained: boolp(true), Sandboxed: true}
	pre := func(tool string, input map[string]any) string {
		return Offline(tool, input, f.project, g, "jim", false, escUserHome)
	}
	out := pre("Write", m("file_path", escUserHome+"/escaped.txt"))
	if !strings.Contains(out, "outside your folders") || !strings.Contains(out, "did not answer") {
		t.Errorf("outside: %q", out)
	}
	if out := pre("Edit", m("file_path", f.dir+"/settings.json")); !strings.Contains(out, "control files") {
		t.Errorf("control: %q", out)
	}
	if out := pre("Write", m("file_path", f.project+"/a.ts")); out != "" {
		t.Errorf("inside: %q", out)
	}
	if out := pre("Edit", m("file_path", "src/b.ts")); out != "" {
		t.Errorf("relative to its cwd: %q", out)
	}
	if out := pre("Read", m("file_path", "/etc/hosts")); out != "" {
		t.Errorf("reads go ahead: %q", out)
	}
	if out := pre("mcp__memory__search", m("q", "x")); out != "" {
		t.Errorf("connections go ahead: %q", out)
	}
	// Not in the JS tests: a patch outside, read from the input's JSON.
	if out := pre("apply_patch", m("input", "*** Begin Patch\n*** Add File: ../../../evil.md\n+x\n*** End Patch")); !strings.Contains(out, "../../../evil.md is outside your folders") {
		t.Errorf("patch outside: %q", out)
	}
	// Absent `contained` counts as contained.
	if out := Offline("Write", m("file_path", "/etc/x"), f.project, OfflinePolicy{Roots: p.Roots}, "jim", false, escUserHome); !strings.Contains(out, "outside your folders") {
		t.Errorf("contained absent: %q", out)
	}
	if out := Offline("Write", m("file_path", "/etc/x"), f.project, OfflinePolicy{Roots: p.Roots, Contained: boolp(false)}, "jim", false, escUserHome); out != "" {
		t.Errorf("let out: %q", out)
	}
}

func TestOfflineShellOnlyWhereSandboxHolds(t *testing.T) {
	f := newEscFloor()
	boxed := OfflinePolicy{Roots: []string{f.project}, Controls: []string{}, Contained: boolp(true), Sandboxed: true}
	bare := OfflinePolicy{Roots: []string{f.project}, Controls: []string{}, Contained: boolp(true), Sandboxed: false}
	in := cmdIn("npm test")
	if out := Offline("Bash", in, f.project, boxed, "jim", false, escUserHome); out != "" {
		t.Errorf("boxed: %q", out)
	}
	if out := Offline("Bash", in, f.project, bare, "jim", false, escUserHome); !strings.Contains(out, "no OS sandbox") {
		t.Errorf("bare: %q", out)
	}
	if out := Offline("Bash", in, f.project, boxed, "jim", true, escUserHome); !strings.Contains(out, "could not be asked") {
		t.Errorf("a custodian waits on every call: %q", out)
	}
}

func TestOfflineNotAHiveAgentUntouched(t *testing.T) {
	if out := Offline("Write", m("file_path", "/etc/x"), "", OfflinePolicy{}, "", false, ""); out != "" {
		t.Errorf("no AGENT_ID: not a hive agent: %q", out)
	}
}
