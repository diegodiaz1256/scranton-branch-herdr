package policy

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// parseYAML reads the YAML subset a policy file needs: block mappings and
// sequences, flow lists and maps ([a, b], {k: v}), quoted and plain scalars,
// block scalars (| and >), comments. No anchors, tags or multi-documents:
// those are errors, never silently misread. (The module has no YAML
// dependency and the box has no network, so this is deliberate and small.)
func parseYAML(src string) (any, error) {
	var lines []yline
	for n, raw := range strings.Split(strings.ReplaceAll(src, "\r\n", "\n"), "\n") {
		if strings.Contains(raw, "\t") && strings.TrimLeft(raw, " ") != strings.TrimLeft(raw, " \t") {
			return nil, fmt.Errorf("line %d: tabs cannot indent", n+1)
		}
		lines = append(lines, yline{n + 1, indentOf(raw), raw})
	}
	p := &yparser{lines: lines}
	p.skipBlank()
	if p.done() {
		return nil, fmt.Errorf("empty document")
	}
	if strings.TrimSpace(p.cur().raw) == "---" {
		p.i++
		p.skipBlank()
	}
	v, err := p.block(p.cur().indent)
	if err != nil {
		return nil, err
	}
	p.skipBlank()
	if !p.done() {
		return nil, fmt.Errorf("line %d: unexpected content (wrong indentation?)", p.cur().no)
	}
	return v, nil
}

type yline struct {
	no, indent int
	raw        string
}

func indentOf(s string) int { return len(s) - len(strings.TrimLeft(s, " ")) }

type yparser struct {
	lines []yline
	i     int
}

func (p *yparser) done() bool { return p.i >= len(p.lines) }
func (p *yparser) cur() yline { return p.lines[p.i] }
func (p *yparser) skipBlank() {
	for !p.done() {
		t := strings.TrimSpace(stripComment(p.cur().raw))
		if t != "" {
			return
		}
		p.i++
	}
}

// stripComment removes a trailing # comment outside quotes.
func stripComment(s string) string {
	var q rune
	for i, r := range s {
		switch {
		case q != 0:
			if r == q {
				q = 0
			}
		case r == '"' || r == '\'':
			q = r
		case r == '#' && (i == 0 || s[i-1] == ' '):
			return s[:i]
		}
	}
	return s
}

func (p *yparser) block(indent int) (any, error) {
	l := p.cur()
	body := strings.TrimSpace(stripComment(l.raw))
	if body == "-" || strings.HasPrefix(body, "- ") {
		return p.seq(indent)
	}
	return p.mapping(indent)
}

func (p *yparser) seq(indent int) ([]any, error) {
	out := []any{}
	for {
		p.skipBlank()
		if p.done() || p.cur().indent != indent {
			if !p.done() && p.cur().indent > indent {
				return nil, fmt.Errorf("line %d: bad indentation", p.cur().no)
			}
			return out, nil
		}
		l := p.cur()
		body := strings.TrimSpace(stripComment(l.raw))
		if body != "-" && !strings.HasPrefix(body, "- ") {
			return out, nil
		}
		rest := strings.TrimSpace(strings.TrimPrefix(body, "-"))
		switch {
		case rest == "":
			p.i++
			p.skipBlank()
			if p.done() || p.cur().indent <= indent {
				out = append(out, nil)
				continue
			}
			v, err := p.block(p.cur().indent)
			if err != nil {
				return nil, err
			}
			out = append(out, v)
		case isKeyLine(rest):
			// "- key: v" opens a mapping whose other keys sit at indent+2.
			after := l.raw[indent+1:]
			col := indent + 1 + (len(after) - len(strings.TrimLeft(after, " ")))
			p.lines[p.i] = yline{l.no, col, strings.Repeat(" ", col) + rest}
			v, err := p.mapping(col)
			if err != nil {
				return nil, err
			}
			out = append(out, v)
		default:
			p.i++
			rest = p.joinFlow(rest)
			v, err := scalar(rest, l.no)
			if err != nil {
				return nil, err
			}
			out = append(out, v)
		}
	}
}

