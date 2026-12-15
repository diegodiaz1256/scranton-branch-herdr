package anon

import (
	"bufio"
	"io"
	"sort"
	"strconv"
	"strings"
)

// SSEEvent is one server-sent event. Raw holds the lines that are not data
// (event:, id:, comments), Data the joined data lines.
type SSEEvent struct {
	Raw     []string
	Data    string
	HasData bool
}

func (e SSEEvent) name() string {
	for _, l := range e.Raw {
		if v, ok := strings.CutPrefix(l, "event:"); ok {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// Write writes the event in wire form.
func (e SSEEvent) Write(w io.Writer) error {
	var b strings.Builder
	for _, l := range e.Raw {
		b.WriteString(l + "\n")
	}
	if e.HasData {
		for _, l := range strings.Split(e.Data, "\n") {
			b.WriteString("data: " + l + "\n")
		}
	}
	b.WriteString("\n")
	_, err := io.WriteString(w, b.String())
	return err
}

// ReadSSE reads events until EOF, calling fn for each.
func ReadSSE(r io.Reader, fn func(SSEEvent) error) error {
	br := bufio.NewReaderSize(r, 64<<10)
	var ev SSEEvent
	var data []string
	emit := func() error {
		if len(ev.Raw) == 0 && len(data) == 0 {
			return nil
		}
		if len(data) > 0 {
			ev.HasData, ev.Data = true, strings.Join(data, "\n")
		}
		e := ev
		ev, data = SSEEvent{}, nil
		return fn(e)
	}
	for {
		line, err := br.ReadString('\n')
		if line != "" {
			line = strings.TrimRight(line, "\r\n")
			switch {
			case line == "":
				if e := emit(); e != nil {
					return e
				}
			case strings.HasPrefix(line, "data:"):
				data = append(data, strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
			default:
				ev.Raw = append(ev.Raw, line)
			}
		}
		if err != nil {
			if err == io.EOF {
				return emit()
			}
			return err
		}
	}
}

// target is one text field of a streamed delta.
type target struct {
	key   string
	m     map[string]any
	field string
	esc   bool // the field is JSON text (a tool call's arguments)
}

func str(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case interface{ String() string }:
		return t.String()
	}
	return ""
}

// targets lists the text fields of a delta event of the Anthropic Messages
// API, OpenAI chat completions or the OpenAI Responses API.
func targets(ev map[string]any) []target {
	var out []target
	typ, _ := ev["type"].(string)
	if typ == "content_block_delta" {
		d, _ := ev["delta"].(map[string]any)
		idx := str(ev["index"])
		switch d["type"] {
		case "text_delta":
			out = append(out, target{"a:" + idx + ":text", d, "text", false})
		case "input_json_delta":
			out = append(out, target{"a:" + idx + ":json", d, "partial_json", true})
		case "thinking_delta":
			out = append(out, target{"a:" + idx + ":think", d, "thinking", false})
		}
		return out
	}
	if chs, ok := ev["choices"].([]any); ok {
		for n, c := range chs {
			cm, _ := c.(map[string]any)
			d, _ := cm["delta"].(map[string]any)
			if d == nil {
				continue
			}
			i := str(cm["index"])
			if i == "" {
				i = itoa(n)
			}
			for _, f := range []string{"content", "reasoning_content"} {
				if _, ok := d[f].(string); ok {
					out = append(out, target{"c:" + i + ":" + f, d, f, false})
				}
			}
			if tcs, ok := d["tool_calls"].([]any); ok {
				for k, tc := range tcs {
					tm, _ := tc.(map[string]any)
					fn, _ := tm["function"].(map[string]any)
					if _, ok := fn["arguments"].(string); ok {
						j := str(tm["index"])
						if j == "" {
							j = itoa(k)
						}
						out = append(out, target{"t:" + i + ":" + j, fn, "arguments", true})
					}
				}
			}
		}
		return out
	}
	if strings.HasPrefix(typ, "response.") && strings.HasSuffix(typ, ".delta") {
		if _, ok := ev["delta"].(string); ok {
			key := "p:" + typ + ":" + str(ev["item_id"]) + ":" + str(ev["output_index"]) + ":" + str(ev["content_index"]) + ":" + str(ev["summary_index"])
			out = append(out, target{key, ev, "delta", strings.Contains(typ, "arguments")})
		}
	}
	return out
}

func itoa(n int) string { return strconv.Itoa(n) }

// terminates: the event ends what was held (a block, a choice, the stream).
func terminates(ev map[string]any) bool {
	typ, _ := ev["type"].(string)
	switch typ {
	case "content_block_stop", "message_delta", "message_stop":
		return true
	}
	if strings.HasPrefix(typ, "response.") && (strings.HasSuffix(typ, ".done") || typ == "response.completed" || typ == "response.failed" || typ == "response.incomplete") {
		return true
	}
	if chs, ok := ev["choices"].([]any); ok {
		for _, c := range chs {
			if cm, ok := c.(map[string]any); ok && cm["finish_reason"] != nil {
				return true
			}
		}
	}
	return false
}

type heldText struct {
	text string
	tmpl []byte // the last event of this key, to build a flush from
	name string // its SSE event name
}

// StreamRestorer restores tokens in a stream of SSE events, including the
// ones split across two events. Delta events are rewritten; other events
// have their strings restored whole.
type StreamRestorer struct {
	s    *Session
	held map[string]*heldText
}

// NewStreamRestorer starts a stream.
func (s *Session) NewStreamRestorer() *StreamRestorer {
	return &StreamRestorer{s: s, held: map[string]*heldText{}}
}

func hasTokenMark(raw string) bool {
	return strings.Contains(raw, tokOpen) || strings.Contains(raw, `«`) || strings.Contains(raw, `«`)
}

// Process returns the events to send in place of ev.
func (r *StreamRestorer) Process(ev SSEEvent) []SSEEvent {
	if !ev.HasData {
		return []SSEEvent{ev}
	}
	v, err := decodeJSON([]byte(ev.Data))
	obj, isObj := v.(map[string]any)
	if err != nil || !isObj {
		// [DONE] and anything else: the stream is ending or opaque.
		out := r.flush()
		if err != nil || hasTokenMark(ev.Data) {
			if err == nil {
				if b, e := encodeJSON(r.s.restoreWalk(v, "")); e == nil {
					ev.Data = string(b)
				}
			}
		}
		return append(out, ev)
	}
	var out []SSEEvent
	ts := targets(obj)
	if len(ts) > 0 {
		changed := false
		for _, t := range ts {
			cur, _ := t.m[t.field].(string)
			h := r.held[t.key]
			if h == nil && !strings.Contains(cur, tokOpen) && !strings.Contains(cur, "«") {
				continue // nothing held, nothing to restore
			}
			full := cur
			if h != nil {
				full = h.text + cur
			}
			emit, hold := Holdback(full)
			t.m[t.field] = r.restore(emit, t.esc)
			changed = true
			if hold != "" {
				// The template is the event as it will leave, with its field
				// still to be filled at flush time.
				r.held[t.key] = &heldText{text: hold, name: ev.name()}
			} else {
				delete(r.held, t.key)
			}
		}
		if len(r.held) > 0 {
			// Templates need the final shape of the event.
			b, _ := encodeJSON(obj)
			for _, h := range r.held {
				if h.tmpl == nil {
					h.tmpl = b
				}
			}
		}
		if changed {
			if b, e := encodeJSON(obj); e == nil {
				ev.Data = string(b)
			}
		}
		return []SSEEvent{ev}
	}
	if terminates(obj) {
		out = r.flush()
	}
	if hasTokenMark(ev.Data) {
		if b, e := encodeJSON(r.s.restoreWalk(obj, "")); e == nil {
			ev.Data = string(b)
		}
	}
	return append(out, ev)
}

func (r *StreamRestorer) restore(text string, esc bool) string {
	if esc {
		return r.s.restoreEscaped(text)
	}
	return r.s.Restore(text)
}

// Flush emits what is still held (end of stream).
func (r *StreamRestorer) Flush() []SSEEvent { return r.flush() }

func (r *StreamRestorer) flush() []SSEEvent {
	if len(r.held) == 0 {
		return nil
	}
	keys := make([]string, 0, len(r.held))
	for k := range r.held {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var out []SSEEvent
	for _, k := range keys {
		h := r.held[k]
		v, err := decodeJSON(h.tmpl)
		obj, _ := v.(map[string]any)
		if err != nil || obj == nil {
			continue
		}
		for _, t := range targets(obj) {
			if t.key == k {
				t.m[t.field] = r.restore(h.text, t.esc)
			} else {
				t.m[t.field] = ""
			}
		}
		b, _ := encodeJSON(obj)
		e := SSEEvent{Data: string(b), HasData: true}
		if h.name != "" {
			e.Raw = []string{"event: " + h.name}
		}
		out = append(out, e)
	}
	r.held = map[string]*heldText{}
	return out
}
