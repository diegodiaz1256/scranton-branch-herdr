package office

import (
	"strings"
	"testing"
	"time"

	"scranton-branch-herdr/internal/hive"
)

// Field report: an idle agent with read notices kept a growing count, and a
// wake for one new message listed them all.
func TestReadNoticesAreNoBadge(t *testing.T) {
	h, c, f, _ := forgetHive(t)
	h.Send(map[string]any{"to": "jim", "act": "inform", "subject": "fyi"}, "god", nil)
	p := h.Pending("jim")
	h.MarkRead("jim", p, p) // from a sandbox: the router's own marks were not written
	if _, err := RouteAndWake(c, h); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	tok, n := f.tokens["p-jim"], len(f.prompts["jim"])
	f.mu.Unlock()
	if tok["sb_inbox"] != "✉1" || tok["sb_mail"] != "✉ 1 seen" || tok["sb_unread"] != "0001" || n != 0 {
		t.Fatalf("%v, woken %d times", tok, n)
	}
	h.Send(map[string]any{"to": "jim", "act": "query", "subject": "when?"}, "pam", nil)
	if _, err := RouteAndWake(c, h); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if got := f.prompts["jim"]; len(got) != 1 || !strings.HasPrefix(got[0], "[hive mail] 1 new, 2 read. New") || strings.Contains(got[0], "fyi") || !strings.Contains(got[0], "when?") {
		t.Fatalf("%q", got)
	}
}

// An engine without hooks: the router files what it read, once it is idle,
// but not what it read after the router looked, nor in a turn a restart cut.
func TestRouterFilesForEnginesWithoutHooks(t *testing.T) {
	h := reasonHive(t)
	_ = h.EnsureAgent(hive.Role{Name: "kev", Kind: "opencode", Cwd: "/tmp"})
	read := func(who string) {
		h.Send(map[string]any{"to": who, "act": "done", "subject": "x"}, "god", nil)
		p := h.Pending(who)
		h.MarkRead(who, p, p)
	}
	left := func(who, status string, asOf time.Time, want int) {
		t.Helper()
		if n := len(takeRead(h, who, status, asOf)); n != want {
			t.Fatalf("%s %s: %d left, want %d", who, status, n, want)
		}
	}
	read("kev")
	left("kev", "working", time.Now(), 1)
	left("kev", "idle", time.Now().Add(-time.Minute), 1)
	Restarted(h, "kev")
	left("kev", "idle", time.Now(), 1)
	if len(h.Unseen("kev", "nudged", h.Pending("kev"))) != 1 {
		t.Fatal("not announced again after the restart")
	}
	p := h.Pending("kev")
	h.MarkRead("kev", p, p)
	left("kev", "idle", time.Now(), 0)
	read("jim") // claude: its Stop hook files
	left("jim", "idle", time.Now(), 1)
}
