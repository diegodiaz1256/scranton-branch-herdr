package connect

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"scranton-branch-herdr/internal/office"
)

func TestBlockedIP(t *testing.T) {
	for ip, want := range map[string]bool{
		"127.0.0.1": true, "10.1.2.3": true, "172.16.0.1": true, "172.31.255.255": true, "192.168.1.1": true,
		"169.254.169.254": true, "100.100.100.200": true, "0.0.0.0": true, "224.0.0.1": true, "255.255.255.255": true,
		"::1": true, "fe80::1": true, "fd00:ec2::254": true, "::ffff:127.0.0.1": true, "::ffff:169.254.169.254": true, "64:ff9b::a9fe:a9fe": true,
		"8.8.8.8": false, "140.82.112.3": false, "172.32.0.1": false, "2606:4700:4700::1111": false, "203.0.113.10": false,
	} {
		if got := BlockedIP(net.ParseIP(ip)); got != want {
			t.Errorf("%s: blocked %v, want %v", ip, got, want)
		}
	}
}

func TestCheckFetchURL(t *testing.T) {
	for raw, ok := range map[string]bool{
		"https://example.com/a?b=c":                           true,
		"http://example.com:8080/":                            true,
		"ftp://example.com/":                                  false,
		"file:///etc/passwd":                                  false,
		"http://user:pw@example.com/":                         false,
		"http://localhost:11434/":                             false,
		"http://a.localhost/":                                 false,
		"http://169.254.169.254/latest/meta-data/":            false,
		"http://[::1]/":                                       false,
		"http://[fd00:ec2::254]/":                             false,
		"http://metadata.google.internal/computeMetadata/v1/": false,
		"http://127.1/":                                       true, // not an IP to url.Parse: refused at dial (no such name resolves public)
	} {
		u, _ := url.Parse(raw)
		if err := CheckFetchURL(u); (err == nil) != ok {
			t.Errorf("%s: %v", raw, err)
		}
	}
}

// fetchRig: names resolve through a fake resolver; the public test address
// 203.0.113.10 dials the httptest server; every dial is recorded.
type fetchRig struct {
	f      *Fetcher
	srv    *httptest.Server
	mu     sync.Mutex
	dialed []string
	flips  int
}

func newFetchRig(t *testing.T, mux *http.ServeMux) *fetchRig {
	r := &fetchRig{srv: httptest.NewServer(mux)}
	t.Cleanup(r.srv.Close)
	r.f = DefaultFetcher()
	r.f.Timeout = 5 * time.Second
	r.f.Resolve = func(_ context.Context, host string) ([]net.IP, error) {
		switch host {
		case "site.test":
			return []net.IP{net.ParseIP("203.0.113.10")}, nil
		case "inside.test":
			return []net.IP{net.ParseIP("10.0.0.5")}, nil
		case "mixed.test":
			return []net.IP{net.ParseIP("203.0.113.10"), net.ParseIP("127.0.0.1")}, nil
		case "flip.test": // DNS rebinding: public first, loopback after
			r.mu.Lock()
			defer r.mu.Unlock()
			r.flips++
			if r.flips == 1 {
				return []net.IP{net.ParseIP("203.0.113.10")}, nil
			}
			return []net.IP{net.ParseIP("127.0.0.1")}, nil
		}
		return nil, errors.New("no such host")
	}
	r.f.Dial = func(ctx context.Context, network, addr string) (net.Conn, error) {
		r.mu.Lock()
		r.dialed = append(r.dialed, addr)
		r.mu.Unlock()
		if strings.HasPrefix(addr, "203.0.113.10:") {
			return (&net.Dialer{}).DialContext(ctx, network, r.srv.Listener.Addr().String())
		}
		return nil, errors.New("test: dial to " + addr + " must never happen")
	}
	return r
}

func (r *fetchRig) dials() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string{}, r.dialed...)
}

