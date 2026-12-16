package office

// Docker through the office (connect/docker.go): the raw Docker socket is
// root on the host, so no sandboxed agent ever sees it. An agent the human
// switched it on for gets its own socket instead (DOCKER_HOST), served by
// its supervisor: a filtering proxy that forwards only what its mode
// allows, only on the objects it made (labelled sb.office / sb.agent), and
// refuses whatever would reach the host (privileged, host namespaces,
// devices, binds outside its folders, the socket itself).
//
// Per agent (its launch spec): off (default), read or manage. The office's
// settings (approval mode, image allow-list, default resource limits) are
// part of access.json; the approvals of runs and builds are
// docker-grants.json, both in the office's secret folder.

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
)

// Docker modes (HireOpts.Docker).
const (
	DockerOff    = ""
	DockerRead   = "read"
	DockerManage = "manage"
)

// Docker approval modes (DockerSettings.Approval).
const (
	DockerApproveNone  = "none"
	DockerApproveFirst = "first" // the first run of each image, and the first build
	DockerApproveEvery = "every" // every run and every build
)

// Labels on every object an agent makes through the office.
const (
	DockerLabelOffice = "sb.office"
	DockerLabelAgent  = "sb.agent"
)

// Default limits put on a container that sets none.
const (
	DefaultDockerMemory = "2g"
	DefaultDockerCPUs   = 2.0
	DefaultDockerPids   = 512
)

// DockerSettings is the office's Docker policy (access.json "docker").
type DockerSettings struct {
	Approval string   `json:"approval,omitempty"` // none | first | every ("": first)
	Images   []string `json:"images,omitempty"`   // allow-list of image globs (empty: any image)
	GPU      bool     `json:"gpu,omitempty"`      // device requests (--gpus) allowed
	Memory   string   `json:"memory,omitempty"`   // default memory limit ("": 2g)
	CPUs     float64  `json:"cpus,omitempty"`     // default CPUs (0: 2)
	Pids     int64    `json:"pids,omitempty"`     // default pids limit (0: 512)
}

// ApprovalMode is the effective approval mode.
func (d DockerSettings) ApprovalMode() string {
	if d.Approval == "" {
		return DockerApproveFirst
	}
	return d.Approval
}

// MemoryBytes is the default memory limit in bytes.
func (d DockerSettings) MemoryBytes() int64 {
	n, err := ParseBytes(orDefault(d.Memory, DefaultDockerMemory))
	if err != nil {
		n, _ = ParseBytes(DefaultDockerMemory)
	}
	return n
}

// NanoCPUs is the default CPU limit (Docker's NanoCpus).
func (d DockerSettings) NanoCPUs() int64 {
	c := d.CPUs
	if c <= 0 {
		c = DefaultDockerCPUs
	}
	return int64(c * 1e9)
}

// PidsLimit is the default pids limit.
func (d DockerSettings) PidsLimit() int64 {
	if d.Pids <= 0 {
		return DefaultDockerPids
	}
	return d.Pids
}

var bytesRe = regexp.MustCompile(`^([0-9]+(?:\.[0-9]+)?)\s*([kmgt]?)i?b?$`)

// ParseBytes reads 512m, 2g, 1.5G, 1048576.
func ParseBytes(s string) (int64, error) {
	m := bytesRe.FindStringSubmatch(strings.ToLower(strings.TrimSpace(s)))
	if m == nil {
		return 0, fmt.Errorf("size %q: a number with k, m, g or t (e.g. 2g)", hive.Clean(s, 30))
	}
	f, err := strconv.ParseFloat(m[1], 64)
	if err != nil || f <= 0 {
		return 0, fmt.Errorf("size %q: more than 0", hive.Clean(s, 30))
	}
	mul := map[string]float64{"": 1, "k": 1 << 10, "m": 1 << 20, "g": 1 << 30, "t": 1 << 40}[m[2]]
	return int64(f * mul), nil
}

