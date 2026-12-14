package phone

import (
	"encoding/base64"
	"strings"
	"testing"

	"scranton-branch-herdr/internal/hive"
)

func TestAgentStatus(t *testing.T) {
	turn := []hive.Activity{{Kind: "prompt"}, {Kind: "tool", Tool: "Bash", Target: "npm test"}}
	for _, x := range []struct {
		state            string
		acts             []hive.Activity
		want, kind, says string
	}{
		{"blocked", turn, Blocked, "permission", "npm test"},
		{"blocked", append(turn[:2:2], hive.Activity{Kind: "stop"}), Blocked, "question", "answer"},
		{"working", turn, Working, "", "Bash npm test"},
		{"idle", append(turn[:2:2], hive.Activity{Kind: "stop", Text: "All green."}), Idle, "", "All green."},
		{"unknown", nil, Idle, "", ""},
	} {
		s := AgentStatus(x.state, "claude", "dev", x.acts)
		if s.State != x.want || s.Kind != x.kind || !strings.Contains(s.Msg, x.says) {
			t.Errorf("%s: %+v", x.state, s)
		}
	}
}

func TestEncode(t *testing.T) {
	// What an agent writes stays data: no field, no sequence of its own.
	e := Status{State: Blocked, Kind: "permission", App: "claude", Title: "a:state=done", Msg: "x\x1b\\\x1b]0;evil\x07y"}.Encode()
	if !strings.HasPrefix(e, "\x1b]7501;state=blocked:kind=permission:app=claude:title=") || strings.Count(e, "\x1b") != 2 || strings.Count(e, "state=") != 1 {
		t.Fatalf("%q", e)
	}
	m := strings.TrimSuffix(e[strings.Index(e, "msg=")+4:], "\x1b\\")
	if b, err := base64.StdEncoding.DecodeString(m); err != nil || strings.ContainsAny(string(b), "\x1b\x07") {
		t.Fatalf("%q %v", b, err)
	}
	if e := (Status{State: Idle, Kind: "question", App: "a:b"}).Encode(); e != "\x1b]7501;state=idle\x1b\\" {
		t.Fatalf("%q", e)
	}
}
