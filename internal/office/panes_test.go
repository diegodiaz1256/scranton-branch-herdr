package office

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
)

// wsHerdr is a herdr with workspaces, agents in them, and new tabs.
type wsHerdr struct {
	mu      sync.Mutex
	spaces  []string
	agents  map[string]map[string]any // by herdr name
	created int
	opened  []string // workspace of each new tab
	listErr int      // workspace.list fails this many times
}

func (f *wsHerdr) answer(method string, p map[string]any) any {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch method {
	case "workspace.list":
		if f.listErr > 0 {
			f.listErr--
			return nil
		}
		out := []any{}
		for _, w := range f.spaces {
			out = append(out, map[string]any{"workspace_id": w})
		}
		return map[string]any{"workspaces": out}
	case "workspace.create":
		f.created++
		id := "new" + strconv.Itoa(f.created)
		f.spaces = append(f.spaces, id)
		return map[string]any{"workspace": map[string]any{"workspace_id": id}}
	case "agent.list":
		out := []any{}
		for _, a := range f.agents {
			out = append(out, a)
		}
		return map[string]any{"agents": out}
	case "agent.get":
		if a := f.agents[p["target"].(string)]; a != nil {
			return map[string]any{"agent": a}
		}
		return nil
	case "layout.apply":
		ws, _ := p["workspace_id"].(string)
		f.opened = append(f.opened, ws)
		pane := ws + ":n" + strconv.Itoa(len(f.opened))
		name := p["tab_label"].(string)
		f.agents[name] = map[string]any{"name": name, "agent": "claude", "agent_status": "idle", "pane_id": pane, "workspace_id": ws, "terminal_id": "t-" + name}
		return map[string]any{"pane_id": pane}
	case "pane.list":
		return map[string]any{"panes": []any{}}
	}
	return map[string]any{}
}

// wsOffice: god, jim and pam; god and jim run in workspace A.
func wsOffice(t *testing.T) (*herdr.Client, *wsHerdr, *hive.Hive) {
	t.Helper()
	t.Setenv("SB_HOME", t.TempDir())
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	h, proj := testHive(t)
	f := &wsHerdr{spaces: []string{"A", "other"}, agents: map[string]map[string]any{}}
	c, _ := fakeSock(t, f.answer)
	for _, n := range []string{"god", "jim", "pam"} {
		god := n == "god"
		_ = h.EnsureAgent(hive.Role{Name: n, Kind: "claude", Orchestrator: god, Cwd: proj, Sandbox: "none"})
		_ = SaveSpec(h, &LaunchSpec{Name: n, Kind: "claude", Bin: "claude", Cwd: proj, Pane: "A:" + n, SessionID: newUUID(),
			Opts: HireOpts{Name: n, Kind: "claude", Cwd: proj, Unsafe: true, Orchestrator: god}})
		if n != "pam" {
			f.agents[HerdrName(h, n)] = map[string]any{"name": HerdrName(h, n), "agent": "claude", "agent_status": "idle", "pane_id": "A:" + n, "workspace_id": "A", "terminal_id": "t-" + n}
		}
	}
	_ = h.UpdateOffice(func(o *hive.Office) { o.Orchestrator = "god" })
	HireBin = "/bin/true"
	t.Cleanup(func() { HireBin = "" })
	return c, f, h
}

func logText(h *hive.Hive) string { b, _ := os.ReadFile(h.LogPath()); return string(b) }

// The office's recorded workspace is gone while its agents run in A: an
// offline agent started for mail joins them. No new workspace.
func TestStaleWorkspaceJoinsLiveAgents(t *testing.T) {
	c, f, h := wsOffice(t)
	t.Setenv(TriggerEnv, "start-for-mail")
	_ = h.UpdateOffice(func(o *hive.Office) { o.Workspace = "gone" })
	if _, err := Restart(c, h, "pam", 5*time.Second); err != nil {
		t.Fatal(err)
	}
	if f.created != 0 || len(f.opened) != 1 || f.opened[0] != "A" || h.Office().Workspace != "A" {
		t.Fatalf("created %d, opened in %v, bound to %q", f.created, f.opened, h.Office().Workspace)
	}
	l := logText(h)
	for _, want := range []string{`"kind":"workspace"`, `"action":"rebind"`, `"old":"gone"`, `"new":"A"`, wsAgents, "start-for-mail pam"} {
		if !strings.Contains(l, want) {
			t.Errorf("log lacks %s:\n%s", want, l)
		}
	}
}

