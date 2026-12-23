package office

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"scranton-branch-herdr/internal/hive"
)

func TestFireClosesPaneAndArchives(t *testing.T) {
	h, _ := testHive(t)
	for _, n := range []string{"god", "jim"} {
		if err := h.EnsureAgent(hive.Role{Name: n, Kind: "claude", Cwd: "/tmp"}); err != nil {
			t.Fatal(err)
		}
	}
	c, f := startFake(t, map[string]string{"god": "idle", "jim": "working"})
	dst, err := Fire(c, h, "jim")
	if err != nil {
		t.Fatal(err)
	}
	if len(f.calls) != 1 || f.calls[0] != "pane.close p-jim" {
		t.Fatalf("calls %v", f.calls)
	}
	if _, err := os.Stat(filepath.Join(dst, "role.json")); err != nil {
		t.Fatal("not archived:", err)
	}
	if !strings.HasPrefix(dst, filepath.Join(h.Root, "archive", "jim-")) {
		t.Fatal(dst)
	}
	if m := h.Members(); len(m) != 1 || m[0] != "god" {
		t.Fatalf("members %v", m)
	}
	if _, err := Fire(c, h, "jim"); err == nil {
		t.Fatal("firing twice should fail")
	}
	if _, err := Fire(c, h, "../god"); err == nil {
		t.Fatal("path-like name accepted")
	}
}

func TestStopAllOnlyHiveAgents(t *testing.T) {
	h, _ := testHive(t)
	_ = h.EnsureAgent(hive.Role{Name: "jim", Kind: "claude", Cwd: "/tmp"})
	c, f := startFake(t, map[string]string{"jim": "idle", "stranger": "idle"})
	got, err := StopAll(c, h)
	if err != nil || len(got) != 1 || got[0] != "jim" {
		t.Fatalf("%v %v", got, err)
	}
	if len(f.calls) != 1 || f.calls[0] != "pane.close p-jim" {
		t.Fatalf("calls %v", f.calls)
	}
	if len(h.Members()) != 1 {
		t.Fatal("stop must not archive")
	}
}

// Mail to the human lands in hive/human/inbox and is announced once with
// a toast whose text went through hive.Clean.
func TestHumanMailToastOnce(t *testing.T) {
	h, _ := testHive(t)
	_ = h.EnsureAgent(hive.Role{Name: "god", Kind: "claude", Cwd: "/tmp"})
	c, f := startFake(t, map[string]string{"god": "working"})
	h.Send(map[string]any{"to": "human", "act": "done", "subject": "shipped\x1b[2J\x07 it"}, "god", nil)
	if _, err := RouteAndWake(c, h); err != nil {
		t.Fatal(err)
	}
	_, _ = RouteAndWake(c, h)
	var toasts []string
	for _, x := range f.calls {
		if strings.HasPrefix(x, "notification.show") {
			toasts = append(toasts, x)
		}
	}
	if len(toasts) != 1 || !strings.Contains(toasts[0], "god | shipped it") || !strings.Contains(toasts[0], "Mail from \U000f01a5 god") {
		t.Fatalf("toasts %q", toasts)
	}
	if strings.ContainsRune(toasts[0], 0x1b) {
		t.Fatal("escape reached the toast")
	}
}

// Field report: from a shell outside herdr, "dev is not a hive agent", when
// dev was in another office than the one opened last.
func TestFireNamesTheOtherOffice(t *testing.T) {
	c, _, a, b := twoOffices(t)
	if err := a.EnsureAgent(hive.Role{Name: "dev", Kind: "claude"}); err != nil {
		t.Fatal(err)
	}
	if _, err := Fire(c, b, "dev"); err == nil || !strings.Contains(err.Error(), "SB_OFFICE=acme") {
		t.Fatal(err)
	}
	if _, err := Fire(c, b, "nobody"); err == nil || !strings.Contains(err.Error(), "not an agent of office beta") {
		t.Fatal(err)
	}
}