// isKeyLine: "key: value" or "key:" (not a quoted scalar or a flow value).
func isKeyLine(s string) bool {
	if s == "" || s[0] == '[' || s[0] == '{' || s[0] == '"' || s[0] == '\'' {
		return false
	}
	i := strings.Index(s, ":")
	return i > 0 && (i == len(s)-1 || s[i+1] == ' ')
}

func (p *yparser) mapping(indent int) (map[string]any, error) {
	out := map[string]any{}
	for {
		p.skipBlank()
		if p.done() || p.cur().indent < indent {
			return out, nil
		}
		l := p.cur()
		if l.indent > indent {
			return nil, fmt.Errorf("line %d: bad indentation", l.no)
		}
		body := strings.TrimSpace(stripComment(l.raw))
		if body == "-" || strings.HasPrefix(body, "- ") {
			return out, nil
		}
		if !isKeyLine(body) {
			return nil, fmt.Errorf("line %d: expected \"key: value\", got %q", l.no, trunc(body, 40))
		}
		i := strings.Index(body, ":")
		key := strings.TrimSpace(body[:i])
		if k, err := unquote(key); err == nil {
			key = k
		}
		if _, dup := out[key]; dup {
			return nil, fmt.Errorf("line %d: key %q twice", l.no, key)
		}
		rest := strings.TrimSpace(body[i+1:])
		p.i++
		switch {
		case rest == "|" || rest == ">" || rest == "|-" || rest == ">-":
			out[key] = p.blockScalar(indent, rest[0] == '>', strings.HasSuffix(rest, "-"))
		case rest == "":
			p.skipBlank()
			switch {
			case p.done() || p.cur().indent < indent || (p.cur().indent == indent && !strings.HasPrefix(strings.TrimSpace(p.cur().raw), "-")):
				out[key] = nil
			default:
				v, err := p.block(p.cur().indent)
				if err != nil {
					return nil, err
				}
				out[key] = v
			}
		default:
			rest = p.joinFlow(rest)
			v, err := scalar(rest, l.no)
			if err != nil {
				return nil, err
			}
			out[key] = v
		}
	}
}

// flowDepth is how many [ or { a flow value leaves open (quotes respected).
func flowDepth(s string) int {
	d := 0
	var q rune
	for _, r := range s {
		switch {
		case q != 0:
			if r == q {
				q = 0
			}
		case r == '"' || r == '\'':
			q = r
		case r == '[' || r == '{':
			d++
		case r == ']' || r == '}':
			d--
		}
	}
	return d
}

// joinFlow: a [..] or {..} value may span lines; take the following lines
// (comments dropped) until its brackets balance. Unbalanced at the end of
// the file stays as is, and the flow parser reports the missing bracket.
func (p *yparser) joinFlow(rest string) string {
	if rest == "" || (rest[0] != '[' && rest[0] != '{') {
		return rest
	}
	for flowDepth(rest) > 0 && !p.done() {
		rest += " " + strings.TrimSpace(stripComment(p.cur().raw))
		p.i++
	}
	return rest
}

// blockScalar reads the indented lines under "key: |" (or ">", folded).
func (p *yparser) blockScalar(parent int, fold, strip bool) string {
	var raw []string
	ind := -1
	for !p.done() {
		l := p.cur()
		if strings.TrimSpace(l.raw) == "" {
			raw = append(raw, "")
			p.i++
			continue
		}
		if l.indent <= parent {
			break
		}
		if ind < 0 {
			ind = l.indent
		}
		if l.indent < ind {
			break
		}
		raw = append(raw, l.raw[ind:])
		p.i++
	}
	for len(raw) > 0 && raw[len(raw)-1] == "" {
		raw = raw[:len(raw)-1]
	}
	sep := "\n"
	if fold {
		sep = " "
	}
	s := strings.Join(raw, sep)
	if !strip {
		s += "\n"
	}
	return s
}

func unquote(s string) (string, error) {
	switch {
	case len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"':
		var out string
		if err := json.Unmarshal([]byte(s), &out); err != nil {
			return "", err
		}
		return out, nil
	case len(s) >= 2 && s[0] == '\'' && s[len(s)-1] == '\'':
		return strings.ReplaceAll(s[1:len(s)-1], "''", "'"), nil
	}
	return s, fmt.Errorf("not quoted")
}

