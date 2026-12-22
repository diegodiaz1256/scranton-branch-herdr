package trigger

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

// testOffice: a hive with god and jim, its state (and secrets) in a temp
// SB_HOME: nothing of the user's is read or written.
func testOffice(t *testing.T) *hive.Hive {
	t.Helper()
	t.Setenv("SB_HOME", t.TempDir())
	t.Setenv("SB_HIVE", "")
	t.Setenv("SB_AGENT", "")
	h, err := hive.Open(filepath.Join(t.TempDir(), "hive"))
	if err != nil {
		t.Fatal(err)
	}
	_ = h.EnsureAgent(hive.Role{Name: "god", Kind: "claude", Orchestrator: true, Cwd: t.TempDir()})
	_ = h.EnsureAgent(hive.Role{Name: "jim", Kind: "claude", Cwd: t.TempDir()})
	_ = h.UpdateOffice(func(o *hive.Office) { o.Orchestrator = "god" })
	old := Route
	Route = func(*herdr.Client, *hive.Hive) {}
	t.Cleanup(func() { Route = old })
	return h
}

func pendingFrom(h *hive.Hive, agent, from string) []hive.Message {
	var out []hive.Message
	for _, m := range h.Pending(agent) {
		if m.From == from {
			out = append(out, m)
		}
	}
	return out
}

