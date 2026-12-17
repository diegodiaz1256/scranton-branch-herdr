package connect

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
	"scranton-branch-herdr/internal/policy"
)

// The REST integration broker (integrationBroker.ts). An agent calls the
// MCP tool integration_request(integration, method, path, body); the
// gateway checks the agent's grant, the methods and hosts the connector
// allows, resolves the credential, adds it to the upstream request and
// returns the answer with every secret masked. Not an open proxy: the
// agent names an integration, never a host (a full URL is accepted only
// for a host the connector lists), and the path stays under the base URL.

const (
	maxRequestBody  = 1 << 20
	maxResponseBody = 256 << 10
	upstreamTimeout = 30 * time.Second
	userAgent       = "scranton-branch-herdr-broker/1"
)

var methodRe = regexp.MustCompile(`^[A-Z]{3,10}$`)

// Request headers an agent may never pass upstream.
var stripRequest = map[string]bool{"authorization": true, "proxy-authorization": true, "cookie": true, "host": true,
	"content-length": true, "connection": true, "keep-alive": true, "te": true, "trailer": true,
	"transfer-encoding": true, "upgrade": true, "x-api-key": true}

// ValidateBaseURL: https (http only for loopback), no userinfo, query,
// fragment or "..".
func ValidateBaseURL(base string) (*url.URL, error) {
	if base == "" {
		return nil, errors.New("base URL is required")
	}
	u, err := url.Parse(base)
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("base URL %q is not a URL", base)
	}
	if u.User != nil {
		return nil, errors.New("base URL must not carry a user or password")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("base URL must not have a query or fragment")
	}
	if strings.Contains(base, "..") {
		return nil, errors.New(`base URL must not contain ".."`)
	}
	if u.Scheme == "https" || (u.Scheme == "http" && isLoopbackHost(u.Hostname())) {
		return u, nil
	}
	return nil, errors.New("base URL must be https (http only for 127.0.0.1/localhost)")
}

func isLoopbackHost(h string) bool { return h == "127.0.0.1" || h == "::1" || h == "localhost" }

// ResolveUpstream joins the base URL and an agent's path, confined under
// the base (resolveUpstreamUrl): nil when the path would escape it.
func ResolveUpstream(base, pathAndQuery string) *url.URL {
	b, err := url.Parse(base)
	if err != nil {
		return nil
	}
	if regexp.MustCompile(`(?i)^[a-z][a-z0-9+.-]*://`).MatchString(pathAndQuery) || strings.HasPrefix(pathAndQuery, "//") || strings.Contains(pathAndQuery, "\\") {
		return nil
	}
	pathOnly := pathAndQuery
	if i := strings.IndexAny(pathOnly, "?#"); i >= 0 {
		pathOnly = pathOnly[:i]
	}
	dec, err := url.PathUnescape(pathOnly)
	if err != nil {
		return nil
	}
	for _, seg := range strings.Split(dec, "/") {
		if seg == ".." || seg == "." {
			return nil
		}
	}
	basePath := b.Path
	if !strings.HasSuffix(basePath, "/") {
		basePath += "/"
	}
	rel := strings.TrimLeft(pathAndQuery, "/")
	r, err := url.Parse(b.Scheme + "://" + b.Host + basePath + rel)
	if err != nil || r.Scheme != b.Scheme || r.Host != b.Host {
		return nil
	}
	if rel == "" {
		r.Path = b.Path // the base itself (Linear's /graphql)
	}
	if r.Path != b.Path && !strings.HasPrefix(r.Path+"/", basePath) {
		return nil
	}
	return r
}

// Paths whose POST only reads: searches, queries, GraphQL (a query).
var readPostPath = regexp.MustCompile(`(?i)(^|/)(search|query|graphql)(/|$)|/search/jql$|/jql/match$`)

// IsReadRequest: does this request only read (connectionAccess.ts)?
func IsReadRequest(method, path, body string) bool {
	m := strings.ToUpper(method)
	if m == "GET" || m == "HEAD" || m == "OPTIONS" {
		return true
	}
	p := path
	if i := strings.IndexByte(p, '?'); i >= 0 {
		p = p[:i]
	}
	if m != "POST" || !readPostPath.MatchString(p) {
		return false
	}
	if strings.Contains(strings.ToLower(p), "graphql") || regexp.MustCompile(`"query"\s*:`).MatchString(body) {
		var j struct {
			Query string `json:"query"`
		}
		q := body
		if json.Unmarshal([]byte(body), &j) == nil {
			q = j.Query
		}
		q = regexp.MustCompile(`#[^\n]*\n`).ReplaceAllString(q, "")
		return !regexp.MustCompile(`(?i)^\s*(mutation|subscription)\b`).MatchString(q)
	}
	return true
}

