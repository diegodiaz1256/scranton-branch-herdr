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
		{Name: "echo", InputSchema: Obj(nil, map[string]any{"x": Str("")}), Handler: func(a map[string]any) (string, error) { return a["x"].(string), nil }},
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

// A call is held to the tool's schema: a missing required argument is
// refused before the handler runs, an unknown one is named in the answer.
func TestCheckArgs(t *testing.T) {
	sch := Obj([]string{"ids"}, map[string]any{"ids": map[string]any{"type": "array"}, "why": Str("")})
	bad, note := CheckArgs(sch, map[string]any{"id": "m1"})
	if !strings.Contains(bad, "missing required argument(s): ids") || !strings.Contains(bad, "it takes: ids, why") || !strings.Contains(bad, "not arguments of this tool: id") {
		t.Fatalf("bad %q", bad)
	}
	if bad, _ := CheckArgs(sch, map[string]any{"ids": nil}); bad == "" {
		t.Fatal("null counts as missing")
	}
	bad, note = CheckArgs(sch, map[string]any{"ids": []any{"m1"}, "idz": 1})
	if bad != "" || !strings.Contains(note, "ignored: idz") {
		t.Fatalf("%q %q", bad, note)
	}
	if bad, note := CheckArgs(sch, map[string]any{"ids": []any{}}); bad != "" || note != "" {
		t.Fatalf("%q %q", bad, note)
	}
	// Required as JSON gives it back ([]any).
	if bad, _ := CheckArgs(map[string]any{"required": []any{"a"}, "properties": map[string]any{"a": Str("")}}, nil); bad == "" {
		t.Fatal("[]any required")
	}
	ran := false
	s := &Server{Tools: []Tool{{Name: "t", InputSchema: sch, Handler: func(map[string]any) (string, error) { ran = true; return "", nil }}}}
	res, _ := s.handle(request{Method: "tools/call", Params: []byte(`{"name":"t","arguments":{"id":"m1"}}`)})
	if ran || res.(map[string]any)["isError"] != true {
		t.Fatalf("ran %v: %v", ran, res)
	}
}
