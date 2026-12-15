package connect

// The office web tools (the app's main/browser.ts, without a browser):
// web_fetch and web_search, run by the office's gateway outside every
// sandbox, for an agent the office gives them to (office.WebEnabled: by
// default the engines without web tools of their own).
//
// web_fetch is a plain HTTP GET with an SSRF guard: http(s) only, no
// credentials in the URL, and every connection (the first and each
// redirect's) goes to an address checked after resolving the name, never
// a private, loopback, link-local, carrier-grade NAT, multicast or other
// special one (the cloud metadata endpoints among them). The checked
// address is the one dialled: a name that resolves to something else the
// next time (DNS rebinding) cannot slip in between. No proxy from the
// environment is used (a proxy would dial for us, unchecked). The answer is
// the page's readable text, capped in size and time.
//
// web_search asks the search backend the human configured (sb access
// search): Brave or Tavily with an API key from the vault, or a SearXNG
// instance by URL.

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

// WebRequest is what an agent's web tool sends.
type WebRequest struct {
	Op    string `json:"op"` // fetch | search
	URL   string `json:"url,omitempty"`
	Query string `json:"query,omitempty"`
	Count int    `json:"count,omitempty"`
}

// Fetcher does web_fetch.
type Fetcher struct {
	// Resolve looks a host up (default net.DefaultResolver).
	Resolve func(ctx context.Context, host string) ([]net.IP, error)
	// Dial connects to a checked ip:port (default net.Dialer).
	Dial         func(ctx context.Context, network, addr string) (net.Conn, error)
	Timeout      time.Duration
	MaxBytes     int64 // read at most
	MaxText      int   // return at most
	MaxRedirects int
}

// DefaultFetcher is the gateway's.
func DefaultFetcher() *Fetcher {
	return &Fetcher{Timeout: 20 * time.Second, MaxBytes: 4 << 20, MaxText: 100 << 10, MaxRedirects: 5}
}

// blockedNets: addresses no fetch may reach.
var blockedNets = func() []*net.IPNet {
	var out []*net.IPNet
	for _, c := range []string{
		"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16", "172.16.0.0/12",
		"192.0.0.0/24", "192.168.0.0/16", "198.18.0.0/15", "224.0.0.0/4", "240.0.0.0/4",
		"::/128", "::1/128", "64:ff9b::/96", "64:ff9b:1::/48", "100::/64", "2001::/32", "2002::/16", "fc00::/7", "fe80::/10", "ff00::/8",
	} {
		_, n, _ := net.ParseCIDR(c)
		out = append(out, n)
	}
	return out
}()

