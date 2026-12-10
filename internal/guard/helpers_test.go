package guard

import (
	"encoding/base64"
	"regexp"
	"slices"
	"strings"
	"testing"
	"unicode/utf16"
)

// m builds a tool input from key/value pairs.
func m(kv ...any) map[string]any {
	out := map[string]any{}
	for i := 0; i+1 < len(kv); i += 2 {
		out[kv[i].(string)] = kv[i+1]
	}
	return out
}

func cmdIn(command string) map[string]any { return m("command", command) }

// U is a Linux path as the app records it on a WSL floor (\\wsl.localhost\Ubuntu\…).
func U(p string) string {
	return `\\wsl.localhost\Ubuntu` + strings.ReplaceAll(p, "/", `\`)
}

func utf16b64(s string) string {
	units := utf16.Encode([]rune(s))
	b := make([]byte, 0, len(units)*2)
	for _, u := range units {
		b = append(b, byte(u), byte(u>>8))
	}
	return base64.StdEncoding.EncodeToString(b)
}

func wantDeny(t *testing.T, v *Verdict, label string) {
	t.Helper()
	if v == nil || !v.Deny {
		t.Errorf("want refused: %s", label)
	}
}

func wantAllow(t *testing.T, v *Verdict, label string) {
	t.Helper()
	if v != nil {
		t.Errorf("want allowed: %s\n  got: %s", label, v.Reason)
	}
}

func wantMatch(t *testing.T, v *Verdict, pattern, label string) {
	t.Helper()
	if v == nil {
		t.Errorf("want refused matching %q: %s", pattern, label)
		return
	}
	if !regexp.MustCompile(pattern).MatchString(v.Reason) {
		t.Errorf("reason does not match %q: %s\n  got: %s", pattern, label, v.Reason)
	}
}

func wantNoMatch(t *testing.T, v *Verdict, pattern, label string) {
	t.Helper()
	if v != nil && regexp.MustCompile(pattern).MatchString(v.Reason) {
		t.Errorf("reason matches %q: %s\n  got: %s", pattern, label, v.Reason)
	}
}

func wantList(t *testing.T, got, want []string, label string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s\n  got:  %q\n  want: %q", label, got, want)
	}
}

func with(p Policy, f func(*Policy)) Policy {
	p.Roots = slices.Clone(p.Roots)
	f(&p)
	return p
}
