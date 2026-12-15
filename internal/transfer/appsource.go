package transfer

// Reading the original app's offices straight from its disk (read only):
//
//	<userData>/config.json            the main floor's settings
//	<userData>/floors/<id>/config.json every other floor (New Floor)
//	  harnessHome                     its office folder, recentHives too
//	<office>/roster.json              the floor's cards (name, model, look)
//	<office>/hive/registry.json       hive identity {godId, agents{id: ...}}
//	<office>/hive/...                 the same hive layout as sb's
//	<office>/hive/cost-ledger.jsonl   one cost row per sample
//
// userData is <appData>/Scranton Branch (the app's productName).

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"

	"scranton-branch-herdr/internal/office"
)

// AppNames are the folder names the app's userData has had.
var AppNames = []string{"Scranton Branch"}

// AppOffice is one office of the app found on disk.
type AppOffice struct {
	Name     string    // the office folder's name
	Home     string    // the office folder as the app wrote it
	Local    string    // the same folder as this machine reads it
	Profile  string    // the floor's config.json
	Agents   int       // agents in its registry
	LastUsed time.Time // when its floor's settings last changed
}

// inWSL: running inside WSL, where the Windows disk is /mnt/c.
func inWSL() bool {
	if os.Getenv("WSL_DISTRO_NAME") != "" {
		return true
	}
	b, _ := os.ReadFile("/proc/version")
	return strings.Contains(strings.ToLower(string(b)), "microsoft")
}

// AppDataDirs lists the app's userData folders on this machine: SB_APP_DATA
// when set, else the Windows profiles' AppData/Roaming (from WSL), the XDG
// config folder (Linux) and Application Support (macOS).
func AppDataDirs() []string {
	if d := os.Getenv("SB_APP_DATA"); d != "" {
		return filepath.SplitList(d)
	}
	var bases []string
	home, _ := os.UserHomeDir()
	switch runtime.GOOS {
	case "darwin":
		bases = append(bases, filepath.Join(home, "Library", "Application Support"))
	case "windows":
		bases = append(bases, os.Getenv("APPDATA"))
	default:
		cfg := os.Getenv("XDG_CONFIG_HOME")
		if cfg == "" {
			cfg = filepath.Join(home, ".config")
		}
		bases = append(bases, cfg)
		if inWSL() {
			users, _ := filepath.Glob("/mnt/c/Users/*/AppData/Roaming")
			bases = append(bases, users...)
		}
	}
	var out []string
	for _, b := range bases {
		for _, n := range AppNames {
			d := filepath.Join(b, n)
			if st, err := os.Stat(d); err == nil && st.IsDir() {
				out = append(out, d)
			}
		}
	}
	return out
}

var floorIDRe = regexp.MustCompile(`^[0-9a-f]{6,32}$`)

type appConfig struct {
	HarnessHome     string             `json:"harnessHome"`
	RecentHives     []string           `json:"recentHives"`
	RegisteredRepos []string           `json:"registeredRepos"`
	GodModel        string             `json:"godModel"`
	GodProvider     string             `json:"godProvider"`
	DefaultModel    string             `json:"defaultModel"`
	CostCapUsd      float64            `json:"costCapUsd"`
	AgentTokenCaps  map[string]float64 `json:"agentTokenCaps"`
	AgentUnsandbox  []string           `json:"agentUnsandboxed"`
	CustomMcp       []struct {
		ID        string `json:"id"`
		Name      string `json:"name"`
		Transport struct {
			Kind    string   `json:"kind"`
			Command string   `json:"command"`
			Args    []string `json:"args"`
			URL     string   `json:"url"`
		} `json:"transport"`
		Env           map[string]string `json:"env"`
		SecretEnv     []string          `json:"secretEnv"`
		Headers       map[string]string `json:"headers"`
		SecretHeaders []string          `json:"secretHeaders"`
		Enabled       bool              `json:"enabled"`
		Agents        []string          `json:"agents"`
	} `json:"customMcp"`
	// REST APIs (Connections -> REST APIs, src/shared/integrations.ts):
	// metadata only; the key is in integration-secrets.json, encrypted with
	// the OS key store (Electron safeStorage), which only the app can read.
	Integrations []struct {
		ID         string `json:"id"`
		Label      string `json:"label"`
		Kind       string `json:"kind"` // github | custom-rest
		BaseURL    string `json:"baseUrl"`
		AuthType   string `json:"authType"` // none | bearer | header | github
		AuthHeader string `json:"authHeader"`
		SecretRef  string `json:"secretRef"`
		Enabled    bool   `json:"enabled"`
	} `json:"integrations"`
	IntegrationScopes map[string][]string `json:"integrationScopes"` // id -> agent ids (absent: everyone)
	IntegrationPolicy map[string]string   `json:"integrationPolicy"` // id -> none | read | readwrite (absent: read)
	ConnectionScopes  map[string][]string `json:"connectionScopes"`
	ConnectionPolicy  map[string]string   `json:"connectionPolicy"`
	EnvVars           []struct {
		Name  string `json:"name"`
		Kind  string `json:"kind"`
		Value string `json:"value"`
	} `json:"envVars"`
}