// Check validates the settings.
func (d DockerSettings) Check() error {
	switch d.Approval {
	case "", DockerApproveNone, DockerApproveFirst, DockerApproveEvery:
	default:
		return fmt.Errorf("docker approval %q: none, first or every", hive.Clean(d.Approval, 30))
	}
	for _, g := range d.Images {
		if _, err := path.Match(g, "x"); err != nil || strings.TrimSpace(g) == "" {
			return fmt.Errorf("image pattern %q: a glob such as python:* or docker.io/library/*", hive.Clean(g, 60))
		}
	}
	if d.Memory != "" {
		if _, err := ParseBytes(d.Memory); err != nil {
			return err
		}
	}
	if d.CPUs < 0 || d.Pids < 0 {
		return errors.New("docker limits: cpus and pids are positive")
	}
	return nil
}

// ---- per agent ----

// CheckDockerMode validates a mode value.
func CheckDockerMode(m string) error {
	switch m {
	case DockerOff, DockerRead, DockerManage:
		return nil
	}
	return fmt.Errorf("docker %q: off, read or manage", hive.Clean(m, 20))
}

// DockerMode is agent's Docker mode now (its launch spec).
func DockerMode(h *hive.Hive, agent string) string {
	s, err := LoadSpec(h, agent)
	if err != nil || CheckDockerMode(s.Opts.Docker) != nil {
		return DockerOff
	}
	return s.Opts.Docker
}

// DockerSocket is where agent's supervisor serves its Docker proxy.
func DockerSocket(h *hive.Hive, name string) string {
	sum := sha256.Sum256([]byte(filepath.Clean(h.Root) + "\x00docker\x00" + name))
	return filepath.Join(hive.RunDir(), "d"+hex.EncodeToString(sum[:7])+".sock")
}

// dockerSocketCandidates: where a Docker (or Podman, or containerd)
// daemon's socket usually is, for the human's user.
func dockerSocketCandidates() []string {
	home, _ := os.UserHomeDir()
	uid := strconv.Itoa(os.Getuid())
	run := os.Getenv("XDG_RUNTIME_DIR")
	out := []string{
		"/var/run/docker.sock", "/run/docker.sock",
		"/run/user/" + uid + "/docker.sock", "/run/user/" + uid + "/podman/podman.sock",
		"/run/podman/podman.sock", "/var/run/podman/podman.sock",
		"/run/containerd/containerd.sock", "/var/run/containerd/containerd.sock",
	}
	if run != "" {
		out = append(out, filepath.Join(run, "docker.sock"), filepath.Join(run, "podman", "podman.sock"))
	}
	if home != "" {
		for _, p := range []string{".docker/run/docker.sock", ".docker/desktop/docker.sock", ".colima/default/docker.sock",
			".colima/docker.sock", ".orbstack/run/docker.sock", ".rd/docker.sock", ".lima/default/sock/docker.sock"} {
			out = append(out, filepath.Join(home, filepath.FromSlash(p)))
		}
	}
	if s := userDockerHostSocket(); s != "" {
		out = append(out, s)
	}
	return uniq(out)
}

// userDockerHostSocket is the unix socket of the human's DOCKER_HOST, if any.
func userDockerHostSocket() string {
	if s, ok := strings.CutPrefix(os.Getenv("DOCKER_HOST"), "unix://"); ok && filepath.IsAbs(s) {
		return filepath.Clean(s)
	}
	return ""
}

// RealDockerSockets are the daemon sockets on this machine, to hide from
// every sandboxed agent (and their real paths, when links).
func RealDockerSockets() []string {
	var out []string
	for _, p := range dockerSocketCandidates() {
		if _, err := os.Lstat(p); err != nil {
			continue
		}
		out = append(out, p)
		if r, err := filepath.EvalSymlinks(p); err == nil && r != p {
			out = append(out, r)
		}
	}
	return uniq(out)
}

// DeniedDockerSockets are the sockets a sandbox refuses a connect to by
// path (macOS): every candidate, there or not yet, so a daemon started
// after the agent is refused too.
func DeniedDockerSockets() []string {
	return uniq(append(dockerSocketCandidates(), RealDockerSockets()...))
}

// UnhiddenDockerSockets are the daemon sockets there now that a bwrap
// command line (an agent's Wrap) does not hide: a daemon started after the
// agent. Its supervisor starts it again, sandboxed anew.
func UnhiddenDockerSockets(wrap []string) []string {
	in := map[string]bool{}
	for _, a := range wrap {
		in[a] = true
	}
	var out []string
	for _, p := range dockerSocketCandidates() {
		if _, err := os.Lstat(p); err != nil || in[p] {
			continue
		}
		if r, err := filepath.EvalSymlinks(p); err == nil && in[r] {
			continue
		}
		out = append(out, p)
	}
	return out
}