// BlockedIP says whether a fetch may not connect to ip.
func BlockedIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}
	for _, n := range blockedNets {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

// blockedHosts: names refused before any lookup.
var blockedHosts = []string{"localhost", "metadata", "metadata.google.internal", "metadata.goog", "instance-data", "instance-data.ec2.internal"}

// CheckFetchURL refuses a URL web_fetch never opens (before any lookup).
func CheckFetchURL(u *url.URL) error {
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("only http and https URLs, not %q", hive.Clean(u.Scheme, 20))
	}
	if u.User != nil {
		return errors.New("no user or password in the URL")
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if host == "" {
		return errors.New("no host in the URL")
	}
	for _, b := range blockedHosts {
		if host == b || strings.HasSuffix(host, ".localhost") {
			return fmt.Errorf("%s is a local or metadata address", host)
		}
	}
	if ip := net.ParseIP(host); ip != nil && BlockedIP(ip) {
		return fmt.Errorf("%s is a private, local or metadata address", host)
	}
	return nil
}

// dialChecked resolves the host, refuses it if any address is blocked,
// and dials a checked address itself.
func (f *Fetcher) dialChecked(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	var ips []net.IP
	if ip := net.ParseIP(host); ip != nil {
		ips = []net.IP{ip}
	} else {
		resolve := f.Resolve
		if resolve == nil {
			resolve = func(ctx context.Context, h string) ([]net.IP, error) {
				as, err := net.DefaultResolver.LookupIPAddr(ctx, h)
				out := make([]net.IP, len(as))
				for i, a := range as {
					out[i] = a.IP
				}
				return out, err
			}
		}
		if ips, err = resolve(ctx, host); err != nil {
			return nil, fmt.Errorf("cannot resolve %s", host)
		}
	}
	if len(ips) == 0 {
		return nil, fmt.Errorf("%s has no address", host)
	}
	for _, ip := range ips {
		if BlockedIP(ip) {
			return nil, fmt.Errorf("%w: %s resolves to %s", ErrBlockedAddress, host, ip)
		}
	}
	dial := f.Dial
	if dial == nil {
		dial = (&net.Dialer{Timeout: 10 * time.Second}).DialContext
	}
	var last error
	for _, ip := range ips {
		c, err := dial(ctx, network, net.JoinHostPort(ip.String(), port))
		if err == nil {
			return c, nil
		}
		last = err
	}
	return nil, last
}

// ErrBlockedAddress: the guard refused where a name led.
var ErrBlockedAddress = errors.New("a private, local or metadata address")

// FetchResult is one fetch.
type FetchResult struct {
	URL    string // after redirects
	Status int
	Type   string
	Text   string
	Bytes  int64
	Cut    bool
}

// Fetch GETs raw under the guard.
func (f *Fetcher) Fetch(ctx context.Context, raw string) (*FetchResult, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return nil, errors.New("not a URL")
	}
	if err := CheckFetchURL(u); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, f.Timeout)
	defer cancel()
	tr := &http.Transport{
		Proxy:                  nil,
		DialContext:            f.dialChecked,
		TLSHandshakeTimeout:    10 * time.Second,
		ResponseHeaderTimeout:  f.Timeout,
		MaxResponseHeaderBytes: 64 << 10,
		DisableKeepAlives:      true,
	}
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) > f.MaxRedirects {
			return fmt.Errorf("more than %d redirects", f.MaxRedirects)
		}
		return CheckFetchURL(req.URL)
	}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; sb-office-fetch/1.0)")
	req.Header.Set("Accept", "text/html,application/xhtml+xml,text/plain,application/json;q=0.9,*/*;q=0.5")
	resp, err := client.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return nil, err
	}
	defer resp.Body.Close()
	res := &FetchResult{URL: resp.Request.URL.String(), Status: resp.StatusCode}
	mt, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	res.Type = mt
	body, err := io.ReadAll(io.LimitReader(resp.Body, f.MaxBytes+1))
	if err != nil && len(body) == 0 {
		return nil, err
	}
	if int64(len(body)) > f.MaxBytes {
		body, res.Cut = body[:f.MaxBytes], true
	}
	res.Bytes = int64(len(body))
	switch {
	case mt == "text/html" || mt == "application/xhtml+xml" || (mt == "" && looksHTML(body)):
		res.Text = HTMLText(string(body))
	case strings.HasPrefix(mt, "text/") || mt == "application/json" || strings.HasSuffix(mt, "+json") || strings.HasSuffix(mt, "xml") || mt == "":
		res.Text = strings.ToValidUTF8(string(body), "?")
	default:
		return res, fmt.Errorf("%s is %s, not text: web_fetch reads pages and text only", res.URL, hive.Clean(mt, 60))
	}
	if len(res.Text) > f.MaxText {
		res.Text, res.Cut = strings.ToValidUTF8(res.Text[:f.MaxText], ""), true
	}
	return res, nil
}

func looksHTML(b []byte) bool {
	s := strings.ToLower(strings.TrimSpace(string(b[:min(len(b), 512)])))
	return strings.HasPrefix(s, "<!doctype html") || strings.HasPrefix(s, "<html") || strings.Contains(s, "<head")
}

