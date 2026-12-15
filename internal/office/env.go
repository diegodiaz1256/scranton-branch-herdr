package office

// API keys of the model providers and the agents' environment variables
// (the app's providerBackends.ts and the plain part of envVault.ts).
//
// Keys are this machine's, for every office: secrets/apikeys.json under
// sb's state folder, 0600, hidden from every agent with the rest of
// secrets/. They are written from the human's side only and never shown
// again. A key reaches an engine that reads it from its environment
// (OpenCode, Crush, pi, Qwen...) when its supervisor starts it: never a
// file in the hive, never a prompt. Claude Code uses its own login.
//
// Variables are the office's: secrets/<office>/env.json. Not secret: in
// the environment of every agent (or the ones listed) at its next start.

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"syscall"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/policy"
)

// Backend is a model provider whose key the engines read from env vars.
type Backend struct {
	ID, Label, EnvVar string
	AlsoEnv           []string // other names the same key goes by
	Prefixes          []string // model slugs prefix/model that select it
}

// Backends: the app's PROVIDER_BACKENDS.
var Backends = []Backend{
	{ID: "anthropic", Label: "Anthropic", EnvVar: "ANTHROPIC_API_KEY", Prefixes: []string{"anthropic"}},
	{ID: "openai", Label: "OpenAI", EnvVar: "OPENAI_API_KEY", Prefixes: []string{"openai"}},
	{ID: "google", Label: "Google · Gemini", EnvVar: "GEMINI_API_KEY", AlsoEnv: []string{"GOOGLE_GENERATIVE_AI_API_KEY"}, Prefixes: []string{"google", "gemini"}},
	{ID: "openrouter", Label: "OpenRouter", EnvVar: "OPENROUTER_API_KEY", Prefixes: []string{"openrouter"}},
	{ID: "groq", Label: "Groq", EnvVar: "GROQ_API_KEY", Prefixes: []string{"groq"}},
	{ID: "mistral", Label: "Mistral", EnvVar: "MISTRAL_API_KEY", Prefixes: []string{"mistral"}},
	{ID: "deepseek", Label: "DeepSeek", EnvVar: "DEEPSEEK_API_KEY", Prefixes: []string{"deepseek"}},
	{ID: "xai", Label: "xAI · Grok", EnvVar: "XAI_API_KEY", Prefixes: []string{"xai"}},
	{ID: "together", Label: "Together AI", EnvVar: "TOGETHER_API_KEY", Prefixes: []string{"together", "togetherai"}},
}

// BackendByID finds a backend.
func BackendByID(id string) *Backend {
	for i := range Backends {
		if Backends[i].ID == id {
			return &Backends[i]
		}
	}
	return nil
}

// backendForModel: the backend a model slug (openai/gpt-5) names, if any.
func backendForModel(slug string) *Backend {
	p, _, ok := strings.Cut(slug, "/")
	if !ok {
		return nil
	}
	p = strings.ToLower(p)
	for i := range Backends {
		if slices.Contains(Backends[i].Prefixes, p) {
			return &Backends[i]
		}
	}
	return nil
}

// KeyEngines: engines that take a provider key from their environment.
var KeyEngines = map[string]bool{"opencode": true, "crush": true, "pi": true, "qwen": true}

// KeysPath is the machine's provider keys.
func KeysPath() string { return filepath.Join(hive.StateBase(), "secrets", "apikeys.json") }

// LoadKeys reads the stored keys (values as stored: a literal, env:NAME or
// op://...).
func LoadKeys() map[string]string {
	m := map[string]string{}
	f, err := os.OpenFile(KeysPath(), os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return m
	}
	defer f.Close()
	_ = json.NewDecoder(f).Decode(&m)
	return m
}

// SetKey stores (or, empty, removes) a provider's key.
func SetKey(id, value string) error {
	if BackendByID(id) == nil {
		return fmt.Errorf("unknown provider %q (sb apikey lists them)", id)
	}
	value = strings.TrimSpace(value)
	if strings.ContainsAny(value, "\r\n\x00") {
		return errors.New("a key is one line")
	}
	m := LoadKeys()
	if value == "" {
		delete(m, id)
	} else {
		m[id] = value
	}
	return writeSecret(KeysPath(), m)
}