// DockerDesktopWSLDir: Docker Desktop's sockets shared with WSL distros.
const DockerDesktopWSLDir = "/mnt/wsl/docker-desktop/shared-sockets"

// UserDockerHost is where the proxy reaches the human's daemon: their
// DOCKER_HOST (unix://, or tcp:// without TLS), else the first daemon
// socket there is. "" when none.
func UserDockerHost() string {
	if v := os.Getenv("DOCKER_HOST"); v != "" {
		return v
	}
	for _, p := range dockerSocketCandidates() {
		if st, err := os.Stat(p); err == nil && st.Mode()&os.ModeSocket != 0 && !strings.Contains(p, "containerd") {
			return "unix://" + p
		}
	}
	return ""
}

// DockerScope is what an agent's containers may mount from the host.
type DockerScope struct {
	Roots    []string // folders (and their subfolders) it may bind: its cwd, its worktree, its added folders, its hive folder
	ReadOnly []string // folders it may bind only read-only (the hive)
	Protect  []string // folders inside a root mounted read-only over any read-write bind of it (.claude)
	Deny     []string // never mounted, nor a folder holding one
	NoParent []string // never mounted, nor a folder above (/, the home folder)
}

// DockerScopeOf computes it from agent's launch spec (real paths).
func DockerScopeOf(h *hive.Hive, agent string) DockerScope {
	var sc DockerScope
	s, err := LoadSpec(h, agent)
	if err != nil {
		return sc
	}
	cwd := orDefault(s.Cwd, s.Opts.Cwd)
	work := append([]string{cwd}, extraFolders(h, s.Opts)...)
	for _, d := range work {
		if d == "" {
			continue
		}
		sc.Roots = append(sc.Roots, canonPath(d))
		sc.Protect = append(sc.Protect, filepath.Join(canonPath(d), ".claude"))
	}
	sc.Roots = uniq(append(sc.Roots, canonPath(h.AgentDir(agent))))
	sc.ReadOnly = []string{canonPath(h.Root)}
	home, _ := os.UserHomeDir()
	dirs, files := hiddenHomePaths(home, nil)
	hd, hf := herdr.Hidden()
	deny := append(append(append(append([]string{}, dirs...), files...), hd...), hf...)
	deny = append(deny, filepath.Dir(SecretsDir(h)), hive.RunDir(), filepath.Join(h.Root, ".launch"), filepath.Join(h.Root, "bin"),
		"/proc", "/sys", "/dev", "/run", "/var/run", "/etc", "/boot", "/root", "/var/lib/docker", "/var/lib/containerd", DockerDesktopWSLDir,
		"/System", "/Library", "/private/etc", "/var/root") // the last four: macOS
	deny = append(deny, dockerSocketCandidates()...)
	for _, d := range deny {
		if d != "" {
			sc.Deny = append(sc.Deny, filepath.Clean(d), canonPath(d))
		}
	}
	sc.Deny = uniq(sc.Deny)
	sc.NoParent = uniq([]string{"/", filepath.Clean(home), canonPath(home), "/home", "/Users", "/mnt", "/mnt/c"})
	return sc
}

// ---- approvals (agent × image, or agent × build) ----

func dockerGrantsPath(h *hive.Hive) string { return filepath.Join(SecretsDir(h), "docker-grants.json") }

type dockerGrant struct {
	Always bool      `json:"always,omitempty"`
	Once   bool      `json:"once,omitempty"`
	At     time.Time `json:"at"`
}

// DockerBuildObject is the grant object of builds.
const DockerBuildObject = "build"

func dockerKey(agent, obj string) string { return agent + "|" + obj }

func loadDockerGrants(h *hive.Hive) map[string]dockerGrant {
	g := map[string]dockerGrant{}
	readSecretJSON(dockerGrantsPath(h), &g)
	return g
}

