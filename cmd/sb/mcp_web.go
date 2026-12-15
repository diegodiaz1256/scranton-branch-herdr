package main

// The office web tools (connect/web.go): web_fetch and web_search, run by
// the office's gateway outside the sandbox. Only for an agent the office
// gives them to (office.WebEnabled); the gateway checks again on every call.

import (
	"errors"

	"scranton-branch-herdr/internal/connect"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/mcp"
	"scranton-branch-herdr/internal/office"
)

// webCall is the gateway round trip (tests replace it).
var webCall = connect.WebCall

func webTools(h *hive.Hive, self string) []mcp.Tool {
	if !office.WebEnabled(h, self) {
		return nil
	}
	return []mcp.Tool{
		{Name: "web_fetch", Description: "Read a web page or text file by URL (HTTP GET by the office, outside your sandbox): its readable text, size-capped. Public addresses only: private, local and cloud metadata addresses are refused.",
			InputSchema: mcp.Obj([]string{"url"}, map[string]any{"url": mcp.Str("http(s) URL")}),
			Ask: func(a map[string]any) (string, error) {
				u := str(a, "url")
				if u == "" {
					return "", errors.New("url is required")
				}
				return webCall(h, self, connect.WebRequest{Op: "fetch", URL: u})
			}},
		{Name: "web_search", Description: "Search the web through the office's search backend: titles, URLs and snippets. Then web_fetch a result to read it.",
			InputSchema: mcp.Obj([]string{"query"}, map[string]any{"query": mcp.Str("what to search for"), "count": map[string]any{"type": "integer", "description": "results, 1-20 (default 8)"}}),
			Ask: func(a map[string]any) (string, error) {
				n := 0
				if f, ok := a["count"].(float64); ok {
					n = int(f)
				}
				return webCall(h, self, connect.WebRequest{Op: "search", Query: str(a, "query"), Count: n})
			}},
	}
}
