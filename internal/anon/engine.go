package anon

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// Actions per entity.
const (
	Pseudonymize = "pseudonymize" // reversible: «PERSON_3», restored in the model's answers
	Mask         = "mask"         // irreversible: [REDACTED:email]
	Generalize   = "generalize"   // irreversible, keeps the coarse part (a /24, a domain, the last 4 digits)
	Block        = "block"        // the request is refused
	Allow        = "allow"        // left alone (the entity's detector is off)
)

// ValidAction reports whether a is one of the actions.
func ValidAction(a string) bool {
	switch a {
	case Pseudonymize, Mask, Generalize, Block, Allow:
		return true
	}
	return false
}

// Term is one dictionary entry (people, customers, codenames, systems).
type Term struct {
	Value   string   `json:"value"`
	Aliases []string `json:"aliases,omitempty"`
	Entity  string   `json:"entity,omitempty"` // default "term"
}

// Regex is a custom detector.
type Regex struct {
	Name    string `json:"name"`    // the entity name (token prefix)
	Pattern string `json:"pattern"` // Go (RE2) syntax
}

// Rules is what a level asks of the gateway.
type Rules struct {
	// Actions: entity -> action. Missing entities use Default.
	Actions map[string]string `json:"actions,omitempty"`
	Default string            `json:"default,omitempty"` // default pseudonymize
	Terms   []Term            `json:"terms,omitempty"`
	Regexes []Regex           `json:"regexes,omitempty"`
	// Secrets: exact values that must never leave (the vault's).
	Secrets []string `json:"-"`
	// Allow: values and domains that are public and left alone (public
	// e-mail domains, the company's own support address...).
	Allow []string `json:"allow,omitempty"`
	// Hosts: the company's internal hosts and URLs (hosts.go).
	Hosts *HostRules `json:"hosts,omitempty"`
	// Reserved: tokens no value is ever given (the examples a policy's own
	// text cites, such as «PERSON_3»): an agent that copies an example never
	// gets a real value back in its place.
	Reserved []string `json:"-"`
}

type termInfo struct{ entity, canon string }
type customRe struct {
	entity string
	re     *regexp.Regexp
}

// Engine is a compiled Rules.
type Engine struct {
	rules   Rules
	off     map[string]bool
	secrets []string
	allow   map[string]bool
	custom  []customRe
	terms   map[string]*termInfo // lowercase spelling -> term
	termRe  *regexp.Regexp
	hosts   *hostDetector
	hostEnt map[string]bool // the entities hosts.go makes
	reserve map[string]bool
}

// NewEngine compiles rules. A bad custom regex is an error.
func NewEngine(r Rules) (*Engine, error) {
	e := &Engine{rules: r, off: map[string]bool{}, terms: map[string]*termInfo{}, allow: map[string]bool{}, hostEnt: map[string]bool{}, reserve: map[string]bool{}}
	for _, t := range r.Reserved {
		e.reserve[t] = true
	}
	if r.Hosts != nil && len(r.Hosts.Internal) > 0 {
		hd, err := newHostDetector(*r.Hosts)
		if err != nil {
			return nil, err
		}
		e.hosts = hd
		for _, ent := range hd.entities() {
			e.hostEnt[ent] = true
		}
	}
	for ent, a := range r.Actions {
		if !ValidAction(a) {
			return nil, fmt.Errorf("entity %s: unknown action %q", ent, a)
		}
		if a == Allow {
			e.off[ent] = true
		}
	}
	if r.Default != "" && !ValidAction(r.Default) {
		return nil, fmt.Errorf("unknown default action %q", r.Default)
	}
	for _, s := range r.Secrets {
		if len(s) >= 6 { // a short value would eat ordinary words
			e.secrets = append(e.secrets, s)
		}
	}
	sort.Slice(e.secrets, func(i, j int) bool { return len(e.secrets[i]) > len(e.secrets[j]) })
	for _, a := range r.Allow {
		e.allow[strings.ToLower(strings.TrimSpace(a))] = true
	}
	for _, c := range r.Regexes {
		re, err := regexp.Compile(c.Pattern)
		if err != nil {
			return nil, fmt.Errorf("regex %q: %w", c.Name, err)
		}
		if !entityRe.MatchString(c.Name) {
			return nil, fmt.Errorf("regex name %q: use letters, digits and _ (starting with a letter)", c.Name)
		}
		e.custom = append(e.custom, customRe{strings.ToLower(c.Name), re})
	}
	var alts []string
	for _, t := range r.Terms {
		ent := strings.ToLower(strings.TrimSpace(t.Entity))
		if ent == "" {
			ent = "term"
		}
		if !entityRe.MatchString(ent) {
			return nil, fmt.Errorf("term %q: bad entity %q", t.Value, t.Entity)
		}
		for _, sp := range append([]string{t.Value}, t.Aliases...) {
			sp = strings.TrimSpace(sp)
			if sp == "" {
				continue
			}
			k := strings.ToLower(sp)
			if _, dup := e.terms[k]; !dup {
				e.terms[k] = &termInfo{ent, t.Value}
				alts = append(alts, regexp.QuoteMeta(sp))
			}
		}
	}
	if len(alts) > 0 {
		sort.Slice(alts, func(i, j int) bool { return len(alts[i]) > len(alts[j]) })
		re, err := regexp.Compile(`(?i)` + strings.Join(alts, "|"))
		if err != nil {
			return nil, err
		}
		re.Longest()
		e.termRe = re
	}
	return e, nil
}

var entityRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{0,23}$`)

func (e *Engine) allowed(v string) bool {
	v = strings.ToLower(v)
	if e.allow[v] {
		return true
	}
	if i := strings.LastIndexByte(v, '@'); i >= 0 {
		return e.allow[v[i+1:]]
	}
	return false
}

func (e *Engine) action(entity string) string {
	if a, ok := e.rules.Actions[entity]; ok {
		return a
	}
	if e.hostEnt[entity] { // "host" sets every kind of host at once
		if a, ok := e.rules.Actions[EntHost]; ok {
			return a
		}
	}
	if e.rules.Default != "" {
		return e.rules.Default
	}
	return Pseudonymize
}

// Result says what one Anonymize call did. Values are never in it.
type Result struct {
	Counts  map[string]int // entity -> how many spans were replaced
	Blocked []string       // entities whose action is block (sorted, unique)
}

func (r *Result) add(ent string) {
	if r.Counts == nil {
		r.Counts = map[string]int{}
	}
	r.Counts[ent]++
}

// Merge adds o's counts.
func (r *Result) Merge(o Result) {
	for k, v := range o.Counts {
		if r.Counts == nil {
			r.Counts = map[string]int{}
		}
		r.Counts[k] += v
	}
	for _, b := range o.Blocked {
		r.block(b)
	}
}

func (r *Result) block(ent string) {
	for _, b := range r.Blocked {
		if b == ent {
			return
		}
	}
	r.Blocked = append(r.Blocked, ent)
	sort.Strings(r.Blocked)
}

// Total is the number of replaced spans.
func (r Result) Total() int {
	n := 0
	for _, v := range r.Counts {
		n += v
	}
	return n
}

// Session holds the reversible mapping of one agent: the same value always
// gets the same token (prompt caching keeps working) and numbers are never
// reused. It is persisted so a resumed session keeps its tokens.
type Session struct {
	mu    sync.Mutex
	eng   *Engine
	path  string
	fwd   map[string]string // entity\x00canonical -> token
	rev   map[string]string // token -> value
	next  map[string]int
	dirty bool
	// ns: tokens are «NS-ENTITY_N» (NewSessionNS), a shape the plain
	// sessions' tokenRe never matches: an agent's gateway leaves them alone.
	ns    string
	nsRe  *regexp.Regexp
	label map[string]string // token -> label (AnonymizeLabeled)
}

// NewSession loads (or starts) the mapping kept at path ("" : memory only).
// The file holds real values: 0600, in a folder agents cannot read.
func NewSession(e *Engine, path string) (*Session, error) { return NewSessionNS(e, path, "") }

var nsRe = regexp.MustCompile(`^[A-Z][A-Z0-9]{0,11}$`)

// NewSessionNS is NewSession whose tokens are «NS-ENTITY_N»: its own
// namespace, never restored by a plain session (an agent's gateway) and
// never confused with one of its tokens.
func NewSessionNS(e *Engine, path, ns string) (*Session, error) {
	s := &Session{eng: e, path: path, fwd: map[string]string{}, rev: map[string]string{}, next: map[string]int{}, label: map[string]string{}}
	if ns != "" {
		if !nsRe.MatchString(ns) {
			return nil, fmt.Errorf("token namespace %q: A-Z and digits", ns)
		}
		s.ns = ns
		s.nsRe = regexp.MustCompile(tokOpen + ns + `-[A-Z][A-Z0-9_]*_[0-9]+` + tokClose)
	}
	if path == "" {
		return s, nil
	}
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	var f struct {
		Next    map[string]int    `json:"next"`
		Entries map[string]string `json:"entries"`          // token -> "entity\x00value"
		Labels  map[string]string `json:"labels,omitempty"` // token -> label
	}
	if err := json.Unmarshal(b, &f); err != nil {
		return nil, fmt.Errorf("mapping %s: %w", path, err)
	}
	for tok, kv := range f.Entries {
		if i := strings.IndexByte(kv, 0); i > 0 {
			s.fwd[kv] = tok
			s.rev[tok] = kv[i+1:]
		}
	}
	if f.Next != nil {
		s.next = f.Next
	}
	for tok, l := range f.Labels {
		if _, ok := s.rev[tok]; ok {
			s.label[tok] = l
		}
	}
	return s, nil
}

// SetEngine swaps the rules (a new policy) and keeps the mapping: every
// value keeps its token, so the model's context stays consistent.
func (s *Session) SetEngine(e *Engine) {
	s.mu.Lock()
	s.eng = e
	s.mu.Unlock()
}

// Has: does the mapping hold this token?
func (s *Session) Has(token string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.rev[token]
	return ok
}

// FindTokens lists the restorable token shapes in text («PERSON_3»,
// «MAIL-EMAIL_1»), unique, in order.
func FindTokens(text string) []string {
	var out []string
	seen := map[string]bool{}
	for _, t := range anyTokenRe.FindAllString(text, -1) {
		if !seen[t] {
			seen[t] = true
			out = append(out, t)
		}
	}
	return out
}

var anyTokenRe = regexp.MustCompile(tokOpen + `(?:[A-Z][A-Z0-9]{0,11}-)?[A-Z][A-Z0-9_]*_[0-9]+` + tokClose)

// Save writes the mapping if it changed.
func (s *Session) Save() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.saveLocked()
}

func (s *Session) saveLocked() error {
	if s.path == "" || !s.dirty {
		return nil
	}
	f := struct {
		Next    map[string]int    `json:"next"`
		Entries map[string]string `json:"entries"`
		Labels  map[string]string `json:"labels,omitempty"`
	}{s.next, map[string]string{}, s.label}
	for k, tok := range s.fwd {
		f.Entries[tok] = k
	}
	b, _ := json.Marshal(f)
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, s.path); err != nil {
		return err
	}
	s.dirty = false
	return nil
}

// Size is how many values the mapping holds.
func (s *Session) Size() int { s.mu.Lock(); defer s.mu.Unlock(); return len(s.rev) }

const (
	tokOpen  = "«"
	tokClose = "»"
)

var tokenRe = regexp.MustCompile(tokOpen + `[A-Z][A-Z0-9_]*_[0-9]+` + tokClose)

func (s *Session) tokenFor(entity, value string) string {
	key := entity + "\x00" + value
	if t, ok := s.fwd[key]; ok {
		return t
	}
	ns := ""
	if s.ns != "" {
		ns = s.ns + "-"
	}
	var t string
	for {
		s.next[entity]++
		t = tokOpen + ns + strings.ToUpper(entity) + "_" + strconv.Itoa(s.next[entity]) + tokClose
		if !s.eng.reserve[t] {
			break
		}
	}
	s.fwd[key] = t
	s.rev[t] = value
	s.dirty = true
	return t
}

// Anonymize replaces the sensitive spans of text.
func (s *Session) Anonymize(text string) (string, Result) { return s.anonymize(text, "", nil) }

// AnonymizeLabeled is Anonymize that also labels each token it writes (the
// zone a value came from): a token already labelled gets keep(old, label).
func (s *Session) AnonymizeLabeled(text, label string, keep func(old, cur string) string) (string, Result) {
	return s.anonymize(text, label, keep)
}

func (s *Session) anonymize(text, label string, keep func(old, cur string) string) (string, Result) {
	var res Result
	if text == "" {
		return text, res
	}
	// What the model gave us earlier (our own tokens, restored then sent back
	// by the CLI) is plain text again: nothing to protect in a token.
	s.mu.Lock()
	eng := s.eng
	s.mu.Unlock()
	ms := eng.detect(text)
	if len(ms) == 0 {
		return text, res
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var b strings.Builder
	last := 0
	for _, m := range ms {
		v := text[m.start:m.end]
		act := eng.action(m.entity)
		b.WriteString(text[last:m.start])
		last = m.end
		switch act {
		case Block:
			res.block(m.entity)
			res.add(m.entity)
			b.WriteString(v)
		case Mask:
			res.add(m.entity)
			b.WriteString("[REDACTED:" + m.entity + "]")
		case Generalize:
			res.add(m.entity)
			b.WriteString(generalize(m.entity, v))
		case Allow:
			b.WriteString(v)
		default:
			res.add(m.entity)
			canon := v
			if m.canon != "" {
				canon = m.canon
			}
			t := s.tokenFor(m.entity, canon)
			if label != "" {
				nl := label
				if old, ok := s.label[t]; ok && keep != nil {
					nl = keep(old, label)
				}
				if s.label[t] != nl {
					s.label[t], s.dirty = nl, true
				}
			}
			b.WriteString(t)
		}
	}
	b.WriteString(text[last:])
	_ = s.saveLocked()
	return b.String(), res
}

// Restore puts the real values back in place of the tokens it knows. Tokens
// it does not know (the model made one up) stay as they are.
func (s *Session) Restore(text string) string {
	out, _ := s.RestoreWhere(text, nil)
	return out
}

// RestoreWhere is Restore for the tokens whose label ok accepts (nil: all),
// and how many it put back. A token it does not restore stays as it is.
func (s *Session) RestoreWhere(text string, ok func(label string) bool) (string, int) {
	if !strings.Contains(text, tokOpen) {
		return text, 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	re := tokenRe
	if s.nsRe != nil {
		re = s.nsRe
	}
	n := 0
	out := re.ReplaceAllStringFunc(text, func(t string) string {
		v, known := s.rev[t]
		if !known || (ok != nil && !ok(s.label[t])) {
			return t
		}
		n++
		return v
	})
	return out, n
}

// maxTokenLen bounds how much of a possible token is held back in a stream.
const maxTokenLen = 48

// Holdback splits text into what is safe to emit and a trailing piece that
// may be the start of a token whose end comes in the next chunk.
func Holdback(text string) (emit, hold string) {
	i := strings.LastIndex(text, tokOpen)
	if i < 0 || strings.Contains(text[i:], tokClose) || len(text)-i > maxTokenLen {
		return text, ""
	}
	return text[:i], text[i:]
}

// generalize keeps the coarse, low-risk part of a value.
func generalize(entity, v string) string {
	switch entity {
	case EntEmail:
		if i := strings.LastIndexByte(v, '@'); i >= 0 {
			return "<user>@" + v[i+1:]
		}
	case EntIP:
		if p := strings.Split(v, "."); len(p) == 4 {
			return p[0] + "." + p[1] + "." + p[2] + ".x"
		}
		return "<ipv6>"
	case EntPhone:
		d := digitsOf(v)
		if strings.HasPrefix(strings.TrimSpace(v), "+") && len(d) > 4 {
			return "+" + d[:2] + " ***"
		}
		return "<phone>"
	case EntCard:
		d := digitsOf(v)
		if len(d) >= 4 {
			return "**** **** **** " + d[len(d)-4:]
		}
	case EntIBAN:
		c := strings.ToUpper(strings.ReplaceAll(v, " ", ""))
		if len(c) >= 4 {
			return c[:2] + "** **** ****"
		}
	case EntNational:
		return "<national id>"
	case EntPerson:
		return "<a person>"
	case EntSecret:
		return "<secret>"
	}
	return "<" + entity + ">"
}
