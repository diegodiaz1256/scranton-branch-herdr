package sandbox

import (
	"regexp"
	"strings"
)

// ClaudeOpts configures one Claude Code agent's settings.json.
type ClaudeOpts struct {
	HookCommand     string   // the command Claude runs for every hook
	Writable        []string // sandbox.filesystem.allowWrite + additionalDirectories
	ControlsNow     []string // real paths: sandbox.filesystem.denyWrite
	ControlPatterns []string // with `*`: Edit(...) deny rules (agents hired later too)
	DenyRead        []string // folders hidden from the shell and the file tools
	DenyReadFiles   []string
	RequireSandbox  bool // failIfUnavailable: never run the shell unconfined
}

var dirControl = regexp.MustCompile(`/(?:bin|\.gemini-hive|extensions|plugins?)$`)

// ClaudeSettings is the settings.json passed with --settings (hive.ts
// hookSettings): Claude Code's native sandbox for Bash, the permission
// rules for the file tools, and every relevant hook routed to `sb hook`.
func ClaudeSettings(o ClaudeOpts) map[string]any {
	entry := func(matcher string) map[string]any {
		e := map[string]any{"hooks": []any{map[string]any{"type": "command", "command": o.HookCommand, "timeout": 30}}}
		if matcher != "" {
			e["matcher"] = matcher
		}
		return e
	}
	var deny []string
	for _, d := range o.DenyRead {
		d = strings.TrimLeft(d, "/")
		deny = append(deny, "Read(/"+"/"+d+"/**)", "Edit(/"+"/"+d+"/**)")
	}
	for _, f := range o.DenyReadFiles {
		f = strings.TrimLeft(f, "/")
		deny = append(deny, "Read(/"+"/"+f+")", "Edit(/"+"/"+f+")")
	}
	for _, p := range o.ControlPatterns {
		suffix := ""
		if dirControl.MatchString(p) {
			suffix = "/**"
		}
		// Claude Code permission paths: `//abs/path` is an absolute path.
		deny = append(deny, "Edit(/"+p+suffix+")")
	}
	fs := map[string]any{"allowWrite": o.Writable}
	if len(o.ControlsNow) > 0 {
		fs["denyWrite"] = o.ControlsNow
	}
	if len(o.DenyRead)+len(o.DenyReadFiles) > 0 {
		fs["denyRead"] = append(append([]string{}, o.DenyRead...), o.DenyReadFiles...)
	}
	sb := map[string]any{
		"enabled":                  true,
		"allowUnsandboxedCommands": false,
		"filesystem":               fs,
	}
	if o.RequireSandbox {
		sb["failIfUnavailable"] = true
	}
	// The office's own tools never prompt: they do their own checks, and what
	// needs the human (a hire) waits for them in the office.
	perms := map[string]any{"additionalDirectories": o.Writable, "allow": []string{"mcp__sb"}}
	if len(deny) > 0 {
		perms["deny"] = deny
	}
	return map[string]any{
		"sandbox":     sb,
		"permissions": perms,
		"hooks": map[string]any{
			"PreToolUse":  []any{entry("*")},
			"PostToolUse": []any{entry("*")},
			// A failed call: its permission request is over too.
			"PostToolUseFailure": []any{entry("*")},
			"UserPromptSubmit":   []any{entry("")},
			"Stop":               []any{entry("")},
			"SessionStart":       []any{entry("")},
			"Notification":       []any{entry("")},
			// A turn that ended on an API error: the breaker's error-storm arm.
			"StopFailure": []any{entry("")},
			// It waits for the human: a day.
			"PermissionRequest": []any{map[string]any{"hooks": []any{map[string]any{"type": "command", "command": o.HookCommand, "timeout": 86400}}}},
		},
	}
}

// AllowUnixSocket lets the sandboxed shell of a Claude Code agent connect
// to one unix socket (SSH through the office: its relay). macOS takes the
// path (sandbox.network.allowUnixSockets). Linux and WSL2 cannot filter by
// path: their seccomp filter blocks every AF_UNIX socket unless
// allowAllUnixSockets is set, so linux sets that too; what else the shell
// could reach that way is hidden from it (denyRead: herdr's sockets, the
// human's real ssh-agent socket) or asks for a token (the gateway).
func AllowUnixSocket(settings map[string]any, sock string, linux bool) {
	sb, ok := settings["sandbox"].(map[string]any)
	if !ok {
		return
	}
	net, _ := sb["network"].(map[string]any)
	if net == nil {
		net = map[string]any{}
	}
	var socks []string
	if s, ok := net["allowUnixSockets"].([]string); ok {
		socks = s
	}
	net["allowUnixSockets"] = append(socks, sock)
	if linux {
		net["allowAllUnixSockets"] = true
	}
	sb["network"] = net
}