func readAppConfig(p string) (*appConfig, map[string]any, error) {
	raw, err := readRegular(p)
	if err != nil {
		return nil, nil, err
	}
	var c appConfig
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil, nil, err
	}
	var generic map[string]any
	_ = json.Unmarshal(raw, &generic)
	return &c, generic, nil
}

// ListAppOffices lists the app's offices on this machine, most recently
// used first. Read only.
func ListAppOffices() []AppOffice {
	var out []AppOffice
	seen := map[string]bool{}
	for _, dir := range AppDataDirs() {
		profiles := []string{filepath.Join(dir, "config.json")}
		ents, _ := os.ReadDir(filepath.Join(dir, "floors"))
		for _, e := range ents {
			if e.IsDir() && floorIDRe.MatchString(e.Name()) {
				profiles = append(profiles, filepath.Join(dir, "floors", e.Name(), "config.json"))
			}
		}
		for _, p := range profiles {
			c, _, err := readAppConfig(p)
			if err != nil {
				continue
			}
			st, _ := os.Stat(p)
			homes := append([]string{c.HarnessHome}, c.RecentHives...)
			for _, home := range homes {
				if home == "" {
					continue
				}
				local := localPath(home)
				if seen[local] {
					continue
				}
				reg := filepath.Join(local, "hive", "registry.json")
				if _, err := os.Stat(reg); err != nil {
					continue
				}
				seen[local] = true
				o := AppOffice{Name: filepath.Base(local), Home: home, Local: local, Profile: p, Agents: len(readRegistry(reg).Agents)}
				if st != nil && home == c.HarnessHome {
					o.LastUsed = st.ModTime()
				}
				out = append(out, o)
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].LastUsed.After(out[j].LastUsed) })
	return out
}

type appRegAgent struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Provider     string `json:"provider"`
	Role         string `json:"role"`
	Cwd          string `json:"cwd"`
	IsGod        bool   `json:"isGod"`
	Archived     bool   `json:"archived"`
	SupersededBy string `json:"supersededBy"`
	Temp         any    `json:"temp"`
}

type appRegistry struct {
	GodID  string                 `json:"godId"`
	Agents map[string]appRegAgent `json:"agents"`
}

func readRegistry(p string) appRegistry {
	var r appRegistry
	if b, err := readRegular(p); err == nil {
		_ = json.Unmarshal(b, &r)
	}
	return r
}

type appCard struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Description  string `json:"description"`
	Goal         string `json:"goal"`
	Provider     string `json:"provider"`
	Model        string `json:"model"`
	Cwd          string `json:"cwd"`
	WorktreePath string `json:"worktreePath"`
	IsGod        bool   `json:"isGod"`
	Character    string `json:"character"`
	Accent       string `json:"accent"`
}

func readRoster(p string) map[string]appCard {
	out := map[string]appCard{}
	b, err := readRegular(p)
	if err != nil {
		return out
	}
	var r struct {
		Agents     []appCard `json:"agents"`
		Archived   []appCard `json:"archived"`
		Restorable []appCard `json:"restorable"`
	}
	if json.Unmarshal(b, &r) != nil {
		return out
	}
	for _, list := range [][]appCard{r.Archived, r.Restorable, r.Agents} { // live cards win
		for _, c := range list {
			if c.ID != "" {
				out[c.ID] = c
			}
		}
	}
	return out
}

// notSecretKey: keys that sound like a secret but describe one (authType:
// "github", authHeader: "X-Api-Token", secretRef: "int:jira"). Their
// values are ordinary words: scrubbing them would cut them out of every
// file (an id "github", a command, a note).
// credURL: a URL that carries a login (user:password@host) is a secret
// whatever its key is called.
var credURL = regexp.MustCompile(`://[^/@\s]*:[^/@\s]*@`)

var notSecretKey = regexp.MustCompile(`(?i)(type|kind|mode|header|ref|label|name|names|id|ids|url|policy|scopes?|caps?|provider|model)$`)

