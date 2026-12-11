package hive

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func linkHive(t *testing.T) (*Hive, string) {
	t.Helper()
	h, err := Open(filepath.Join(t.TempDir(), "hive"))
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"god", "jim", "pam"} {
		if err := h.EnsureAgent(Role{Name: n, Kind: "claude", Cwd: t.TempDir(), Orchestrator: n == "god"}); err != nil {
			t.Fatal(err)
		}
	}
	_ = h.SetOffice(Office{Orchestrator: "god"})
	victim := filepath.Join(t.TempDir(), "victim")
	_ = os.MkdirAll(victim, 0o755)
	return h, victim
}

func unchanged(t *testing.T, p, want string) {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil || string(b) != want {
		t.Fatalf("%s was written through a link: %q %v", p, b, err)
	}
}

// An agent plants outbox/.sent as a link to a folder of the human's: the
// router (outside the sandbox) must not write the sent copy there.
func TestRouteDoesNotFollowSentLink(t *testing.T) {
	h, victim := linkHive(t)
	bashrc := filepath.Join(victim, "m1.json")
	_ = os.WriteFile(bashrc, []byte("precious"), 0o644)
	sent := filepath.Join(h.AgentDir("jim"), "outbox", ".sent")
	_ = os.RemoveAll(sent)
	if err := os.Symlink(victim, sent); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(h.AgentDir("jim"), "outbox", "m1.json"), []byte(`{"to":"god","subject":"hi"}`), 0o644)
	h.Route(nil)
	unchanged(t, bashrc, "precious")
	if st, err := os.Lstat(sent); err != nil || !st.IsDir() {
		t.Fatal(".sent link not replaced by a real folder")
	}
	if len(h.Pending("god")) != 1 {
		t.Fatal("the message itself must still be delivered")
	}
}

// inbox/ as a link: a delivery must not land in the link's target.
func TestDeliverDoesNotFollowInboxLink(t *testing.T) {
	h, victim := linkHive(t)
	inbox := filepath.Join(h.AgentDir("pam"), "inbox")
	_ = os.RemoveAll(inbox)
	_ = os.Symlink(victim, inbox)
	_ = os.WriteFile(filepath.Join(h.AgentDir("jim"), "outbox", "m2.json"), []byte(`{"to":"pam","subject":"x"}`), 0o644)
	h.Route(nil)
	if ents, _ := os.ReadDir(victim); len(ents) != 0 {
		t.Fatalf("delivered through the inbox link: %v", ents)
	}
	if len(h.Pending("pam")) != 0 {
		t.Fatal("Pending read through the inbox link")
	}
}

// jim's outbox as a link to pam's outbox: pam's mail must not be routed
// as jim's (reattributed), and a link or hard link in an outbox is dropped,
// never read.
func TestOutboxLinksAreNotRead(t *testing.T) {
	h, victim := linkHive(t)
	pamOut := filepath.Join(h.AgentDir("pam"), "outbox")
	_ = os.WriteFile(filepath.Join(pamOut, "p1.json"), []byte(`{"to":"god","subject":"from pam"}`), 0o644)
	jimOut := filepath.Join(h.AgentDir("jim"), "outbox")
	_ = os.RemoveAll(jimOut)
	_ = os.Symlink(pamOut, jimOut)
	secret := filepath.Join(victim, "secret.json")
	_ = os.WriteFile(secret, []byte(`{"to":"god","subject":"SECRET"}`), 0o600)
	godOut := filepath.Join(h.AgentDir("god"), "outbox")
	_ = os.Symlink(secret, filepath.Join(godOut, "s1.json"))
	if err := os.Link(secret, filepath.Join(godOut, "s2.json")); err != nil {
		t.Skip("no hard links here:", err)
	}
	h.Route(nil)
	for _, m := range h.Pending("god") {
		if m.From == "jim" {
			t.Fatal("pam's mail was routed as jim's through a linked outbox")
		}
		if strings.Contains(m.Subject, "SECRET") {
			t.Fatal("a linked file was read and delivered")
		}
	}
	unchanged(t, secret, `{"to":"god","subject":"SECRET"}`)
	if _, err := os.Lstat(filepath.Join(godOut, "s1.json")); err == nil {
		t.Fatal("the planted link is still in the outbox")
	}
}

// memory.md as a dangling link to ~/.bashrc: a (re)hire never writes
// through it.
func TestEnsureAgentDoesNotWriteThroughMemoryLink(t *testing.T) {
	h, victim := linkHive(t)
	target := filepath.Join(victim, ".bashrc")
	mem := filepath.Join(h.AgentDir("jim"), "memory.md")
	_ = os.Remove(mem)
	_ = os.Symlink(target, mem) // dangling
	if err := h.EnsureAgent(Role{Name: "jim", Kind: "claude", Cwd: victim}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(target); err == nil {
		t.Fatal("memory.md was written through a dangling link")
	}
	if st, err := os.Lstat(mem); err != nil || !st.Mode().IsRegular() {
		t.Fatal("memory.md link not replaced")
	}
	// role.json as a link to a file of the human's is not read.
	role := filepath.Join(h.AgentDir("jim"), "role.json")
	_ = os.Remove(role)
	_ = os.WriteFile(target, []byte(`{"name":"jim","cwd":"/"}`), 0o644)
	_ = os.Symlink(target, role)
	if _, err := h.Role("jim"); err == nil {
		t.Fatal("role.json read through a link")
	}
}
