// Package aigw is the AI gateway: a local HTTP proxy between an agent's CLI
// and its model API. Outbound requests are scanned and their sensitive
// values replaced under the policy (internal/anon); the model's answers,
// whole or streamed, get the real values back, so the agent and its tools
// work with real data while the provider only sees placeholders.
//
// It speaks no provider protocol beyond what it must: it rewrites the string
// content of JSON bodies (Anthropic Messages, OpenAI chat completions,
// Responses, embeddings: anything JSON), and restores SSE streams of those
// APIs. Anything it cannot inspect (a non-JSON upload) it refuses rather
// than forward: the gateway fails closed.
package aigw

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"scranton-branch-herdr/internal/anon"
)

// HealthPath answers 200 without touching the upstream.
const HealthPath = "/__sb_gateway/health"

// DefaultMaxBody is the largest request the gateway scans.
const DefaultMaxBody = 128 << 20

// Event is one request's outcome. It never holds a value.
type Event struct {
	Path     string
	Status   int
	Counts   map[string]int
	Blocked  []string
	Err      string
	Streamed bool
	Duration time.Duration
}

// Config configures a gateway.
type Config struct {
	Upstream *url.URL // scheme://host[/base]: where the model API is
	Session  *anon.Session
	Client   *http.Client // nil: a plain client without a timeout (streams are long)
	MaxBody  int64
	OnEvent  func(Event) // called after each request (audit, stats)
	// Before runs ahead of each request, before it is scanned: the place to
	// load changed rules (Session.SetEngine) so no request goes out under
	// rules that are no longer the policy's.
	Before func()
}

// Gateway is the proxy. Serve it with http.Server or Listen.
type Gateway struct {
	cfg      Config
	requests atomic.Int64
	blocked  atomic.Int64
	errs     atomic.Int64
	mu       sync.Mutex
	entities map[string]int
}