// KeyEnv: the provider keys for one engine start, as stored (the caller
// resolves references). Only engines that read them; only the model's
// provider when the model names one, else every stored key.
func KeyEnv(kind, model string) map[string]string {
	out := map[string]string{}
	if !KeyEngines[kind] {
		return out
	}
	keys := LoadKeys()
	bs := Backends
	if b := backendForModel(model); b != nil {
		bs = []Backend{*b}
	}
	for _, b := range bs {
		if v := keys[b.ID]; v != "" {
			out[b.EnvVar] = v
			for _, e := range b.AlsoEnv {
				out[e] = v
			}
		}
	}
	return out
}

// EnvVar is one of the office's variables.
type EnvVar struct {
	Name   string   `json:"name"`
	Value  string   `json:"value"`
	Agents []string `json:"agents,omitempty"` // empty: every agent
}

// EnvPath is the office's variables.
func EnvPath(h *hive.Hive) string { return filepath.Join(SecretsDir(h), "env.json") }

var envNameRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)

// reservedEnv: what sb sets or what would change how an agent runs.
func reservedEnv(n string) bool {
	u := strings.ToUpper(n)
	return strings.HasPrefix(u, "SB_") || strings.HasPrefix(u, "HERDR_") || strings.HasPrefix(u, "CLAUDE") ||
		slices.Contains([]string{"PATH", "HOME", "USER", "SHELL", "LD_PRELOAD", "LD_LIBRARY_PATH", "TMPDIR", "TEMP", "TMP", "XDG_RUNTIME_DIR"}, u)
}

// LoadEnv reads the office's variables, by name.
func LoadEnv(h *hive.Hive) []EnvVar {
	var vs []EnvVar
	f, err := os.OpenFile(EnvPath(h), os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil
	}
	defer f.Close()
	_ = json.NewDecoder(f).Decode(&vs)
	sort.Slice(vs, func(i, j int) bool { return vs[i].Name < vs[j].Name })
	return vs
}

// SetEnv adds or changes a variable (empty value: removes it).
func SetEnv(h *hive.Hive, name, value string, agents []string) error {
	if !envNameRe.MatchString(name) {
		return fmt.Errorf("%q: letters, digits and _, not starting with a digit", hive.Clean(name, 40))
	}
	if reservedEnv(name) {
		return fmt.Errorf("%s is sb's or the system's: not settable", name)
	}
	if strings.ContainsAny(value, "\x00") || len(value) > 8000 {
		return errors.New("value too long or not text")
	}
	for _, a := range agents {
		if !hive.NameRe.MatchString(a) {
			return fmt.Errorf("bad agent name %q", hive.Clean(a, 40))
		}
	}
	if _, secret := SecretByName(h, name); secret && value != "" {
		return fmt.Errorf("%s is a secret (sb secret): a plain variable of that name would put it in every agent's environment", name)
	}
	vs := slices.DeleteFunc(LoadEnv(h), func(v EnvVar) bool { return v.Name == name })
	if value != "" {
		vs = append(vs, EnvVar{Name: name, Value: value, Agents: agents})
	}
	return writeSecret(EnvPath(h), vs)
}

// AgentEnv: the variables and provider keys for one start of name, as
// stored (references unresolved).
func AgentEnv(h *hive.Hive, name, kind, model string) map[string]string {
	out := map[string]string{}
	secret := map[string]bool{} // never, even if env.json was edited by hand
	for _, s := range LoadSecrets(h) {
		secret[s.Name] = true
	}
	for _, v := range LoadEnv(h) {
		if (len(v.Agents) == 0 || slices.Contains(v.Agents, name)) && !reservedEnv(v.Name) && !secret[v.Name] && policy.SecretLabelledAbove(h, name, v.Name) == "" {
			out[v.Name] = v.Value
		}
	}
	for k, v := range KeyEnv(kind, model) {
		out[k] = v
	}
	return out
}
