package mcp

import (
	"bufio"
	"encoding/json"
	"io"
	"strings"
	"testing"
)

// While the human thinks, the server answers everything else.
func TestElicit(t *testing.T) {
	var s *Server
	s = &Server{Name: "x", Tools: []Tool{
		{Name: "ask", Ask: func(map[string]any) (string, error) {
			a, c, err := s.Elicit("sure?", Obj(nil, nil))
			if err != nil {
				return "", err
			}
			v, _ := c["answer"].(string)
			return a + " " + v, nil
		}},
		{Name: "fast", Handler: func(map[string]any) (string, error) { return "quick", nil }}}}
	ir, iw := io.Pipe()
	or, ow := io.Pipe()
	done := make(chan struct{})
	go func() { _ = s.Serve(ir, ow); close(done) }()
	lines := bufio.NewScanner(or)
	next := func() map[string]any {
		lines.Scan()
		var m map[string]any
		_ = json.Unmarshal(lines.Bytes(), &m)
		return m
	}
	say := func(l string) { _, _ = io.WriteString(iw, l+"\n") }
	say(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"capabilities":{}}}`)
	next()
	say(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"ask"}}`)
	if m := next(); !strings.Contains(toJSON(m), ErrCannotAsk.Error()) {
		t.Fatal(m)
	}
	say(`{"jsonrpc":"2.0","id":3,"method":"initialize","params":{"capabilities":{"elicitation":{}}}}`)
	next()
	say(`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"ask"}}`)
	q := next()
	if q["method"] != "elicitation/create" {
		t.Fatal(q)
	}
	say(`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"fast"}}`)
	if m := next(); m["id"] != float64(5) {
		t.Fatal("blocked by the question", m)
	}
	say(`{"jsonrpc":"2.0","id":"` + q["id"].(string) + `","result":{"action":"accept","content":{"answer":"yes"}}}`)
	if m := next(); m["id"] != float64(4) || !strings.Contains(toJSON(m), "accept yes") {
		t.Fatal(m)
	}
	// The session ends with a question open: nobody hangs.
	say(`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"ask"}}`)
	next()
	go func() { next() }()
	iw.Close()
	<-done
}

func toJSON(v any) string { b, _ := json.Marshal(v); return string(b) }

// A question withdrawn (answered elsewhere): the client is told to close
// it, the tool returns, and a late answer is dropped.
func TestElicitWithdrawn(t *testing.T) {
	var s *Server
	stop := make(chan struct{})
	s = &Server{Name: "x", Tools: []Tool{
		{Name: "ask", Ask: func(map[string]any) (string, error) {
			_, _, err := s.ElicitUntil("sure?", Obj(nil, nil), stop)
			return "", err
		}}}}
	ir, iw := io.Pipe()
	or, ow := io.Pipe()
	go func() { _ = s.Serve(ir, ow) }()
	lines := bufio.NewScanner(or)
	next := func() map[string]any {
		lines.Scan()
		var m map[string]any
		_ = json.Unmarshal(lines.Bytes(), &m)
		return m
	}
	say := func(l string) { _, _ = io.WriteString(iw, l+"\n") }
	say(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"capabilities":{"elicitation":{}}}}`)
	next()
	say(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"ask"}}`)
	q := next()
	if q["method"] != "elicitation/create" {
		t.Fatal(q)
	}
	close(stop)
	got := []map[string]any{next(), next()}
	var cancelled, result bool
	for _, m := range got {
		if m["method"] == "notifications/cancelled" {
			p, _ := m["params"].(map[string]any)
			cancelled = p["requestId"] == q["id"]
		}
		if m["id"] == float64(2) {
			result = strings.Contains(toJSON(m), ErrWithdrawn.Error())
		}
	}
	if !cancelled || !result {
		t.Fatal(got)
	}
	say(`{"jsonrpc":"2.0","id":"` + q["id"].(string) + `","result":{"action":"accept"}}`) // late: dropped
	say(`{"jsonrpc":"2.0","id":3,"method":"ping"}`)
	if m := next(); m["id"] != float64(3) {
		t.Fatal(m)
	}
	iw.Close()
}
