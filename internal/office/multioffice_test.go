package office

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"sync"
	"testing"

	"scranton-branch-herdr/internal/hive"
)

// An office other than default: its agents run in herdr as acme_<name>,
// yet the office, its mail and its views know them by their own names. An
// agent still running under its bare name (an older sb) is found too, and
// a name used by another office's agent is not taken for ours.
func TestOfficeAgentsHaveTheirOwnHerdrNames(t *testing.T) {
	h, err := hive.Open(filepath.Join(t.TempDir(), "offices", "acme", "hive"))
	if err != nil {
		t.Fatal(err)
	}
	if h.Name() != "acme" || HerdrName(h, "god") != "acme_god" {
		t.Fatalf("office %q, herdr name %q", h.Name(), HerdrName(h, "god"))
	}
	panes := map[string]string{"god": "w1:p1", "jim": "w1:p2", "pam": "w1:p3", "kev": "w1:p4"}
	for n, p := range panes {
		_ = h.EnsureAgent(hive.Role{Name: n, Kind: "claude", Sandbox: "none"})
		_ = SaveSpec(h, &LaunchSpec{Name: n, Kind: "claude", Bin: "claude", Pane: p, SessionID: newUUID(), Opts: HireOpts{Name: n, Kind: "claude", Unsafe: true}})
	}
	// kev's supervisor runs; herdr sees an unnamed agent in its pane.
	sup := exec.Command("/bin/sh", "-c", "sleep 5; :", "run", "kev")
	if err := sup.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sup.Process.Kill(); _ = sup.Wait() })
	_ = os.MkdirAll(filepath.Dir(PidPath(h, "kev")), 0o755)
	_ = os.WriteFile(PidPath(h, "kev"), []byte(strconv.Itoa(sup.Process.Pid)+" w1:p4\n"), 0o644)

	agents := []map[string]any{
		{"name": "acme_god", "pane_id": "w1:p1", "agent_status": "idle", "agent": "claude"},
		{"name": "jim", "pane_id": "w1:p2", "agent_status": "working", "agent": "claude"},   // started by an older sb
		{"name": "acme_pam", "pane_id": "w7:p1", "agent_status": "idle", "agent": "claude"}, // not in pam's pane
		{"name": "god", "pane_id": "w2:p1", "agent_status": "idle", "agent": "claude"},      // the default office's god
		{"name": "", "pane_id": "w1:p4", "agent_status": "idle", "agent": "claude"},
	}
	var mu sync.Mutex
	var renamed []string
	c, _ := fakeSock(t, func(method string, p map[string]any) any {
		mu.Lock()
		defer mu.Unlock()
		switch method {
		case "agent.list":
			list := []any{}
			for _, a := range agents {
				list = append(list, a)
			}
			return map[string]any{"agents": list}
		case "agent.get":
			for _, a := range agents {
				if a["name"] == p["target"] || a["pane_id"] == p["target"] {
					return map[string]any{"agent": a}
				}
			}
			return nil
		case "agent.rename":
			renamed = append(renamed, p["name"].(string))
			return map[string]any{}
		}
		return map[string]any{}
	})

	live, err := LiveAgents(c, h)
	if err != nil {
		t.Fatal(err)
	}
	if len(live) != 2 || live["god"].PaneID != "w1:p1" || live["god"].Name != "god" || live["jim"].PaneID != "w1:p2" {
		t.Fatalf("live agents by office name: %+v", live)
	}
	if a, err := LiveAgent(c, h, "god"); err != nil || a == nil || a.Name != "god" || a.PaneID != "w1:p1" {
		t.Fatalf("god: %+v %v", a, err)
	}
	if a, err := LiveAgent(c, h, "jim"); err != nil || a == nil || a.PaneID != "w1:p2" {
		t.Fatalf("jim under its bare name: %+v %v", a, err)
	}
	if a, err := LiveAgent(c, h, "pam"); a != nil || !errors.Is(err, ErrOtherOffice) {
		t.Fatalf("pam's herdr name in another pane: %+v %v", a, err)
	}
	if got := AgentName(h, "acme_god"); got != "god" {
		t.Fatalf("acme_god is %q", got)
	}
	if got := AgentName(h, "other_god"); got != "" {
		t.Fatalf("another office's agent is %q here", got)
	}
	if got := Claim(c, h); len(got) != 1 || got[0] != "kev" {
		t.Fatalf("claimed %v", got)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(renamed) != 1 || renamed[0] != "acme_kev" {
		t.Fatalf("herdr name given: %v", renamed)
	}
}

// The default office keeps its bare herdr names.
func TestDefaultOfficeKeepsBareNames(t *testing.T) {
	h, _ := testHive(t)
	if h.Name() != hive.DefaultOffice || HerdrName(h, "god") != "god" {
		t.Fatalf("office %q, herdr name %q", h.Name(), HerdrName(h, "god"))
	}
	if !regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`).MatchString(HerdrName(&hive.Hive{Root: filepath.Join("x", "offices", "a-very-long-office-name-indeed", "hive")}, "worker-with-a-long-name-t12")) {
		t.Fatal("a long herdr name breaks herdr's rule")
	}
}
