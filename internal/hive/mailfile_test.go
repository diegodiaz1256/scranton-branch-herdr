package hive

import (
	"strings"
	"testing"
	"time"
)

func ids(ms []Message) string {
	var s []string
	for _, m := range ms {
		s = append(s, m.Subject)
	}
	return strings.Join(s, " ")
}

// What needs no answer is filed once read in full and the turn is over;
// requests, what was only announced and what is in progress stay.
func TestFileRead(t *testing.T) {
	h := newHive(t, "god", "jim")
	got := map[string]Message{}
	for _, act := range []string{"request", "query", "propose", "inform", "done", "refuse"} {
		got[act] = h.Send(map[string]any{"to": "jim", "act": act, "subject": act}, "god", nil)
	}
	got["asks"] = h.Send(map[string]any{"to": "jim", "act": "inform", "subject": "asks", "requires_reply": true}, "god", nil)
	got["busy"] = h.Send(map[string]any{"to": "jim", "act": "inform", "subject": "busy"}, "god", nil)
	p := h.Pending("jim")
	h.MarkShown("jim", p)
	if n := h.FileRead("jim", time.Time{}, time.Now()); n != 0 {
		t.Fatalf("filed %d it never read", n)
	}
	h.MarkRead("jim", p, p)
	if err := h.StartMail("jim", got["busy"].ID, ""); err != nil {
		t.Fatal(err)
	}
	h.Send(map[string]any{"to": "jim", "act": "inform", "subject": "late"}, "god", nil)
	if n := h.FileRead("jim", time.Now(), time.Now()); n != 0 {
		t.Fatalf("filed %d read before a restart", n)
	}
	if n := h.FileRead("jim", time.Time{}, time.Now()); n != 3 {
		t.Fatalf("filed %d", n)
	}
	if s := ids(h.Pending("jim")); s != "request query propose asks busy late" {
		t.Fatal(s)
	}
	if _, ok := h.Received("jim", got["inform"].ID); !ok {
		t.Fatal("lost, not filed")
	}
}

// The wake counts the inbox by state and lists only what is new.
func TestMailTextListsOnlyNew(t *testing.T) {
	h := newHive(t, "god", "jim")
	send := func(act, subject string) Message {
		return h.Send(map[string]any{"to": "jim", "act": act, "subject": subject}, "god", nil)
	}
	a := send("request", "aaa")
	send("request", "bbb")
	send("inform", "ccc")
	p := h.Pending("jim")
	if s := h.MailText("jim", p, p); !strings.HasPrefix(s, "[hive mail] 3 new, oldest first: [") {
		t.Fatal(s)
	}
	h.MarkShown("jim", p)
	h.MarkRead("jim", p, p)
	_ = h.StartMail("jim", a.ID, "")
	send("query", "ddd")
	p = h.Pending("jim")
	s := h.MailText("jim", h.Unseen("jim", "nudged", p), p)
	if !strings.HasPrefix(s, "[hive mail] 1 new, 1 in progress, 2 read. New, oldest first: [") || !strings.Contains(s, "ddd") ||
		strings.Contains(s, "aaa") || strings.Contains(s, "bbb") || strings.Contains(s, "ccc") {
		t.Fatal(s)
	}
	if c := h.CountMail("jim", p); c.Open() != 3 || c.Detail() != "1 new, 1 seen, 1 in progress; 1 notice" {
		t.Fatalf("%d %q", c.Open(), c.Detail())
	}
	// A failed turn: all is announced again, but only ddd was never read.
	h.ForgetNudged("jim")
	if c := h.CountMail("jim", p); c.New != 1 {
		t.Fatalf("%+v", c)
	}
	if s := h.MailText("jim", p[:2], p[:2]); !strings.HasPrefix(s, "[hive mail] nothing new, 1 in progress, 1 read. Still open, oldest first: [") || !strings.Contains(s, "bbb") {
		t.Fatal(s)
	}
}
