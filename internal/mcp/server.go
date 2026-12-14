// Package mcp is a minimal MCP server over stdio (JSON-RPC 2.0, one JSON
// message per line): initialize, tools/list, tools/call, ping.
package mcp

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
)

// Tool is one MCP tool.
type Tool struct {
	Name        string                                    `json:"name"`
	Description string                                    `json:"description"`
	InputSchema map[string]any                            `json:"inputSchema"`
	Handler     func(args map[string]any) (string, error) `json:"-"`
	// Ask is a Handler that may ask the human (Server.Elicit) and wait: it
	// runs beside the other calls.
	Ask func(args map[string]any) (string, error) `json:"-"`
}

// Server serves tools.
type Server struct {
	Name, Version, Instructions string
	Tools                       []Tool
	mu                          sync.Mutex
	send                        func(any)
	canAsk                      bool // the client shows dialogs (elicitation)
	asked                       int
	waits                       map[string]chan json.RawMessage
	closed                      chan struct{}
}

// Errors of Elicit.
var (
	ErrCannotAsk = errors.New("this client cannot show a question to the human")
	ErrGone      = errors.New("the session ended")
)

// Elicit shows the human a form in the client's own dialog and waits. The
// model neither writes the question nor gives the answer. action is accept,
// decline or cancel.
func (s *Server) Elicit(message string, schema map[string]any) (action string, content map[string]any, err error) {
	s.mu.Lock()
	if !s.canAsk || s.send == nil {
		s.mu.Unlock()
		return "", nil, ErrCannotAsk
	}
	s.asked++
	id := fmt.Sprintf("sb-ask-%d", s.asked)
	ch := make(chan json.RawMessage, 1)
	s.waits[id] = ch
	s.mu.Unlock()
	s.send(map[string]any{"jsonrpc": "2.0", "id": id, "method": "elicitation/create",
		"params": map[string]any{"mode": "form", "message": message, "requestedSchema": schema}})
	select {
	case raw := <-ch:
		var r struct {
			Action  string         `json:"action"`
			Content map[string]any `json:"content"`
		}
		if json.Unmarshal(raw, &r) != nil || r.Action == "" {
			return "", nil, ErrCannotAsk
		}
		return r.Action, r.Content, nil
	case <-s.closed:
		return "", nil, ErrGone
	}
}

type request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"` // an answer to Elicit
}

// Serve reads requests from in until EOF.
func (s *Server) Serve(in io.Reader, out io.Writer) error {
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	w := bufio.NewWriter(out)
	send := func(v any) {
		s.mu.Lock()
		defer s.mu.Unlock()
		b, _ := json.Marshal(v)
		w.Write(append(b, '\n'))
		w.Flush()
	}
	s.mu.Lock()
	s.send, s.waits, s.closed = send, map[string]chan json.RawMessage{}, make(chan struct{})
	s.mu.Unlock()
	var asks sync.WaitGroup
	defer asks.Wait()
	defer close(s.closed)
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		var req request
		if err := json.Unmarshal(line, &req); err != nil {
			send(map[string]any{"jsonrpc": "2.0", "id": nil, "error": map[string]any{"code": -32700, "message": "parse error"}})
			continue
		}
		if len(req.ID) == 0 {
			continue // a notification (initialized, cancelled...)
		}
		if req.Method == "" { // an answer to Elicit
			var id string
			_ = json.Unmarshal(req.ID, &id)
			s.mu.Lock()
			ch := s.waits[id]
			delete(s.waits, id)
			s.mu.Unlock()
			if ch != nil {
				ch <- append(json.RawMessage{}, req.Result...)
			}
			continue
		}
		answer := func(req request) {
			res, rerr := s.handle(req)
			msg := map[string]any{"jsonrpc": "2.0", "id": req.ID}
			if rerr != nil {
				msg["error"] = rerr
			} else {
				msg["result"] = res
			}
			send(msg)
		}
		if s.asks(req) {
			asks.Add(1)
			go func() { defer asks.Done(); answer(req) }()
			continue
		}
		answer(req)
	}
	return sc.Err()
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// asks: is it a call of a tool that waits for the human?
func (s *Server) asks(req request) bool {
	if req.Method != "tools/call" {
		return false
	}
	var p struct {
		Name string `json:"name"`
	}
	_ = json.Unmarshal(req.Params, &p)
	for _, t := range s.Tools {
		if t.Name == p.Name {
			return t.Ask != nil
		}
	}
	return false
}

func (s *Server) handle(req request) (any, *rpcError) {
	switch req.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string                     `json:"protocolVersion"`
			Capabilities    map[string]json.RawMessage `json:"capabilities"`
		}
		_ = json.Unmarshal(req.Params, &p)
		s.mu.Lock()
		_, s.canAsk = p.Capabilities["elicitation"]
		s.mu.Unlock()
		v := p.ProtocolVersion
		if v == "" {
			v = "2025-06-18"
		}
		r := map[string]any{
			"protocolVersion": v,
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
			"serverInfo":      map[string]any{"name": s.Name, "version": s.Version},
		}
		if s.Instructions != "" {
			r["instructions"] = s.Instructions
		}
		return r, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		return map[string]any{"tools": s.Tools}, nil
	case "tools/call":
		var p struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, &rpcError{-32602, "invalid params"}
		}
		for _, t := range s.Tools {
			if t.Name == p.Name {
				if p.Arguments == nil {
					p.Arguments = map[string]any{}
				}
				do := t.Handler
				if t.Ask != nil {
					do = t.Ask
				}
				text, err := safeCall(do, p.Arguments)
				if err != nil {
					return map[string]any{"content": []any{map[string]any{"type": "text", "text": err.Error()}}, "isError": true}, nil
				}
				return map[string]any{"content": []any{map[string]any{"type": "text", "text": text}}}, nil
			}
		}
		return nil, &rpcError{-32602, "unknown tool " + p.Name}
	case "resources/list":
		return map[string]any{"resources": []any{}}, nil
	case "prompts/list":
		return map[string]any{"prompts": []any{}}, nil
	}
	return nil, &rpcError{-32601, "method not found: " + req.Method}
}

func safeCall(h func(map[string]any) (string, error), a map[string]any) (s string, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("internal error: %v", r)
		}
	}()
	return h(a)
}

// Obj builds a JSON schema object.
func Obj(required []string, props map[string]any) map[string]any {
	s := map[string]any{"type": "object", "properties": props}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

// Str is a string property.
func Str(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }

// Bool is a boolean parameter.
func Bool(desc string) map[string]any { return map[string]any{"type": "boolean", "description": desc} }
