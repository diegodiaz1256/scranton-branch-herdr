package office

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"scranton-branch-herdr/internal/hive"
)

// A long or multi-line message from the human: the whole text in the
// agent's own inbox/attachments, a one-line pointer typed into its pane.
func TestChatLongMessageAttached(t *testing.T) {
	h, proj := testHive(t)
	_ = h.EnsureAgent(hive.Role{Name: "jim", Kind: "claude", Cwd: proj})
	_ = SaveSpec(h, &LaunchSpec{Name: "jim", Kind: "claude", Cwd: proj, Pane: "p-jim"})
	c, _ := startFake(t, map[string]string{"jim": "working"}) // busy: the turn stays queued

	// One short line: typed as is.
	res, err := Chat(c, h, "jim", "carry on", nil)
	if err != nil || res.Attached != "" || res.Truncated {
		t.Fatalf("short: %+v %v", res, err)
	}
	if q, _ := h.PopChat("jim"); q != "carry on" {
		t.Fatalf("short turn: %q", q)
	}

	// Several lines, with a control sequence: kept whole, cleaned.
	text := "Plan:\n1. fix the \x1b[31mparser\x1b[0m\n2. add tests\n\n3. ship"
	res, err = Chat(c, h, "jim", text, nil)
	if err != nil || res.Attached == "" || res.Truncated {
		t.Fatalf("multi-line: %+v %v", res, err)
	}
	if filepath.Dir(res.Attached) != ChatAttachDir(h, "jim") || !strings.HasPrefix(res.Attached, h.AgentDir("jim")) {
		t.Fatalf("not in the agent's own folder: %s", res.Attached)
	}
	b, err := os.ReadFile(res.Attached)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(b); got != "Plan:\n1. fix the parser\n2. add tests\n\n3. ship\n" {
		t.Fatalf("attached text: %q", got)
	}
	turn, _ := h.PopChat("jim")
	if !strings.Contains(turn, "read "+res.Attached) || !strings.Contains(turn, "5 lines") || strings.ContainsAny(turn, "\n\x1b") || !strings.Contains(turn, `"Plan:"`) {
		t.Fatalf("turn: %q", turn)
	}

	// Past 4000 characters on one line: not cut, attached.
	long := strings.Repeat("word ", 1200)
	res, err = Chat(c, h, "jim", long, nil)
	if err != nil || res.Attached == "" || res.Truncated {
		t.Fatalf("long: %+v %v", res, err)
	}
	if b, _ := os.ReadFile(res.Attached); len(b) < 5999 {
		t.Fatalf("attached %d bytes", len(b))
	}
	if turn, _ := h.PopChat("jim"); len([]rune(turn)) > ChatMax {
		t.Fatalf("pointer too long: %d", len([]rune(turn)))
	}
	// The router does not take attachments for mail.
	if p := h.Pending("jim"); len(p) != 0 {
		t.Fatalf("attachments read as mail: %+v", p)
	}
	// Old attachments go.
	old := filepath.Join(ChatAttachDir(h, "jim"), "human-old.md")
	_ = os.WriteFile(old, []byte("x"), 0o644)
	past := time.Now().Add(-40 * 24 * time.Hour)
	_ = os.Chtimes(old, past, past)
	pruneAttachments(h, ChatAttachDir(h, "jim"), time.Now())
	if _, err := os.Stat(old); err == nil {
		t.Fatal("old attachment kept")
	}
}