func post(t *testing.T, hd http.Handler, path string, body string, hdr map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	for k, v := range hdr {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	hd.ServeHTTP(w, r)
	return w
}

// Token, HMAC and GitHub signatures: a right one fires (a fenced request
// from "trigger" to the target), a wrong or missing one is refused with no
// detail and kept in the history; an off trigger is not found; GitHub's
// ping is answered and fires nothing.
func TestWebhookAuth(t *testing.T) {
	h := testOffice(t)
	now := time.Now()
	tok, err := Add(h, Trigger{ID: "deploy", Kind: KindWebhook, To: "jim", Template: "Deploy {{service}} at {{sha}}"}, now)
	if err != nil {
		t.Fatal(err)
	}
	hm, _ := Add(h, Trigger{ID: "ci", Kind: KindWebhook, Auth: AuthHMAC}, now)
	gh, _ := Add(h, Trigger{ID: "gh", Kind: KindWebhook, Auth: AuthGitHub, Make: MakeTask}, now)
	if len(tok.Token) != 64 || hm.Secret == "" || gh.Secret == "" || tok.To != "jim" || hm.To != "god" {
		t.Fatalf("defaults: %+v %+v", tok, hm)
	}
	hd := &Handler{H: h, Now: func() time.Time { return now }}
	body := `{"service":"api","sha":"abc123"}`

	if w := post(t, hd, "/hooks/deploy/"+tok.Token, body, nil); w.Code != 202 {
		t.Fatalf("good token: %d %s", w.Code, w.Body)
	}
	got := pendingFrom(h, "jim", hive.Trigger)
	if len(got) != 1 || !strings.Contains(got[0].Body, "Deploy api at abc123") || !strings.Contains(got[0].Body, "<<<EXTERNAL") || got[0].Act != "request" {
		t.Fatalf("message: %+v", got)
	}
	for _, p := range []string{"/hooks/deploy/" + strings.Repeat("0", 64), "/hooks/deploy", "/hooks/deploy/"} {
		if w := post(t, hd, p, body, nil); w.Code != 401 || strings.Contains(w.Body.String(), "token") {
			t.Fatalf("%s: %d %s", p, w.Code, w.Body)
		}
	}
	if w := post(t, hd, "/hooks/nope/x", body, nil); w.Code != 404 {
		t.Fatalf("unknown: %d", w.Code)
	}
	// HMAC.
	if w := post(t, hd, "/hooks/ci", body, map[string]string{"X-SB-Signature": "sha256=" + Sign(hm.Secret, []byte(body))}); w.Code != 202 {
		t.Fatalf("good hmac: %d %s", w.Code, w.Body)
	}
	if w := post(t, hd, "/hooks/ci", body, map[string]string{"X-SB-Signature": "sha256=" + Sign("wrong", []byte(body))}); w.Code != 401 {
		t.Fatalf("bad hmac: %d", w.Code)
	}
	if w := post(t, hd, "/hooks/ci", body+" ", map[string]string{"X-SB-Signature": "sha256=" + Sign(hm.Secret, []byte(body))}); w.Code != 401 {
		t.Fatalf("tampered body: %d", w.Code)
	}
	// GitHub.
	issue := `{"action":"opened","issue":{"title":"Crash on save","number":7}}`
	sig := map[string]string{"X-Hub-Signature-256": "sha256=" + Sign(gh.Secret, []byte(issue)), "X-GitHub-Event": "issues"}
	if w := post(t, hd, "/hooks/gh", issue, sig); w.Code != 202 {
		t.Fatalf("good github: %d %s", w.Code, w.Body)
	}
	tasks, _ := h.Tasks()
	if len(tasks) != 1 || !strings.Contains(tasks[0].Title, "issues opened · Crash on save") || tasks[0].Assignee != "" {
		t.Fatalf("card: %+v", tasks)
	}
	if n := len(pendingFrom(h, "god", hive.Trigger)); n != 2 { // the ci message and the card's notice
		t.Fatalf("god got %d", n)
	}
	if w := post(t, hd, "/hooks/gh", issue, map[string]string{"X-Hub-Signature-256": "sha256=deadbeef", "X-GitHub-Event": "issues"}); w.Code != 401 {
		t.Fatalf("bad github: %d", w.Code)
	}
	ping := `{"zen":"hi"}`
	if w := post(t, hd, "/hooks/gh", ping, map[string]string{"X-Hub-Signature-256": "sha256=" + Sign(gh.Secret, []byte(ping)), "X-GitHub-Event": "ping"}); w.Code != 200 || !strings.Contains(w.Body.String(), "pong") {
		t.Fatalf("ping: %d %s", w.Code, w.Body)
	}
	// Off: not found.
	_ = Enable(h, "deploy", false)
	if w := post(t, hd, "/hooks/deploy/"+tok.Token, body, nil); w.Code != 404 {
		t.Fatalf("off: %d", w.Code)
	}
	// GET is refused; a body over the cap too.
	r := httptest.NewRequest(http.MethodGet, "/hooks/ci", nil)
	w := httptest.NewRecorder()
	hd.ServeHTTP(w, r)
	if w.Code != 405 {
		t.Fatalf("GET: %d", w.Code)
	}
	if w := post(t, hd, "/hooks/ci", strings.Repeat("x", MaxBody+1), nil); w.Code != 413 {
		t.Fatalf("big: %d", w.Code)
	}
	// History: newest first, fires and refusals; the trigger's counters.
	hist := History(h, "", 0)
	var ok, refused int
	for _, e := range hist {
		if e.OK {
			ok++
		} else if strings.HasPrefix(e.Result, "refused") {
			refused++
		}
	}
	if ok != 3 || refused != 6 {
		t.Fatalf("history ok %d refused %d: %+v", ok, refused, hist)
	}
	if g, _ := Get(h, "deploy"); g.Fires != 1 || g.LastResult == "" {
		t.Fatalf("counters: %+v", g)
	}
	// Triggers live in the secrets folder, 0600, not in the hive.
	if st, err := os.Stat(filePath(h)); err != nil || st.Mode().Perm() != 0o600 || strings.HasPrefix(filePath(h), h.Root) {
		t.Fatalf("triggers file: %v %v", st, err)
	}
}

// A trigger fires at most RateMax times a minute.
func TestWebhookRateLimit(t *testing.T) {
	h := testOffice(t)
	now := time.Now()
	tr, _ := Add(h, Trigger{ID: "spam", Kind: KindWebhook}, now)
	hd := &Handler{H: h, Now: func() time.Time { return now }}
	for i := 0; i < RateMax; i++ {
		if w := post(t, hd, "/hooks/spam/"+tr.Token, "{}", nil); w.Code != 202 {
			t.Fatalf("%d: %d", i, w.Code)
		}
	}
	if w := post(t, hd, "/hooks/spam/"+tr.Token, "{}", nil); w.Code != 429 {
		t.Fatalf("over: %d", w.Code)
	}
	now = now.Add(time.Minute)
	if w := post(t, hd, "/hooks/spam/"+tr.Token, "{}", nil); w.Code != 202 {
		t.Fatalf("after a minute: %d", w.Code)
	}
}

func TestRenderAndCheck(t *testing.T) {
	f := map[string]any{"issue": map[string]any{"user": map[string]any{"login": "pam"}, "n": float64(12)}, "list": []any{"a", "b"}}
	if got := Render("{{issue.user.login}} #{{ issue.n }} {{list.1}} [{{missing}}]", f); got != "pam #12 b []" {
		t.Fatalf("render: %q", got)
	}
	h := testOffice(t)
	now := time.Now()
	for _, bad := range []Trigger{
		{Kind: "ftp"}, {Kind: KindGitHub, Label: "x"}, {Kind: KindGitHub, Repo: "a/b"}, {Kind: KindLinear},
		{Kind: KindWebhook, To: "nobody"}, {Kind: KindWebhook, Make: "email"}, {Kind: KindSlack, Make: MakeTask}, {Kind: KindWebhook, ID: "Bad ID"},
	} {
		if _, err := Add(h, bad, now); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
	if tr, err := Add(h, Trigger{Kind: KindSlack, To: "temp:jim"}, now); err != nil || tr.Make != MakeTemp || tr.AppSecret != DefaultSlackApp {
		t.Fatalf("slack temp: %+v %v", tr, err)
	}
	if _, err := Add(h, Trigger{ID: "dup", Kind: KindWebhook}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := Add(h, Trigger{ID: "dup", Kind: KindWebhook}, now); err == nil {
		t.Fatal("duplicate id")
	}
	// A paused office fires nothing, and says so.
	_, _ = h.SetOfficePaused(true)
	tr, _ := Get(h, "dup")
	if _, err := FireAndRecord(nil, h, tr, Event{}, now); err == nil || !strings.Contains(History(h, "dup", 1)[0].Result, "paused") {
		t.Fatalf("paused fired: %v", err)
	}
}

// fakeGH writes a gh that answers `issue list` from a file and records
// every `issue comment`.
func fakeGH(t *testing.T, issues string) (log string) {
	t.Helper()
	bin := t.TempDir()
	log = filepath.Join(bin, "calls")
	list := filepath.Join(bin, "issues.json")
	_ = os.WriteFile(list, []byte(issues), 0o644)
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> " + log + "\n" +
		"if [ \"$1 $2\" = 'issue list' ]; then cat " + list + "; exit 0; fi\n" +
		"if [ \"$1 $2\" = 'issue comment' ]; then echo \"GH_TOKEN=$GH_TOKEN\" >> " + log + "; exit 0; fi\n" +
		"echo unknown >&2; exit 1\n"
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return log
}

// GitHub: each open labelled issue becomes a card once; when the card
// moves, a status comment goes back through gh (with GH_TOKEN from the
// vault when the trigger names one).
func TestGitHubPollAndStatusComment(t *testing.T) {
	h := testOffice(t)
	log := fakeGH(t, `[{"number":12,"title":"Login broken","body":"steps…","url":"https://github.com/acme/app/issues/12","author":{"login":"pam"}},{"number":13,"title":"Typo","body":"","url":"u","author":{"login":"jim"}}]`)
	if err := office.SetSecret(h, "GH_TEST_TOKEN", "ghp_fake", nil, ""); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	tr, err := Add(h, Trigger{ID: "issues", Kind: KindGitHub, Repo: "acme/app", Label: "agent", To: "jim", KeySecret: "GH_TEST_TOKEN"}, now)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := PollGitHub(nil, h, tr, now); err != nil || n != 2 {
		t.Fatalf("poll: %d %v", n, err)
	}
	if n, _ := PollGitHub(nil, h, tr, now.Add(time.Minute)); n != 0 {
		t.Fatalf("fired twice: %d", n)
	}
	tasks, _ := h.Tasks()
	if len(tasks) != 2 || tasks[0].Assignee != "jim" || !strings.Contains(tasks[0].Title, "acme/app#12: Login broken") {
		t.Fatalf("cards: %+v", tasks)
	}
	calls, _ := os.ReadFile(log)
	if !strings.Contains(string(calls), "issue list --repo acme/app --label agent --state open") {
		t.Fatalf("calls: %s", calls)
	}
	Sweep(h, now, nil) // nothing moved
	if strings.Contains(readFile(log), "issue comment") {
		t.Fatal("comment before a change")
	}
	if _, _, err := h.PatchTask(tasks[0].ID, map[string]any{"status": "doing"}); err != nil {
		t.Fatal(err)
	}
	Sweep(h, now, nil)
	Sweep(h, now, nil) // once
	c := readFile(log)
	if strings.Count(c, "issue comment 12 --repo acme/app --body Scranton Branch: task "+tasks[0].ID+" is now doing (jim).") != 1 || !strings.Contains(c, "GH_TOKEN=ghp_fake") {
		t.Fatalf("comment: %s", c)
	}
	// gh failing is in the history, not a crash.
	GH = "gh-missing-for-test"
	t.Cleanup(func() { GH = "gh" })
	if _, err := PollGitHub(nil, h, tr, now); err == nil {
		t.Fatal("no error without gh")
	}
}

func readFile(p string) string { b, _ := os.ReadFile(p); return string(b) }

// Linear: the issues query with the key from the vault, a card per issue,
// and a comment when the card moves.
func TestLinearPollAndComment(t *testing.T) {
	h := testOffice(t)
	var mu sync.Mutex
	var comments []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "lin_fake" {
			w.WriteHeader(401)
			_, _ = w.Write([]byte(`{"errors":[{"message":"auth"}]}`))
			return
		}
		var q struct {
			Query     string         `json:"query"`
			Variables map[string]any `json:"variables"`
		}
		_ = json.NewDecoder(r.Body).Decode(&q)
		if strings.Contains(q.Query, "commentCreate") {
			mu.Lock()
			comments = append(comments, q.Variables["id"].(string)+": "+q.Variables["body"].(string))
			mu.Unlock()
			_, _ = w.Write([]byte(`{"data":{"commentCreate":{"success":true}}}`))
			return
		}
		if q.Variables["label"] != "agent" || q.Variables["team"] != "ENG" {
			t.Errorf("vars %v", q.Variables)
		}
		_, _ = w.Write([]byte(`{"data":{"issues":{"nodes":[{"id":"uuid-1","identifier":"ENG-4","title":"Slow search","description":"p95 2s","url":"https://linear.app/x/ENG-4"}]}}}`))
	}))
	defer srv.Close()
	old := LinearURL
	LinearURL = srv.URL
	t.Cleanup(func() { LinearURL = old })
	_ = office.SetSecret(h, DefaultLinearKey, "lin_fake", nil, "")
	now := time.Now()
	tr, err := Add(h, Trigger{ID: "lin", Kind: KindLinear, Label: "agent", Team: "ENG"}, now)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := PollLinear(nil, h, tr, now); err != nil || n != 1 {
		t.Fatalf("poll %d %v", n, err)
	}
	tasks, _ := h.Tasks()
	if len(tasks) != 1 || !strings.Contains(tasks[0].Title, "ENG-4: Slow search") || tasks[0].Assignee != "" {
		t.Fatalf("cards %+v", tasks)
	}
	_, _, _ = h.PatchTask(tasks[0].ID, map[string]any{"status": "done", "assignee": "jim"})
	Sweep(h, now, nil)
	if len(comments) != 1 || !strings.HasPrefix(comments[0], "uuid-1: Scranton Branch: task "+tasks[0].ID+" is now done (jim)") {
		t.Fatalf("comments %v", comments)
	}
	// A wrong key: an error, no fire.
	_ = office.SetSecret(h, DefaultLinearKey, "nope", nil, "")
	if _, err := PollLinear(nil, h, tr, now); err == nil {
		t.Fatal("bad key accepted")
	}
}