// New builds a gateway.
func New(cfg Config) (*Gateway, error) {
	if cfg.Upstream == nil || cfg.Upstream.Host == "" || (cfg.Upstream.Scheme != "https" && cfg.Upstream.Scheme != "http") {
		return nil, errors.New("gateway: the upstream must be an http(s) URL")
	}
	if cfg.Session == nil {
		return nil, errors.New("gateway: no session")
	}
	if cfg.MaxBody <= 0 {
		cfg.MaxBody = DefaultMaxBody
	}
	if cfg.Client == nil {
		cfg.Client = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	return &Gateway{cfg: cfg, entities: map[string]int{}}, nil
}

// Stats is a snapshot of the counters.
type Stats struct {
	Requests, Blocked, Errors int
	Entities                  map[string]int
}

// Stats returns the counters (counts of what was replaced, by entity).
func (g *Gateway) Stats() Stats {
	g.mu.Lock()
	defer g.mu.Unlock()
	e := map[string]int{}
	for k, v := range g.entities {
		e[k] = v
	}
	return Stats{int(g.requests.Load()), int(g.blocked.Load()), int(g.errs.Load()), e}
}

// Listen serves on a free loopback port and returns the listener (close it
// to stop) and the base URL the CLI should use.
func (g *Gateway) Listen() (net.Listener, string, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, "", err
	}
	srv := &http.Server{Handler: g, ReadHeaderTimeout: 15 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	return ln, "http://" + ln.Addr().String() + strings.TrimRight(g.cfg.Upstream.Path, "/"), nil
}

var hopHeaders = []string{"Connection", "Proxy-Connection", "Keep-Alive", "Proxy-Authenticate", "Proxy-Authorization", "Te", "Trailer", "Transfer-Encoding", "Upgrade"}

func copyHeader(dst, src http.Header, skip ...string) {
	drop := map[string]bool{}
	for _, h := range append(hopHeaders, skip...) {
		drop[http.CanonicalHeaderKey(h)] = true
	}
	for _, c := range src.Values("Connection") {
		for _, f := range strings.Split(c, ",") {
			drop[http.CanonicalHeaderKey(strings.TrimSpace(f))] = true
		}
	}
	for k, vs := range src {
		if drop[http.CanonicalHeaderKey(k)] {
			continue
		}
		for _, v := range vs {
			dst.Add(k, v)
		}
	}
}

func (g *Gateway) finish(ev Event, start time.Time) {
	ev.Duration = time.Since(start)
	g.requests.Add(1)
	if len(ev.Blocked) > 0 {
		g.blocked.Add(1)
	}
	if ev.Err != "" {
		g.errs.Add(1)
	}
	g.mu.Lock()
	for k, v := range ev.Counts {
		g.entities[k] += v
	}
	g.mu.Unlock()
	if g.cfg.OnEvent != nil {
		g.cfg.OnEvent(ev)
	}
}

func fail(w http.ResponseWriter, path string, status int, kind, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	var body any
	if strings.Contains(path, "/messages") {
		body = map[string]any{"type": "error", "error": map[string]any{"type": kind, "message": msg}}
	} else {
		body = map[string]any{"error": map[string]any{"message": msg, "type": kind, "code": "blocked_by_policy"}}
	}
	_ = json.NewEncoder(w).Encode(body)
}

// ServeHTTP is the proxy.
func (g *Gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == HealthPath {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"ok":true}`)
		return
	}
	start := time.Now()
	ev := Event{Path: r.URL.Path}
	if g.cfg.Before != nil {
		g.cfg.Before()
	}
	defer func() {
		if rec := recover(); rec != nil {
			// Fail closed: whatever broke, nothing was forwarded after it.
			ev.Err = fmt.Sprint("panic: ", rec)
			ev.Status = 500
			fail(w, r.URL.Path, http.StatusInternalServerError, "gateway_error", "The AI gateway failed on this request and sent nothing to the model. Tell the human.")
			g.finish(ev, start)
		}
	}()

	var body []byte
	if r.Body != nil && r.Method != http.MethodGet && r.Method != http.MethodHead {
		var err error
		body, err = io.ReadAll(io.LimitReader(r.Body, g.cfg.MaxBody+1))
		if err != nil {
			ev.Err, ev.Status = "read: "+err.Error(), 400
			fail(w, r.URL.Path, 400, "invalid_request_error", "The AI gateway could not read the request.")
			g.finish(ev, start)
			return
		}
		if int64(len(body)) > g.cfg.MaxBody {
			ev.Err, ev.Status = "body too large", 413
			fail(w, r.URL.Path, 413, "request_too_large", "The AI gateway scans every request and this one is too large to scan.")
			g.finish(ev, start)
			return
		}
	}
	if len(bytes.TrimSpace(body)) > 0 {
		ct := strings.ToLower(r.Header.Get("Content-Type"))
		if !strings.Contains(ct, "json") && !looksJSON(body) {
			ev.Err, ev.Status = "non-json body", 415
			fail(w, r.URL.Path, 415, "invalid_request_error", "The AI gateway can only forward requests it can scan (JSON). This one was not sent.")
			g.finish(ev, start)
			return
		}
		out, res, err := g.cfg.Session.AnonymizeJSON(body)
		if err != nil {
			ev.Err, ev.Status = "unparsable json", 400
			fail(w, r.URL.Path, 400, "invalid_request_error", "The AI gateway could not parse the request body, so it was not sent.")
			g.finish(ev, start)
			return
		}
		ev.Counts, ev.Blocked = res.Counts, res.Blocked
		if len(res.Blocked) > 0 {
			ev.Status = 403
			fail(w, r.URL.Path, 403, "permission_error", "Blocked by the company AI policy: this request contains "+strings.Join(res.Blocked, ", ")+" that this zone never sends to the model. Nothing was sent. Remove it (or ask the human) and try again; do not retry with the value written differently.")
			g.finish(ev, start)
			return
		}
		body = out
	}

	up := *g.cfg.Upstream
	up.Path = r.URL.Path
	up.RawQuery = r.URL.RawQuery
	req, err := http.NewRequestWithContext(r.Context(), r.Method, up.String(), bytes.NewReader(body))
	if err != nil {
		ev.Err, ev.Status = err.Error(), 502
		fail(w, r.URL.Path, 502, "api_error", "The AI gateway could not build the upstream request.")
		g.finish(ev, start)
		return
	}
	copyHeader(req.Header, r.Header, "Host", "Content-Length", "Accept-Encoding")
	req.ContentLength = int64(len(body))
	resp, err := g.cfg.Client.Do(req)
	if err != nil {
		ev.Err, ev.Status = "upstream: "+errText(err), 502
		fail(w, r.URL.Path, 502, "api_error", "The AI gateway could not reach the model API ("+errText(err)+"). Nothing was sent anywhere else.")
		g.finish(ev, start)
		return
	}
	defer resp.Body.Close()
	ev.Status = resp.StatusCode
	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	hdr := w.Header()
	copyHeader(hdr, resp.Header, "Content-Length", "Content-Encoding")
	switch {
	case strings.Contains(ct, "text/event-stream"):
		ev.Streamed = true
		w.WriteHeader(resp.StatusCode)
		g.stream(w, resp.Body, &ev)
	case strings.Contains(ct, "json"):
		b, err := io.ReadAll(io.LimitReader(resp.Body, g.cfg.MaxBody))
		if err == nil {
			if out, e := g.cfg.Session.RestoreJSON(b); e == nil {
				b = out
			}
		}
		w.WriteHeader(resp.StatusCode)
		_, _ = w.Write(b)
	default:
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
	}
	g.finish(ev, start)
}

func (g *Gateway) stream(w http.ResponseWriter, body io.Reader, ev *Event) {
	fl, _ := w.(http.Flusher)
	rs := g.cfg.Session.NewStreamRestorer()
	write := func(es []anon.SSEEvent) {
		for _, e := range es {
			if err := e.Write(w); err != nil {
				return
			}
		}
		if fl != nil {
			fl.Flush()
		}
	}
	err := anon.ReadSSE(body, func(e anon.SSEEvent) error {
		write(rs.Process(e))
		return nil
	})
	write(rs.Flush())
	if err != nil && err != io.EOF {
		ev.Err = "stream: " + errText(err)
	}
}

func looksJSON(b []byte) bool {
	b = bytes.TrimSpace(b)
	return len(b) > 0 && (b[0] == '{' || b[0] == '[')
}

// errText is an error without anything that could carry a value (URLs with
// query strings are cut).
func errText(err error) string {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Op + ": " + ue.Err.Error()
	}
	return err.Error()
}