// MethodAllowed: the connector's methods (empty: reads only).
func MethodAllowed(c office.Connector, method, path, body string) bool {
	m := strings.ToUpper(method)
	if len(c.Methods) == 0 {
		return IsReadRequest(m, path, body)
	}
	if m == "GET" || m == "HEAD" || m == "OPTIONS" {
		return true
	}
	for _, x := range c.Methods {
		if strings.EqualFold(x, m) || x == "*" {
			return true
		}
	}
	return false
}

// AuthHeaders: what the broker adds for this connector's credential.
func AuthHeaders(c office.Connector, secret string) map[string]string {
	switch c.Auth {
	case "bearer":
		if secret != "" {
			return map[string]string{"Authorization": "Bearer " + secret}
		}
	case "header":
		if secret != "" && c.AuthHeader != "" {
			return map[string]string{c.AuthHeader: secret}
		}
	case "basic":
		if secret != "" {
			if strings.HasPrefix(secret, "Basic ") {
				return map[string]string{"Authorization": secret}
			}
			return map[string]string{"Authorization": "Basic " + base64.StdEncoding.EncodeToString([]byte(secret))}
		}
	case "github":
		h := map[string]string{"Accept": "application/vnd.github+json", "X-GitHub-Api-Version": "2022-11-28"}
		if secret != "" {
			h["Authorization"] = "Bearer " + secret
		}
		return h
	}
	return map[string]string{}
}

