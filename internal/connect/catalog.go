package connect

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"scranton-branch-herdr/internal/office"
)

// Field is one value a preset asks for (mcpCatalog.ts McpSecretField).
type Field struct {
	Key         string // env var, header name, or base_url / auth / auth_header / token (REST)
	Label       string
	Help        string // where to get it, which scopes
	Placeholder string // its shape, never a real value
	Secret      bool
	Optional    bool
	HostOnly    bool     // a bare host: a pasted URL keeps only its host
	SiteURL     bool     // a site's address: https:// added when missing, no trailing slash
	Header      bool     // goes into the request headers (remote MCP)
	Format      string   // e.g. "Bearer %s" (headers)
	Default     string   // pre-filled value
	Options     []string // a choice (REST auth)
}

// PresetDef is one catalog entry (mcpCatalog.ts MCP_CATALOG and
// integrations.ts INTEGRATION_TEMPLATES in one list).
type PresetDef struct {
	ID        string
	Name      string
	Desc      string
	Transport string // stdio | http | rest
	Command   string
	Args      []string // "<cwd>" becomes the agent's folder
	URL       string
	Fields    []Field
	Docs      string
	Overrides []string // uv overrides (uvx servers)
	// Probe: a cheap authenticated read of the service's API that
	// `connectors test` makes after the server lists its tools, so a server
	// that starts but cannot reach its API (a token refused, a CA not
	// trusted) does not pass.
	Probe *ProbeDef
	// More: what the server keeps out of its first tool list and what
	// opens it, for agents (<id> is the connector's).
	More string
	// REST
	BaseURL    string
	Auth       string
	AuthHeader string
	Examples   []string
}

const docsGitHubPAT = "https://github.com/settings/personal-access-tokens/new"

const docsGitLabPAT = "https://gitlab.com/-/user_settings/personal_access_tokens"

const docsBitbucketToken = "https://confluence.atlassian.com/bitbucketserver/http-access-tokens-939515499.html"

// ProbeDef is one read-only HTTPS GET. {NAME} in URL and Headers is the
// connector's env value NAME (or its field's default); a probe with an
// empty value is skipped.
type ProbeDef struct {
	URL     string
	Headers map[string]string
	// OKField: a JSON boolean the answer must have true (Slack answers
	// 200 with "ok": false).
	OKField string
}

