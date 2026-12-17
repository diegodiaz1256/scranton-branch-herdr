// Package anon finds personal and policy-defined sensitive values in text and
// swaps them for stable placeholders («PERSON_3»), reversibly or not, per
// entity. It is the core of the AI gateway (internal/aigw): the model only
// sees placeholders, the CLI keeps working with the real values.
//
// Detection is local, deterministic and conservative: checksummed detectors
// (IBAN mod 97, cards Luhn, Spanish DNI/NIE letters), explicit dictionaries
// from the policy, vault secret values and credential-shaped strings.
package anon

import (
	"regexp"
	"sort"
	"strings"
	"unicode"
)

// Built-in entity names. Dictionary entries and custom regexes bring their own.
const (
	EntEmail    = "email"
	EntPhone    = "phone"
	EntIBAN     = "iban"
	EntCard     = "card"
	EntNational = "national_id"
	EntIP       = "ip"
	EntSecret   = "secret"
	EntPerson   = "person"
	EntOrg      = "org"
)

// BuiltinEntities are the detectors that need no configuration.
var BuiltinEntities = []string{EntEmail, EntPhone, EntIBAN, EntCard, EntNational, EntIP, EntSecret, EntPerson}

// match is one detected span.
type match struct {
	start, end int
	entity     string
	canon      string // the dictionary term it stands for ("" : the matched text itself)
	prio       int    // higher wins an overlap at equal start
	rule       string // what found it (policy explain)
}

var (
	reEmail  = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9\-]+(?:\.[A-Za-z0-9\-]+)*\.[A-Za-z]{2,}`)
	rePhoneI = regexp.MustCompile(`(?:\+|\b00)\d{1,3}[ .\-]?(?:\(\d{1,4}\)[ .\-]?)?\d{1,4}(?:[ .\-]?\d{2,4}){1,4}`)
	rePhoneS = regexp.MustCompile(`\b[6-9]\d{2}[ .\-]?\d{3}[ .\-]?\d{3}\b`)
	reIBAN   = regexp.MustCompile(`\b[A-Z]{2}\d{2}(?: ?[A-Z0-9]{4}){2,7}(?: ?[A-Z0-9]{1,4})?\b`)
	reCard   = regexp.MustCompile(`\b\d(?:[ \-]?\d){12,18}\b`)
	reDNI    = regexp.MustCompile(`\b\d{8}[ \-]?[A-Za-z]\b`)
	reNIE    = regexp.MustCompile(`\b[XYZxyz][ \-]?\d{7}[ \-]?[A-Za-z]\b`)
	reSSN    = regexp.MustCompile(`\b\d{3}-\d{2}-\d{4}\b`)
	reIPv4   = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}\b`)
	reIPv6   = regexp.MustCompile(`\b(?:[0-9A-Fa-f]{1,4}:){7}[0-9A-Fa-f]{1,4}\b`)
	rePerson = regexp.MustCompile(`\b(?:Mr|Mrs|Ms|Miss|Dr|Prof|Sr|Sra|Srta|Don|Doña|Dña|D|Dª)\.? ` +
		`\p{Lu}[\p{L}'\-]+(?: \p{Lu}[\p{L}'\-]+){0,2}`)
	reSecrets = regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----[\s\S]*?-----END [A-Z ]*PRIVATE KEY-----` +
		`|\bsk-ant-[A-Za-z0-9_\-]{20,}` +
		`|\bsk-(?:proj-)?[A-Za-z0-9_\-]{32,}` +
		`|\bAKIA[0-9A-Z]{16}\b` +
		`|\bgh[pousr]_[A-Za-z0-9]{36,}` +
		`|\bgithub_pat_[A-Za-z0-9_]{50,}` +
		`|\bxox[baprs]-[A-Za-z0-9\-]{10,}` +
		`|\bAIza[0-9A-Za-z_\-]{35}\b` +
		`|\beyJ[A-Za-z0-9_\-]{8,}\.eyJ[A-Za-z0-9_\-]{8,}\.[A-Za-z0-9_\-]{8,}` +
		`|\b(?:password|passwd|secret|api[_-]?key|token)\s*[=:]\s*["']?[^\s"']{8,}`)
)