// DockerAllowed says whether agent may run obj (an image, or "build")
// without asking, and spends a one-time approval. every: the office asks
// for every run, so only a one-time approval counts.
func DockerAllowed(h *hive.Hive, agent, obj string, every bool) bool {
	defer h.Lock("docker-grants")()
	all := loadDockerGrants(h)
	g, ok := all[dockerKey(agent, obj)]
	switch {
	case !ok:
		return false
	case g.Always && !every:
		return true
	case !g.Once:
		return false
	}
	if g.Always { // a standing approval stays; the one-time one is spent
		g.Once = false
		all[dockerKey(agent, obj)] = g
	} else {
		delete(all, dockerKey(agent, obj))
	}
	return writeSecret(dockerGrantsPath(h), all) == nil
}

func grantDocker(h *hive.Hive, agent, obj string, always bool) error {
	defer h.Lock("docker-grants")()
	all := loadDockerGrants(h)
	g := all[dockerKey(agent, obj)]
	g.Always, g.Once, g.At = g.Always || always, g.Once || !always, time.Now().UTC()
	all[dockerKey(agent, obj)] = g
	return writeSecret(dockerGrantsPath(h), all)
}

// DockerGrantInfo is one standing approval.
type DockerGrantInfo struct {
	Agent, Object string
	Always        bool
	At            time.Time
}

// DockerGrants lists the approvals, by agent then object.
func DockerGrants(h *hive.Hive) []DockerGrantInfo {
	var out []DockerGrantInfo
	for k, g := range loadDockerGrants(h) {
		a, obj, _ := strings.Cut(k, "|")
		out = append(out, DockerGrantInfo{Agent: a, Object: obj, Always: g.Always, At: g.At})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Agent != out[j].Agent {
			return out[i].Agent < out[j].Agent
		}
		return out[i].Object < out[j].Object
	})
	return out
}

// RevokeDocker drops agent's Docker approvals (obj "": all; agent "": everyone's for obj).
func RevokeDocker(h *hive.Hive, agent, obj string) (int, error) {
	defer h.Lock("docker-grants")()
	all := loadDockerGrants(h)
	n := 0
	for k := range all {
		a, o, _ := strings.Cut(k, "|")
		if (agent == "" || a == agent) && (obj == "" || o == obj) {
			delete(all, k)
			n++
		}
	}
	if n == 0 {
		return 0, nil
	}
	h.Log(map[string]any{"kind": "docker-revoke", "agent": agent, "object": obj, "count": n})
	return n, writeSecret(dockerGrantsPath(h), all)
}

// DockerAskPrefix starts the runner-ask name of a Docker question (Kind "docker").
const DockerAskPrefix = "docker:"

// FileDockerAsk asks the human whether agent may op ("run" or "build")
// obj (an image, or "build"). every: only "once" makes sense.
func FileDockerAsk(h *hive.Hive, agent, op, obj, detail string, every bool) (RunnerAsk, error) {
	why := ""
	if every {
		why = DockerApproveEvery
	}
	return FileRunnerAsk(h, RunnerAsk{Kind: "docker", Agent: agent, Host: obj, Key: op, Fingerprint: op + " " + obj, Why: why,
		Runner: Runner{Name: DockerAskPrefix + obj, Command: hive.Clean("docker "+op+" "+obj+" "+detail, 300)}})
}

// answerDocker is AnswerRun for a Docker question.
func answerDocker(h *hive.Hive, a RunnerAsk, allow, always bool) error {
	if a.Why == DockerApproveEvery {
		always = false
	}
	if allow {
		if err := grantDocker(h, a.Agent, a.Host, always); err != nil {
			return err
		}
	}
	p, _ := askFile(h, a.ID, ".answer")
	if err := writeSecret(p, RunnerAnswer{Allow: allow, Always: always, At: time.Now().UTC()}); err != nil {
		return err
	}
	h.Log(map[string]any{"kind": "docker-answer", "agent": a.Agent, "op": a.Key, "object": a.Host, "allow": allow, "always": always})
	if st, err := os.Lstat(strings.TrimSuffix(p, ".answer") + ".wait"); err == nil && time.Since(st.ModTime()) < 5*time.Second {
		return nil // the proxy still waits: it answers the docker command itself
	}
	CloseRunnerAsk(h, a.ID)
	what := "docker " + a.Key + " " + a.Host
	if allow {
		informSystem(h, a.Agent, "[docker] "+what+" approved", "The human approved "+what+". Run the docker command again.")
	} else {
		informSystem(h, a.Agent, "[docker] "+what+" declined", "The human declined "+what+". Do not try again; say what you needed it for.")
	}
	return nil
}
