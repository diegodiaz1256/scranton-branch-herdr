package office

import (
	"os"
	"path/filepath"
	"testing"

	"scranton-branch-herdr/internal/hive"
)

func TestKeysAndEnv(t *testing.T) {
	t.Setenv("SB_HOME", t.TempDir())
	h := &hive.Hive{Root: t.TempDir()}
	if err := SetKey("openai", "sk-one"); err != nil {
		t.Fatal(err)
	}
	if err := SetKey("openrouter", "env:OR_KEY"); err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(KeysPath()); st.Mode().Perm() != 0o600 {
		t.Fatalf("keys file mode %v", st.Mode().Perm())
	}
	if e := KeyEnv("claude", ""); len(e) != 0 {
		t.Fatal("claude uses its own login:", e)
	}
	if e := KeyEnv("pi", "openai/gpt-5"); len(e) != 1 || e["OPENAI_API_KEY"] != "sk-one" {
		t.Fatal("scoped to the model's provider:", e)
	}
	if e := KeyEnv("opencode", ""); e["OPENAI_API_KEY"] == "" || e["OPENROUTER_API_KEY"] != "env:OR_KEY" {
		t.Fatal("every key without a provider in the model:", e)
	}
	if err := SetEnv(h, "PATH", "/x", nil); err == nil {
		t.Fatal("PATH is the system's")
	}
	if err := SetEnv(h, "SB_AGENT", "x", nil); err == nil {
		t.Fatal("SB_ is sb's")
	}
	_ = SetEnv(h, "NODE_ENV", "development", nil)
	_ = SetEnv(h, "ONLY_JIM", "1", []string{"jim"})
	if e := AgentEnv(h, "pam", "claude", ""); e["NODE_ENV"] != "development" || e["ONLY_JIM"] != "" {
		t.Fatal(e)
	}
	if e := AgentEnv(h, "jim", "pi", "openai/x"); e["ONLY_JIM"] != "1" || e["OPENAI_API_KEY"] != "sk-one" {
		t.Fatal(e)
	}
	_ = SetEnv(h, "NODE_ENV", "", nil)
	if len(LoadEnv(h)) != 1 {
		t.Fatal("unset")
	}
	// The keys sit under secrets/, which agents never see.
	if filepath.Dir(filepath.Dir(KeysPath())) != filepath.Dir(filepath.Dir(SecretsDir(h))) {
		t.Fatal("keys outside secrets/")
	}
}