// fakeSlack records posts; its connection hands out envelopes and records
// what is written back (the acks).
type fakeSlack struct {
	mu    sync.Mutex
	posts []string
	conn  *fakeConn
}

func (f *fakeSlack) Connect(ctx context.Context) (SlackConn, error) {
	if f.conn == nil {
		return nil, errors.New("no socket")
	}
	c := f.conn
	f.conn = nil
	return c, nil
}

func (f *fakeSlack) Post(ch, thread, text string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.posts = append(f.posts, ch+"/"+thread+": "+text)
	return nil
}

func (f *fakeSlack) all() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.posts...)
}

type fakeConn struct {
	mu     sync.Mutex
	in     [][]byte
	wrote  []string
	closed bool
}

func (c *fakeConn) Read() ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.in) == 0 {
		return nil, io.EOF
	}
	b := c.in[0]
	c.in = c.in[1:]
	return b, nil
}
func (c *fakeConn) Write(b []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.wrote = append(c.wrote, string(b))
	return nil
}
func (c *fakeConn) Close() error { c.mu.Lock(); c.closed = true; c.mu.Unlock(); return nil }

func mention(env, text, ts string) []byte {
	b, _ := json.Marshal(map[string]any{"type": "events_api", "envelope_id": env, "payload": map[string]any{"event": map[string]any{"type": "app_mention", "channel": "C1", "user": "U9", "text": text, "ts": ts}}})
	return b
}

