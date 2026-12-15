package office

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"scranton-branch-herdr/internal/hive"
)

// The dashboard's answer is the same file the dialog writes: the waiting
// hook turns it into the same decision.
func TestAnswerAskFromDashboard(t *testing.T) {
	h := &hive.Hive{Root: t.TempDir()}
	r := fileAsk(t, h, "perm-2", os.Getpid())
	if got := AsksBy(WaitingAsks(h)); got["jim"] != 1 {
		t.Fatalf("waiting: %v", got)
	}
	if !strings.HasPrefix(r.Summary(80), "Bash: npm test") {
		t.Fatalf("summary: %q", r.Summary(80))
	}
	if _, err := AnswerAsk(h, "perm-2", true, true, ""); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(askPath(h, "perm-2", ".answer"))
	var a askAnswer
	_ = json.Unmarshal(b, &a)
	d, _ := json.Marshal(a.decision(r))
	if !a.Allow || !a.Always || !strings.Contains(string(d), "updatedPermissions") || strings.Contains(string(d), "bypass") {
		t.Fatalf("answer %+v decision %s", a, d)
	}
	if len(WaitingAsks(h)) != 0 {
		t.Fatal("answered request still waits")
	}
	// Answered once: a second answer is refused, the first stands.
	if _, err := AnswerAsk(h, "perm-2", false, false, "no"); !errors.Is(err, ErrAskOver) {
		t.Fatalf("second answer: %v", err)
	}
	// Deny with a note.
	_ = os.Remove(askPath(h, "perm-2", ".answer"))
	r = fileAsk(t, h, "perm-3", os.Getpid())
	if _, err := AnswerAsk(h, "perm-3", false, true, "use yarn"); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(askPath(h, "perm-3", ".answer"))
	a = askAnswer{}
	_ = json.Unmarshal(b, &a)
	d, _ = json.Marshal(a.decision(r))
	if a.Allow || a.Always || !strings.Contains(string(d), "use yarn") || !strings.Contains(string(d), "deny") {
		t.Fatalf("deny: %+v %s", a, d)
	}
	if _, err := AnswerAsk(h, "nope", true, false, ""); !errors.Is(err, ErrAskOver) {
		t.Fatalf("unknown id: %v", err)
	}
}

func TestCrashMark(t *testing.T) {
	h, _ := testHive(t)
	if _, ok := Crashed(h, "jim"); ok {
		t.Fatal("crashed before anything")
	}
	MarkCrashed(h, "jim", 4)
	ci, ok := Crashed(h, "jim")
	if !ok || ci.Exits != 4 || ci.Pid != os.Getpid() {
		t.Fatalf("mark: %+v %v", ci, ok)
	}
	ClearCrashed(h, "jim")
	if _, ok := Crashed(h, "jim"); ok {
		t.Fatal("cleared mark still there")
	}
	// A mark whose supervisor is gone is stale.
	_ = hive.WriteJSONAtomic(CrashPath(h, "jim"), CrashInfo{Exits: 4, Pid: 1 << 30})
	if _, ok := Crashed(h, "jim"); ok {
		t.Fatal("stale mark counts")
	}
	if _, err := os.Stat(CrashPath(h, "jim")); err == nil {
		t.Fatal("stale mark kept")
	}
	MarkCrashed(h, "../x", 4) // never a path out of launch/
	if _, ok := Crashed(h, "../x"); ok {
		t.Fatal("bad name")
	}
}
