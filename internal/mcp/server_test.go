package mcp

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestServe(t *testing.T) {
	s := &Server{Name: "sb", Version: "t", Tools: []Tool{
		{Name: "echo", InputSchema: Obj(nil, map[string]any{}), Handler: func(a map[string]any) (string, error) { return a["x"].(string), nil }},
		{Name: "fail", InputSchema: Obj(nil, map[string]any{}), Handler: func(map[string]any) (string, error) { return "", errors.New("nope") }},
		{Name: "panic", InputSchema: Obj(nil, map[string]any{}), Handler: func(map[string]any) (string, error) { panic("boom") }},
	}}
	in := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"echo","arguments":{"x":"hi"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"fail"}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"panic"}}`,
		`{"jsonrpc":"2.0","id":6,"method":"nope"}`,
	}, "\n") + "\n"
	var out bytes.Buffer
	if err := s.Serve(strings.NewReader(in), &out); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 6 {
		t.Fatalf("%d responses: %s", len(lines), out.String())
	}
	var r []map[string]any
	for _, l := range lines {
		var m map[string]any
		_ = json.Unmarshal([]byte(l), &m)
		r = append(r, m)
	}
	if r[0]["result"].(map[string]any)["protocolVersion"] != "2025-06-18" {
		t.Fatal(r[0])
	}
	if len(r[1]["result"].(map[string]any)["tools"].([]any)) != 3 {
		t.Fatal(r[1])
	}
	if !strings.Contains(lines[2], `"text":"hi"`) || !strings.Contains(lines[3], `"isError":true`) || !strings.Contains(lines[4], "internal error") || r[5]["error"] == nil {
		t.Fatal(out.String())
	}
}
