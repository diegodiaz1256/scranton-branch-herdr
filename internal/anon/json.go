package anon

import (
	"bytes"
	"encoding/json"
	"strings"
)

// skipKeys are fields whose string values are protocol, not content: ids,
// names of tools, media types, signatures, schemas. Rewriting them would
// break the API call.
var skipKeys = map[string]bool{
	"model": true, "type": true, "role": true, "id": true, "name": true, "tool_use_id": true,
	"call_id": true, "tool_call_id": true, "signature": true, "data": true, "media_type": true,
	"stop_reason": true, "encrypted_content": true, "cache_control": true, "tools": true,
	"tool_choice": true, "metadata": true, "response_format": true, "stop_sequences": true,
	"service_tier": true, "object": true, "finish_reason": true, "status": true, "event": true,
	"anthropic_version": true, "previous_response_id": true, "prompt_cache_key": true, "user": true,
}

func decodeJSON(b []byte) (any, error) {
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		return nil, err
	}
	return v, nil
}

func encodeJSON(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

// AnonymizeJSON rewrites every string of a request body that is content.
func (s *Session) AnonymizeJSON(body []byte) ([]byte, Result, error) {
	v, err := decodeJSON(body)
	if err != nil {
		return nil, Result{}, err
	}
	var res Result
	v = s.walk(v, "", &res)
	out, err := encodeJSON(v)
	return out, res, err
}

func (s *Session) walk(v any, key string, res *Result) any {
	if skipKeys[key] {
		return v
	}
	switch t := v.(type) {
	case string:
		if skipKeys[key] {
			return t
		}
		out, r := s.Anonymize(t)
		res.Merge(r)
		return out
	case []any:
		for i := range t {
			t[i] = s.walk(t[i], key, res)
		}
		return t
	case map[string]any:
		// A plain-text document source carries its content in "data".
		textDoc := t["type"] == "text" && t["media_type"] != nil
		for k, x := range t {
			if str, ok := x.(string); ok && textDoc && k == "data" {
				out, r := s.Anonymize(str)
				res.Merge(r)
				t[k] = out
				continue
			}
			t[k] = s.walk(x, k, res)
		}
		return t
	}
	return v
}

// jsonText: fields that hold JSON text themselves (a tool call's arguments):
// a restored value inside them needs the escaping of a JSON string.
func jsonText(key string) bool { return key == "arguments" || key == "partial_json" }

// escapeJSONString is s as the inside of a JSON string literal.
func escapeJSONString(s string) string {
	b, _ := encodeJSON(s)
	return string(b[1 : len(b)-1])
}

// RestoreJSON puts the real values back in a response body.
func (s *Session) RestoreJSON(body []byte) ([]byte, error) {
	v, err := decodeJSON(body)
	if err != nil {
		return nil, err
	}
	return encodeJSON(s.restoreWalk(v, ""))
}

func (s *Session) restoreWalk(v any, key string) any {
	switch t := v.(type) {
	case string:
		if jsonText(key) {
			return s.restoreEscaped(t)
		}
		return s.Restore(t)
	case []any:
		for i := range t {
			t[i] = s.restoreWalk(t[i], key)
		}
		return t
	case map[string]any:
		for k, x := range t {
			t[k] = s.restoreWalk(x, k)
		}
		return t
	}
	return v
}

// restoreEscaped restores tokens inside a string that is itself JSON text.
func (s *Session) restoreEscaped(text string) string {
	if !strings.Contains(text, tokOpen) {
		return text
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return tokenRe.ReplaceAllStringFunc(text, func(t string) string {
		if v, ok := s.rev[t]; ok {
			return escapeJSONString(v)
		}
		return t
	})
}