// secretLooking collects string values under secret-sounding keys.
func secretLooking(v any, key string, red *Redactor, depth int) {
	if depth > 8 {
		return
	}
	switch x := v.(type) {
	case string:
		if secretName.MatchString(key) && (!notSecretKey.MatchString(key) || credURL.MatchString(x)) {
			red.Add(x)
		}
	case []any:
		for _, e := range x {
			// A list under a secret-sounding key names secrets
			// (secretEnv: ["LINEAR_KEY"]); its values are not ones.
			secretLooking(e, "", red, depth+1)
		}
	case map[string]any:
		for k, e := range x {
			secretLooking(e, k, red, depth+1)
		}
	}
}

// ExportAppOffice writes the app's office (as found on disk) to w, in the
// same format the app's own export writes. Read only.
func ExportAppOffice(o AppOffice, w io.Writer, version string) (*Manifest, []string, error) {
	b, err := exportApp(o, w, version, ImportOpts{})
	for _, s := range b.skipped {
		b.warn("left out for its size: %s", s)
	}
	if err != nil {
		return nil, b.warnings, err
	}
	return &b.m, b.warnings, nil
}

func exportApp(o AppOffice, w io.Writer, version string, opts ImportOpts) (*bundle, error) {
	b := appBundle(o, version, opts)
	return b, b.write(w)
}

