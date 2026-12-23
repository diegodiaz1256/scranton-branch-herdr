package main

// sb doctor: what this machine needs for sb, checked without a UI. It runs
// no agent and no engine: it looks at files and PATH, asks herdr's socket
// for a ping, runs `herdr --version` and the sandbox probe (a trivial
// bwrap). Login files are only looked for (os.Stat): their contents are
// never read. Exit status 1 when a check fails; warnings do not fail.

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"scranton-branch-herdr/internal/connect"
	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
	"scranton-branch-herdr/internal/sandbox"
)

func registerQuickwinCmds() {
	register("doctor", "check this machine for sb: sandbox, herdr, plugin link, keys, engines and logins, sb build, gateway, memory, stale asks, split offices, connectors; --fix repairs what it can (--json)", cmdDoctor)
	register("worktrees", "list every agent worktree and branch (merged? dirty? age, agent fired?); --prune [--yes] removes the merged, clean ones of fired agents", cmdWorktrees)
}

// Doctor check levels.
const (
	docOK   = "ok"
	docInfo = "info" // optional, not there
	docWarn = "warn"
	docFail = "fail"
)

type docCheck struct {
	Name   string `json:"name"`
	Level  string `json:"level"`
	Detail string `json:"detail"`
	Fix    string `json:"fix,omitempty"`
	// repair does the fix (sb doctor --fix); it says what it did.
	repair func() (string, error)
}

// minHerdr is herdr-plugin.toml's min_herdr_version.
const minHerdr = "0.9.5"

// doctorEnv is what the checks look at (tests swap it).
type doctorEnv struct {
	home      string
	goos      string
	lookPath  func(string) (string, error)
	herdrVer  func() (string, error) // `herdr --version`
	ping      func() error
	selfExe   string // the running sb
	configDir string // herdr's (plugins.json, config.toml)
	probe     func() (sandbox.Kind, error)
	offices   func() []*hive.Hive // the offices to look into
	client    *herdr.Client       // nil: herdr is not asked about the agents
}

func realDoctorEnv() doctorEnv {
	home, _ := os.UserHomeDir()
	exe, _ := os.Executable()
	if r, err := filepath.EvalSymlinks(exe); err == nil {
		exe = r
	}
	c := herdr.New()
	return doctorEnv{
		home: home, goos: runtime.GOOS, lookPath: exec.LookPath, selfExe: exe,
		configDir: filepath.Dir(herdrConfigPath(nil)),
		herdrVer: func() (string, error) {
			out, err := exec.Command("herdr", "--version").Output()
			return strings.TrimSpace(string(out)), err
		},
		ping: c.Ping, client: c,
		probe: func() (sandbox.Kind, error) {
			k, _ := sandbox.Available()
			if k == sandbox.None {
				return k, nil
			}
			return k, sandbox.Probe()
		},
		offices: func() []*hive.Hive {
			var out []*hive.Hive
			for _, o := range hive.ListOffices(office.Session(c)) {
				out = append(out, &hive.Hive{Root: o.Root})
			}
			return out
		},
	}
}

func cmdDoctor(args []string) error {
	asJSON := slices.Contains(args, "--json")
	office.HireBin = sbBin()
	checks := runDoctor(realDoctorEnv())
	if slices.Contains(args, "--fix") && !asJSON {
		if repairDoctor(os.Stdout, checks) > 0 {
			checks = runDoctor(realDoctorEnv())
		}
	}
	if asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(checks)
	} else {
		printDoctor(os.Stdout, checks)
	}
	fails := 0
	for _, c := range checks {
		if c.Level == docFail {
			fails++
		}
	}
	if fails > 0 {
		return fmt.Errorf("%d check(s) failed", fails)
	}
	return nil
}

func printDoctor(w io.Writer, checks []docCheck) {
	mark := map[string]string{docOK: "✓", docInfo: "·", docWarn: "!", docFail: "✗"}
	fails, warns := 0, 0
	for _, c := range checks {
		fmt.Fprintf(w, "%s %-22s %s\n", mark[c.Level], c.Name, c.Detail)
		if c.Fix != "" && c.Level != docOK {
			for _, l := range strings.Split(c.Fix, "\n") {
				fmt.Fprintf(w, "    %s\n", l)
			}
		}
		switch c.Level {
		case docFail:
			fails++
		case docWarn:
			warns++
		}
	}
	fmt.Fprintf(w, "\n%d failed, %d warning(s)\n", fails, warns)
	if n := len(repairable(checks)); n > 0 {
		fmt.Fprintf(w, "sb doctor --fix repairs %d of them\n", n)
	}
}