// Slack: a mention is acked, becomes a request to the agent it names, and
// the bot says so in the thread; the agent's reply goes to the thread once.
// The bot's own posts and other events are acked and ignored.
func TestSlackMentionToAgentAndReplyBack(t *testing.T) {
	h := testOffice(t)
	now := time.Now()
	tr, err := Add(h, Trigger{ID: "slack", Kind: KindSlack}, now)
	if err != nil {
		t.Fatal(err)
	}
	bot, _ := json.Marshal(map[string]any{"type": "events_api", "envelope_id": "e2", "payload": map[string]any{"event": map[string]any{"type": "message", "channel_type": "im", "bot_id": "B1", "text": "hi", "ts": "2"}}})
	conn := &fakeConn{in: [][]byte{[]byte(`{"type":"hello"}`), mention("e1", "<@UBOT> jim: please check the build", "1700.1"), bot, []byte(`{"type":"disconnect"}`)}}
	api := &fakeSlack{conn: conn}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { RunSlack(ctx, nil, h, tr, api, time.Now); close(done) }()
	deadline := time.Now().Add(5 * time.Second)
	for len(api.all()) == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done
	conn.mu.Lock()
	wrote := strings.Join(conn.wrote, ",")
	conn.mu.Unlock()
	if !strings.Contains(wrote, `"envelope_id":"e1"`) || !strings.Contains(wrote, `"envelope_id":"e2"`) {
		t.Fatalf("acks: %s", wrote)
	}
	got := pendingFrom(h, "jim", hive.Trigger)
	if len(got) != 1 || !strings.Contains(got[0].Body, "please check the build") || strings.Contains(got[0].Body, "jim:") {
		t.Fatalf("jim got %+v", got)
	}
	if p := api.all(); len(p) != 1 || !strings.HasPrefix(p[0], "C1/1700.1: Sent to jim") {
		t.Fatalf("posts %v", p)
	}
	// jim answers; the router files it in .sent.
	if _, err := h.WriteOutbox("jim", map[string]any{"act": "done", "subject": "done: build", "body": "Build is green.", "in_reply_to": got[0].ID, "conversation": got[0].Conversation}); err != nil {
		t.Fatal(err)
	}
	h.Route(nil)
	slack := func(Trigger) (SlackAPI, error) { return api, nil }
	Sweep(h, now, slack)
	Sweep(h, now, slack)
	p := api.all()
	if len(p) != 2 || !strings.HasPrefix(p[1], "C1/1700.1: jim (done): done: build") || !strings.Contains(p[1], "Build is green.") {
		t.Fatalf("reply posts %v", p)
	}
	// The answer to a trigger reaches god too (like a scheduled run's).
	var godGot bool
	for _, m := range h.Pending("god") {
		godGot = godGot || m.From == "jim" && strings.Contains(m.Body, "green")
	}
	if !godGot {
		t.Fatal("god did not get jim's answer")
	}
	// A message that names nobody goes to the trigger's target (god); a
	// channel filter keeps others out.
	ev, _, ok := SlackEvent(h, tr, mention("e3", "<@UBOT> what is up?", "5"))
	if !ok || ev.To != "" || ev.Thread != "5" {
		t.Fatalf("plain: %+v %v", ev, ok)
	}
	tr.Channels = []string{"C2"}
	if _, _, ok := SlackEvent(h, tr, mention("e4", "hi", "6")); ok {
		t.Fatal("other channel accepted")
	}
}