func digitsOf(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func luhn(d string) bool {
	if len(d) < 13 || len(d) > 19 {
		return false
	}
	sum, alt := 0, false
	for i := len(d) - 1; i >= 0; i-- {
		n := int(d[i] - '0')
		if alt {
			n *= 2
			if n > 9 {
				n -= 9
			}
		}
		sum += n
		alt = !alt
	}
	return sum%10 == 0
}

// ibanOK is the ISO 13616 mod-97 check.
func ibanOK(s string) bool {
	s = strings.ToUpper(strings.ReplaceAll(s, " ", ""))
	if len(s) < 15 || len(s) > 34 {
		return false
	}
	r := s[4:] + s[:4]
	rem := 0
	for _, c := range r {
		switch {
		case c >= '0' && c <= '9':
			rem = (rem*10 + int(c-'0')) % 97
		case c >= 'A' && c <= 'Z':
			rem = (rem*100 + int(c-'A') + 10) % 97
		default:
			return false
		}
	}
	return rem == 1
}

const dniLetters = "TRWAGMYFPDXBNJZSQVHLCKE"

func dniOK(s string) bool {
	s = strings.ToUpper(strings.NewReplacer(" ", "", "-", "").Replace(s))
	if len(s) != 9 {
		return false
	}
	n := 0
	for _, c := range s[:8] {
		if c < '0' || c > '9' {
			return false
		}
		n = n*10 + int(c-'0')
	}
	return dniLetters[n%23] == s[8]
}

func nieOK(s string) bool {
	s = strings.ToUpper(strings.NewReplacer(" ", "", "-", "").Replace(s))
	if len(s) != 9 {
		return false
	}
	pre := map[byte]string{'X': "0", 'Y': "1", 'Z': "2"}[s[0]]
	if pre == "" {
		return false
	}
	return dniOK(pre + s[1:])
}

func ssnOK(s string) bool {
	a := s[:3]
	return a != "000" && a != "666" && a[0] != '9' && s[4:6] != "00" && s[7:] != "0000"
}

func ipv4OK(s string) bool {
	parts := strings.Split(s, ".")
	if len(parts) != 4 {
		return false
	}
	for _, p := range parts {
		if len(p) > 3 || (len(p) > 1 && p[0] == '0') {
			return false
		}
		n := 0
		for _, c := range p {
			n = n*10 + int(c-'0')
		}
		if n > 255 {
			return false
		}
	}
	// Loopback, unspecified and the all-ones/zeros are not anybody's address.
	return !strings.HasPrefix(s, "127.") && s != "0.0.0.0" && s != "255.255.255.255"
}

func isWordRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' }

// boundaryOK: the span [a,b) is not inside a longer word.
func boundaryOK(s string, a, b int) bool {
	if a > 0 {
		r := []rune(s[max(0, a-4):a])
		if len(r) > 0 && isWordRune(r[len(r)-1]) {
			return false
		}
	}
	if b < len(s) {
		for _, r := range s[b:] {
			return !isWordRune(r)
		}
	}
	return true
}

// detect lists the matches of every enabled entity. enabled(entity) says
// whether an entity is turned off ("allow" in the rules).
func (e *Engine) detect(s string) []match {
	var out []match
	on := func(ent string) bool { return !e.off[ent] }
	add := func(re *regexp.Regexp, ent string, prio int, ok func(string) bool, rule string) {
		if !on(ent) {
			return
		}
		for _, loc := range re.FindAllStringIndex(s, -1) {
			t := s[loc[0]:loc[1]]
			if ok != nil && !ok(t) {
				continue
			}
			out = append(out, match{start: loc[0], end: loc[1], entity: ent, prio: prio, rule: rule})
		}
	}
	add(reSecrets, EntSecret, 90, nil, "built-in: credential pattern")
	if on(EntSecret) {
		for _, v := range e.secrets {
			for from := 0; ; {
				i := strings.Index(s[from:], v)
				if i < 0 {
					break
				}
				out = append(out, match{start: from + i, end: from + i + len(v), entity: EntSecret, prio: 100, rule: "a vault secret's value"})
				from += i + len(v)
			}
		}
	}
	add(reEmail, EntEmail, 50, func(t string) bool { return !e.allowed(t) }, "built-in: e-mail")
	add(reIBAN, EntIBAN, 70, ibanOK, "built-in: IBAN (mod 97)")
	add(reCard, EntCard, 60, func(t string) bool { return luhn(digitsOf(t)) }, "built-in: card number (Luhn)")
	add(reDNI, EntNational, 65, dniOK, "built-in: DNI (letter checked)")
	add(reNIE, EntNational, 65, nieOK, "built-in: NIE (letter checked)")
	add(reSSN, EntNational, 65, ssnOK, "built-in: SSN")
	add(rePhoneI, EntPhone, 40, func(t string) bool { n := len(digitsOf(t)); return n >= 8 && n <= 15 }, "built-in: international phone")
	add(rePhoneS, EntPhone, 30, nil, "built-in: Spanish phone")
	add(reIPv4, EntIP, 45, func(t string) bool { return ipv4OK(t) && !e.allowed(t) }, "built-in: IPv4")
	add(reIPv6, EntIP, 45, nil, "built-in: IPv6")
	add(rePerson, EntPerson, 20, nil, "built-in: title and name")
	for _, c := range e.custom {
		if e.off[c.entity] {
			continue
		}
		for _, loc := range c.re.FindAllStringIndex(s, -1) {
			if loc[1] > loc[0] {
				out = append(out, match{start: loc[0], end: loc[1], entity: c.entity, prio: 80, rule: "regex " + c.entity})
			}
		}
	}
	if e.hosts != nil {
		out = append(out, e.hosts.detect(s, e.allowed, e.off)...)
	}
	if e.termRe != nil {
		for _, loc := range e.termRe.FindAllStringIndex(s, -1) {
			if !boundaryOK(s, loc[0], loc[1]) {
				continue
			}
			t := e.terms[strings.ToLower(s[loc[0]:loc[1]])]
			if t == nil || e.off[t.entity] {
				continue
			}
			out = append(out, match{start: loc[0], end: loc[1], entity: t.entity, canon: t.canon, prio: 85, rule: "dictionary (" + t.entity + ")"})
		}
	}
	return resolve(out)
}

// resolve drops overlaps: the earliest start wins, then priority, then length.
func resolve(ms []match) []match {
	sort.SliceStable(ms, func(i, j int) bool {
		a, b := ms[i], ms[j]
		if a.start != b.start {
			return a.start < b.start
		}
		if a.prio != b.prio {
			return a.prio > b.prio
		}
		return a.end > b.end
	})
	var out []match
	end := -1
	for _, m := range ms {
		if m.start < end {
			// A higher-priority match that starts inside a weaker one
			// replaces it (a secret inside a phone-looking run).
			if n := len(out); n > 0 && m.prio > out[n-1].prio && m.end >= out[n-1].end {
				out[n-1] = m
				end = m.end
			}
			continue
		}
		out = append(out, m)
		end = m.end
	}
	return out
}
