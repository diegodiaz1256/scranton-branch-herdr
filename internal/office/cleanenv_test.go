package office

import (
	"slices"
	"testing"
)

func TestCleanEnv(t *testing.T) {
	env := []string{"PATH=/bin", "HOME=/home/u", "LC_ALL=C", "SB_AGENT=jim", "MY_SECRET=x", "AWS_SECRET_ACCESS_KEY=y",
		"ANTHROPIC_API_KEY=k", "OPENAI_API_KEY=o", "GITHUB_TOKEN=g", "CLAUDE_CODE_CHILD_SESSION=1"}
	c := CleanEnv(env, "claude")
	for _, want := range []string{"PATH=/bin", "HOME=/home/u", "LC_ALL=C", "SB_AGENT=jim", "ANTHROPIC_API_KEY=k"} {
		if !slices.Contains(c, want) {
			t.Fatal("kept:", want, c)
		}
	}
	for _, gone := range []string{"MY_SECRET=x", "AWS_SECRET_ACCESS_KEY=y", "OPENAI_API_KEY=o", "GITHUB_TOKEN=g", "CLAUDE_CODE_CHILD_SESSION=1"} {
		if slices.Contains(c, gone) {
			t.Fatal("dropped:", gone, c)
		}
	}
	if !slices.Contains(CleanEnv(env, "codex"), "OPENAI_API_KEY=o") || slices.Contains(CleanEnv(env, "codex"), "ANTHROPIC_API_KEY=k") {
		t.Fatal("each engine its own login")
	}
}