var (
	reDrop    = regexp.MustCompile(`(?is)<(script|style|noscript|svg|template|iframe|object|canvas)\b.*?</\s*(script|style|noscript|svg|template|iframe|object|canvas)\s*>`)
	reComment = regexp.MustCompile(`(?s)<!--.*?-->`)
	reTitle   = regexp.MustCompile(`(?is)<title\b[^>]*>(.*?)</title>`)
	reHead    = regexp.MustCompile(`(?is)<head\b.*?</head>`)
	reBlock   = regexp.MustCompile(`(?i)<\s*/?\s*(p|div|br|hr|li|ul|ol|tr|table|section|article|header|footer|nav|aside|main|h[1-6]|pre|blockquote|dd|dt|dl|figure|figcaption|form)\b[^>]*>`)
	reHeading = regexp.MustCompile(`(?i)<\s*h([1-6])\b[^>]*>`)
	reLi      = regexp.MustCompile(`(?i)<\s*li\b[^>]*>`)
	reTag     = regexp.MustCompile(`(?s)<[^>]*>`)
	reSpaces  = regexp.MustCompile(`[ \t\f\v\r\x{a0}]+`)
	reLines   = regexp.MustCompile(`\n\s*\n\s*\n+`)
)

// HTMLText is a page's readable text: the title, headings marked with #,
// list items with -, scripts, styles and markup gone.
func HTMLText(s string) string {
	title := ""
	if m := reTitle.FindStringSubmatch(s); m != nil {
		title = strings.TrimSpace(html.UnescapeString(reTag.ReplaceAllString(m[1], "")))
	}
	s = reComment.ReplaceAllString(s, "")
	s = reDrop.ReplaceAllString(s, "")
	s = reHead.ReplaceAllString(s, "")
	s = reHeading.ReplaceAllStringFunc(s, func(t string) string {
		n := reHeading.FindStringSubmatch(t)[1]
		return "\n\n" + strings.Repeat("#", int(n[0]-'0')) + " "
	})
	s = reLi.ReplaceAllString(s, "\n- ")
	s = reBlock.ReplaceAllString(s, "\n")
	s = reTag.ReplaceAllString(s, "")
	s = html.UnescapeString(s)
	var lines []string
	for _, l := range strings.Split(s, "\n") {
		lines = append(lines, strings.TrimSpace(reSpaces.ReplaceAllString(l, " ")))
	}
	s = strings.TrimSpace(reLines.ReplaceAllString(strings.Join(lines, "\n"), "\n\n"))
	if title != "" {
		s = "Title: " + title + "\n\n" + s
	}
	return strings.ToValidUTF8(s, "?")
}

// ---- search ----

// SearchResult is one hit.
type SearchResult struct {
	Title, URL, Snippet string
}

// Searcher runs web_search for one backend.
type Searcher struct {
	Backend string
	BaseURL string // the API's (tests and SearXNG)
	Key     string
	Client  *http.Client
}

// ErrNoSearch: no backend configured.
var ErrNoSearch = errors.New("web_search is not set up in this office. The human chooses a backend: `sb access search brave --secret BRAVE_API_KEY` (or tavily, with the key as a vault secret: sb secret set), or `sb access search searxng --url http://127.0.0.1:8888` for their own SearXNG. Until then, use web_fetch on a page you know")

// SearcherFor is the office's backend, its key read now (op:// and env:
// references resolve outside the sandbox).
func SearcherFor(h *hive.Hive) (*Searcher, error) {
	c := office.LoadAccess(h).Search
	if c.Backend == "" {
		return nil, ErrNoSearch
	}
	s := &Searcher{Backend: c.Backend, BaseURL: c.URL, Client: &http.Client{Timeout: 20 * time.Second}}
	if c.Backend != "searxng" {
		if c.Secret == "" {
			return nil, fmt.Errorf("web_search (%s) has no API key: sb access search %s --secret NAME (a vault secret)", c.Backend, c.Backend)
		}
		key, err := searchKey(h, c.Secret)
		if err != nil {
			return nil, err
		}
		s.Key = key
	}
	return s, nil
}