func scalar(s string, no int) (any, error) {
	s = strings.TrimSpace(s)
	switch {
	case s == "":
		return nil, nil
	case s[0] == '&' || s[0] == '*' || s[0] == '!':
		return nil, fmt.Errorf("line %d: anchors, aliases and tags are not supported", no)
	case s[0] == '[' || s[0] == '{':
		v, rest, err := flow(s, no)
		if err != nil {
			return nil, err
		}
		if strings.TrimSpace(rest) != "" {
			return nil, fmt.Errorf("line %d: text after the closing bracket", no)
		}
		return v, nil
	case s[0] == '"' || s[0] == '\'':
		v, err := unquote(s)
		if err != nil {
			return nil, fmt.Errorf("line %d: bad quoted string", no)
		}
		return v, nil
	}
	return plain(s), nil
}

func plain(s string) any {
	switch s {
	case "true", "True", "TRUE":
		return true
	case "false", "False", "FALSE":
		return false
	case "null", "Null", "NULL", "~":
		return nil
	}
	if n, err := strconv.Atoi(s); err == nil && !(len(s) > 1 && s[0] == '0') {
		return n
	}
	return s
}

// flow parses "[a, b]" or "{k: v}" and returns what follows it.
func flow(s string, no int) (any, string, error) {
	s = strings.TrimLeft(s, " ")
	if s == "" {
		return nil, "", fmt.Errorf("line %d: unterminated bracket", no)
	}
	switch s[0] {
	case '[':
		out := []any{}
		s = strings.TrimLeft(s[1:], " ")
		for {
			if s == "" {
				return nil, "", fmt.Errorf("line %d: missing ]", no)
			}
			if s[0] == ']' {
				return out, s[1:], nil
			}
			v, rest, err := flowItem(s, no, "],")
			if err != nil {
				return nil, "", err
			}
			out = append(out, v)
			s = strings.TrimLeft(strings.TrimPrefix(strings.TrimLeft(rest, " "), ","), " ")
		}
	case '{':
		out := map[string]any{}
		s = strings.TrimLeft(s[1:], " ")
		for {
			if s == "" {
				return nil, "", fmt.Errorf("line %d: missing }", no)
			}
			if s[0] == '}' {
				return out, s[1:], nil
			}
			k, rest, err := flowItem(s, no, ":}")
			if err != nil {
				return nil, "", err
			}
			rest = strings.TrimLeft(rest, " ")
			if rest == "" || rest[0] != ':' {
				return nil, "", fmt.Errorf("line %d: expected ':' in {…}", no)
			}
			v, rest2, err := flowItem(strings.TrimLeft(rest[1:], " "), no, ",}")
			if err != nil {
				return nil, "", err
			}
			out[fmt.Sprint(k)] = v
			s = strings.TrimLeft(strings.TrimPrefix(strings.TrimLeft(rest2, " "), ","), " ")
		}
	}
	return nil, "", fmt.Errorf("line %d: bad flow value", no)
}

func flowItem(s string, no int, stop string) (any, string, error) {
	s = strings.TrimLeft(s, " ")
	if s == "" {
		return nil, "", fmt.Errorf("line %d: missing value", no)
	}
	switch s[0] {
	case '[', '{':
		return flow(s, no)
	case '"', '\'':
		q := s[0]
		for i := 1; i < len(s); i++ {
			if s[i] == '\\' && q == '"' {
				i++
				continue
			}
			if s[i] == q {
				if q == '\'' && i+1 < len(s) && s[i+1] == '\'' {
					i++
					continue
				}
				v, err := unquote(s[:i+1])
				if err != nil {
					return nil, "", fmt.Errorf("line %d: bad quoted string", no)
				}
				return v, s[i+1:], nil
			}
		}
		return nil, "", fmt.Errorf("line %d: unterminated string", no)
	}
	i := strings.IndexAny(s, stop)
	if i < 0 {
		i = len(s)
	}
	return plain(strings.TrimSpace(s[:i])), s[i:], nil
}

func trunc(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