// The WebSocket client against a test server: handshake, a masked text
// frame out, a ping answered, a text frame in, close.
func TestWebSocketClient(t *testing.T) {
	got := make(chan string, 2)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hj, _ := w.(http.Hijacker)
		conn, rw, err := hj.Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: " + AcceptKey(r.Header.Get("Sec-WebSocket-Key")) + "\r\n\r\n")
		// A ping, then a text message.
		_, _ = rw.Write([]byte{0x89, 0x02, 'h', 'i'})
		msg := []byte(`{"type":"hello"}`)
		_, _ = rw.Write(append([]byte{0x81, byte(len(msg))}, msg...))
		_ = rw.Flush()
		for i := 0; i < 2; i++ {
			op, p := readClientFrame(t, rw.Reader)
			got <- fmt.Sprintf("%d:%s", op, p)
		}
	}))
	defer srv.Close()
	c, err := DialWS("ws"+strings.TrimPrefix(srv.URL, "http")+"/link?x=1", 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	m, err := c.Read()
	if err != nil || string(m) != `{"type":"hello"}` {
		t.Fatalf("read %q %v", m, err)
	}
	if err := c.Write([]byte(`{"envelope_id":"x"}`)); err != nil {
		t.Fatal(err)
	}
	if a, b := <-got, <-got; a != "10:hi" || b != `1:{"envelope_id":"x"}` {
		t.Fatalf("server got %q %q", a, b)
	}
	c.Close()
}