// Catalog: MCP servers first (keyless, then keyed), then REST APIs, then
// the custom entries.
var Catalog = []PresetDef{
	{ID: "context7", Name: "Context7 Docs", Desc: "Up-to-date library and framework documentation lookups.", Transport: "stdio",
		Command: "npx", Args: []string{"-y", "@upstash/context7-mcp"}, Docs: "https://github.com/upstash/context7"},
	{ID: "filesystem", Name: "Filesystem (cwd)", Desc: "Read and edit files in the agent's folder only.", Transport: "stdio",
		Command: "npx", Args: []string{"-y", "@modelcontextprotocol/server-filesystem", "<cwd>"}, Docs: "https://github.com/modelcontextprotocol/servers/tree/main/src/filesystem"},
	{ID: "git", Name: "Git (cwd)", Desc: "git in the agent's repository. Needs uv (uvx).", Transport: "stdio",
		Command: "uvx", Args: []string{"mcp-server-git", "--repository", "<cwd>"}, Docs: "https://github.com/modelcontextprotocol/servers/tree/main/src/git"},
	{ID: "fetch", Name: "Fetch", Desc: "Fetch a URL as markdown (read-only HTTP GET). Needs uv (uvx).", Transport: "stdio",
		Command: "uvx", Args: []string{"mcp-server-fetch"}, Docs: "https://github.com/modelcontextprotocol/servers/tree/main/src/fetch"},
	{ID: "browser", Name: "Browser (Playwright)", Desc: "Drive a headless browser: open pages, click, fill forms, screenshots.", Transport: "stdio",
		Command: "npx", Args: []string{"-y", "@playwright/mcp@latest", "--headless"}, Docs: "https://github.com/microsoft/playwright-mcp"},
	{ID: "time", Name: "Time", Desc: "Current time and timezone conversions. Needs uv (uvx).", Transport: "stdio",
		Command: "uvx", Args: []string{"mcp-server-time"}},
	{ID: "sequential-thinking", Name: "Sequential Thinking", Desc: "A step-by-step reasoning scratchpad. No I/O.", Transport: "stdio",
		Command: "npx", Args: []string{"-y", "@modelcontextprotocol/server-sequential-thinking"}},

	{ID: "github", Name: "GitHub", Desc: "Issues, pull requests and repositories.", Transport: "stdio",
		Command: "npx", Args: []string{"-y", "@modelcontextprotocol/server-github"}, Docs: docsGitHubPAT,
		Fields: []Field{{Key: "GITHUB_PERSONAL_ACCESS_TOKEN", Label: "Personal access token", Secret: true, Placeholder: "github_pat_…",
			Help: "A fine-grained token with access to the repos the agents work on (Contents, Issues, Pull requests)."}},
		Probe:    &ProbeDef{URL: "https://api.github.com/user", Headers: map[string]string{"Authorization": "Bearer {GITHUB_PERSONAL_ACCESS_TOKEN}"}},
		Examples: []string{"List the open issues in <owner>/<repo> labelled bug.", "Open a pull request from this branch to main."}},
	{ID: "github-remote", Name: "GitHub (remote MCP)", Desc: "GitHub's hosted MCP server, called through the gateway with your token.", Transport: "http",
		URL: "https://api.githubcopilot.com/mcp/", Docs: docsGitHubPAT,
		Fields: []Field{{Key: "Authorization", Label: "Personal access token", Secret: true, Header: true, Format: "Bearer %s", Placeholder: "github_pat_…",
			Help: "A fine-grained token (Contents, Issues, Pull requests)."}}},
	{ID: "gitlab", Name: "GitLab", Desc: "Issues, merge requests, pipelines and repositories on gitlab.com or your own instance.", Transport: "stdio",
		Command: "npx", Args: []string{"-y", "@zereight/mcp-gitlab"}, Docs: docsGitLabPAT,
		Fields: []Field{
			{Key: "GITLAB_PERSONAL_ACCESS_TOKEN", Label: "Personal access token", Secret: true, Placeholder: "glpat-…",
				Help: "User settings → Access tokens: scope api (read_api for read only)."},
			{Key: "GITLAB_API_URL", Label: "API URL", Default: "https://gitlab.com/api/v4", Help: "Your instance's /api/v4 when self-hosted."},
			{Key: "GITLAB_PERMISSION_MODE", Label: "Permission mode (optional)", Optional: true, Placeholder: "modify",
				Help: "readonly: reads only; modify: creates and edits, never deletes; full (default): everything."},
			{Key: "GITLAB_TOOLSETS", Label: "Tool sets (optional)", Optional: true, Placeholder: "core,pipelines,milestones,wiki",
				Help: "What it lists from the start; empty: the core set, and discover_tools opens the others for a session."}},
		More:     "it lists only its core tools at first; pipelines, milestones, wiki and others exist: its discover_tools lists them and opens one for your session. To have them always, the human runs sb connectors edit <id> --set GITLAB_TOOLSETS=core,pipelines",
		Probe:    &ProbeDef{URL: "{GITLAB_API_URL}/user", Headers: map[string]string{"PRIVATE-TOKEN": "{GITLAB_PERSONAL_ACCESS_TOKEN}"}},
		Examples: []string{"List the open issues in <group>/<project> labelled bug.", "Open a merge request from this branch to main."}},
	{ID: "bitbucket", Name: "Bitbucket (self-hosted)", Desc: "Pull requests, reviews, branches, files and code search on your own Bitbucket Data Center or Server (not bitbucket.org). Needs Node 22 or later.", Transport: "stdio",
		Command: "npx", Args: []string{"-y", "@garc33/bitbucket-server-mcp-server"}, Docs: docsBitbucketToken,
		Fields: []Field{
			{Key: "BITBUCKET_URL", Label: "Bitbucket URL", SiteURL: true, Placeholder: "https://bitbucket.example.com", Help: "Your instance's address, with its context path if it has one; without /rest."},
			{Key: "BITBUCKET_TOKEN", Label: "HTTP access token", Secret: true, Placeholder: "BBDC-…",
				Help: "Manage account → HTTP access tokens (a project's or repository's works too): Repository read, or write for pull requests."},
			{Key: "BITBUCKET_DEFAULT_PROJECT", Label: "Default project (optional)", Optional: true, Placeholder: "PROJ", Help: "The project key used when a call names none."},
			{Key: "BITBUCKET_READ_ONLY", Label: "Read only (optional)", Optional: true, Placeholder: "true", Help: "true: it can read and search, never create or change."}},
		Probe:    &ProbeDef{URL: "{BITBUCKET_URL}/rest/api/1.0/projects?limit=1", Headers: map[string]string{"Authorization": "Bearer {BITBUCKET_TOKEN}"}},
		Examples: []string{"List the open pull requests in <PROJ>/<repo>.", "Open a pull request from this branch to main."}},
	{ID: "linear", Name: "Linear", Desc: "Linear's hosted MCP server: issues, projects, comments.", Transport: "http",
		URL: "https://mcp.linear.app/mcp", Docs: "https://linear.app/settings/account/security",
		Fields: []Field{{Key: "Authorization", Label: "API key", Secret: true, Header: true, Format: "Bearer %s", Placeholder: "lin_api_…",
			Help: "Linear → Settings → Security & access → Personal API keys."}}},
	{ID: "slack", Name: "Slack", Desc: "Read channels and threads, post messages as a bot.", Transport: "stdio",
		Command: "npx", Args: []string{"-y", "@modelcontextprotocol/server-slack"}, Docs: "https://api.slack.com/apps",
		Fields: []Field{
			{Key: "SLACK_BOT_TOKEN", Label: "Bot token", Secret: true, Placeholder: "xoxb-…", Help: "Create an app, add bot scopes (channels:history, chat:write…), install it, copy the Bot User OAuth Token."},
			{Key: "SLACK_TEAM_ID", Label: "Workspace (team) id", Placeholder: "T01234567", Help: "From the workspace URL or the app's Basic Information."},
			{Key: "SLACK_CHANNEL_IDS", Label: "Channel ids (optional)", Optional: true, Placeholder: "C012,C034", Help: "Limit it to these channels; empty: every channel the bot is in."}},
		Probe: &ProbeDef{URL: "https://slack.com/api/auth.test", Headers: map[string]string{"Authorization": "Bearer {SLACK_BOT_TOKEN}"}, OKField: "ok"}},
	{ID: "notion", Name: "Notion", Desc: "Search, read and edit the Notion pages shared with the integration.", Transport: "stdio",
		Command: "npx", Args: []string{"-y", "@notionhq/notion-mcp-server"}, Docs: "https://www.notion.so/profile/integrations",
		Fields: []Field{{Key: "NOTION_TOKEN", Label: "Integration secret", Secret: true, Placeholder: "ntn_…",
			Help: "Create an internal integration, then share the pages it may use with it (••• → Connections)."}},
		Probe: &ProbeDef{URL: "https://api.notion.com/v1/users/me", Headers: map[string]string{"Authorization": "Bearer {NOTION_TOKEN}", "Notion-Version": "2022-06-28"}}},
	{ID: "sentry", Name: "Sentry", Desc: "Issues, events and releases in Sentry.", Transport: "stdio",
		Command: "npx", Args: []string{"-y", "@sentry/mcp-server"}, Docs: "https://sentry.io/settings/account/api/auth-tokens/",
		Fields: []Field{
			{Key: "SENTRY_ACCESS_TOKEN", Label: "User auth token", Secret: true, Placeholder: "sntryu_…", Help: "Scopes: org:read, project:read, project:write, team:read, team:write, event:write."},
			{Key: "SENTRY_HOST", Label: "Host (self-hosted only)", Optional: true, HostOnly: true, Placeholder: "sentry.example.com", Help: "Leave empty for sentry.io."}},
		Probe: &ProbeDef{URL: "https://{SENTRY_HOST|sentry.io}/api/0/organizations/", Headers: map[string]string{"Authorization": "Bearer {SENTRY_ACCESS_TOKEN}"}}},
	{ID: "jira-mcp", Name: "Jira (MCP)", Desc: "Search with JQL, read, create and edit issues, comment, change status. Jira Cloud or Server/Data Center. Needs uv (uvx).", Transport: "stdio",
		Command: "uvx", Args: []string{"mcp-atlassian"}, Docs: "https://github.com/sooperset/mcp-atlassian",
		Fields: []Field{
			{Key: "JIRA_URL", Label: "Jira URL", Placeholder: "https://your-domain.atlassian.net", Help: "Your Atlassian site (Cloud) or your Jira server."},
			{Key: "JIRA_USERNAME", Label: "Email (Cloud)", Optional: true, Placeholder: "you@example.com", Help: "Cloud: the account's email. Server/Data Center: leave empty and use a personal token."},
			{Key: "JIRA_API_TOKEN", Label: "API token (Cloud)", Secret: true, Optional: true, Placeholder: "ATATT…", Help: "id.atlassian.com → Security → API tokens."},
			{Key: "JIRA_PERSONAL_TOKEN", Label: "Personal token (Server/DC)", Secret: true, Optional: true, Placeholder: "…", Help: "Server/Data Center only: profile → Personal Access Tokens."},
			{Key: "JIRA_PROJECTS_FILTER", Label: "Projects (optional)", Optional: true, Placeholder: "PROJ,OPS", Help: "Limit it to these project keys; empty: every project the account sees."},
			{Key: "READ_ONLY_MODE", Label: "Read only (optional)", Optional: true, Placeholder: "true", Help: "true: it can read and search, never create or change."}}},
	{ID: "postgres", Name: "Postgres (read-only)", Desc: "Query a Postgres database in restricted (read-only) mode. Needs uv (uvx).", Transport: "stdio",
		Command: "uvx", Args: []string{"postgres-mcp", "--access-mode=restricted"}, Overrides: []string{"pglast>=7.20,<8", "mcp<2"},
		Fields: []Field{{Key: "DATABASE_URI", Label: "Connection string", Secret: true, Placeholder: "postgresql://user:password@host:5432/db",
			Help: "Use a read-only database user."}}},
	{ID: "brave-search", Name: "Web Search (Brave)", Desc: "Keyed web search.", Transport: "stdio",
		Command: "npx", Args: []string{"-y", "@brave/brave-search-mcp-server"}, Docs: "https://api-dashboard.search.brave.com/app/keys",
		Fields: []Field{{Key: "BRAVE_API_KEY", Label: "API key", Secret: true, Placeholder: "BSA…", Help: "From the Brave Search API dashboard (the free plan works)."}}},

	{ID: "github-api", Name: "GitHub REST API", Desc: "api.github.com through the broker (integration_request).", Transport: "rest",
		BaseURL: "https://api.github.com", Auth: "github", Docs: "https://docs.github.com/rest",
		Fields: []Field{{Key: "token", Label: "Personal access token", Secret: true, Placeholder: "github_pat_…", Help: "Fine-grained or classic PAT with the scopes the agents need."}}},
	{ID: "gitlab-api", Name: "GitLab REST API", Desc: "GitLab REST v4 (gitlab.com or self-hosted) through the broker (integration_request).", Transport: "rest",
		Auth: "bearer", Docs: "https://docs.gitlab.com/api/rest/",
		Fields: []Field{
			{Key: "base_url", Label: "Base URL", Default: "https://gitlab.com/api/v4", Help: "Your instance's https://<host>/api/v4 when self-hosted."},
			{Key: "token", Label: "Personal access token", Secret: true, Placeholder: "glpat-…", Help: "User settings → Access tokens: scope api (read_api for read only)."}}},
	{ID: "bitbucket-api", Name: "Bitbucket REST API (self-hosted)", Desc: "Bitbucket Data Center or Server REST 1.0 through the broker (integration_request).", Transport: "rest",
		Auth: "bearer", Docs: "https://developer.atlassian.com/server/bitbucket/rest/",
		Fields: []Field{
			{Key: "base_url", Label: "Base URL", SiteURL: true, Placeholder: "https://bitbucket.example.com/rest/api/1.0", Help: "https://<your host>/rest/api/1.0, after its context path if it has one."},
			{Key: "token", Label: "HTTP access token", Secret: true, Placeholder: "BBDC-…", Help: "Manage account → HTTP access tokens, with the permissions the agents need."}}},
	{ID: "linear-api", Name: "Linear GraphQL API", Desc: "api.linear.app/graphql: every call POSTs a query.", Transport: "rest",
		BaseURL: "https://api.linear.app/graphql", Auth: "header", AuthHeader: "Authorization", Docs: "https://developers.linear.app/docs/graphql/working-with-the-graphql-api",
		Fields: []Field{{Key: "token", Label: "API key", Secret: true, Placeholder: "lin_api_…", Help: "Sent verbatim in Authorization (no Bearer)."}}},
	{ID: "jira", Name: "Jira", Desc: "Jira Cloud REST v3.", Transport: "rest", Auth: "basic", Docs: "https://developer.atlassian.com/cloud/jira/platform/rest/v3/intro/",
		Fields: []Field{
			{Key: "base_url", Label: "Base URL", Default: "https://your-domain.atlassian.net/rest/api/3", Help: "Replace your-domain with your Atlassian site."},
			{Key: "token", Label: "email:api-token", Secret: true, Placeholder: "you@example.com:ATATT…", Help: "Token at id.atlassian.com → Security → API tokens; sent as Basic auth."}}},
	{ID: "confluence", Name: "Confluence", Desc: "Confluence Cloud REST v2.", Transport: "rest", Auth: "basic", Docs: "https://developer.atlassian.com/cloud/confluence/rest/v2/intro/",
		Fields: []Field{
			{Key: "base_url", Label: "Base URL", Default: "https://your-domain.atlassian.net/wiki/api/v2", Help: "Replace your-domain with your Atlassian site."},
			{Key: "token", Label: "email:api-token", Secret: true, Placeholder: "you@example.com:ATATT…", Help: "The same Atlassian token as Jira; sent as Basic auth."}}},
	{ID: "notion-api", Name: "Notion REST API", Desc: "api.notion.com/v1 (send Notion-Version: 2022-06-28).", Transport: "rest",
		BaseURL: "https://api.notion.com/v1", Auth: "bearer", Docs: "https://developers.notion.com/reference/intro",
		Fields: []Field{{Key: "token", Label: "Internal integration secret", Secret: true, Placeholder: "ntn_…", Help: "notion.so/my-integrations; share the pages with it."}}},
	{ID: "stripe", Name: "Stripe", Desc: "api.stripe.com/v1 (bodies are form-encoded).", Transport: "rest",
		BaseURL: "https://api.stripe.com/v1", Auth: "bearer", Docs: "https://stripe.com/docs/api",
		Fields: []Field{{Key: "token", Label: "Secret key", Secret: true, Placeholder: "rk_live_… (a restricted key)", Help: "Developers → API keys; a restricted key is safer."}}},
	{ID: "sentry-api", Name: "Sentry REST API", Desc: "sentry.io/api/0.", Transport: "rest",
		BaseURL: "https://sentry.io/api/0", Auth: "bearer", Docs: "https://docs.sentry.io/api/",
		Fields: []Field{{Key: "token", Label: "Auth token", Secret: true, Placeholder: "sntryu_…", Help: "Settings → Auth Tokens."}}},
	{ID: "hubspot", Name: "HubSpot", Desc: "api.hubapi.com CRM.", Transport: "rest",
		BaseURL: "https://api.hubapi.com", Auth: "bearer", Docs: "https://developers.hubspot.com/docs/api/crm/understanding-the-crm",
		Fields: []Field{{Key: "token", Label: "Private app token", Secret: true, Placeholder: "pat-…", Help: "Settings → Integrations → Private Apps."}}},

	{ID: "custom-stdio", Name: "Custom MCP server (command)", Desc: "Any stdio MCP server: a command and its env.", Transport: "stdio"},
	{ID: "custom-http", Name: "Custom MCP server (URL)", Desc: "Any remote (streamable HTTP) MCP server; auth headers go through the gateway.", Transport: "http"},
	{ID: "custom-rest", Name: "Custom REST API", Desc: "Any REST API through the broker.", Transport: "rest", Auth: "bearer",
		Fields: []Field{
			{Key: "base_url", Label: "Base URL", Placeholder: "https://api.example.com/v1", Help: "https (http only for localhost)."},
			{Key: "auth", Label: "Auth", Default: "bearer", Options: []string{"bearer", "header", "basic", "none"}},
			{Key: "auth_header", Label: "Header name (auth: header)", Optional: true, Placeholder: "X-API-Key"},
			{Key: "token", Label: "Token", Secret: true, Optional: true, Placeholder: "the key, env:NAME or op://vault/item/field"}}},
}

