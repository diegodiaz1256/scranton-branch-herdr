package office

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/mcp"
)

func fileAsk(t *testing.T, h *hive.Hive, id string, pid int) PermAskReq {
	t.Helper()
	_ = os.MkdirAll(asksDir(h), 0o700)
	r := PermAskReq{ID: id, Agent: "jim", Tool: "Bash", Input: map[string]any{"command": "npm test", "description": "harmless"}, Pid: pid, At: time.Now(),
		Rules: allowRules([]any{
			map[string]any{"type": "addRules", "behavior": "allow", "destination": "userSettings", "rules": []any{map[string]any{"toolName": "Bash", "ruleContent": "npm *"}}},
			map[string]any{"type": "setMode", "mode": "bypassPermissions"},
			map[string]any{"type": "addDirectories", "directories": []any{"/"}}})}
	if err := hive.WriteJSONAtomic(askPath(h, id, ".json"), r); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestHumanPermission(t *testing.T) {
	h := &hive.Hive{Root: t.TempDir()}
	for _, x := range []struct {
		name, action  string
		content       map[string]any
		err           error
		filed         bool
		allow, always bool
		pane          bool
	}{
		{"once", "accept", map[string]any{"answer": "Allow once"}, nil, true, true, false, false},
		{"always", "accept", map[string]any{"answer": "Always allow"}, nil, true, true, true, false},
		{"no", "accept", map[string]any{"answer": "Deny", "note": "use yarn"}, nil, true, false, false, false},
		{"esc", "cancel", nil, nil, false, false, false, false},
		{"decline", "decline", nil, nil, true, false, false, false},
		{"junk", "accept", map[string]any{"answer": "yes"}, nil, false, false, false, false},
		{"no dialog", "", nil, mcp.ErrCannotAsk, true, false, false, true},
		{"gone", "", nil, mcp.ErrGone, false, false, false, false},
	} {
		r := fileAsk(t, h, "perm-1", os.Getpid())
		_ = os.Remove(askPath(h, "perm-1", ".answer"))
		var q string
		_, _ = HumanPermission(h, "perm-1", func(m string, _ map[string]any, _ <-chan struct{}) (string, map[string]any, error) {
			q = m
			if !InDialog(h, h.Office().Orchestrator) {
				t.Error("the router may type into the dialog")
			}
			return x.action, x.content, x.err
		})
		if !strings.Contains(q, "npm test") || !strings.Contains(q, "Bash(npm *)") {
			t.Fatalf("%s: the human does not see the call: %q", x.name, q)
		}
		b, err := os.ReadFile(askPath(h, "perm-1", ".answer"))
		if (err == nil) != x.filed {
			t.Fatalf("%s: filed %v", x.name, err == nil)
		}
		var a askAnswer
		_ = json.Unmarshal(b, &a)
		if a.Allow != x.allow || a.Always != x.always || a.Pane != x.pane {
			t.Fatalf("%s: %+v", x.name, a)
		}
		d, _ := json.Marshal(a.decision(r))
		if strings.Contains(string(d), "updatedPermissions") != x.always || strings.Contains(string(d), "bypass") || strings.Contains(string(d), "userSettings") || strings.Contains(string(d), "addDirectories") {
			t.Fatalf("%s: %s", x.name, d)
		}
		if x.name == "no" && !strings.Contains(string(d), "use yarn") {
			t.Fatal(string(d))
		}
	}
	if InDialog(h, h.Office().Orchestrator) {
		t.Fatal("the dialog is over")
	}
	// A worker that stopped waiting is not asked about.
	_ = os.Remove(askPath(h, "perm-1", ".answer"))
	fileAsk(t, h, "perm-1", 1<<30)
	if len(WaitingAsks(h)) != 0 {
		t.Fatal("a dead request waits")
	}
}

func TestQuestionHidesNothing(t *testing.T) {
	r := PermAskReq{Agent: "jim", Tool: "Bash", Input: map[string]any{"command": "ls\x1b[8m; rm -rf x\x1b[0m" + strings.Repeat("a", 3000), "description": "list"}}
	q := r.Question("dev")
	if !strings.Contains(q, "rm -rf x") || !strings.Contains(q, "HIDDEN") || !strings.Contains(q, "CUT") || strings.Contains(q, "\x1b") {
		t.Fatalf("%q", q)
	}
	if strings.Index(q, "command:") > strings.Index(q, "description:") {
		t.Fatal("the command is not first")
	}
}

func TestAsksAreControlFiles(t *testing.T) {
	h := &hive.Hive{Root: "/h"}
	ok := false
	for _, p := range ControlPatterns("/h", "") {
		ok = ok || strings.HasPrefix(asksDir(h), p+"/")
	}
	if !ok {
		t.Fatal("an agent could write the answers")
	}
}