func appBundle(o AppOffice, version string, opts ImportOpts) *bundle {
	b := &bundle{lim: opts.limits()}
	c, generic, err := readAppConfig(o.Profile)
	if err != nil {
		c = &appConfig{}
		b.warn("the floor's settings were not read (%v): engines, caps and connectors left out", err)
	}
	secretLooking(generic, "", &b.red, 0)
	for _, v := range c.EnvVars {
		b.red.Add(v.Value)
	}
	hiveDir := filepath.Join(o.Local, "hive")
	reg := readRegistry(filepath.Join(hiveDir, "registry.json"))
	cards := readRoster(filepath.Join(o.Local, "roster.json"))
	project := ""
	if len(c.RegisteredRepos) > 0 {
		project = c.RegisteredRepos[0]
	}
	unsandboxed := map[string]bool{}
	for _, id := range c.AgentUnsandbox {
		unsandboxed[id] = true
	}
	b.m = Manifest{
		Spec:       Spec,
		ExportedAt: time.Now().UTC().Format(time.RFC3339),
		Source:     Source{App: "app", Version: version, OS: map[bool]string{true: "win32", false: osName()}[IsWindowsPath(o.Home)]},
		Office:     Office{Name: o.Name, Project: project, Orchestrator: reg.GodID, Model: c.GodModel, Caps: Caps{OfficeCapUSD: c.CostCapUsd}},
		Agents:     []Agent{},
	}
	ids := make([]string, 0, len(reg.Agents))
	for id := range reg.Agents {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		ra := reg.Agents[id]
		if ra.SupersededBy != "" || ra.Temp != nil || !agentIDRe.MatchString(id) {
			continue
		}
		card := cards[id]
		a := Agent{ID: id, Name: firstNonEmpty(card.Name, ra.Name, id), Role: firstNonEmpty(ra.Role, card.Description), Goal: card.Goal,
			Provider: firstNonEmpty(ra.Provider, card.Provider, "claude"), Model: card.Model, Worktree: card.WorktreePath != "",
			Sandbox: "default", Orchestrator: id == reg.GodID || ra.IsGod || card.IsGod, Character: card.Character, Accent: card.Accent, Archived: ra.Archived}
		if unsandboxed[id] {
			a.Sandbox = "none"
		}
		if v := c.AgentTokenCaps[id]; v > 0 {
			a.TokenCap = int64(v)
		}
		if a.Orchestrator {
			if a.Model == "" {
				a.Model = c.GodModel
			}
			if b.m.Office.Orchestrator == "" {
				b.m.Office.Orchestrator = id
			}
		}
		agentDir := filepath.Join(o.Home, "hive", "agents", id)
		if IsWindowsPath(o.Home) {
			agentDir = o.Home + `\hive\agents\` + id
		}
		a.Cwd = ToPlaceholder(firstNonEmpty(ra.Cwd, card.Cwd), project, agentDir, o.Home)
		b.m.Agents = append(b.m.Agents, a)
		b.addAgentFiles(id, filepath.Join(hiveDir, "agents", id))
	}
	need := map[string]bool{}
	b.m.Connectors = appConnectors(c, &b.red, need, b.warn)
	for _, v := range c.EnvVars {
		if v.Kind == "secret" {
			need[v.Name] = true
		}
	}
	for k := range need {
		b.m.RequiredSecrets = append(b.m.RequiredSecrets, k)
	}
	b.addFile("hive/board.md", filepath.Join(hiveDir, "board.md"))
	b.addFile("hive/tasks.json", filepath.Join(hiveDir, "tasks.json"))
	if opts.NoResearch {
		b.m.Notes = append(b.m.Notes, "hive/research was left out (--no-research).")
	} else {
		b.addTree("hive/research", filepath.Join(hiveDir, "research"))
	}
	b.m.Skills = readSkills(filepath.Join(hiveDir, "skills", "office.json"))
	b.m.Cost = ledgerCost(filepath.Join(hiveDir, "cost-ledger.jsonl"))
	b.m.Memory.Kind = "none"
	b.m.Notes = append(b.m.Notes, "The app's semantic memory (MemPalace) is not carried; each agent's memory.md is.",
		"Session ids are not carried: every agent starts a fresh session with its memory, identity and mail.")
	return b
}

// ledgerCost sums the app's cost-ledger.jsonl per agent.
func ledgerCost(p string) *Cost {
	f, err := os.Open(p)
	if err != nil {
		return nil
	}
	defer f.Close()
	byID := map[string]*CostRow{}
	models := map[string]map[string]bool{}
	sc := bufio.NewScanner(io.LimitReader(f, 512<<20))
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		var r struct {
			Agent      string  `json:"agent_id"`
			Input      int64   `json:"input"`
			Output     int64   `json:"output"`
			CacheRead  int64   `json:"cache_read"`
			CacheWrite int64   `json:"cache_creation"`
			Model      string  `json:"model"`
			USD        float64 `json:"usd"`
		}
		if json.Unmarshal(sc.Bytes(), &r) != nil || r.Agent == "" {
			continue
		}
		row := byID[r.Agent]
		if row == nil {
			row = &CostRow{ID: r.Agent}
			byID[r.Agent] = row
			models[r.Agent] = map[string]bool{}
		}
		row.USD += r.USD
		row.Input += r.Input
		row.Output += r.Output
		row.CacheRead += r.CacheRead
		row.CacheWrite += r.CacheWrite
		if r.Model != "" {
			models[r.Agent][r.Model] = true
		}
	}
	if len(byID) == 0 {
		return nil
	}
	c := &Cost{}
	for id, row := range byID {
		for m := range models[id] {
			row.Models = append(row.Models, m)
		}
		sort.Strings(row.Models)
		c.TotalUSD += row.USD
		c.Agents = append(c.Agents, *row)
	}
	sort.Slice(c.Agents, func(i, j int) bool { return c.Agents[i].ID < c.Agents[j].ID })
	return c
}

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}

// ImportAppOffice imports the app's office into the session (the app's
// data is only read).
func ImportAppOffice(o AppOffice, opts ImportOpts, version string) (*ImportResult, []string, error) {
	tmp, err := os.CreateTemp("", "sb-app-office-*"+Ext)
	if err != nil {
		return nil, nil, err
	}
	defer os.Remove(tmp.Name())
	b, err := exportApp(o, tmp, version, opts)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return nil, b.warnings, err
	}
	// The file is our own, written just now: only its members' limits
	// apply, not the stored size a file from elsewhere may have.
	lim := opts.limits()
	lim.archive = max(lim.archive, lim.total+lim.total/8+(16<<20))
	res, err := importFile(tmp.Name(), opts, lim)
	if res != nil {
		res.Skipped = append(b.skipped, res.Skipped...)
	}
	return res, b.warnings, err
}

// appConnectors turns the app's own MCP servers (customMcp) and REST APIs
// (integrations) into the file's connectors. In customMcp, env and headers
// hold the values that are NOT secret (kept); secretEnv and secretHeaders
// name the ones in the app's encrypted store (set again here). A REST
// API's key is in that store too: it comes as "needs its key".
func appConnectors(c *appConfig, red *Redactor, need map[string]bool, warn func(string, ...any)) []Connector {
	for _, m := range c.CustomMcp {
		for k, v := range m.Env {
			if office.LooksSecret(k, v) {
				red.Add(v)
			}
		}
		for k, v := range m.Headers {
			if office.LooksSecret(k, v) || strings.EqualFold(k, "authorization") {
				red.Add(v)
			}
		}
	}
	var out []Connector
	used := map[string]bool{}
	for _, m := range c.CustomMcp {
		if !m.Enabled {
			warn("connector %s left out: it is turned off in the app", m.Name)
			continue
		}
		id := firstNonEmpty(Slug(m.Name), m.ID)
		used[id] = true
		e := Connector{ID: id, Type: m.Transport.Kind, Command: m.Transport.Command, Args: SafeArgs(m.Transport.Args, red), URL: SafeURL(m.Transport.URL)}
		if e.Type == "" {
			e.Type = "stdio"
			if e.URL != "" {
				e.Type = "http"
			}
		}
		agents := m.Agents
		if len(agents) == 0 {
			agents = c.ConnectionScopes[m.ID]
		}
		e.Agents, e.Access = appAccess(agents, c.ConnectionPolicy[m.ID])
		secret := map[string]bool{}
		for _, k := range m.SecretEnv {
			secret[k] = true
		}
		for k, v := range m.Env {
			e.EnvNames = append(e.EnvNames, k)
			switch {
			case isRef(v):
				e.Refs = setKV(e.Refs, k, v)
			case secret[k] || office.LooksSecret(k, v):
				need[k] = true
				e.Secret = append(e.Secret, k)
			default:
				e.Values = setKV(e.Values, k, red.Text(v))
			}
		}
		for k := range secret {
			if _, ok := m.Env[k]; !ok {
				e.EnvNames = append(e.EnvNames, k)
				e.Secret = append(e.Secret, k)
				need[k] = true
			}
		}
		secretH := map[string]bool{}
		for _, k := range m.SecretHeaders {
			secretH[k] = true
		}
		for k, v := range m.Headers {
			e.HeaderNames = append(e.HeaderNames, k)
			switch {
			case isRef(v):
				e.HeaderRefs = setKV(e.HeaderRefs, k, v)
			case secretH[k] || office.LooksSecret(k, v) || strings.EqualFold(k, "authorization"):
				need[k] = true
				e.Secret = append(e.Secret, k)
			default:
				e.HeaderValues = setKV(e.HeaderValues, k, red.Text(v))
			}
		}
		for k := range secretH {
			if _, ok := m.Headers[k]; !ok {
				e.HeaderNames = append(e.HeaderNames, k)
				e.Secret = append(e.Secret, k)
				need[k] = true
			}
		}
		sort.Strings(e.EnvNames)
		sort.Strings(e.HeaderNames)
		e.Secret = uniqSorted(e.Secret)
		out = append(out, e)
	}
	for _, it := range c.Integrations {
		label := firstNonEmpty(it.Label, it.ID)
		if !it.Enabled {
			warn("REST API %s left out: it is turned off in the app", label)
			continue
		}
		if it.BaseURL == "" {
			warn("REST API %s left out: it has no base URL", label)
			continue
		}
		id := it.ID
		if !connIDRe.MatchString(id) {
			id = Slug(label)
		}
		if used[id] {
			id += "-api"
		}
		used[id] = true
		auth := it.AuthType
		if auth == "" {
			auth = "bearer"
		}
		e := Connector{ID: id, Type: "rest", Note: label + " (a REST API from the app)",
			Rest: &Rest{BaseURL: SafeURL(it.BaseURL), Auth: auth, AuthHeader: it.AuthHeader}}
		lvl := c.IntegrationPolicy[it.ID]
		e.Agents, e.Access = appAccess(c.IntegrationScopes[it.ID], lvl)
		if lvl == office.AccessFull { // the app let agents write through it
			e.Rest.Methods = []string{"POST", "PUT", "PATCH", "DELETE"}
		}
		if auth != "none" {
			// The app's key is encrypted with this machine's key store
			// (safeStorage): nothing but the app can read it.
			e.Rest.NeedsToken = true
			need[tokenName(id)] = true
			e.Note += "; its key stays in the app (encrypted): set it with sb connectors edit " + id + " --token TOKEN"
		}
		out = append(out, e)
	}
	return out
}

// appAccess is a grant from the app: its agents (none: everyone) and its
// level (absent or "read": read-only, set when imported; "none": nobody).
func appAccess(agents []string, level string) ([]string, map[string]string) {
	switch level {
	case office.AccessNone:
		return []string{"-"}, nil
	case office.AccessFull:
		if len(agents) == 0 {
			return nil, map[string]string{"*": office.AccessFull}
		}
		acc := map[string]string{}
		for _, a := range agents {
			acc[a] = office.AccessFull
		}
		return agents, acc
	}
	return agents, nil
}