// Preset finds a catalog entry.
func Preset(id string) (PresetDef, bool) {
	for _, p := range Catalog {
		if p.ID == id {
			return p, true
		}
	}
	return PresetDef{}, false
}

// cleanHost keeps the host of a pasted URL (Sentry's SENTRY_HOST).
func cleanHost(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return v
	}
	s := v
	if !strings.Contains(s, "://") {
		s = "https://" + s
	}
	if u, err := url.Parse(s); err == nil && u.Host != "" {
		return u.Host
	}
	return v
}

// FromPreset builds a connector from a preset and the values given
// (field key → value; secrets may be literals, env:NAME or op://…).
// Custom entries take "command" (a command line), "url" and "env:K"/
// "header:K" keys too.
func FromPreset(p PresetDef, vals map[string]string, agents []string) (office.Connector, error) {
	c := office.Connector{Preset: p.ID, Agents: agents}
	get := func(f Field) (string, error) {
		v, ok := vals[f.Key]
		if !ok || strings.TrimSpace(v) == "" {
			v = f.Default
		}
		v = strings.TrimSpace(v)
		if f.HostOnly {
			v = cleanHost(v)
		}
		if f.SiteURL {
			v = cleanSite(v)
		}
		if v == "" && !f.Optional {
			return "", fmt.Errorf("%s (%s) is required", f.Label, f.Key)
		}
		if len(f.Options) > 0 && v != "" && !contains(f.Options, v) {
			return "", fmt.Errorf("%s: one of %s", f.Label, strings.Join(f.Options, ", "))
		}
		return v, nil
	}
	switch p.Transport {
	case "stdio":
		c.Command, c.Args, c.UVOverrides = p.Command, append([]string{}, p.Args...), p.Overrides
		if p.ID == "custom-stdio" {
			f := strings.Fields(vals["command"])
			if len(f) == 0 {
				return c, errors.New("a command is required")
			}
			c.Command, c.Args = f[0], f[1:]
		}
	case "http":
		c.URL, c.Type = p.URL, "http"
		if p.ID == "custom-http" {
			c.URL = strings.TrimSpace(vals["url"])
		}
		if u, err := url.Parse(c.URL); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			return c, fmt.Errorf("url %q: want an http(s) URL", c.URL)
		}
	case "rest":
		c.Type, c.BaseURL, c.Auth, c.AuthHeader = "rest", p.BaseURL, p.Auth, p.AuthHeader
	}
	for _, f := range p.Fields {
		v, err := get(f)
		if err != nil {
			return c, err
		}
		switch {
		case p.Transport == "rest":
			switch f.Key {
			case "base_url":
				c.BaseURL = v
			case "auth":
				c.Auth = v
			case "auth_header":
				c.AuthHeader = v
			case "token":
				c.Token = v
			}
		case f.Header:
			if v == "" {
				continue
			}
			if f.Format != "" && !strings.HasPrefix(v, strings.SplitN(f.Format, " ", 2)[0]+" ") {
				v = fmt.Sprintf(f.Format, v)
			}
			if c.Headers == nil {
				c.Headers = map[string]string{}
			}
			c.Headers[f.Key] = v
		default:
			if v == "" {
				continue
			}
			if c.Env == nil {
				c.Env = map[string]string{}
			}
			c.Env[f.Key] = v
		}
		if f.Secret && !contains(c.Secret, f.Key) && p.Transport != "rest" {
			c.Secret = append(c.Secret, f.Key)
		}
	}
	// Extra env / headers for the custom entries (and any preset).
	for k, v := range vals {
		switch {
		case strings.HasPrefix(k, "env:"):
			if c.Env == nil {
				c.Env = map[string]string{}
			}
			c.Env[k[4:]] = v
		case strings.HasPrefix(k, "header:"):
			if c.Headers == nil {
				c.Headers = map[string]string{}
			}
			c.Headers[k[7:]] = v
		case strings.HasPrefix(k, "secret:"):
			if c.Env == nil {
				c.Env = map[string]string{}
			}
			c.Env[k[7:]] = v
			c.Secret = append(c.Secret, k[7:])
		}
	}
	if c.Kind() == "rest" {
		if err := CheckRest(c); err != nil {
			return c, err
		}
	}
	return c, nil
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

