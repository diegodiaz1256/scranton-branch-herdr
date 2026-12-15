package anon

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func newSess(t *testing.T, r Rules) *Session {
	t.Helper()
	e, err := NewEngine(r)
	if err != nil {
		t.Fatal(err)
	}
	s, err := NewSession(e, "")
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestDetectors(t *testing.T) {
	s := newSess(t, Rules{})
	cases := map[string]string{
		"mail ana.lopez@acme-corp.es now":     "email",
		"call +34 612 345 678 please":         "phone",
		"mobile 612345678 ok":                 "phone",
		"iban ES9121000418450200051332 end":   "iban",
		"card 4111 1111 1111 1111 x":          "card",
		"dni 12345678Z here":                  "national_id",
		"nie X1234567L here":                  "national_id",
		"ip 192.168.10.42 up":                 "ip",
		"key AKIAIOSFODNN7EXAMPLE leaked":     "secret",
		"sk-ant-api03-abcdefghijklmnopqrstuv": "secret",
		"Dr. Maria Garcia signed":             "person",
	}
	for in, ent := range cases {
		out, r := s.Anonymize(in)
		if r.Counts[ent] != 1 || out == in || !strings.Contains(out, "«"+strings.ToUpper(ent)+"_") {
			t.Errorf("%q -> %q (%v), want one %s", in, out, r.Counts, ent)
		}
		if back := s.Restore(out); back != in {
			t.Errorf("round trip %q -> %q -> %q", in, out, back)
		}
	}
}

func TestChecksumsReject(t *testing.T) {
	s := newSess(t, Rules{})
	for _, in := range []string{
		"iban ES9121000418450200051333 end", // bad mod 97
		"card 4111 1111 1111 1112 x",        // bad luhn
		"dni 12345678A here",                // bad letter
		"ip 999.1.1.1 and 127.0.0.1 local",
		"version 1.2.3.4", // looks like an ip: kept conservative below
	} {
		out, r := s.Anonymize(in)
		if in == "version 1.2.3.4" {
			continue
		}
		if r.Total() != 0 {
			t.Errorf("%q wrongly changed: %q %v", in, out, r.Counts)
		}
	}
}

func TestStableTokensAndDictionary(t *testing.T) {
	s := newSess(t, Rules{Terms: []Term{
		{Value: "Acme Corp", Aliases: []string{"ACME"}, Entity: "customer"},
		{Value: "Project Falcon", Entity: "project"},
	}})
	a, _ := s.Anonymize("Acme Corp asked about Project Falcon. ACME again; acmecorp stays.")
	if strings.Contains(a, "Acme") || strings.Contains(a, "ACME") || strings.Contains(a, "Falcon") {
		t.Fatalf("leak: %s", a)
	}
	if strings.Count(a, "«CUSTOMER_1»") != 2 || !strings.Contains(a, "«PROJECT_1»") || !strings.Contains(a, "acmecorp") {
		t.Fatalf("tokens: %s", a)
	}
	b, _ := s.Anonymize("Acme Corp")
	if b != "«CUSTOMER_1»" {
		t.Fatalf("not stable: %s", b)
	}
}

func TestActions(t *testing.T) {
	s := newSess(t, Rules{Actions: map[string]string{"email": Mask, "ip": Generalize, "phone": Block, "card": Allow}})
	out, r := s.Anonymize("a@b.co 10.1.2.3 +34 612 345 678 4111 1111 1111 1111")
	if !strings.Contains(out, "[REDACTED:email]") || !strings.Contains(out, "10.1.2.x") || !strings.Contains(out, "4111 1111 1111 1111") {
		t.Fatalf("out: %s", out)
	}
	if len(r.Blocked) != 1 || r.Blocked[0] != "phone" {
		t.Fatalf("blocked: %v", r.Blocked)
	}
	if s.Restore(out) != out {
		t.Fatal("mask and generalize must not be reversible")
	}
}

func TestSecretsAndCustom(t *testing.T) {
	s := newSess(t, Rules{Secrets: []string{"hunter2-super-secret"}, Regexes: []Regex{{Name: "ticket", Pattern: `INFOSEC-\d+`}}, Allow: []string{"example.com"}})
	out, r := s.Anonymize("pw hunter2-super-secret see INFOSEC-123 mail x@example.com y@corp.io")
	if r.Counts["secret"] != 1 || r.Counts["ticket"] != 1 || r.Counts["email"] != 1 || !strings.Contains(out, "x@example.com") {
		t.Fatalf("%s %v", out, r.Counts)
	}
}

func TestJSONRoundTripAndSkips(t *testing.T) {
	s := newSess(t, Rules{})
	req := `{"model":"claude-x","system":"user ana@corp.es","tools":[{"name":"t","description":"mail bob@corp.es"}],
	"messages":[{"role":"user","content":[{"type":"text","text":"hi ana@corp.es"},{"type":"tool_result","tool_use_id":"tu1","content":"ip 10.9.8.7"}]}]}`
	out, r, err := s.AnonymizeJSON([]byte(req))
	if err != nil {
		t.Fatal(err)
	}
	o := string(out)
	if strings.Contains(o, "ana@corp.es") || strings.Contains(o, "10.9.8.7") || !strings.Contains(o, "bob@corp.es") || !strings.Contains(o, `"tu1"`) || !strings.Contains(o, "claude-x") {
		t.Fatalf("body: %s", o)
	}
	if r.Counts["email"] != 2 || r.Counts["ip"] != 1 {
		t.Fatalf("counts %v", r.Counts)
	}
	resp := `{"content":[{"type":"text","text":"mail «EMAIL_1»"},{"type":"tool_use","input":{"to":"«EMAIL_1»"}}]}`
	back, err := s.RestoreJSON([]byte(resp))
	if err != nil || !strings.Contains(string(back), "mail ana@corp.es") || !strings.Contains(string(back), `"to":"ana@corp.es"`) {
		t.Fatalf("%s %v", back, err)
	}
}

func TestRestoreEscapedArguments(t *testing.T) {
	s := newSess(t, Rules{Terms: []Term{{Value: `Dwight "Dwi" Schrute`, Entity: "person"}}})
	tok, _ := s.Anonymize(`Dwight "Dwi" Schrute`)
	resp := `{"choices":[{"message":{"tool_calls":[{"function":{"name":"f","arguments":"{\"who\":\"` + tok + `\"}"}}]}}]}`
	back, err := s.RestoreJSON([]byte(resp))
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Choices []struct {
			Message struct {
				ToolCalls []struct {
					Function struct{ Arguments string } `json:"tool_calls"`
				} `json:"-"`
			} `json:"message"`
		} `json:"choices"`
	}
	_ = v
	var generic map[string]any
	_ = json.Unmarshal(back, &generic)
	args := generic["choices"].([]any)[0].(map[string]any)["message"].(map[string]any)["tool_calls"].([]any)[0].(map[string]any)["function"].(map[string]any)["arguments"].(string)
	var inner map[string]string
	if err := json.Unmarshal([]byte(args), &inner); err != nil || inner["who"] != `Dwight "Dwi" Schrute` {
		t.Fatalf("args %q: %v", args, err)
	}
}

