package trigger

// The webhook listener: POST /hooks/<id>/<token> (auth token) or
// POST /hooks/<id> with X-SB-Signature: sha256=<hex> (auth hmac) or
// GitHub's X-Hub-Signature-256 (auth github), both an HMAC-SHA256 of the
// raw body with the trigger's secret. Every comparison is constant-time.
// An unknown trigger, a wrong token and a bad signature all answer 404 or
// 401 with no detail; a disabled one 404. Bodies are capped at 1 MiB; a
// trigger fires at most RateMax times a minute. The listener binds to
// 127.0.0.1 unless the human set another address (a tunnel is how the
// outside reaches it: README).

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
)

// MaxBody is the largest payload read.
const MaxBody = 1 << 20

// RateMax fires per trigger per minute.
const RateMax = 20

// Sign is the hex HMAC-SHA256 of body with secret ("sha256=" + it is the header).
func Sign(secret string, body []byte) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write(body)
	return hex.EncodeToString(m.Sum(nil))
}

// VerifySignature checks a "sha256=<hex>" header against body.
func VerifySignature(secret, header string, body []byte) bool {
	got, ok := strings.CutPrefix(strings.TrimSpace(header), "sha256=")
	if !ok || secret == "" {
		return false
	}
	sig, err := hex.DecodeString(got)
	if err != nil {
		return false
	}
	want, _ := hex.DecodeString(Sign(secret, body))
	return hmac.Equal(sig, want)
}

// Handler serves the webhooks of one office.
type Handler struct {
	H   *hive.Hive
	C   *herdr.Client
	Now func() time.Time

	mu   sync.Mutex
	hits map[string][]time.Time
}

func (s *Handler) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Handler) limited(id string, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.hits == nil {
		s.hits = map[string][]time.Time{}
	}
	l := s.hits[id][:0]
	for _, t := range s.hits[id] {
		if now.Sub(t) < time.Minute {
			l = append(l, t)
		}
	}
	if len(l) >= RateMax {
		s.hits[id] = l
		return true
	}
	s.hits[id] = append(l, now)
	return false
}

func reply(w http.ResponseWriter, code int, v map[string]any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rest, ok := strings.CutPrefix(r.URL.Path, "/hooks/")
	if !ok {
		if r.URL.Path == "/healthz" {
			reply(w, 200, map[string]any{"ok": true})
			return
		}
		reply(w, 404, map[string]any{"error": "not found"})
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		reply(w, 405, map[string]any{"error": "POST only"})
		return
	}
	id, token, _ := strings.Cut(rest, "/")
	t, err := Get(s.H, id)
	if err != nil || t.Kind != KindWebhook || !t.Enabled {
		reply(w, 404, map[string]any{"error": "not found"})
		return
	}
	now := s.now()
	src := "webhook " + r.RemoteAddr
	body, err := io.ReadAll(io.LimitReader(r.Body, MaxBody+1))
	if err != nil || len(body) > MaxBody {
		reply(w, 413, map[string]any{"error": "payload too large"})
		return
	}
	refuse := func(why string) {
		Record(s.H, Entry{At: now, ID: t.ID, Kind: t.Kind, Source: src, Result: "refused: " + why})
		reply(w, 401, map[string]any{"error": "unauthorized"})
	}
	switch t.Auth {
	case AuthToken:
		if token == "" || subtle.ConstantTimeCompare([]byte(token), []byte(t.Token)) != 1 {
			refuse("wrong token")
			return
		}
	case AuthHMAC:
		if !VerifySignature(t.Secret, r.Header.Get("X-SB-Signature"), body) {
			refuse("bad X-SB-Signature")
			return
		}
	case AuthGitHub:
		if !VerifySignature(t.Secret, r.Header.Get("X-Hub-Signature-256"), body) {
			refuse("bad X-Hub-Signature-256")
			return
		}
	case AuthGitLab:
		// GitLab sends the secret token itself, not a signature.
		if got := r.Header.Get("X-Gitlab-Token"); got == "" || subtle.ConstantTimeCompare([]byte(got), []byte(t.Secret)) != 1 {
			refuse("wrong X-Gitlab-Token")
			return
		}
	case AuthBitbucket:
		if !VerifySignature(t.Secret, r.Header.Get("X-Hub-Signature"), body) {
			refuse("bad X-Hub-Signature")
			return
		}
	default:
		refuse("no authentication set")
		return
	}
	event := r.Header.Get("X-GitHub-Event")
	if t.Auth == AuthGitLab {
		event = r.Header.Get("X-Gitlab-Event") // "Issue Hook", "Merge Request Hook", …
	}
	if t.Auth == AuthBitbucket {
		event = r.Header.Get("X-Event-Key") // "pr:opened", "repo:refs_changed", …
	}
	if event == "ping" || event == "diagnostics:ping" {
		reply(w, 200, map[string]any{"ok": true, "result": "pong"})
		return
	}
	if s.limited(t.ID, now) {
		Record(s.H, Entry{At: now, ID: t.ID, Kind: t.Kind, Source: src, Result: "refused: over the rate limit"})
		reply(w, 429, map[string]any{"error": "too many requests"})
		return
	}
	fields := map[string]any{}
	if json.Unmarshal(body, &fields) != nil {
		fields = map[string]any{"text": string(body)}
	}
	fields["_event"] = event
	title := "Webhook " + t.ID
	if event != "" {
		title += ": " + event
		if a, ok := Lookup(fields, "action"); ok {
			title += " " + toText(a)
		} else if a, ok := Lookup(fields, "object_attributes.action"); ok {
			title += " " + toText(a)
		}
	}
	for _, k := range []string{"issue.title", "pull_request.title", "pullRequest.title", "object_attributes.title", "title", "subject"} {
		if v, ok := Lookup(fields, k); ok && toText(v) != "" {
			title += " · " + toText(v)
			break
		}
	}
	res, err := FireAndRecord(s.C, s.H, t, Event{Title: title, Fields: fields, Source: src}, now)
	if err != nil {
		reply(w, 503, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	reply(w, 202, map[string]any{"ok": true, "result": res.Text})
}

// URL is how the trigger is called on the listener at addr.
func (t Trigger) URL(addr string) string {
	u := "http://" + addr + "/hooks/" + t.ID
	if t.Auth == AuthToken {
		u += "/" + t.Token
	}
	return u
}
