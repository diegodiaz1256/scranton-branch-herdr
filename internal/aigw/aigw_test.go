package aigw

import (
	"bufio"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"scranton-branch-herdr/internal/anon"
)

type fake struct {
	mu     sync.Mutex
	bodies []string
	hdrs   []http.Header
	h      http.HandlerFunc
	srv    *httptest.Server
}

func newFake(t *testing.T, h http.HandlerFunc) *fake {
	f := &fake{h: h}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.bodies = append(f.bodies, string(b))
		f.hdrs = append(f.hdrs, r.Header.Clone())
		f.mu.Unlock()
		r.Body = io.NopCloser(strings.NewReader(string(b)))
		f.h(w, r)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fake) all() string { f.mu.Lock(); defer f.mu.Unlock(); return strings.Join(f.bodies, "\n") }

func gw(t *testing.T, up string, r anon.Rules) (*Gateway, *httptest.Server, *[]Event) {
	t.Helper()
	e, err := anon.NewEngine(r)
	if err != nil {
		t.Fatal(err)
	}
	s, _ := anon.NewSession(e, "")
	u, _ := url.Parse(up)
	var evs []Event
	var mu sync.Mutex
	g, err := New(Config{Upstream: u, Session: s, OnEvent: func(e Event) { mu.Lock(); evs = append(evs, e); mu.Unlock() }})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(g)
	t.Cleanup(srv.Close)
	return g, srv, &evs
}

const anthropicReq = `{"model":"claude-x","max_tokens":10,"system":"You help Acme Corp.","messages":[{"role":"user","content":[{"type":"text","text":"Mail ana@corp.es and call +34 612 345 678 about Acme Corp."},{"type":"tool_result","tool_use_id":"t1","content":"host 10.20.30.40 key AKIAIOSFODNN7EXAMPLE"}]}]}`

func rules() anon.Rules {
	return anon.Rules{Terms: []anon.Term{{Value: "Acme Corp", Entity: "customer"}}}
}

func TestAnthropicNonStreaming(t *testing.T) {
	f := newFake(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Accept-Encoding") != "" && r.Header.Get("Accept-Encoding") != "gzip" {
			t.Errorf("accept-encoding %q", r.Header.Get("Accept-Encoding"))
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"id":"m1","type":"message","content":[{"type":"text","text":"Writing to «EMAIL_1» about «CUSTOMER_1»"},{"type":"tool_use","id":"tu","name":"Bash","input":{"command":"ping «IP_1»"}}],"stop_reason":"tool_use"}`)
	})
	_, srv, evs := gw(t, f.srv.URL, rules())
	req, _ := http.NewRequest("POST", srv.URL+"/v1/messages", strings.NewReader(anthropicReq))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-api-key", "sk-test")
	req.Header.Set("anthropic-version", "2023-06-01")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	// The provider never saw a value.
	up := f.all()
	for _, v := range []string{"ana@corp.es", "612 345 678", "Acme", "10.20.30.40", "AKIAIOSFODNN7EXAMPLE"} {
		if strings.Contains(up, v) {
			t.Errorf("upstream saw %q: %s", v, up)
		}
	}
	for _, tok := range []string{"«EMAIL_1»", "«CUSTOMER_1»", "«IP_1»", "«PHONE_1»", "«SECRET_1»"} {
		if !strings.Contains(up, tok) {
			t.Errorf("upstream lacks %s: %s", tok, up)
		}
	}
	if f.hdrs[0].Get("X-Api-Key") != "sk-test" || f.hdrs[0].Get("Anthropic-Version") != "2023-06-01" {
		t.Fatalf("headers not forwarded: %v", f.hdrs[0])
	}
	// The CLI gets the real values.
	var out struct {
		Content []struct {
			Text  string
			Input map[string]string
		}
	}
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatalf("%s: %v", b, err)
	}
	if out.Content[0].Text != "Writing to ana@corp.es about Acme Corp" || out.Content[1].Input["command"] != "ping 10.20.30.40" {
		t.Fatalf("restored: %s", b)
	}
	if len(*evs) != 1 || (*evs)[0].Counts["email"] != 1 || (*evs)[0].Status != 200 {
		t.Fatalf("events %+v", *evs)
	}
	for _, e := range *evs {
		if strings.Contains(strings.Join(e.Blocked, ""), "@") {
			t.Fatal("value in event")
		}
	}
}

func sse(t *testing.T, w http.ResponseWriter, evs ...string) {
	w.Header().Set("Content-Type", "text/event-stream")
	fl := w.(http.Flusher)
	for _, e := range evs {
		io.WriteString(w, e+"\n\n")
		fl.Flush()
	}
}

func TestAnthropicStreamingSplitTokens(t *testing.T) {
	f := newFake(t, func(w http.ResponseWriter, r *http.Request) {
		sse(t, w,
			`event: message_start`+"\n"+`data: {"type":"message_start","message":{"id":"m","content":[]}}`,
			`event: content_block_delta`+"\n"+`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Hi «PERS"}}`,
			`event: content_block_delta`+"\n"+`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"ON_1» and «EMA"}}`,
			`event: ping`+"\n"+`data: {"type":"ping"}`,
			`event: content_block_delta`+"\n"+`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"IL_1»."}}`,
			`event: content_block_stop`+"\n"+`data: {"type":"content_block_stop","index":0}`,
			`event: message_stop`+"\n"+`data: {"type":"message_stop"}`)
	})
	r := rules()
	r.Terms = append(r.Terms, anon.Term{Value: "Dwight Schrute", Entity: "person"})
	_, srv, _ := gw(t, f.srv.URL, r)
	body := `{"model":"m","stream":true,"messages":[{"role":"user","content":"Dwight Schrute: dwight@dm.com"}]}`
	resp, err := http.Post(srv.URL+"/v1/messages", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(resp.Header.Get("Content-Type"), "event-stream") {
		t.Fatalf("content-type %q", resp.Header.Get("Content-Type"))
	}
	var text strings.Builder
	sc := bufio.NewScanner(resp.Body)
	stops := 0
	for sc.Scan() {
		l := sc.Text()
		if strings.Contains(l, "content_block_stop") || strings.Contains(l, "message_stop") {
			stops++
		}
		if d, ok := strings.CutPrefix(l, "data: "); ok {
			var m struct{ Delta struct{ Text string } }
			_ = json.Unmarshal([]byte(d), &m)
			text.WriteString(m.Delta.Text)
		}
	}
	if text.String() != "Hi Dwight Schrute and dwight@dm.com." {
		t.Fatalf("streamed text %q", text.String())
	}
	if stops < 2 {
		t.Fatal("stop events lost")
	}
	if strings.Contains(f.all(), "Dwight") || strings.Contains(f.all(), "dwight@") {
		t.Fatalf("upstream saw values: %s", f.all())
	}
}

