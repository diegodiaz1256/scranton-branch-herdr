package office

// BaseURLVar is the environment variable that points an engine's CLI at
// its model API, "" when sb knows none: the endpoint the policy checks and
// the AI gateway takes over.
func BaseURLVar(kind string) string {
	switch kind {
	case "claude":
		return "ANTHROPIC_BASE_URL"
	case "codex", "opencode", "pi":
		return "OPENAI_BASE_URL"
	}
	return ""
}
