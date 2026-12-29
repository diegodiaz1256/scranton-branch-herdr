package office

import (
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"scranton-branch-herdr/internal/hive"
)

// The human's Docker socket is root on the host: hidden from every agent,
// switched on or not; one switched on may reach its own proxy socket.
func TestDockerSocketHidden(t *testing.T) {
	if _, err := SandboxFor("codex", false); err != nil {
		t.Skip("no OS sandbox here: ", err)
	}
	h, proj := testHive(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("SB_HOME", t.TempDir())
	t.Setenv("HERDR_SOCKET_PATH", "")
	sd, err := os.MkdirTemp("/tmp", "sbds")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(sd)
	sock := filepath.Join(sd, "docker.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	t.Setenv("DOCKER_HOST", "unix://"+sock)
	if !strings.Contains(strings.Join(RealDockerSockets(), " "), sock) || UserDockerHost() != "unix://"+sock {
		t.Fatalf("sockets %v, host %s", RealDockerSockets(), UserDockerHost())
	}
	pr, err := Prepare(h, HireOpts{Name: "cody", Kind: "opencode", Cwd: proj, SbBin: "/opt/sb"})
	if err != nil {
		t.Fatal(err)
	}
	w, want := strings.Join(pr.Wrap, " "), "--ro-bind /dev/null "+sock
	if pr.Mode == "seatbelt" { // its rules are in the file of -f
		b, _ := os.ReadFile(pr.Wrap[len(pr.Wrap)-1])
		w, want = string(b), `(deny network-outbound (remote unix-socket (path-literal "`+sock+`")))`
	}
	if !strings.Contains(w, want) {
		t.Fatal("the Docker socket is reachable inside the sandbox:", w)
	}
	if _, err := Prepare(h, HireOpts{Name: "jim", Kind: "claude", Cwd: proj, SbBin: "/opt/sb", Docker: DockerManage}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(h.AgentDir("jim"), "settings.json"))
	if !strings.Contains(string(b), `"`+sock+`"`) {
		t.Fatal("claude's shell may reach the Docker socket")
	}
	if !strings.Contains(string(b), DockerSocket(h, "jim")) {
		t.Fatal("claude's shell may not reach its Docker proxy")
	}
}

// A daemon started after the agent: its socket was not there to hide, so
// the supervisor sees it unhidden and starts the agent again, which hides it.
func TestDockerSocketLateDaemon(t *testing.T) {
	if _, err := SandboxFor("codex", false); err != nil {
		t.Skip("no OS sandbox here: ", err)
	}
	h, proj := testHive(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("SB_HOME", t.TempDir())
	t.Setenv("HERDR_SOCKET_PATH", "")
	sd, err := os.MkdirTemp("/tmp", "sbds")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(sd)
	sock := filepath.Join(sd, "docker.sock")
	t.Setenv("DOCKER_HOST", "unix://"+sock)
	if !strings.Contains(strings.Join(DeniedDockerSockets(), " "), sock) {
		t.Fatal("a socket not there yet is not denied by path")
	}
	if runtime.GOOS != "linux" {
		return // denied by path from the start: nothing to restart
	}
	opts := HireOpts{Name: "cody", Kind: "opencode", Cwd: proj, SbBin: "/opt/sb"}
	pr, err := Prepare(h, opts)
	if err != nil {
		t.Fatal(err)
	}
	if u := UnhiddenDockerSockets(pr.Wrap); len(u) != 0 {
		t.Fatal("no daemon yet, unhidden:", u)
	}
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if u := UnhiddenDockerSockets(pr.Wrap); strings.Join(u, " ") != sock {
		t.Fatal("the late daemon's socket is not seen:", u)
	}
	if pr, err = Prepare(h, opts); err != nil {
		t.Fatal(err)
	}
	if u := UnhiddenDockerSockets(pr.Wrap); len(u) != 0 {
		t.Fatal("prepared again, still unhidden:", u)
	}
}

func TestDockerScopeAndSettings(t *testing.T) {
	h, proj := testHive(t)
	t.Setenv("SB_HOME", t.TempDir())
	s := &LaunchSpec{Name: "jim", Kind: "claude", Cwd: proj, Opts: HireOpts{Name: "jim", Docker: DockerRead}}
	if err := h.EnsureAgent(hive.Role{Name: "jim", Kind: "claude", Cwd: proj}); err != nil {
		t.Fatal(err)
	}
	if err := SaveSpec(h, s); err != nil {
		t.Fatal(err)
	}
	if DockerMode(h, "jim") != DockerRead || DockerMode(h, "nobody") != DockerOff {
		t.Fatal("mode")
	}
	sc := DockerScopeOf(h, "jim")
	if len(sc.Roots) != 2 || sc.Roots[0] != canonPath(proj) || sc.Roots[1] != canonPath(h.AgentDir("jim")) {
		t.Fatalf("roots %v", sc.Roots)
	}
	if sc.ReadOnly[0] != canonPath(h.Root) || sc.Protect[0] != filepath.Join(canonPath(proj), ".claude") {
		t.Fatalf("scope %+v", sc)
	}
	deny := strings.Join(sc.Deny, " ")
	for _, d := range []string{filepath.Dir(SecretsDir(h)), "/proc", "/var/run", "/etc"} {
		if !strings.Contains(deny, d) {
			t.Fatalf("%s not denied: %s", d, deny)
		}
	}
	for _, bad := range []DockerSettings{{Approval: "sometimes"}, {Images: []string{"["}}, {Memory: "lots"}, {CPUs: -1}} {
		if bad.Check() == nil {
			t.Fatalf("%+v accepted", bad)
		}
	}
	d := DockerSettings{Memory: "512m", CPUs: 1.5}
	if d.MemoryBytes() != 512<<20 || d.NanoCPUs() != 1.5e9 || d.PidsLimit() != DefaultDockerPids || d.ApprovalMode() != DockerApproveFirst {
		t.Fatalf("%+v", d)
	}
	if CheckDockerMode("root") == nil {
		t.Fatal("mode root accepted")
	}
}