func TestOpenAIChatStreamAndToolArgs(t *testing.T) {
	f := newFake(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			t.Errorf("path %s", r.URL.Path)
		}
		sse(t, w,
			`data: {"choices":[{"index":0,"delta":{"role":"assistant","content":"to «EMAI"}}]}`,
			`data: {"choices":[{"index":0,"delta":{"content":"L_1»"}}]}`,
			`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"c","type":"function","function":{"name":"send","arguments":"{\"to\":\"«EM"}}]}}]}`,
			`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"AIL_1»\"}"}}]}}]}`,
			`data: {"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
			`data: [DONE]`)
	})
	_, srv, _ := gw(t, f.srv.URL, anon.Rules{})
	body := `{"model":"gpt","stream":true,"messages":[{"role":"user","content":"write ana@corp.es"}]}`
	resp, err := http.Post(srv.URL+"/v1/chat/completions", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(resp.Body)
	var content, args strings.Builder
	for _, l := range strings.Split(string(raw), "\n") {
		d, ok := strings.CutPrefix(l, "data: ")
		if !ok || d == "[DONE]" {
			continue
		}
		var m struct {
			Choices []struct {
				Delta struct {
					Content   string
					ToolCalls []struct{ Function struct{ Arguments string } } `json:"tool_calls"`
				}
			}
		}
		if json.Unmarshal([]byte(d), &m) != nil {
			t.Fatalf("bad json: %s", d)
		}
		content.WriteString(m.Choices[0].Delta.Content)
		for _, tc := range m.Choices[0].Delta.ToolCalls {
			args.WriteString(tc.Function.Arguments)
		}
	}
	if content.String() != "to ana@corp.es" || args.String() != `{"to":"ana@corp.es"}` || !strings.Contains(string(raw), "[DONE]") {
		t.Fatalf("content %q args %q\n%s", content.String(), args.String(), raw)
	}
	if strings.Contains(f.all(), "ana@corp.es") {
		t.Fatal("upstream saw the email")
	}
}

func TestResponsesAPI(t *testing.T) {
	f := newFake(t, func(w http.ResponseWriter, r *http.Request) {
		sse(t, w,
			`event: response.output_text.delta`+"\n"+`data: {"type":"response.output_text.delta","item_id":"i","output_index":0,"content_index":0,"delta":"ip «I"}`,
			`event: response.output_text.delta`+"\n"+`data: {"type":"response.output_text.delta","item_id":"i","output_index":0,"content_index":0,"delta":"P_1»"}`,
			`event: response.completed`+"\n"+`data: {"type":"response.completed","response":{"output":[{"content":[{"type":"output_text","text":"ip «IP_1»"}]}]}}`)
	})
	_, srv, _ := gw(t, f.srv.URL, anon.Rules{})
	resp, _ := http.Post(srv.URL+"/v1/responses", "application/json", strings.NewReader(`{"model":"m","input":"host 10.1.2.3"}`))
	raw, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(raw), `"delta":"ip 10.1.2.3"`) && !(strings.Contains(string(raw), `"delta":"ip "`) && strings.Contains(string(raw), `"delta":"10.1.2.3"`)) {
		t.Fatalf("deltas: %s", raw)
	}
	if !strings.Contains(string(raw), `"text":"ip 10.1.2.3"`) || strings.Contains(f.all(), "10.1.2.3") {
		t.Fatalf("%s\nup: %s", raw, f.all())
	}
}

func TestBlockAndFailClosed(t *testing.T) {
	f := newFake(t, func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "{}") })
	_, srv, evs := gw(t, f.srv.URL, anon.Rules{Actions: map[string]string{"card": anon.Block}})
	resp, _ := http.Post(srv.URL+"/v1/messages", "application/json", strings.NewReader(`{"messages":[{"role":"user","content":"pay 4111 1111 1111 1111"}]}`))
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 403 || !strings.Contains(string(b), `"permission_error"`) || strings.Contains(string(b), "4111") {
		t.Fatalf("%d %s", resp.StatusCode, b)
	}
	if len(f.bodies) != 0 {
		t.Fatal("a blocked request reached the upstream")
	}
	if (*evs)[0].Blocked[0] != "card" {
		t.Fatalf("%+v", *evs)
	}
	// OpenAI-shaped error elsewhere.
	resp, _ = http.Post(srv.URL+"/v1/chat/completions", "application/json", strings.NewReader(`{"messages":[{"role":"user","content":"4111 1111 1111 1111"}]}`))
	b, _ = io.ReadAll(resp.Body)
	if resp.StatusCode != 403 || !strings.Contains(string(b), "blocked_by_policy") {
		t.Fatalf("%d %s", resp.StatusCode, b)
	}
	// Not JSON: refused, never forwarded.
	resp, _ = http.Post(srv.URL+"/v1/files", "multipart/form-data; boundary=x", strings.NewReader("--x\r\nsecret\r\n--x--"))
	if resp.StatusCode != 415 || len(f.bodies) != 0 {
		t.Fatalf("%d, forwarded %d", resp.StatusCode, len(f.bodies))
	}
	// Broken JSON: refused.
	resp, _ = http.Post(srv.URL+"/v1/messages", "application/json", strings.NewReader(`{"a":`))
	if resp.StatusCode != 400 || len(f.bodies) != 0 {
		t.Fatalf("%d", resp.StatusCode)
	}
	// Upstream down: 502, and nothing leaks anywhere.
	dead := httptest.NewServer(nil)
	dead.Close()
	_, srv2, _ := gw(t, dead.URL, anon.Rules{})
	resp, err := http.Post(srv2.URL+"/v1/messages", "application/json", strings.NewReader(`{"messages":[{"role":"user","content":"x"}]}`))
	if err != nil || resp.StatusCode != 502 {
		t.Fatalf("%v %d", err, resp.StatusCode)
	}
}

func TestPassThroughGETAndHealth(t *testing.T) {
	f := newFake(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"data":[{"id":"m1"}]}`)
	})
	_, srv, _ := gw(t, f.srv.URL, anon.Rules{})
	resp, _ := http.Get(srv.URL + "/v1/models")
	b, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(b), "m1") {
		t.Fatal(string(b))
	}
	resp, _ = http.Get(srv.URL + HealthPath)
	if resp.StatusCode != 200 || len(f.bodies) != 1 {
		t.Fatal("health went upstream or failed")
	}
}