// repairable are the checks sb can fix by itself.
func repairable(checks []docCheck) []docCheck {
	var out []docCheck
	for _, c := range checks {
		if c.repair != nil && c.Level != docOK {
			out = append(out, c)
		}
	}
	return out
}

// repairDoctor does those fixes and says how each went.
func repairDoctor(w io.Writer, checks []docCheck) int {
	list := repairable(checks)
	for _, c := range list {
		msg, err := c.repair()
		if err != nil {
			fmt.Fprintf(w, "✗ %-22s %v\n", c.Name, err)
			continue
		}
		fmt.Fprintf(w, "✓ %-22s %s\n", c.Name, msg)
	}
	if len(list) > 0 {
		fmt.Fprintln(w)
	}
	return len(list)
}

func runDoctor(e doctorEnv) []docCheck {
	var out []docCheck
	add := func(name, level, detail, fix string) {
		out = append(out, docCheck{Name: name, Level: level, Detail: detail, Fix: fix})
	}
	repair := func(f func() (string, error)) { out[len(out)-1].repair = f }

	// The OS sandbox: bwrap with user namespaces, or sandbox-exec.
	switch k, err := e.probe(); {
	case k == sandbox.None:
		add("sandbox", docFail, "no OS sandbox found: sb refuses to start agents", sandbox.InstallHint())
	case err != nil:
		why := "user namespaces blocked?"
		if k == sandbox.Seatbelt {
			why = "sb inside another sandbox?"
		}
		add("sandbox", docFail, string(k)+" is installed but cannot create a sandbox ("+why+")", err.Error())
	default:
		detail := string(k) + " works"
		switch k {
		case sandbox.Bwrap:
			detail += " (user namespaces available)"
		case sandbox.Seatbelt:
			detail += " (sandbox-exec, macOS seatbelt)"
		}
		add("sandbox", docOK, detail, "")
	}

	// herdr: installed, new enough, its socket answers.
	if _, err := e.lookPath("herdr"); err != nil {
		add("herdr", docFail, "herdr is not on PATH", "install herdr "+minHerdr+" or later: https://herdr.dev")
	} else if v, err := e.herdrVer(); err != nil {
		add("herdr", docFail, "herdr --version failed: "+err.Error(), "")
	} else if ver := versionIn(v); ver == "" {
		add("herdr", docWarn, "unknown version: "+hive.Clean(v, 80), "")
	} else if versionLess(ver, minHerdr) {
		add("herdr", docFail, "herdr "+ver+" is older than "+minHerdr, "update herdr (herdr update, or its installer)")
	} else {
		add("herdr", docOK, "herdr "+ver, "")
	}
	if err := e.ping(); err != nil {
		add("herdr socket", docFail, "the herdr server does not answer: "+hive.Clean(err.Error(), 160), "start herdr (or run this inside it); HERDR_SOCKET_PATH points elsewhere?")
	} else {
		add("herdr socket", docOK, "the server answers", "")
	}

	// The plugin: linked, enabled, at this checkout.
	root := ""
	switch pr, enabled, err := pluginRoot(e.configDir); {
	case err != nil:
		add("plugin", docFail, "scranton-branch is not linked in herdr ("+hive.Clean(err.Error(), 120)+")", `herdr plugin link "$PWD"   (in this checkout)`)
	case !enabled:
		root = pr
		add("plugin", docFail, "linked at "+pr+" but disabled", "herdr plugin enable "+pluginID())
	default:
		root = pr
		if co := checkoutOf(e.selfExe); co != "" && filepath.Clean(co) != filepath.Clean(pr) {
			add("plugin", docWarn, "linked to "+pr+", this sb is from "+co, `herdr plugin link "`+co+`"   (to use this checkout)`)
		} else if _, err := os.Stat(filepath.Join(pr, "herdr-plugin.toml")); err != nil {
			add("plugin", docFail, "linked to "+pr+", which has no herdr-plugin.toml", `herdr plugin link "$PWD"   (in the checkout)`)
		} else {
			add("plugin", docOK, "linked to "+pr, "")
		}
	}

	// The Alt shortcuts in herdr's config.
	cfg, _ := os.ReadFile(filepath.Join(e.configDir, "config.toml"))
	switch {
	case !strings.Contains(string(cfg), keysBegin):
		add("shortcuts", docWarn, "the Alt shortcuts are not installed", "sb keys install")
	case withKeys(string(cfg)) != string(cfg):
		add("shortcuts", docWarn, "the Alt shortcuts are from an older sb", "sb keys install")
	default:
		add("shortcuts", docOK, "installed", "")
	}

	// herdr's toasts are off unless its config turns them on: approvals would
	// show only in the indicator.
	if m := toastRe.FindStringSubmatch(string(cfg)); m == nil || m[1] == "off" {
		add("notices", docWarn, "herdr's toasts are off: no notice when an agent waits for you", "in "+filepath.Join(e.configDir, "config.toml")+": [ui.toast] delivery = \"herdr\"   (then sb notify test)")
	} else {
		add("notices", docOK, "herdr toasts: "+m[1], "")
	}

	// Engines on PATH, and their login files (presence only).
	for _, kind := range engineKinds {
		bin := kind
		if kind == "cursor" {
			bin = "cursor-agent"
		}
		if _, err := e.lookPath(bin); err != nil {
			lvl := docInfo
			if kind == "claude" {
				lvl = docFail
			}
			add("engine "+kind, lvl, "not installed", engineInstall[kind])
			continue
		}
		files, known := loginFiles(kind, e.home, e.goos)
		switch {
		case !known && kind == "claude" && e.goos == "darwin":
			add("engine "+kind, docOK, "installed (its login is in the macOS Keychain: not checked)", "")
		case !known:
			add("engine "+kind, docOK, "installed (its login is not checked)", "")
		case anyExists(files):
			add("engine "+kind, docOK, "installed, logged in", "")
		default:
			add("engine "+kind, docWarn, "installed, no login found ("+tilde(files[0])+")", "run "+bin+" once in a shell of yours and sign in (or give it an API key in Setup)")
		}
	}

	// sb itself: the sb on PATH and the agents' copy are this build.
	self := fileSum(e.selfExe)
	if p, err := e.lookPath("sb"); err != nil {
		add("sb on PATH", docWarn, "no sb on PATH", "add ~/.local/bin to PATH (scripts/build.sh --install puts sb there)")
	} else if r, _ := filepath.EvalSymlinks(p); fileSum(orDefaultStr(r, p)) != self {
		add("sb on PATH", docWarn, p+" is another build than this one ("+e.selfExe+")", "scripts/build.sh --install   (or herdr plugin link again)")
	} else {
		add("sb on PATH", docOK, p+" is this build", "")
	}
	if root != "" {
		agents := filepath.Join(e.home, ".local", "bin", "sb")
		if built := filepath.Join(root, "bin", "sb"); fileSum(built) != "" && fileSum(agents) != "" && fileSum(built) != fileSum(agents) {
			add("agents' sb", docWarn, agents+" differs from the plugin's "+built, "scripts/build.sh --install   (then Office: apply the sb update)")
		}
	}

	// Each office: its gateway (when it has connectors) and stale supervisors.
	for _, h := range e.offices() {
		name := h.Name()
		if conns, err := office.LoadConnectors(h); err == nil && len(conns) > 0 {
			if connect.Running(h) {
				add("gateway "+name, docOK, "the connector gateway answers", "")
			} else {
				add("gateway "+name, docWarn, fmt.Sprintf("%d connector(s), no gateway running (it starts with the next agent that uses one)", len(conns)), "sb connectors test <id>")
			}
		}
		var stale, manual []string
		for _, n := range h.Members() {
			switch office.SupervisorStale(h, n) {
			case office.StaleAuto:
				stale = append(stale, n)
			case office.StaleManual:
				manual = append(manual, n)
			}
		}
		if len(manual) > 0 {
			add("supervisors "+name, docWarn, "run a replaced sb and cannot reload: "+strings.Join(manual, ", "), "sb update --when-free   (or q in each pane, then start it again)")
		} else if len(stale) > 0 {
			add("supervisors "+name, docInfo, "reload the new sb at their next start: "+strings.Join(stale, ", "), "sb update --when-free")
		}
		if len(manual)+len(stale) > 0 && e.client != nil {
			repair(func() (string, error) {
				return office.ApplyUpdate(e.client, h, func(s office.StaleAgent) string {
					if len(s.Blockers) > 0 {
						return office.UpdateLater
					}
					return office.UpdateNow
				}).String(), nil
			})
		}
		doctorOffice(e, h, add, repair)
	}
	return out
}

