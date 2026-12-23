package office

import (
	"os"
	"reflect"
	"strconv"
	"testing"
)

// Gather brings back the agent whose pane is in another workspace, out of a
// zoomed tab too, and the pane it has now is the one recorded.
func TestGather(t *testing.T) {
	h := reasonHive(t)
	o := h.Office()
	o.Workspace = "w1"
	_ = h.SetOffice(o)
	where := map[string]string{"god": "w1", "jim": "w2", "pam": "w1"}
	zoomed, pane := true, map[string]string{"god": "w1:god", "jim": "w2:jim", "pam": "w1:pam"}
	var dest map[string]any
	c, calls := fakeSock(t, func(method string, p map[string]any) any {
		switch method {
		case "workspace.list":
			return map[string]any{"workspaces": []any{map[string]any{"workspace_id": "w1", "label": "acme"}, map[string]any{"workspace_id": "w2", "label": "other"}}}
		case "agent.list":
			var l []any
			for n, ws := range where {
				l = append(l, map[string]any{"name": HerdrName(h, n), "pane_id": pane[n], "terminal_id": "t" + n, "workspace_id": ws, "agent_status": "working"})
			}
			return map[string]any{"agents": l}
		case "pane.zoom":
			zoomed = false
			return map[string]any{}
		case "pane.move":
			if zoomed {
				return map[string]any{"type": "pane_move", "move_result": map[string]any{"changed": false, "reason": "zoomed_tab"}}
			}
			dest = p["destination"].(map[string]any)
			ws := "w1"
			if dest["type"] == "new_workspace" {
				ws = "w7"
			}
			where["jim"], pane["jim"] = ws, ws+":p9"
			// As herdr 0.9.5 answers.
			return map[string]any{"type": "pane_move", "move_result": map[string]any{"changed": true, "previous_pane_id": p["pane_id"], "pane": map[string]any{"pane_id": ws + ":p9", "workspace_id": ws}}}
		}
		return map[string]any{}
	})
	if err := os.MkdirAll(launchDir(h), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(PidPath(h, "jim"), []byte(strconv.Itoa(os.Getpid())), 0o644)
	if err := SaveSpec(h, &LaunchSpec{Name: "jim", Pane: "w2:jim"}); err != nil {
		t.Fatal(err)
	}
	moved, failed, err := Gather(c, h)
	if err != nil || len(failed) > 0 || !reflect.DeepEqual(moved, []string{"jim"}) {
		t.Fatal(moved, failed, err, calls())
	}
	if dest["type"] != "new_tab" || dest["workspace_id"] != "w1" {
		t.Fatalf("%v", dest)
	}
	if s, err := LoadSpec(h, "jim"); err != nil || s.Pane != "w1:p9" {
		t.Fatal(s.Pane, err)
	}
	if moved, _, err := Gather(c, h); err != nil || len(moved) != 0 {
		t.Fatal("moved again", moved, err)
	}
	// A workspace of its own: herdr makes it with the pane, so no empty shell.
	if err := MovePane(c, h, "jim", ""); err != nil || dest["type"] != "new_workspace" {
		t.Fatal(err, dest)
	}
	if s, _ := LoadSpec(h, "jim"); s.Pane != "w7:p9" {
		t.Fatal(s.Pane)
	}
}

// A new agent starts with the office's rules for new agents; one with rules
// of its own keeps them.
func TestSeedNewAgentGit(t *testing.T) {
	h := reasonHive(t)
	r := GitRule{Host: "git.example.com", Repo: "team/app", Mode: GitRead}
	if err := SetNewAgentGit(h, []GitRule{r}); err != nil {
		t.Fatal(err)
	}
	own := GitRule{Host: "git.example.com", Repo: "other/x", Mode: GitRead}
	if err := SetGitRules(h, "pam", []GitRule{own}); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"jim", "pam"} {
		if err := seedNewAgentGit(h, n); err != nil {
			t.Fatal(err)
		}
	}
	if g := GitRules(h, "jim"); len(g) != 1 || g[0].Repo != "team/app" {
		t.Fatalf("%+v", g)
	}
	if g := GitRules(h, "pam"); len(g) != 1 || g[0].Repo != "other/x" {
		t.Fatalf("%+v", g)
	}
}