var headerName = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)

// CheckRest validates a REST connector (integrations.ts validateIntegrationRecord).
func CheckRest(c office.Connector) error {
	if _, err := ValidateBaseURL(c.BaseURL); err != nil {
		return err
	}
	switch c.Auth {
	case "none", "bearer", "basic", "github":
	case "header":
		if !headerName.MatchString(c.AuthHeader) {
			return errors.New("auth header: a header name ([A-Za-z0-9-], up to 64)")
		}
	default:
		return fmt.Errorf("auth %q: none, bearer, header, basic or github", c.Auth)
	}
	for _, m := range c.Methods {
		if !methodRe.MatchString(strings.ToUpper(m)) {
			return fmt.Errorf("method %q", m)
		}
	}
	for _, h := range c.Hosts {
		if h == "" || strings.ContainsAny(h, "/:@ ") {
			return fmt.Errorf("host %q: a bare host name", h)
		}
	}
	return nil
}

// HasPlaceholderHost: a template's your-domain is still there.
func HasPlaceholderHost(base string) bool {
	u, err := url.Parse(base)
	return err == nil && regexp.MustCompile(`(?i)(^|\.)your-domain(\.|$)`).MatchString(u.Hostname())
}

// cleanSite is a site's address as servers want it, ready for a path after
// it ("bitbucket.example.com/ctx/" -> "https://bitbucket.example.com/ctx").
// A reference to a secret (env:, op://) stays as it is.
func cleanSite(v string) string {
	if v == "" || strings.HasPrefix(v, "env:") || strings.HasPrefix(v, "op://") {
		return v
	}
	if !strings.Contains(v, "://") {
		v = "https://" + v
	}
	return strings.TrimRight(v, "/")
}