// HTTPClient is the broker's client (no redirects followed: a redirect
// could carry the credential elsewhere). Tests may replace it.
var HTTPClient = &http.Client{
	Timeout:       upstreamTimeout,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// Broker serves integration_request for one office.
type Broker struct {
	H   *hive.Hive
	Log func(rec map[string]any)
}

// Integrations: the REST connectors an agent may use now (live).
func (b *Broker) Integrations(agent string) ([]string, map[string]office.Connector, error) {
	m, err := office.LoadConnectors(b.H)
	if err != nil {
		return nil, nil, err
	}
	var ids []string
	for _, id := range office.ConnectorIDs(m) {
		if c := m[id]; c.Kind() == "rest" && c.Allowed(agent) && policy.ConnectorOK(b.H, agent, id) == "" {
			ids = append(ids, id)
		}
	}
	return ids, m, nil
}

// upstreamURL: a path under the base, or a full https URL to a listed host.
func upstreamURL(c office.Connector, path string) (*url.URL, error) {
	if strings.HasPrefix(path, "https://") || strings.HasPrefix(path, "http://") {
		u, err := url.Parse(path)
		if err != nil || u.User != nil || u.Host == "" {
			return nil, errors.New("not a usable URL")
		}
		if u.Scheme != "https" && !isLoopbackHost(u.Hostname()) {
			return nil, errors.New("a full URL must be https")
		}
		if base, err := url.Parse(c.BaseURL); err == nil && strings.EqualFold(base.Host, u.Host) {
			if r := ResolveUpstream(c.BaseURL, strings.TrimPrefix(u.RequestURI(), base.Path)); r != nil && strings.HasPrefix(u.Path, strings.TrimSuffix(base.Path, "/")) {
				return r, nil
			}
			return nil, errors.New("that path is outside the integration's base URL")
		}
		for _, h := range c.Hosts {
			if strings.EqualFold(h, u.Hostname()) {
				return u, nil
			}
		}
		return nil, fmt.Errorf("host %s is not allowed for this integration (allowed: the base URL's host%s)", u.Hostname(), listHosts(c.Hosts))
	}
	r := ResolveUpstream(c.BaseURL, path)
	if r == nil {
		return nil, errors.New("invalid path: it must stay under the integration's base URL")
	}
	return r, nil
}

func listHosts(h []string) string {
	if len(h) == 0 {
		return ""
	}
	return ", " + strings.Join(h, ", ")
}

// Request runs one agent request. The answer (status, content type and
// body) has every secret masked; errors never carry a secret.
func (b *Broker) Request(agent, id, method, path, body string, hdr map[string]string) (string, error) {
	method = strings.ToUpper(strings.TrimSpace(method))
	if method == "" {
		method = "GET"
	}
	pathOnly := path
	if i := strings.IndexAny(pathOnly, "?#"); i >= 0 {
		pathOnly = pathOnly[:i]
	}
	note := func(allowed bool, status int, why string) {
		if b.Log != nil {
			rec := map[string]any{"ts": time.Now().UTC().Format(time.RFC3339), "agent": agent, "integration": id, "method": method, "path": pathOnly, "allowed": allowed}
			if status != 0 {
				rec["status"] = status
			}
			if why != "" {
				rec["why"] = why
			}
			b.Log(rec)
		}
	}
	if !methodRe.MatchString(method) {
		return "", fmt.Errorf("method %q", method)
	}
	if len(body) > maxRequestBody {
		return "", errors.New("request body too large (1 MB max)")
	}
	_, all, err := b.Integrations(agent)
	if err != nil {
		return "", err
	}
	c, ok := all[id]
	if !ok || c.Kind() != "rest" {
		return "", fmt.Errorf("no integration %q (integration_list shows yours)", id)
	}
	if why := policy.ConnectorOK(b.H, agent, id); why != "" {
		note(false, 0, "policy")
		return "", fmt.Errorf("integration %q is refused by the sensitivity policy: %s", id, why)
	}
	if !c.Allowed(agent) {
		note(false, 0, "not granted")
		return "", fmt.Errorf("integration %q is not granted to you; ask the human (Office: manage → Connectors → Grants)", id)
	}
	u, err := upstreamURL(c, path)
	if err != nil {
		note(false, 0, "url")
		return "", err
	}
	if c.Level(agent) != office.AccessFull && !IsReadRequest(method, u.Path, body) {
		note(false, 0, "read-only")
		return "", fmt.Errorf("%s %s changes things, and you have read-only access to %s. Ask the human to allow it (sb connectors grant %s %s --read-write)", method, pathOnly, id, id, agent)
	}
	if !MethodAllowed(c, method, u.Path, body) {
		note(false, 0, "method")
		allowed := "reads only (GET, and POST searches/GraphQL queries)"
		if len(c.Methods) > 0 {
			allowed = "GET, " + strings.Join(c.Methods, ", ")
		}
		return "", fmt.Errorf("%s %s is not allowed on %s: it allows %s. Ask the human to allow more methods", method, pathOnly, id, allowed)
	}
	if HasPlaceholderHost(c.BaseURL) {
		return "", fmt.Errorf("integration %q still has the template's your-domain base URL; ask the human to set it", id)
	}
	res, err := ResolveAll(office.Connector{Token: c.Token})
	if err != nil {
		note(false, 0, "secret")
		return "", fmt.Errorf("integration %q has no usable credential (%v); ask the human", id, err)
	}
	if c.Auth != "none" && c.Auth != "" && res.Token == "" {
		return "", fmt.Errorf("integration %q has no credential set; ask the human", id)
	}
	status, ctype, text, err := doUpstream(c, method, u, body, hdr, res.Token)
	if err != nil {
		note(true, 0, "upstream")
		return "", errors.New(Mask(err.Error(), res.Secrets))
	}
	note(true, status, "")
	return Mask(fmt.Sprintf("HTTP %d\ncontent-type: %s\n\n%s", status, ctype, text), res.Secrets), nil
}

// doUpstream sends one request with the credential added.
func doUpstream(c office.Connector, method string, u *url.URL, body string, hdr map[string]string, secret string) (int, string, string, error) {
	var rd io.Reader
	if body != "" && method != "GET" && method != "HEAD" {
		rd = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, u.String(), rd)
	if err != nil {
		return 0, "", "", err
	}
	auth := AuthHeaders(c, secret)
	for k, v := range hdr {
		lk := strings.ToLower(k)
		if stripRequest[lk] || strings.HasPrefix(lk, "proxy-") || (c.AuthHeader != "" && strings.EqualFold(k, c.AuthHeader)) {
			continue
		}
		req.Header.Set(k, v)
	}
	if rd != nil && req.Header.Get("Content-Type") == "" {
		if strings.HasPrefix(strings.TrimSpace(body), "{") || strings.HasPrefix(strings.TrimSpace(body), "[") {
			req.Header.Set("Content-Type", "application/json")
		} else {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
	}
	if req.Header.Get("User-Agent") == "" {
		req.Header.Set("User-Agent", userAgent)
	}
	for k, v := range auth {
		req.Header.Set(k, v) // injected auth always wins
	}
	resp, err := HTTPClient.Do(req)
	if err != nil {
		// url.Error carries the URL (no secret: it never holds one).
		return 0, "", "", errors.New(office.WithTLSHint(fmt.Sprintf("upstream request failed: %v", err)))
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, maxResponseBody+1))
	text := string(b)
	if len(b) > maxResponseBody {
		text = string(b[:maxResponseBody]) + "\n…(truncated at 256 KB)"
	}
	if loc := resp.Header.Get("Location"); loc != "" && resp.StatusCode >= 300 && resp.StatusCode < 400 {
		text = "redirect to " + loc + " (not followed)\n" + text
	}
	return resp.StatusCode, resp.Header.Get("Content-Type"), text, nil
}

// LogPath is the gateway's activity log (no secret values, no bodies).
func LogPath(h *hive.Hive) string { return filepath.Join(office.SecretsDir(h), "gateway.log") }

// FileLogger appends JSON lines to the gateway log (0600).
func FileLogger(h *hive.Hive) func(map[string]any) {
	var mu sync.Mutex
	return func(rec map[string]any) {
		mu.Lock()
		defer mu.Unlock()
		_ = os.MkdirAll(office.SecretsDir(h), 0o700)
		f, err := os.OpenFile(LogPath(h), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			return
		}
		defer f.Close()
		b, _ := json.Marshal(rec)
		f.Write(append(b, '\n'))
	}
}