// pluginRoot reads herdr's plugins.json for scranton-branch.
func pluginRoot(configDir string) (root string, enabled bool, err error) {
	b, err := os.ReadFile(filepath.Join(configDir, "plugins.json"))
	if err != nil {
		return "", false, err
	}
	var ps []struct {
		ID      string `json:"plugin_id"`
		Root    string `json:"plugin_root"`
		Enabled *bool  `json:"enabled"`
	}
	if err := json.Unmarshal(b, &ps); err != nil {
		return "", false, fmt.Errorf("plugins.json: %v", err)
	}
	for _, p := range ps {
		if p.ID == pluginID() {
			return p.Root, p.Enabled == nil || *p.Enabled, nil
		}
	}
	return "", false, fmt.Errorf("not in %s", tilde(filepath.Join(configDir, "plugins.json")))
}

// checkoutOf is the checkout an sb binary was built in (<root>/bin/sb), or "".
func checkoutOf(exe string) string {
	root := filepath.Dir(filepath.Dir(exe))
	if filepath.Base(filepath.Dir(exe)) != "bin" {
		return ""
	}
	if _, err := os.Stat(filepath.Join(root, "herdr-plugin.toml")); err != nil {
		return ""
	}
	return root
}

// loginFiles are where an engine keeps its login; known=false when sb does
// not know (or it lives in the macOS Keychain). Never read: only looked for.
func loginFiles(kind, home, goos string) (files []string, known bool) {
	j := func(p ...string) string { return filepath.Join(append([]string{home}, p...)...) }
	switch kind {
	case "claude":
		if goos == "darwin" {
			return nil, false // the Keychain
		}
		dir := orDefaultStr(os.Getenv("CLAUDE_CONFIG_DIR"), j(".claude"))
		return []string{filepath.Join(dir, ".credentials.json")}, true
	case "codex":
		dir := orDefaultStr(os.Getenv("CODEX_HOME"), j(".codex"))
		return []string{filepath.Join(dir, "auth.json")}, true
	case "gemini":
		return []string{j(".gemini", "oauth_creds.json"), j(".gemini", ".env")}, true
	case "qwen":
		return []string{j(".qwen", "oauth_creds.json")}, true
	case "opencode":
		return []string{j(".local", "share", "opencode", "auth.json")}, true
	case "pi":
		return []string{j(".pi", "agent", "auth.json")}, true
	}
	return nil, false
}

