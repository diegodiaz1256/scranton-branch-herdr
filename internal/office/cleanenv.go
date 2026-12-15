package office

// What of the human's environment an agent sees. herdr's server inherits
// the shell it was started from, every export of ~/.zshrc included, and its
// panes inherit the server. An agent gets only what it needs to run and to
// log in to its own engine; anything else it should have goes through
// Setup → Variables (env.go).

import (
	"slices"
	"strings"
)

// baseEnv: the system, the terminal and the locale.
var baseEnv = []string{"PATH", "HOME", "USER", "LOGNAME", "SHELL", "TERM", "COLORTERM", "TERM_PROGRAM", "LANG", "LANGUAGE", "TZ",
	"TMPDIR", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME", "WSL_DISTRO_NAME", "WSLENV", "WSL_INTEROP",
	"NO_COLOR", "FORCE_COLOR", "EDITOR", "VISUAL", "PAGER",
	// proxies and certificates: without them nothing reaches the network
	"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "http_proxy", "https_proxy", "no_proxy", "SSL_CERT_FILE", "SSL_CERT_DIR", "NODE_EXTRA_CA_CERTS"}

// basePrefixes: whole families of the above.
var basePrefixes = []string{"LC_", "SB_", "HERDR_"}

// engineEnv: how each engine finds its config and logs in.
var engineEnv = map[string][]string{
	"claude": {"CLAUDE_CONFIG_DIR", "CLAUDE_CODE_OAUTH_TOKEN", "CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX",
		"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_BASE_URL", "ANTHROPIC_MODEL", "ANTHROPIC_SMALL_FAST_MODEL",
		"ANTHROPIC_VERTEX_PROJECT_ID", "CLOUD_ML_REGION", "AWS_REGION", "AWS_PROFILE", "AWS_BEARER_TOKEN_BEDROCK"},
	"codex":    {"CODEX_HOME", "OPENAI_API_KEY", "OPENAI_BASE_URL"},
	"gemini":   {"GEMINI_API_KEY", "GOOGLE_API_KEY", "GOOGLE_CLOUD_PROJECT", "GOOGLE_CLOUD_LOCATION", "GOOGLE_GENAI_USE_VERTEXAI", "GOOGLE_APPLICATION_CREDENTIALS"},
	"qwen":     {"QWEN_API_KEY", "DASHSCOPE_API_KEY", "OPENAI_API_KEY", "OPENAI_BASE_URL", "OPENAI_MODEL"},
	"kimi":     {"KIMI_API_KEY", "MOONSHOT_API_KEY"},
	"grok":     {"XAI_API_KEY", "GROK_API_KEY"},
	"copilot":  {"GH_TOKEN", "GITHUB_TOKEN", "COPILOT_GITHUB_TOKEN"},
	"cursor":   {"CURSOR_API_KEY"},
	"opencode": {"OPENCODE_CONFIG", "OPENCODE_CONFIG_DIR"},
	"crush":    {"CRUSH_CONFIG"},
	"pi":       {"PI_CODING_AGENT_DIR"},
}

// CleanEnv keeps from environ (KEY=value lines) what an agent of this
// engine may see.
func CleanEnv(environ []string, kind string) []string {
	keep := append(append([]string{}, baseEnv...), engineEnv[kind]...)
	var out []string
	for _, kv := range environ {
		k, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		if slices.Contains(keep, k) || slices.ContainsFunc(basePrefixes, func(p string) bool { return strings.HasPrefix(k, p) }) {
			out = append(out, kv)
		}
	}
	return out
}
