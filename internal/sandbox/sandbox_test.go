package sandbox

import (
	"reflect"
	"slices"
	"strings"
	"testing"
)

func pairs(args []string, flag string) []string {
	var out []string
	for i, a := range args {
		if a == flag && i+1 < len(args) {
			out = append(out, args[i+1])
		}
	}
	return out
}

func in(xs []string) func(string) bool { return func(p string) bool { return slices.Contains(xs, p) } }

// pi-sandbox.test.cjs: the disk is read-only except the writable set; /tmp is private; credentials are hidden.
func TestReadOnlyExceptWritable(t *testing.T) {
	a := BwrapArgs(Profile{
		Writable:      []string{"/home/u/office/hive/agents/jim", "/home/u/office/hive", "/home/u/project/"},
		WritableFiles: []string{"/home/u/.pi/agent/auth.json"},
		Home:          "/home/u",
	}, in([]string{"/home/u/.ssh", "/home/u/.aws", "/home/u/.pi/agent/auth.json"}))
	if !reflect.DeepEqual(a[:11], []string{"--die-with-parent", "--unshare-pid", "--ro-bind", "/", "/", "--dev", "/dev", "--proc", "/proc", "--tmpfs", "/tmp"}) {
		t.Fatal(a[:11])
	}
	if got := pairs(a, "--bind-try"); !reflect.DeepEqual(got, []string{"/home/u/office/hive/agents/jim", "/home/u/office/hive", "/home/u/project"}) {
		t.Fatal(got)
	}
	if got := pairs(a, "--bind"); !reflect.DeepEqual(got, []string{"/home/u/.pi/agent/auth.json"}) {
		t.Fatal(got)
	}
	if got := pairs(a, "--tmpfs"); !reflect.DeepEqual(got, []string{"/tmp", "/home/u/.ssh", "/home/u/.aws"}) {
		t.Fatal("only existing credential folders are hidden:", got)
	}
	if slices.Index(a, "/home/u/.ssh") < lastIndex(a, "--bind-try") {
		t.Fatal("hidden after the writable binds")
	}
	if slices.Contains(a, "--unshare-net") {
		t.Fatal("host network by default")
	}
	if !slices.Contains(a, "WSL_INTEROP") {
		t.Fatal("WSL_INTEROP unset")
	}
}

func lastIndex(xs []string, s string) int {
	for i := len(xs) - 1; i >= 0; i-- {
		if xs[i] == s {
			return i
		}
	}
	return -1
}

// pi-sandbox.test.cjs: folders it may not read are hidden; no network when asked; nonsense paths are dropped.
func TestHiddenNoNetworkNonsense(t *testing.T) {
	a := BwrapArgs(Profile{Writable: []string{"/", "/tmp", "relative", "/ok"}, Hide: []string{"/home/u/office/confidential"}, Home: "/home/u", Network: "none"},
		in([]string{"/home/u/office/confidential"}))
	if got := pairs(a, "--bind-try"); !reflect.DeepEqual(got, []string{"/ok"}) {
		t.Fatal(got)
	}
	if !slices.Contains(pairs(a, "--tmpfs"), "/home/u/office/confidential") || !slices.Contains(a, "--unshare-net") {
		t.Fatal(a)
	}
}

// pi-sandbox.test.cjs: mount points to check.
func TestMountPoints(t *testing.T) {
	m := MountPoints(Profile{Hide: []string{"/x"}, WritableFiles: []string{"/home/u/.pi/agent/auth.json"}, Home: "/home/u/"})
	for _, want := range []string{"/home/u/.ssh", "/x", "/home/u/.pi/agent/auth.json", "/run/WSL", "/home/u/.aws", "/home/u/.netrc"} {
		if !slices.Contains(m, want) {
			t.Fatal("missing", want)
		}
	}
	creds := 0
	for _, s := range CloudCredentials {
		creds += len(s.Dirs) + len(s.Files)
	}
	if len(m) != len(SecretHomeDirs)+creds+3 {
		t.Fatal(len(m))
	}
}

// sandbox-escapes.test.cjs: bubblewrap keeps the controls read-only over a writable folder.
func TestControlsOverWritable(t *testing.T) {
	a := BwrapArgs(Profile{Writable: []string{"/h/hive", "/h/hive/agents/jim"}, ReadOnly: []string{"/h/hive/agents"},
		Controls: []string{"/h/hive/bin", "/h/hive/agents/jim/settings.json"}, Home: "/home/u"}, func(string) bool { return false })
	if lastIndex(a, "/h/hive/bin") <= slices.Index(a, "/h/hive") {
		t.Fatal("after the hive is opened")
	}
	i := lastIndex(a, "/h/hive/agents/jim/settings.json")
	if a[i-2] != "--ro-bind-try" {
		t.Fatal(a[i-2])
	}
	if i <= lastIndex(a, "/h/hive/agents/jim") {
		t.Fatal("after its own folder is reopened")
	}
	// The agent's own folder is reopened after the read-only agents/ mount.
	if lastIndex(a, "/h/hive/agents/jim") <= slices.Index(a, "/h/hive/agents") {
		t.Fatal("own folder not reopened")
	}
}