func anyExists(files []string) bool {
	for _, f := range files {
		if _, err := os.Stat(f); err == nil {
			return true
		}
	}
	return false
}

// fileSum is a file's sha256 ("" when unreadable).
func fileSum(p string) string {
	if p == "" {
		return ""
	}
	f, err := os.Open(p)
	if err != nil {
		return ""
	}
	defer f.Close()
	s := sha256.New()
	if _, err := io.Copy(s, f); err != nil {
		return ""
	}
	return fmt.Sprintf("%x", s.Sum(nil))
}

var verRe = regexp.MustCompile(`\d+\.\d+(\.\d+)?`)

func versionIn(s string) string { return verRe.FindString(s) }

// versionLess compares dotted numbers.
func versionLess(a, b string) bool {
	pa, pb := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < max(len(pa), len(pb)); i++ {
		var x, y int
		if i < len(pa) {
			x, _ = strconv.Atoi(pa[i])
		}
		if i < len(pb) {
			y, _ = strconv.Atoi(pb[i])
		}
		if x != y {
			return x < y
		}
	}
	return false
}

// doctorSetupItems are the doctor's checks the Setup view does not have
// already (herdr, the plugin link, sb's build, gateways, supervisors).
func doctorSetupItems() []setupItem {
	var out []setupItem
	for _, c := range runDoctor(realDoctorEnv()) {
		if c.Name == "sandbox" || c.Name == "shortcuts" || strings.HasPrefix(c.Name, "engine ") {
			continue
		}
		st := map[string]string{docOK: "ok", docInfo: "optional", docWarn: "optional", docFail: "missing"}[c.Level]
		it := setupItem{name: "Doctor: " + c.Name, value: c.Detail, state: st, help: "From sb doctor."}
		if c.Fix != "" && c.Level != docOK {
			it.help += " " + c.Fix
		}
		out = append(out, it)
	}
	return out
}

// toastRe is [ui.toast] delivery in herdr's config.
var toastRe = regexp.MustCompile(`(?ms)^[ \t]*\[ui\.toast\][ \t]*(?:#[^\n]*)?\n(?:[^\[\n][^\n]*\n|[ \t]*\n)*?[ \t]*delivery[ \t]*=[ \t]*"(\w+)"`)