func searchKey(h *hive.Hive, name string) (string, error) {
	v, ok := office.SecretByName(h, name)
	if !ok {
		return "", fmt.Errorf("web_search: no vault secret named %s", name)
	}
	if v.Kind == "op" || v.Kind == "env" {
		s, err := Resolve(v.Ref)
		if err != nil {
			return "", fmt.Errorf("web_search: %s does not resolve", name)
		}
		return s, nil
	}
	if s := office.SecretValue(h, name); s != "" {
		return s, nil
	}
	return "", fmt.Errorf("web_search: %s has no value", name)
}

// SearchStatus says what web_search uses (never a key).
func SearchStatus(h *hive.Hive) string {
	c := office.LoadAccess(h).Search
	switch c.Backend {
	case "":
		return "not set up (sb access search brave|tavily|searxng)"
	case "searxng":
		return "SearXNG at " + c.URL
	}
	s := c.Backend + " with the key in vault secret " + orStr(c.Secret, "(none)")
	if c.URL != "" {
		s += " at " + c.URL
	}
	return s
}

// Search asks the backend.
func (s *Searcher) Search(ctx context.Context, q string, n int) ([]SearchResult, error) {
	if n <= 0 || n > 20 {
		n = 8
	}
	base := strings.TrimRight(s.BaseURL, "/")
	var req *http.Request
	var err error
	switch s.Backend {
	case "brave":
		if base == "" {
			base = "https://api.search.brave.com"
		}
		req, err = http.NewRequestWithContext(ctx, http.MethodGet, base+"/res/v1/web/search?"+url.Values{"q": {q}, "count": {fmt.Sprint(n)}}.Encode(), nil)
		if err == nil {
			req.Header.Set("X-Subscription-Token", s.Key)
		}
	case "tavily":
		if base == "" {
			base = "https://api.tavily.com"
		}
		b, _ := json.Marshal(map[string]any{"query": q, "max_results": n})
		req, err = http.NewRequestWithContext(ctx, http.MethodPost, base+"/search", strings.NewReader(string(b)))
		if err == nil {
			req.Header.Set("Authorization", "Bearer "+s.Key)
			req.Header.Set("Content-Type", "application/json")
		}
	case "searxng":
		req, err = http.NewRequestWithContext(ctx, http.MethodGet, base+"/search?"+url.Values{"q": {q}, "format": {"json"}}.Encode(), nil)
	default:
		return nil, fmt.Errorf("unknown search backend %q", s.Backend)
	}
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := s.Client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%s: %s", s.Backend, Mask(scrubURLError(err), []string{s.Key}))
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s answered %d: %s", s.Backend, resp.StatusCode, Mask(hive.Clean(string(body), 200), []string{s.Key}))
	}
	var raw struct {
		Web struct {
			Results []struct{ Title, URL, Description string } `json:"results"`
		} `json:"web"`
		Results []struct{ Title, URL, Content string } `json:"results"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Errorf("%s answered something unreadable", s.Backend)
	}
	var out []SearchResult
	for _, r := range raw.Web.Results {
		out = append(out, SearchResult{Title: r.Title, URL: r.URL, Snippet: r.Description})
	}
	for _, r := range raw.Results {
		out = append(out, SearchResult{Title: r.Title, URL: r.URL, Snippet: r.Content})
	}
	if len(out) > n {
		out = out[:n]
	}
	return out, nil
}

// SearchText is the tool's answer.
func SearchText(rs []SearchResult) string {
	if len(rs) == 0 {
		return "No results."
	}
	var b strings.Builder
	for i, r := range rs {
		fmt.Fprintf(&b, "%d. %s\n   %s\n", i+1, hive.Clean(HTMLText(r.Title), 200), hive.Clean(r.URL, 500))
		if sn := hive.Clean(HTMLText(r.Snippet), 400); sn != "" {
			fmt.Fprintf(&b, "   %s\n", sn)
		}
	}
	return b.String()
}

// ---- the gateway's side ----

// serveWeb answers one request on a gateway connection.
func (g *Gateway) serveWeb(agent string, in *bufio.Reader, out io.Writer) {
	line, err := in.ReadBytes('\n')
	if err != nil && len(line) == 0 {
		return
	}
	var req WebRequest
	if json.Unmarshal(line, &req) != nil {
		writeLine(out, runnerReply{Error: "bad request"})
		return
	}
	text, err := WebDo(g.H, agent, req, g.log)
	if err != nil {
		writeLine(out, runnerReply{Error: err.Error()})
		return
	}
	writeLine(out, runnerReply{Text: text})
}

// WebFetcher is the gateway's fetcher (tests replace it).
var WebFetcher = DefaultFetcher

// WebDo runs one web request for agent; every fetch and search is logged
// (the URL without its query, the status, the size; never the text).
func WebDo(h *hive.Hive, agent string, req WebRequest, log func(map[string]any)) (string, error) {
	if !office.WebEnabled(h, agent) {
		return "", errors.New("the office web tools are not given to you (the human switches them on in your edit form)")
	}
	ctx := context.Background()
	switch req.Op {
	case "fetch":
		rec := map[string]any{"agent": agent, "connector": office.WebID, "op": "fetch", "url": logURL(req.URL)}
		res, err := WebFetcher().Fetch(ctx, req.URL)
		if err != nil {
			rec["allowed"], rec["why"] = false, hive.Clean(err.Error(), 200)
			log(rec)
			return "", fmt.Errorf("web_fetch: %v", err)
		}
		rec["allowed"], rec["status"], rec["bytes"], rec["final"] = true, res.Status, res.Bytes, logURL(res.URL)
		log(rec)
		head := fmt.Sprintf("%s (HTTP %d, %s)", res.URL, res.Status, orStr(res.Type, "no type"))
		if res.Cut {
			head += " [cut: the page is longer]"
		}
		return head + "\n\n" + res.Text, nil
	case "search":
		q := strings.TrimSpace(req.Query)
		if q == "" || len(q) > 400 {
			return "", errors.New("web_search: a query of 1 to 400 characters")
		}
		s, err := SearcherFor(h)
		if err != nil {
			return "", err
		}
		rs, err := s.Search(ctx, q, req.Count)
		log(map[string]any{"agent": agent, "connector": office.WebID, "op": "search", "backend": s.Backend, "results": len(rs), "allowed": err == nil})
		if err != nil {
			return "", fmt.Errorf("web_search: %v", err)
		}
		return SearchText(rs), nil
	}
	return "", errors.New("unknown web request")
}

// logURL: scheme, host and path (a query may hold a token).
func logURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return hive.Clean(raw, 100)
	}
	return hive.Clean(u.Scheme+"://"+u.Host+u.Path, 300)
}

// WebCall sends one request to the gateway as agent (the MCP tools).
func WebCall(h *hive.Hive, agent string, req WebRequest) (string, error) {
	conn, r, err := dialGateway(h, agent, office.WebID)
	if err != nil {
		return "", err
	}
	defer conn.Close()
	writeLine(conn, req)
	_ = conn.SetReadDeadline(time.Now().Add(60 * time.Second))
	line, err := r.ReadBytes('\n')
	if err != nil {
		return "", fmt.Errorf("the gateway did not answer: %v", err)
	}
	var rep runnerReply
	if json.Unmarshal(line, &rep) != nil {
		return "", errors.New("the gateway answered something unreadable")
	}
	if rep.Error != "" {
		return "", errors.New(rep.Error)
	}
	return rep.Text, nil
}
