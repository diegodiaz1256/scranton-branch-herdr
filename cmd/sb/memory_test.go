package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/memory"
)

func memHive(t *testing.T) *hive.Hive {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("SB_MEMPALACE", "off")
	h := &hive.Hive{Root: t.TempDir()}
	if err := h.EnsureAgent(hive.Role{Name: "jim", Kind: "codex"}); err != nil {
		t.Fatal(err)
	}
	return h
}

// memory_remember outside the sandbox writes memory.db; inside it (the
// hive root read-only, as under bwrap) it queues in the agent's own
// memory-outbox/, and the router files it.
func TestMemoryRememberSandboxed(t *testing.T) {
	h := memHive(t)
	msg, err := rememberFor(h, "jim", "Staging deploys need the VPN", "ops")
	if err != nil || !strings.Contains(msg, "Remembered as #1") {
		t.Fatal(msg, err)
	}
	agents := filepath.Join(h.Root, "agents")
	if err := os.Chmod(agents, 0o555); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(agents, 0o755)
	if h.CanRoute() {
		t.Skip("running as root: cannot make the hive read-only")
	}
	msg, err = rememberFor(h, "jim", "Use pnpm, not npm", "")
	if err != nil || !strings.Contains(msg, "Queued") {
		t.Fatal(msg, err)
	}
	if ents, _ := os.ReadDir(memory.OutboxDir(h, "jim")); len(ents) != 1 {
		t.Fatal("not queued", ents)
	}
	os.Chmod(agents, 0o755)
	if n := memory.Ingest(h); n != 1 {
		t.Fatal("ingest", n)
	}
	out, err := memorySearchText(h.Root, "pnpm", 5)
	if err != nil || !strings.Contains(out, "mode: "+memory.LabelNoCLI) || !strings.Contains(out, "#2 jim (") || !strings.Contains(out, "Use pnpm") {
		t.Fatalf("%v\n%s", err, out)
	}
	if out, err := memoryWakeupText(h.Root, ""); err != nil || !strings.HasPrefix(out, "mode: keyword search") || !strings.Contains(out, "pnpm") {
		t.Fatalf("digest without mempalace: %v\n%s", err, out)
	}
	if out, _ := memorySearchText(h.Root, "zzz", 5); !strings.Contains(out, "No memories match.") {
		t.Fatal(out)
	}
}

// The memory tools are the same for every engine: sb's own MCP server.
func TestMemoryToolsInEveryEngine(t *testing.T) {
	h := memHive(t)
	s := mcpServer(nil, h, "jim")
	have := map[string]bool{}
	for _, tl := range s.Tools {
		have[tl.Name] = true
	}
	if !have["memory_search"] || !have["memory_remember"] || !have["memory_wakeup"] {
		t.Fatal(have)
	}
}

func TestTUIMemoryBadge(t *testing.T) {
	m := fakeTUI(120, 30)
	m.setNav(navMemory)
	m.memLoaded = true
	m.Update(memMsg{q: "", mode: memory.ModeKeyword, label: memory.LabelNoCLI, total: 1,
		items: []memory.Item{{ID: 3, Agent: "w01", Text: "uses \x1b[2J pnpm", Created: "2026-12-01T10:00:00Z", Source: "memory.db"}}})
	out := ansi.Strip(m.View())
	for _, want := range []string{"Shared memory", "[keyword]", "install mempalace for semantic", "#3", "2026-12-01", "remembered", "uses"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in\n%s", want, out)
		}
	}
	m.Update(memMsg{q: "auth", mode: memory.ModeSemantic, label: memory.LabelSemantic, total: 1,
		items: []memory.Item{{Agent: "w01", Text: "JWT signed with RS256", Created: "2026-12-02T10:00:00Z", Source: "agents/w01/memory.md", Score: 0.81}}})
	out = ansi.Strip(m.View())
	for _, want := range []string{"[semantic]", "semantic (mempalace)", "agents/w01/memory.md", "JWT signed"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in\n%s", want, out)
		}
	}
	if strings.Contains(m.View(), "\x1b[2J") {
		t.Fatal("agent text leaked an escape")
	}
}
