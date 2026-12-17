package office

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"scranton-branch-herdr/internal/hive"
)

func fileHire(t *testing.T, h *hive.Hive, who, name, body string) {
	t.Helper()
	dir := filepath.Join(h.AgentDir(who), "hires")
	_ = os.MkdirAll(dir, 0o755)
	if err := os.WriteFile(filepath.Join(dir, name+".json"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// By default a hire request waits for the human: nothing starts, the
// request sits in hive/.hires (outside every agent's folder), and a second
// request for the same name is refused.
func TestHireRequestWaitsForReview(t *testing.T) {
	h, proj := testHive(t)
	t.Setenv("SB_AUTO_APPROVE_HIRES", "")
	_ = h.EnsureAgent(hive.Role{Name: "god", Kind: "claude", Orchestrator: true, Cwd: proj})
	_ = h.EnsureAgent(hive.Role{Name: "jim", Kind: "claude", Cwd: proj})
	_ = h.SetOffice(hive.Office{Orchestrator: "god", Model: "haiku"})
	fileHire(t, h, "god", "alice", `{"name":"alice","role":"implementer"}`)
	fileHire(t, h, "jim", "bob", `{"name":"bob","role":"tester","kind":"codex"}`)
	fileHire(t, h, "god", "evil", `{"name":"../../x","role":"r"}`)
	if got := ProcessHires(nil, h, "sb"); len(got) != 0 {
		t.Fatalf("started without review: %v", got)
	}
	ps := PendingHires(h)
	if len(ps) != 2 {
		t.Fatalf("want alice and bob waiting, got %+v", ps)
	}
	byName := map[string]PendingHire{}
	for _, p := range ps {
		byName[p.Name] = p
	}
	if a := byName["alice"]; a.From != "god" || a.Model != "haiku" || a.Cwd != "" {
		t.Fatalf("alice: %+v", a)
	}
	if b := byName["bob"]; b.From != "jim" || b.Kind != "codex" || b.Cwd != proj || b.Model != "" {
		t.Fatalf("bob (a worker's request also waits, in its folder): %+v", b)
	}
	if _, err := os.Stat(filepath.Join(h.Root, "x.json")); err == nil {
		t.Fatal("a bad name escaped the hires folder")
	}
	if !hasMail(h, "god", "[hire refused] ../../x") {
		t.Fatal("bad name not refused")
	}
	fileHire(t, h, "god", "alice", `{"name":"alice","role":"again"}`)
	ProcessHires(nil, h, "sb")
	if !hasMail(h, "god", "[hire refused] alice") || len(PendingHires(h)) != 2 {
		t.Fatal("a duplicate request must be refused, the first one kept")
	}
	if _, err := os.Stat(filepath.Join(h.AgentDir("god"), "hires", ".queued", "alice.json")); err != nil {
		t.Fatal("the queued request is not filed out of hires/")
	}
}

// Reject tells the requester with act=refuse; edit validates; a decided
// request is gone.
func TestRejectAndEditHire(t *testing.T) {
	h, proj := testHive(t)
	t.Setenv("SB_AUTO_APPROVE_HIRES", "0")
	_ = h.EnsureAgent(hive.Role{Name: "god", Kind: "claude", Orchestrator: true, Cwd: proj})
	_ = h.SetOffice(hive.Office{Orchestrator: "god", Model: "haiku", AutoApproveHires: true})
	fileHire(t, h, "god", "alice", `{"name":"alice","role":"implementer"}`)
	ProcessHires(nil, h, "sb") // SB_AUTO_APPROVE_HIRES=0 wins over office.json
	if !IsPending(h, "alice") {
		t.Fatal("not waiting")
	}
	if _, err := EditHire(h, "alice", "", "Bad Kind", ""); err == nil {
		t.Fatal("bad engine accepted")
	}
	if _, err := EditHire(h, "alice", "", "", filepath.Join(proj, "nope")); err == nil {
		t.Fatal("missing folder accepted")
	}
	p, err := EditHire(h, "alice", "reviewer", "codex", proj)
	if err != nil {
		t.Fatal(err)
	}
	if p.Role != "reviewer" || p.Kind != "codex" || p.Cwd != proj || p.Model != "" {
		t.Fatalf("edit: %+v", p)
	}
	if err := RejectHire(h, "alice", "not now"); err != nil {
		t.Fatal(err)
	}
	if IsPending(h, "alice") {
		t.Fatal("still waiting after reject")
	}
	m := mailTo(h, "god", "[hire refused] alice")
	if m == nil || m.Act != "refuse" || m.From != "human" || !strings.Contains(m.Body, "not now") {
		t.Fatalf("reject answer: %+v", m)
	}
	if err := RejectHire(h, "alice", ""); err == nil {
		t.Fatal("rejected twice")
	}
}

func mailTo(h *hive.Hive, who, subject string) *hive.Message {
	for _, m := range h.Pending(who) {
		if m.Subject == subject {
			return &m
		}
	}
	return nil
}

func hasMail(h *hive.Hive, who, subject string) bool { return mailTo(h, who, subject) != nil }

// A hire that asks for Docker or git over SSH starts by itself only from the
// orchestrator with that God power; otherwise it waits for the human, who
// sees the access and can take it out.
func TestHireAccessNeedsGodPower(t *testing.T) {
	h, proj := testHive(t)
	t.Setenv("SB_AUTO_APPROVE_HIRES", "1")
	_ = h.EnsureAgent(hive.Role{Name: "god", Kind: "claude", Orchestrator: true, Cwd: proj})
	_ = h.EnsureAgent(hive.Role{Name: "jim", Kind: "claude", Cwd: proj})
	_ = h.SetOffice(hive.Office{Orchestrator: "god"})
	fileHire(t, h, "god", "dock", `{"name":"dock","role":"ops","docker":"manage"}`)
	fileHire(t, h, "god", "gitty", `{"name":"gitty","role":"dev","git_ssh":true,"git_write":true}`)
	fileHire(t, h, "jim", "odd", `{"name":"odd","role":"dev","git_write":true}`)
	fileHire(t, h, "god", "bad", `{"name":"bad","role":"x","docker":"root"}`)
	fileHire(t, h, "jim", "sneak", `{"name":"sneak","role":"x","docker":"read"}`)
	if got := ProcessHires(nil, h, "sb"); len(got) != 0 {
		t.Fatalf("started without the power: %v", got)
	}
	by := map[string]PendingHire{}
	for _, p := range PendingHires(h) {
		by[p.Name] = p
	}
	if by["dock"].Docker != DockerManage || by["dock"].AccessText() != "Docker manage" {
		t.Fatalf("dock: %+v", by["dock"])
	}
	if by["odd"].AsksAccess() {
		t.Fatalf("git_write without git_ssh asks nothing: %+v", by["odd"])
	}
	if by["gitty"].GitMode() != GitWrite || by["gitty"].AccessText() != "git over SSH (write)" {
		t.Fatalf("gitty: %+v", by["gitty"])
	}
	if _, ok := by["sneak"]; !ok {
		t.Fatal("a worker's request with access must wait for the human")
	}
	if _, ok := by["bad"]; ok || !hasMail(h, "god", "[hire refused] bad") {
		t.Fatal("a bad docker mode must be refused")
	}
	// The human takes the access out before approving.
	if p, err := SetHireAccess(h, "gitty", DockerOff, GitRead); err != nil || p.GitMode() != GitRead {
		t.Fatalf("%+v %v", p, err)
	}
	if _, err := SetHireAccess(h, "gitty", DockerOff, "admin"); err == nil {
		t.Fatal("bad git mode accepted")
	}
	p, err := SetHireAccess(h, "dock", DockerOff, "")
	if err != nil || p.AsksAccess() {
		t.Fatalf("%+v %v", p, err)
	}
	if _, err := SetHireAccess(h, "dock", "root", ""); err == nil {
		t.Fatal("bad mode accepted")
	}

	pw := hive.GodPowers{Docker: true}
	if !GodMayGrant(pw, HireRequest{Docker: DockerRead}) || GodMayGrant(pw, HireRequest{Docker: DockerRead, GitSSH: true}) {
		t.Fatal("docker power")
	}
	pw = hive.GodPowers{Git: true}
	if !GodMayGrant(pw, HireRequest{GitSSH: true}) || GodMayGrant(pw, HireRequest{Docker: DockerManage}) || !GodMayGrant(hive.GodPowers{}, HireRequest{}) {
		t.Fatal("git power")
	}
	if d := hive.DefaultGodPowers(); d.Docker || d.Git {
		t.Fatal("Docker and Git powers must be off by default")
	}
}

// God's Git power sets the project's remotes to read or write, leaving the
// agent's other rules alone.
func TestGitSetRemotes(t *testing.T) {
	h, proj := testHive(t)
	t.Setenv("SB_HOME", t.TempDir())
	if out, err := exec.Command("git", "-C", proj, "init", "-q").CombinedOutput(); err != nil {
		t.Skip(string(out))
	}
	_ = exec.Command("git", "-C", proj, "remote", "add", "origin", "git@github.com:org/proj.git").Run()
	_ = h.EnsureAgent(hive.Role{Name: "ann", Kind: "claude", Cwd: proj})
	if err := SaveSpec(h, &LaunchSpec{Name: "ann", Cwd: proj}); err != nil {
		t.Fatal(err)
	}
	other, _ := AddGitRule(h, "ann", GitRule{Host: "gitlab.example.org", Repo: "x/y", Mode: GitWrite, Refs: []string{"sb/ann/*"}})
	mode := func() string {
		for _, r := range GitRules(h, "ann") {
			if r.Host == "github.com" && r.Repo == "org/proj" {
				return r.Mode
			}
		}
		return ""
	}
	if _, err := GitSetRemotes(h, "ann", GitWrite); err != nil || mode() != GitWrite {
		t.Fatalf("write: %q %v", mode(), err)
	}
	pol := GitPolicy{Rules: GitRules(h, "ann")}
	r, ok, _ := pol.Match("github.com", 22, "org/proj", GitWrite)
	if !ok {
		t.Fatal("no write")
	}
	if ok, _ := r.RefAllowed("ann", "refs/heads/main", false); ok {
		t.Fatal("main pushable by god's grant")
	}
	if ok, _ := r.RefAllowed("ann", "refs/heads/feature", true); ok {
		t.Fatal("delete allowed by god's grant")
	}
	if _, err := GitSetRemotes(h, "ann", GitRead); err != nil || mode() != GitRead {
		t.Fatalf("read: %q %v", mode(), err)
	}
	found := false
	for _, r := range GitRules(h, "ann") {
		if r.Key() == other.Key() && r.Mode == GitWrite && len(r.Refs) == 1 {
			found = true
		}
	}
	if !found {
		t.Fatal("another rule was touched")
	}
	if _, err := GitSetRemotes(h, "ann", "admin"); err == nil {
		t.Fatal("bad mode")
	}
}