func webMux() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/page", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<!doctype html><html><head><title>Hello &amp; welcome</title><style>p{color:red}</style><script>alert(1)</script></head>
<body><h1>Big news</h1><p>First <b>para</b>graph.</p><ul><li>one</li><li>two</li></ul><!-- secret comment --><noscript>enable js</noscript></body></html>`))
	})
	redirect := func(to string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, to, http.StatusFound) }
	}
	mux.HandleFunc("/meta", redirect("http://169.254.169.254/latest/meta-data/iam/"))
	mux.HandleFunc("/local", redirect("http://localhost:11434/api/tags"))
	mux.HandleFunc("/inside", redirect("http://inside.test/admin"))
	mux.HandleFunc("/file", redirect("file:///etc/passwd"))
	mux.HandleFunc("/flip", redirect("http://flip.test/again"))
	mux.HandleFunc("/loop", redirect("http://site.test/loop"))
	mux.HandleFunc("/ok", redirect("http://site.test/page"))
	mux.HandleFunc("/big", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte(strings.Repeat("a", 3000)))
	})
	mux.HandleFunc("/png", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write([]byte("\x89PNG"))
	})
	return mux
}

func TestFetchReadableText(t *testing.T) {
	r := newFetchRig(t, webMux())
	res, err := r.f.Fetch(context.Background(), "http://site.test/page")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Title: Hello & welcome", "# Big news", "First paragraph.", "- one", "- two"} {
		if !strings.Contains(res.Text, want) {
			t.Errorf("missing %q in %q", want, res.Text)
		}
	}
	for _, bad := range []string{"alert", "color:red", "secret comment", "enable js", "<"} {
		if strings.Contains(res.Text, bad) {
			t.Errorf("%q left in %q", bad, res.Text)
		}
	}
	if res, err := r.f.Fetch(context.Background(), "http://site.test/ok"); err != nil || res.URL != "http://site.test/page" {
		t.Fatalf("a public redirect: %v %v", res, err)
	}
}

// The SSRF guard, redirects and DNS rebinding included: nothing internal
// is ever dialled.
func TestFetchGuard(t *testing.T) {
	for _, tc := range []struct{ url, why string }{
		{"http://site.test/meta", "metadata"},
		{"http://site.test/local", "local"},
		{"http://site.test/inside", "resolves to 10.0.0.5"},
		{"http://site.test/file", "only http and https"},
		{"http://site.test/loop", "redirects"},
		{"http://inside.test/", "resolves to 10.0.0.5"},
		{"http://mixed.test/", "resolves to 127.0.0.1"},
		{"http://169.254.169.254/latest/meta-data/", "metadata"},
		{"http://flip.test/flip", "resolves to 127.0.0.1"}, // rebinding: the redirect's lookup turned internal
	} {
		t.Run(tc.url, func(t *testing.T) {
			r := newFetchRig(t, webMux())
			_, err := r.f.Fetch(context.Background(), tc.url)
			if err == nil || !strings.Contains(err.Error(), tc.why) {
				t.Fatalf("err %v, want %q", err, tc.why)
			}
			for _, d := range r.dials() {
				if !strings.HasPrefix(d, "203.0.113.10:") {
					t.Fatalf("dialled %s", d)
				}
			}
		})
	}
}

func TestFetchCaps(t *testing.T) {
	r := newFetchRig(t, webMux())
	r.f.MaxText = 1000
	res, err := r.f.Fetch(context.Background(), "http://site.test/big")
	if err != nil || len(res.Text) != 1000 || !res.Cut {
		t.Fatalf("cap: %d %v %v", len(res.Text), res.Cut, err)
	}
	r.f.MaxBytes = 100
	if res, _ := r.f.Fetch(context.Background(), "http://site.test/big"); res.Bytes != 100 || !res.Cut {
		t.Fatalf("bytes cap: %d", res.Bytes)
	}
	if _, err := r.f.Fetch(context.Background(), "http://site.test/png"); err == nil || !strings.Contains(err.Error(), "not text") {
		t.Fatalf("binary: %v", err)
	}
	slow := http.NewServeMux()
	slow.HandleFunc("/", func(w http.ResponseWriter, req *http.Request) {
		select {
		case <-time.After(3 * time.Second):
		case <-req.Context().Done():
		}
	})
	r2 := newFetchRig(t, slow)
	r2.f.Timeout = 200 * time.Millisecond
	if _, err := r2.f.Fetch(context.Background(), "http://site.test/"); err == nil {
		t.Fatal("no timeout")
	}
}

func TestSearchBackends(t *testing.T) {
	h := testHive(t)
	if _, err := SearcherFor(h); !errors.Is(err, ErrNoSearch) || !strings.Contains(err.Error(), "sb access search") {
		t.Fatalf("unconfigured: %v", err)
	}
	var got struct {
		path, q, auth, body string
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b := make([]byte, 1024)
		n, _ := r.Body.Read(b)
		got.path, got.q, got.body = r.URL.Path, r.URL.Query().Get("q"), string(b[:n])
		got.auth = r.Header.Get("X-Subscription-Token") + r.Header.Get("Authorization")
		switch r.URL.Path {
		case "/res/v1/web/search":
			_ = json.NewEncoder(w).Encode(map[string]any{"web": map[string]any{"results": []map[string]string{{"title": "Go <strong>docs</strong>", "url": "https://go.dev", "description": "The Go site"}}}})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"results": []map[string]string{{"title": "Go", "url": "https://go.dev", "content": "The Go site"}, {"title": "Two", "url": "https://two.example", "content": "x"}}})
		}
	}))
	defer srv.Close()
	if err := office.SetSecret(h, "SEARCH_KEY", "k-123", nil, ""); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ backend, path, auth string }{
		{"brave", "/res/v1/web/search", "k-123"},
		{"tavily", "/search", "Bearer k-123"},
		{"searxng", "/search", ""},
	} {
		cfg := office.SearchConfig{Backend: tc.backend, URL: srv.URL}
		if tc.backend != "searxng" {
			cfg.Secret = "SEARCH_KEY"
		}
		if err := office.SaveAccess(h, office.AccessSettings{Search: cfg}); err != nil {
			t.Fatal(err)
		}
		s, err := SearcherFor(h)
		if err != nil {
			t.Fatal(err)
		}
		rs, err := s.Search(context.Background(), "golang docs", 1)
		if err != nil || len(rs) != 1 || rs[0].URL != "https://go.dev" {
			t.Fatalf("%s: %v %v", tc.backend, rs, err)
		}
		if got.path != tc.path || got.auth != tc.auth {
			t.Fatalf("%s: path %s auth %q", tc.backend, got.path, got.auth)
		}
		if tc.backend == "tavily" && !strings.Contains(got.body, `"query":"golang docs"`) || tc.backend != "tavily" && got.q != "golang docs" {
			t.Fatalf("%s: query not sent: %q %q", tc.backend, got.q, got.body)
		}
		if txt := SearchText(rs); !strings.Contains(txt, "1. Go") || strings.Contains(txt, "<strong>") {
			t.Fatalf("text: %s", txt)
		}
		if strings.Contains(SearchStatus(h), "k-123") {
			t.Fatal("the key in the status")
		}
	}
	if err := office.SaveAccess(h, office.AccessSettings{Search: office.SearchConfig{Backend: "brave", Secret: "NOPE"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := SearcherFor(h); err == nil || !strings.Contains(err.Error(), "no vault secret") {
		t.Fatalf("missing secret: %v", err)
	}
}

func TestWebToolsGrant(t *testing.T) {
	for _, tc := range []struct {
		kind, set string
		on        bool
	}{
		{"pi", "", true}, {"opencode", "", true}, {"crush", "", true},
		{"claude", "", false}, {"codex", "", false}, {"gemini", "", false}, {"", "", false},
		{"claude", "on", true}, {"pi", "off", false},
	} {
		if got := office.WebToolsOn(tc.kind, tc.set); got != tc.on {
			t.Errorf("%s/%q: %v", tc.kind, tc.set, got)
		}
	}
	h := testHive(t)
	if _, err := WebDo(h, "jim", WebRequest{Op: "fetch", URL: "https://example.com"}, func(map[string]any) {}); err == nil || !strings.Contains(err.Error(), "not given") {
		t.Fatalf("no spec, no tools: %v", err)
	}
}

// The gateway refuses the web service to an agent without the tools.
func TestWebThroughGatewayRefused(t *testing.T) {
	h, _ := runnerHive(t) // jim: a codex agent, no launch spec (tools off)
	if _, err := WebCall(h, "jim", WebRequest{Op: "fetch", URL: "https://example.com"}); err == nil || !strings.Contains(err.Error(), "not given") {
		t.Fatalf("got %v", err)
	}
}