// cloud-credentials.test.cjs: folders under a tmpfs, files under /dev/null, exposed ones left readable.
func TestCredentials(t *testing.T) {
	present := []string{"/home/u/.ssh", "/home/u/.aws", "/home/u/.config/gh", "/home/u/.netrc", "/home/u/.git-credentials"}
	hidden := BwrapArgs(Profile{Home: "/home/u"}, in(present))
	if got := pairs(hidden, "--tmpfs"); !reflect.DeepEqual(got, []string{"/tmp", "/home/u/.ssh", "/home/u/.config/gh", "/home/u/.aws"}) {
		t.Fatal(got)
	}
	var devnull []string
	for i, a := range hidden {
		if a == "--ro-bind" && i+2 < len(hidden) && hidden[i+1] == "/dev/null" {
			devnull = append(devnull, hidden[i+2])
		}
	}
	if !reflect.DeepEqual(devnull, []string{"/home/u/.netrc", "/home/u/.git-credentials"}) {
		t.Fatal(devnull)
	}
	gh := BwrapArgs(Profile{Home: "/home/u", Expose: []string{"gh", "git"}}, in(present))
	if slices.Contains(gh, "/home/u/.config/gh") || slices.Contains(gh, "/home/u/.git-credentials") {
		t.Fatal("exposed")
	}
	for _, w := range []string{"/home/u/.ssh", "/home/u/.aws", "/home/u/.netrc"} {
		if !slices.Contains(gh, w) {
			t.Fatal("the rest stay hidden", w)
		}
	}
}

func TestSeatbelt(t *testing.T) {
	s := SeatbeltProfile(Profile{Writable: []string{"/h/hive", "/h/hive/agents/jim"}, ReadOnly: []string{"/h/hive/agents"},
		Controls: []string{"/h/hive/agents/jim/settings.json"}, Home: "/Users/u"})
	order := []string{
		`(deny file-write*)`,
		`(allow file-write* (subpath "/h/hive"))`,
		`(deny file-write* (subpath "/h/hive/agents"))`,
		`(allow file-write* (subpath "/h/hive/agents/jim"))`,
		`(deny file-write* (subpath "/h/hive/agents/jim/settings.json"))`,
		`(deny file-read* file-write* (subpath "/Users/u/.ssh"))`,
	}
	last := -1
	for _, o := range order {
		i := strings.LastIndex(s, o)
		if i < 0 || i < last {
			t.Fatalf("%s missing or out of order in\n%s", o, s)
		}
		last = i
	}
}

// sandbox-escapes.test.cjs: a Claude agent may not run commands outside its
// sandbox; controls read-only to its shell and refused to its file tools.
func TestClaudeSettings(t *testing.T) {
	s := ClaudeSettings(ClaudeOpts{
		HookCommand: "/x/sb hook claude", Writable: []string{"/p", "/h/agents/jim", "/h"},
		ControlsNow:     []string{"/h/agents/jim/settings.json"},
		ControlPatterns: []string{"/h/agents/*/settings.json", "/h/bin"},
		DenyRead:        []string{"/home/u/.ssh"}, RequireSandbox: true,
	})
	sb := s["sandbox"].(map[string]any)
	if sb["enabled"] != true || sb["allowUnsandboxedCommands"] != false || sb["failIfUnavailable"] != true {
		t.Fatal(sb)
	}
	fs := sb["filesystem"].(map[string]any)
	if !reflect.DeepEqual(fs["denyWrite"], []string{"/h/agents/jim/settings.json"}) {
		t.Fatal(fs)
	}
	rules := s["permissions"].(map[string]any)["deny"].([]string)
	for _, want := range []string{"Edit(//h/agents/*/settings.json)", "Edit(//h/bin/**)", "Read(//home/u/.ssh/**)"} {
		if !slices.Contains(rules, want) {
			t.Fatal("missing rule", want, rules)
		}
	}
	hooks := s["hooks"].(map[string]any)
	for _, ev := range []string{"PreToolUse", "PostToolUse", "UserPromptSubmit", "Stop"} {
		if hooks[ev] == nil {
			t.Fatal("hook", ev)
		}
	}
}

func TestAllowUnixSocket(t *testing.T) {
	s := ClaudeSettings(ClaudeOpts{HookCommand: "sb hook claude"})
	AllowUnixSocket(s, "/state/run/k1.sock", false)
	n := s["sandbox"].(map[string]any)["network"].(map[string]any)
	if got := n["allowUnixSockets"].([]string); len(got) != 1 || got[0] != "/state/run/k1.sock" || n["allowAllUnixSockets"] != nil {
		t.Fatalf("macOS: %v", n)
	}
	AllowUnixSocket(s, "/state/run/k1.sock", true)
	if n["allowAllUnixSockets"] != true {
		t.Fatalf("linux: %v", n)
	}
}

// A unix socket hidden as a file is still reachable by connect on macOS:
// the profile denies connecting to the Docker daemon's sockets.
func TestSeatbeltDenySockets(t *testing.T) {
	s := SeatbeltProfile(Profile{Home: "/Users/u", DenySockets: []string{"/var/run/docker.sock", "/Users/u/.docker/run/docker.sock"}})
	for _, want := range []string{
		`(deny network-outbound (remote unix-socket (path-literal "/var/run/docker.sock")))`,
		`(deny network-outbound (remote unix-socket (path-literal "/Users/u/.docker/run/docker.sock")))`,
	} {
		if !strings.Contains(s, want) {
			t.Fatalf("missing %s in\n%s", want, s)
		}
	}
}