// herdr not answering is not "the workspace is gone": one failure is tried
// again, a lasting one is an error, and nothing is created.
func TestWorkspaceListFailureCreatesNothing(t *testing.T) {
	c, f, h := wsOffice(t)
	_ = h.UpdateOffice(func(o *hive.Office) { o.Workspace = "A" })
	f.listErr = 1
	if ws, err := placeAgent(c, h, "", "/", "test"); err != nil || ws != "A" {
		t.Fatalf("%q %v", ws, err)
	}
	f.listErr = 100
	if ws, err := placeAgent(c, h, "", "/", "test"); err == nil || ws != "" {
		t.Fatalf("%q %v", ws, err)
	}
	if f.created != 0 {
		t.Fatal("created a workspace")
	}
}

// Agents that start together, with no workspace left, share one.
func TestStartsTogetherShareAWorkspace(t *testing.T) {
	c, f, h := wsOffice(t)
	f.agents = map[string]map[string]any{}
	_ = h.UpdateOffice(func(o *hive.Office) { o.Workspace = "gone" })
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if ws, err := placeAgent(c, h, "gone", "/", "test"); err != nil || ws != "new1" {
				t.Errorf("%q %v", ws, err)
			}
		}()
	}
	wg.Wait()
	if f.created != 1 {
		t.Fatalf("created %d", f.created)
	}
}

// Opening the orchestrator from another workspace leaves the office where
// its agents are.
func TestAdoptWorkspaceKeepsTheOfficesOwn(t *testing.T) {
	c, f, h := wsOffice(t)
	_ = h.UpdateOffice(func(o *hive.Office) { o.Workspace = "A" })
	if err := AdoptWorkspace(c, h, "other"); err != nil || h.Office().Workspace != "A" {
		t.Fatalf("%q %v", h.Office().Workspace, err)
	}
	f.agents = map[string]map[string]any{}
	_ = h.UpdateOffice(func(o *hive.Office) { o.Workspace = "gone" })
	if err := AdoptWorkspace(c, h, "other"); err != nil || h.Office().Workspace != "other" {
		t.Fatalf("%q %v", h.Office().Workspace, err)
	}
}

// herdr pane move: a new pane id, the same terminal. The agent stays
// online, and the office follows when all of them went.
func TestMovedPaneStaysOnline(t *testing.T) {
	c, f, h := wsOffice(t)
	_ = h.UpdateOffice(func(o *hive.Office) { o.Workspace = "A" })
	for _, n := range []string{"god", "jim"} {
		sup := exec.Command("/bin/sh", "-c", "sleep 30; :", "run", n)
		if err := sup.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = sup.Process.Kill(); _ = sup.Wait() })
		_ = os.MkdirAll(filepath.Dir(PidPath(h, n)), 0o755)
		_ = os.WriteFile(PidPath(h, n), []byte(strconv.Itoa(sup.Process.Pid)+" A:"+n+"\n"), 0o644)
		for i := 0; i < 100 && !SupervisorAlive(h, n); i++ {
			time.Sleep(10 * time.Millisecond)
		}
	}
	Claim(c, h) // a router pass: the terminals are known
	move := func(n string) {
		f.mu.Lock()
		defer f.mu.Unlock()
		a := f.agents[HerdrName(h, n)]
		a["pane_id"], a["workspace_id"] = "other:"+n, "other"
	}
	move("jim")
	if a, err := LiveAgent(c, h, "jim"); err != nil || a == nil || a.PaneID != "other:jim" {
		t.Fatalf("jim after the move: %+v %v", a, err)
	}
	Claim(c, h)
	if s, _ := LoadSpec(h, "jim"); s.Pane != "other:jim" || SupervisorPane(h, "jim") != "other:jim" {
		t.Fatalf("spec %q, supervisor %q", s.Pane, SupervisorPane(h, "jim"))
	}
	if h.Office().Workspace != "A" {
		t.Fatal("the office left while god is still in A")
	}
	move("god")
	Claim(c, h)
	if h.Office().Workspace != "other" {
		t.Fatalf("office in %q", h.Office().Workspace)
	}
	// Somebody else's terminal under the same name is not ours.
	f.mu.Lock()
	f.agents[HerdrName(h, "jim")]["pane_id"], f.agents[HerdrName(h, "jim")]["terminal_id"] = "x:1", "t-else"
	f.mu.Unlock()
	if a, err := LiveAgent(c, h, "jim"); err == nil && a != nil {
		t.Fatalf("a stranger is jim: %+v", a)
	}
}