func TestListenBaseURLKeepsUpstreamPath(t *testing.T) {
	f := newFake(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"path":"`+r.URL.Path+`"}`)
	})
	e, _ := anon.NewEngine(anon.Rules{})
	s, _ := anon.NewSession(e, "")
	u, _ := url.Parse(f.srv.URL + "/v1")
	g, _ := New(Config{Upstream: u, Session: s})
	ln, base, err := g.Listen()
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if !strings.HasSuffix(base, "/v1") || !strings.HasPrefix(base, "http://127.0.0.1:") {
		t.Fatal(base)
	}
	resp, err := http.Post(base+"/chat/completions", "application/json", strings.NewReader(`{"a":1}`))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(b), "/v1/chat/completions") {
		t.Fatal(string(b))
	}
}

func TestPromptCacheStability(t *testing.T) {
	f := newFake(t, func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "{}") })
	_, srv, _ := gw(t, f.srv.URL, anon.Rules{})
	body := `{"messages":[{"role":"user","content":"a ana@corp.es b"}]}`
	for i := 0; i < 2; i++ {
		resp, _ := http.Post(srv.URL+"/v1/messages", "application/json", strings.NewReader(body))
		resp.Body.Close()
	}
	if f.bodies[0] != f.bodies[1] {
		t.Fatalf("not byte-identical across turns:\n%s\n%s", f.bodies[0], f.bodies[1])
	}
}