func readClientFrame(t *testing.T, r *bufio.Reader) (byte, []byte) {
	h := make([]byte, 2)
	if _, err := io.ReadFull(r, h); err != nil {
		t.Error(err)
		return 0, nil
	}
	if h[1]&0x80 == 0 {
		t.Error("client frame not masked")
	}
	n := int(h[1] & 0x7f)
	if n == 126 {
		b := make([]byte, 2)
		_, _ = io.ReadFull(r, b)
		n = int(binary.BigEndian.Uint16(b))
	}
	mask := make([]byte, 4)
	_, _ = io.ReadFull(r, mask)
	p := make([]byte, n)
	_, _ = io.ReadFull(r, p)
	for i := range p {
		p[i] ^= mask[i%4]
	}
	return h[0] & 0x0f, p
}

// The listener: it serves the webhooks on loopback while the office is
// open and a trigger is on, and ends when the office closes.
func TestServerServesThenStops(t *testing.T) {
	h := testOffice(t)
	now := time.Now()
	tr, _ := Add(h, Trigger{ID: "hook", Kind: KindWebhook, To: "jim"}, now)
	_ = SetListen(h, "127.0.0.1:0")
	var open sync.Mutex
	active := true
	ready := make(chan string, 1)
	s := &Server{H: h, Tick: 20 * time.Millisecond, Reexec: func(*os.File) {},
		Active: func() bool { open.Lock(); defer open.Unlock(); return active },
		Ready:  func(a string) { ready <- a }}
	done := make(chan error, 1)
	go func() { done <- s.Run(context.Background()) }()
	var addr string
	select {
	case addr = <-ready:
	case <-time.After(5 * time.Second):
		t.Fatal("not listening")
	}
	if !Running(h) {
		t.Fatal("lock not held")
	}
	resp, err := http.Post("http://"+addr+"/hooks/hook/"+tr.Token, "application/json", strings.NewReader(`{"a":1}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 202 || len(pendingFrom(h, "jim", hive.Trigger)) != 1 {
		t.Fatalf("served %d", resp.StatusCode)
	}
	open.Lock()
	active = false
	open.Unlock()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("did not stop when the office closed")
	}
	if _, err := net.DialTimeout("tcp", addr, 200*time.Millisecond); err == nil {
		t.Fatal("still listening")
	}
	if Running(h) {
		t.Fatal("lock kept")
	}
}

// fakeGLab writes a glab that answers `api … projects/…/issues?…` from a
// file and records every call, with its GITLAB_HOST and GITLAB_TOKEN.
func fakeGLab(t *testing.T, issues string) (log string) {
	t.Helper()
	bin := t.TempDir()
	log = filepath.Join(bin, "calls")
	list := filepath.Join(bin, "issues.json")
	_ = os.WriteFile(list, []byte(issues), 0o644)
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> " + log + "\n" +
		"echo \"GITLAB_HOST=$GITLAB_HOST GITLAB_TOKEN=$GITLAB_TOKEN NO_PROMPT=$GLAB_NO_PROMPT PWD=$PWD\" >> " + log + "\n" +
		"[ \"$1\" = api ] || { echo unknown >&2; exit 1; }\n" +
		"case \"$*\" in *missing*) echo 'glab: 404 Not Found' >&2; exit 1;; *--method\\ POST*) echo '{\"id\":1}'; exit 0;; *issues\\?*) cat " + list + "; exit 0;; esac\n" +
		"echo 'glab: 404 Not Found' >&2; exit 1\n"
	if err := os.WriteFile(filepath.Join(bin, "glab"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return log
}

// GitLab: each open labelled issue becomes a card once (through glab api,
// on the trigger's host, the project path escaped); when the card moves, a
// note goes back; a vault token is GITLAB_TOKEN.
func TestGitLabPollAndStatusComment(t *testing.T) {
	h := testOffice(t)
	log := fakeGLab(t, `[{"iid":12,"title":"Login broken","description":"steps…","web_url":"https://gl.example.com/acme/web/app/-/issues/12","author":{"username":"pam"}},{"iid":13,"title":"Typo","description":"","web_url":"u","author":{"username":"jim"}}]`)
	if err := office.SetSecret(h, "GL_TEST_TOKEN", "glpat-fake", nil, ""); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	tr, err := Add(h, Trigger{ID: "gl", Kind: KindGitLab, Repo: "acme/web/app", Host: "https://GL.example.com/", Label: "agent ready", To: "jim", KeySecret: "GL_TEST_TOKEN"}, now)
	if err != nil {
		t.Fatal(err)
	}
	if tr.Host != "gl.example.com" || tr.Make != MakeTask {
		t.Fatalf("defaults: %+v", tr)
	}
	if n, err := PollGitLab(nil, h, tr, now); err != nil || n != 2 {
		t.Fatalf("poll: %d %v", n, err)
	}
	if n, _ := PollGitLab(nil, h, tr, now.Add(time.Minute)); n != 0 {
		t.Fatalf("fired twice: %d", n)
	}
	tasks, _ := h.Tasks()
	if len(tasks) != 2 || tasks[0].Assignee != "jim" || !strings.Contains(tasks[0].Title, "acme/web/app#12: Login broken") {
		t.Fatalf("cards: %+v", tasks)
	}
	calls := readFile(log)
	if !strings.Contains(calls, "api --hostname gl.example.com projects/acme%2Fweb%2Fapp/issues?") || !strings.Contains(calls, "labels=agent+ready") || !strings.Contains(calls, "state=opened") ||
		!strings.Contains(calls, "GITLAB_HOST=gl.example.com GITLAB_TOKEN=glpat-fake NO_PROMPT=1") || strings.Contains(calls, "PWD="+mustWd(t)+" ") {
		t.Fatalf("calls: %s", calls)
	}
	Sweep(h, now, nil)
	if strings.Contains(readFile(log), "POST") {
		t.Fatal("comment before a change")
	}
	if _, _, err := h.PatchTask(tasks[0].ID, map[string]any{"status": "doing"}); err != nil {
		t.Fatal(err)
	}
	Sweep(h, now, nil)
	Sweep(h, now, nil) // once
	c := readFile(log)
	if strings.Count(c, "api --hostname gl.example.com --method POST projects/acme%2Fweb%2Fapp/issues/12/notes --raw-field body=Scranton Branch: task "+tasks[0].ID+" is now doing (jim).") != 1 {
		t.Fatalf("comment: %s", c)
	}
	// Without a vault secret, glab's own login: no GITLAB_TOKEN set by sb.
	t.Setenv("GITLAB_TOKEN", "")
	tr2, err := Add(h, Trigger{ID: "gl2", Kind: KindGitLab, Repo: "acme/app", Label: "x"}, now)
	if err != nil || tr2.Host != DefaultGitLabHost {
		t.Fatalf("default host: %+v %v", tr2, err)
	}
	_ = os.Truncate(log, 0)
	if _, err := PollGitLab(nil, h, tr2, now); err != nil {
		t.Fatal(err)
	}
	if c := readFile(log); !strings.Contains(c, "GITLAB_HOST=gitlab.com GITLAB_TOKEN= ") {
		t.Fatalf("own login: %s", c)
	}
	// glab failing is an error with its stderr, not a crash.
	if err := CommentGitLab(h, tr2, "gitlab:acme/missing#1", "hi"); err == nil || !strings.Contains(err.Error(), "404") {
		t.Fatalf("glab error: %v", err)
	}
	GLab = "glab-missing-for-test"
	t.Cleanup(func() { GLab = "glab" })
	if _, err := PollGitLab(nil, h, tr, now); err == nil || !strings.Contains(err.Error(), "glab is not installed") {
		t.Fatalf("no glab: %v", err)
	}
}

func mustWd(t *testing.T) string {
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	return wd
}

// GitLab triggers: repo paths with subgroups, hosts from URLs, bad ones refused.
func TestGitLabCheck(t *testing.T) {
	h := testOffice(t)
	now := time.Now()
	for _, bad := range []Trigger{
		{Kind: KindGitLab, Repo: "app", Label: "x"},
		{Kind: KindGitLab, Repo: "a/../b", Label: "x"},
		{Kind: KindGitLab, Repo: "a/b c", Label: "x"},
		{Kind: KindGitLab, Repo: "a/b"},
		{Kind: KindGitLab, Repo: "a/b", Label: "x", Host: "evil host"},
		{Kind: KindGitLab, Repo: "a/b", Label: "x", Host: "-x.com"},
		{Kind: KindWebhook, Auth: "gitlabx"},
	} {
		if _, err := Add(h, bad, now); err == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
	for in, want := range map[string]string{"": "gitlab.com", "gitlab.example.com": "gitlab.example.com", "https://Git.Corp.io:8443/x/y": "git.corp.io:8443"} {
		if got, err := GitLabHost(in); err != nil || got != want {
			t.Fatalf("%q: %q %v", in, got, err)
		}
	}
	if got := Render(DefaultTemplate(KindGitLab), map[string]any{"repo": "g/r", "iid": 3, "title": "T", "web_url": "U", "author": map[string]any{"username": "pam"}, "description": "D"}); got != "GitLab issue g/r#3: T\nU\nBy pam\n\nD" {
		t.Fatalf("template: %q", got)
	}
}

// A GitLab webhook: X-Gitlab-Token must match the secret; the event and
// object_attributes make the title.
func TestWebhookGitLab(t *testing.T) {
	h := testOffice(t)
	now := time.Now()
	gl, err := Add(h, Trigger{ID: "glhook", Kind: KindWebhook, Auth: AuthGitLab, Make: MakeTask}, now)
	if err != nil || gl.Secret == "" {
		t.Fatalf("add: %+v %v", gl, err)
	}
	hd := &Handler{H: h, Now: func() time.Time { return now }}
	body := `{"object_kind":"issue","object_attributes":{"title":"Crash on save","action":"open","iid":7}}`
	for _, hdr := range []map[string]string{nil, {"X-Gitlab-Token": "wrong"}, {"X-Hub-Signature-256": "sha256=" + Sign(gl.Secret, []byte(body))}} {
		if w := post(t, hd, "/hooks/glhook", body, hdr); w.Code != 401 {
			t.Fatalf("%v: %d", hdr, w.Code)
		}
	}
	if w := post(t, hd, "/hooks/glhook", body, map[string]string{"X-Gitlab-Token": gl.Secret, "X-Gitlab-Event": "Issue Hook"}); w.Code != 202 {
		t.Fatalf("good: %d %s", w.Code, w.Body)
	}
	tasks, _ := h.Tasks()
	if len(tasks) != 1 || !strings.Contains(tasks[0].Title, "Issue Hook open · Crash on save") {
		t.Fatalf("card: %+v", tasks)
	}
}

// A Bitbucket Data Center webhook: signed in X-Hub-Signature; its own ping
// fires nothing; the event and the pull request make the title.
func TestWebhookBitbucket(t *testing.T) {
	h := testOffice(t)
	now := time.Now()
	bb, err := Add(h, Trigger{ID: "bbhook", Kind: KindWebhook, Auth: AuthBitbucket, Make: MakeTask}, now)
	if err != nil || bb.Secret == "" {
		t.Fatalf("add: %+v %v", bb, err)
	}
	hd := &Handler{H: h, Now: func() time.Time { return now }}
	body := `{"eventKey":"pr:opened","pullRequest":{"id":7,"title":"Fix the crash"}}`
	sig := "sha256=" + Sign(bb.Secret, []byte(body))
	for _, hdr := range []map[string]string{nil, {"X-Hub-Signature": "sha256=00"}, {"X-Hub-Signature-256": sig}} {
		if w := post(t, hd, "/hooks/bbhook", body, hdr); w.Code != 401 {
			t.Fatalf("%v: %d", hdr, w.Code)
		}
	}
	if w := post(t, hd, "/hooks/bbhook", body, map[string]string{"X-Hub-Signature": sig, "X-Event-Key": "diagnostics:ping"}); w.Code != 200 {
		t.Fatalf("ping: %d", w.Code)
	}
	if w := post(t, hd, "/hooks/bbhook", body, map[string]string{"X-Hub-Signature": sig, "X-Event-Key": "pr:opened"}); w.Code != 202 {
		t.Fatalf("good: %d %s", w.Code, w.Body)
	}
	tasks, _ := h.Tasks()
	if len(tasks) != 1 || !strings.Contains(tasks[0].Title, "pr:opened · Fix the crash") {
		t.Fatalf("cards: %+v", tasks)
	}
}