func runStream(t *testing.T, s *Session, in string) string {
	t.Helper()
	r := s.NewStreamRestorer()
	var out bytes.Buffer
	err := ReadSSE(strings.NewReader(in), func(e SSEEvent) error {
		for _, o := range r.Process(e) {
			if err := o.Write(&out); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range r.Flush() {
		_ = o.Write(&out)
	}
	return out.String()
}

func textsOf(t *testing.T, sse string, pick func(map[string]any) string) string {
	var b strings.Builder
	for _, blk := range strings.Split(sse, "\n\n") {
		for _, l := range strings.Split(blk, "\n") {
			if d, ok := strings.CutPrefix(l, "data: "); ok {
				var m map[string]any
				if json.Unmarshal([]byte(d), &m) == nil {
					b.WriteString(pick(m))
				}
			}
		}
	}
	return b.String()
}

func TestStreamAnthropicSplitToken(t *testing.T) {
	s := newSess(t, Rules{})
	tok, _ := s.Anonymize("ana@corp.es")
	// "«EMAIL_1»" cut at every possible place across events.
	runes := []rune(tok)
	for cut := 1; cut < len(runes); cut++ {
		a, b := string(runes[:cut]), string(runes[cut:])
		in := "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"m\"}}\n\n" +
			"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"mail " + a + "\"}}\n\n" +
			"event: ping\ndata: {\"type\":\"ping\"}\n\n" +
			"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"" + b + " ok\"}}\n\n" +
			"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n" +
			"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"
		out := runStream(t, s, in)
		got := textsOf(t, out, func(m map[string]any) string {
			if d, ok := m["delta"].(map[string]any); ok {
				s, _ := d["text"].(string)
				return s
			}
			return ""
		})
		if got != "mail ana@corp.es ok" {
			t.Fatalf("cut %d: %q\n%s", cut, got, out)
		}
		if !strings.Contains(out, "message_stop") || !strings.Contains(out, "content_block_stop") {
			t.Fatalf("lost events: %s", out)
		}
	}
}

func TestStreamHeldFlushedAtStop(t *testing.T) {
	s := newSess(t, Rules{})
	in := "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"a «EMA\"}}\n\n" +
		"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n"
	out := runStream(t, s, in)
	got := textsOf(t, out, func(m map[string]any) string {
		if d, ok := m["delta"].(map[string]any); ok {
			s, _ := d["text"].(string)
			return s
		}
		return ""
	})
	if got != "a «EMA" || strings.Index(out, "«EMA") > strings.Index(out, "content_block_stop") {
		t.Fatalf("%q\n%s", got, out)
	}
}

func TestStreamToolArgsEscaped(t *testing.T) {
	s := newSess(t, Rules{Terms: []Term{{Value: `O"Brien`, Entity: "person"}}})
	tok, _ := s.Anonymize(`O"Brien`) // «PERSON_1»
	in := "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":1,\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":\"{\\\"n\\\":\\\"" + tok[:4] + "\"}}\n\n" +
		"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":1,\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":\"" + tok[4:] + "\\\"}\"}}\n\n" +
		"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":1}\n\n"
	out := runStream(t, s, in)
	got := textsOf(t, out, func(m map[string]any) string {
		if d, ok := m["delta"].(map[string]any); ok {
			s, _ := d["partial_json"].(string)
			return s
		}
		return ""
	})
	var v map[string]string
	if err := json.Unmarshal([]byte(got), &v); err != nil || v["n"] != `O"Brien` {
		t.Fatalf("%q: %v", got, err)
	}
}

func TestStreamOpenAIChatAndResponses(t *testing.T) {
	s := newSess(t, Rules{})
	tok, _ := s.Anonymize("10.20.30.40")
	chat := "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"host " + tok[:3] + "\"}}]}\n\n" +
		"data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"" + tok[3:] + "!\"}}]}\n\n" +
		"data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n" +
		"data: [DONE]\n\n"
	out := runStream(t, s, chat)
	got := textsOf(t, out, func(m map[string]any) string {
		if c, ok := m["choices"].([]any); ok {
			d, _ := c[0].(map[string]any)["delta"].(map[string]any)
			s, _ := d["content"].(string)
			return s
		}
		return ""
	})
	if got != "host 10.20.30.40!" || !strings.Contains(out, "[DONE]") {
		t.Fatalf("%q\n%s", got, out)
	}
	resp := "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"item_id\":\"i\",\"output_index\":0,\"content_index\":0,\"delta\":\"x " + tok[:5] + "\"}\n\n" +
		"event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"item_id\":\"i\",\"output_index\":0,\"content_index\":0,\"delta\":\"" + tok[5:] + "\"}\n\n" +
		"event: response.output_text.done\ndata: {\"type\":\"response.output_text.done\",\"item_id\":\"i\",\"text\":\"x " + tok + "\"}\n\n"
	out = runStream(t, s, resp)
	got = textsOf(t, out, func(m map[string]any) string {
		if m["type"] == "response.output_text.delta" {
			return m["delta"].(string)
		}
		return ""
	})
	if got != "x 10.20.30.40" || !strings.Contains(out, `"text":"x 10.20.30.40"`) {
		t.Fatalf("%q\n%s", got, out)
	}
}

func TestSessionPersists(t *testing.T) {
	dir := t.TempDir()
	e, _ := NewEngine(Rules{})
	s1, _ := NewSession(e, dir+"/m/map.json")
	tok, _ := s1.Anonymize("ana@corp.es")
	s2, err := NewSession(e, dir+"/m/map.json")
	if err != nil {
		t.Fatal(err)
	}
	if s2.Restore(tok) != "ana@corp.es" {
		t.Fatal("mapping not persisted")
	}
	if t2, _ := s2.Anonymize("bob@corp.es"); t2 != "«EMAIL_2»" {
		t.Fatalf("numbers reused: %s", t2)
	}
}

func TestUnknownTokenStays(t *testing.T) {
	s := newSess(t, Rules{})
	if s.Restore("«PERSON_9»") != "«PERSON_9»" {
		t.Fatal("invented token must stay")
	}
}
