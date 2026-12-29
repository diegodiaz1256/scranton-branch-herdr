package office

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/policy"
	"scranton-branch-herdr/internal/sandbox"
)

const mailHidePolicy = `
name: T
default_label: public
levels:
  - name: public
  - name: confidential
    mail_down: pseudonymize
`

// An agent cannot read a folder labelled above it, the mail of an agent
// cleared above it, nor the human's: a restored mail placeholder there would be readable to it. In the
// real sandbox (bwrap or seatbelt, as a pane runs it) and in Claude Code's denyRead.
func TestHigherMailHiddenInSandbox(t *testing.T) {
	if k, _ := sandbox.Available(); k == sandbox.None || sandbox.Probe() != nil {
		t.Skip("no usable OS sandbox here")
	}
	// Outside /tmp: the sandbox mounts an empty /tmp of its own.
	home, _ := os.UserHomeDir()
	base, err := os.MkdirTemp(home, ".sb-mailhide-")
	if err != nil {
		t.Skip(err)
	}
	t.Cleanup(func() { os.RemoveAll(base) })
	t.Setenv("SB_HOME", filepath.Join(base, "state"))
	t.Setenv("SB_AGENT", "")
	h, err := hive.Open(filepath.Join(base, "hive"))
	if err != nil {
		t.Fatal(err)
	}
	proj := filepath.Join(base, "proj")
	_ = os.MkdirAll(proj, 0o755)
	_ = h.SetOffice(hive.Office{Orchestrator: "god"})
	for _, a := range []string{"god", "pub", "pubc", "conf"} {
		if err := h.EnsureAgent(hive.Role{Name: a, Kind: "claude", Cwd: proj, Orchestrator: a == "god"}); err != nil {
			t.Fatal(err)
		}
	}
	p, err := policy.Parse([]byte(mailHidePolicy))
	if err != nil {
		t.Fatal(err)
	}
	// A folder labelled above it: hidden from its shell too, not only from
	// its file tools.
	labelled := filepath.Join(base, "finance")
	_ = os.MkdirAll(labelled, 0o755)
	_ = os.WriteFile(filepath.Join(labelled, "q3.txt"), []byte("salaries"), 0o644)
	p.Labels.Paths = []policy.PathLabel{{Glob: labelled, Level: "confidential"}}
	if _, err := policy.Save(h, p, "t"); err != nil {
		t.Fatal(err)
	}
	p, _ = policy.Load(h)
	for _, a := range []string{"conf", "god"} {
		_ = policy.SetClearance(h, p, a, "confidential", "t")
	}
	h.Send(map[string]any{"to": "conf", "act": "inform", "subject": "s", "body": "ana@corp.es"}, "god", nil)
	h.Send(map[string]any{"to": "human", "act": "inform", "subject": "s", "body": "ana@corp.es"}, "conf", nil)
	h.Send(map[string]any{"to": "pub", "act": "inform", "subject": "s", "body": "hello"}, "god", nil)
	confIn := filepath.Join(h.AgentDir("conf"), "inbox")
	humanIn := filepath.Join(h.HumanDir(), "inbox")
	ownIn := filepath.Join(h.AgentDir("pub"), "inbox")
	for _, d := range []string{confIn, humanIn, ownIn} {
		if ents, _ := os.ReadDir(d); len(ents) == 0 {
			t.Fatalf("no mail in %s", d)
		}
	}

	// A wrapped engine, as its pane runs.
	pr, err := Prepare(h, HireOpts{Name: "pub", Kind: "codex", Cwd: proj, SbBin: "/opt/sb"})
	if err != nil {
		t.Fatal(err)
	}
	if len(pr.Wrap) == 0 || (pr.Wrap[0] != "bwrap" && pr.Wrap[0] != "sandbox-exec") {
		t.Fatalf("not wrapped: %v", pr.Wrap)
	}
	run := func(script string) (string, error) {
		args := append(append([]string{}, pr.Wrap...), "sh", "-c", script)
		if pr.Mode == "bwrap" && args[len(args)-4] != "--" {
			args = append(append(append([]string{}, pr.Wrap...), "--"), "sh", "-c", script)
		}
		cmd := exec.Command(args[0], args[1:]...)
		cmd.Dir = proj
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	if out, err := run("cat " + ownIn + "/*.json"); err != nil || !strings.Contains(out, "hello") {
		t.Fatalf("its own inbox: %v %s", err, out)
	}
	for _, d := range []string{confIn, humanIn, labelled} {
		if out, _ := run("ls -A " + d + " 2>/dev/null; cat " + d + "/*.json 2>/dev/null"); strings.TrimSpace(out) != "" {
			t.Fatalf("pub reads %s inside its sandbox: %s", d, out)
		}
	}

	// Claude Code's native sandbox: denyRead in its settings.
	if _, err := Prepare(h, HireOpts{Name: "pubc", Kind: "claude", Cwd: proj, SbBin: "/opt/sb"}); err != nil {
		t.Fatal(err)
	}
	st := readJSON(t, filepath.Join(h.AgentDir("pubc"), "settings.json"))
	deny := strings.Join(anyStrings(st["sandbox"].(map[string]any)["filesystem"].(map[string]any)["denyRead"]), "\n")
	for _, d := range []string{confIn, humanIn, labelled} {
		if !strings.Contains(deny, d) {
			t.Errorf("%s not in pubc's denyRead", d)
		}
	}
	if strings.Contains(deny, filepath.Join(h.AgentDir("pubc"), "inbox")) {
		t.Error("its own inbox hidden")
	}
}
