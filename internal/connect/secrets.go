// Package connect is the office's connector layer (Scranton Branch's
// mcpServers.ts, mcpGateway.ts, integrationBroker.ts and envVault.ts):
// the catalog of presets, secret resolution (literal, env:NAME, op://)
// and masking, the MCP gateway that keeps keys out of agents, the REST
// integration broker, and the connection test.
package connect

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"sort"
	"strings"
	"time"

	"scranton-branch-herdr/internal/office"
)

func init() { office.ConnectorSecret = Resolve }

// OpRead reads a 1Password reference with the `op` CLI (`op read`). Its
// output is the secret: never logged, never returned to an agent. Tests
// replace it.
var OpRead = func(ref string) (string, error) {
	bin, err := exec.LookPath("op")
	if err != nil {
		return "", errors.New("the 1Password CLI (op) is not installed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "read", "--no-newline", ref)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if i := strings.IndexByte(msg, '\n'); i >= 0 {
			msg = msg[:i]
		}
		if msg == "" {
			msg = err.Error()
		}
		return "", errors.New("op read: " + msg)
	}
	return string(out), nil
}

// OpAvailable: is the 1Password CLI on PATH (tests replace it)?
var OpAvailable = func() bool { _, err := exec.LookPath("op"); return err == nil }

// refPart splits "Bearer op://v/i/f" into ("Bearer ", "op://v/i/f"); a
// plain reference has no prefix; a value with no reference returns "".
func refPart(v string) (prefix, ref string) {
	if office.IsSecretRef(v) {
		return "", v
	}
	if i := strings.LastIndexByte(v, ' '); i > 0 && office.IsSecretRef(v[i+1:]) {
		return v[:i+1], v[i+1:]
	}
	return "", ""
}

// HasRef: the value is (or ends in) a reference.
func HasRef(v string) bool { _, r := refPart(v); return r != "" }

// Resolve turns a stored value into the secret: a literal stays as it is
// ("literal:" escapes one that starts like a reference), env:NAME is read
// from this process's environment and op://… with `op read`. A header
// like "Bearer op://…" resolves its reference.
func Resolve(v string) (string, error) {
	if strings.HasPrefix(v, "literal:") {
		return strings.TrimPrefix(v, "literal:"), nil
	}
	prefix, ref := refPart(v)
	if ref == "" {
		return v, nil
	}
	var s string
	switch {
	case strings.HasPrefix(ref, "env:"):
		name := strings.TrimPrefix(ref, "env:")
		s = os.Getenv(name)
		if s == "" {
			return "", fmt.Errorf("$%s is not set where the gateway runs", name)
		}
	default:
		var err error
		if s, err = OpRead(ref); err != nil {
			return "", err
		}
		s = strings.TrimRight(s, "\r\n")
		if s == "" {
			return "", fmt.Errorf("1Password returned nothing for %s", ref)
		}
	}
	return prefix + s, nil
}

// Missing says what keeps a connector from working, without resolving any
// secret: a required value that is empty, an env:NAME that is unset, an
// op:// reference with no op CLI. Empty: ready.
func Missing(c office.Connector) []string {
	var out []string
	check := func(name, v string, required bool) {
		_, ref := refPart(v)
		switch {
		case v == "" || strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(v, "Bearer"), "Basic")) == "":
			if required {
				out = append(out, name+" is empty")
			}
		case strings.HasPrefix(ref, "env:"):
			if os.Getenv(strings.TrimPrefix(ref, "env:")) == "" {
				out = append(out, name+": $"+strings.TrimPrefix(ref, "env:")+" is not set")
			}
		case strings.HasPrefix(ref, "op://"):
			if !OpAvailable() {
				out = append(out, name+": needs the 1Password CLI (op)")
			}
		}
	}
	sec := c.SecretKeys()
	optional := map[string]bool{}
	if p, ok := Preset(c.Preset); ok {
		for _, f := range p.Fields {
			if f.Optional {
				optional[f.Key] = true
			}
		}
	}
	for _, k := range sortedKeys(c.Env) {
		check(k, c.Env[k], sec[k] && !optional[k])
	}
	for _, k := range sortedKeys(c.Headers) {
		check(k, c.Headers[k], sec[k])
	}
	if c.Kind() == "rest" && c.Auth != "none" && c.Auth != "" {
		check("token", c.Token, true)
	}
	if c.Kind() == "rest" && c.BaseURL == "" {
		out = append(out, "base URL is empty")
	}
	if c.Kind() == "rest" && HasPlaceholderHost(c.BaseURL) {
		out = append(out, "base URL: replace your-domain")
	}
	if c.Kind() == "stdio" && c.Command == "" {
		out = append(out, "no command")
	}
	return out
}

func sortedKeys(m map[string]string) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}

// Resolved is a connector's secrets, resolved for one use.
type Resolved struct {
	Env     map[string]string
	Headers map[string]string
	Token   string
	Secrets []string // every secret value, to mask
}

// ResolveAll resolves every value of the connector (refs included). The
// error names the field, never a value.
func ResolveAll(c office.Connector) (*Resolved, error) {
	r := &Resolved{Env: map[string]string{}, Headers: map[string]string{}}
	sec := c.SecretKeys()
	do := func(dst map[string]string, k, v string) error {
		s, err := Resolve(v)
		if err != nil {
			return fmt.Errorf("%s: %w", k, err)
		}
		dst[k] = s
		if sec[k] || HasRef(v) {
			r.addSecret(s)
		}
		return nil
	}
	for k, v := range c.Env {
		if err := do(r.Env, k, v); err != nil {
			return nil, err
		}
	}
	for k, v := range c.Headers {
		if err := do(r.Headers, k, v); err != nil {
			return nil, err
		}
	}
	if c.Token != "" {
		s, err := Resolve(c.Token)
		if err != nil {
			return nil, fmt.Errorf("token: %w", err)
		}
		r.Token = s
		r.addSecret(s)
	}
	return r, nil
}

func (r *Resolved) addSecret(s string) {
	s = strings.TrimSpace(s)
	if s == "" {
		return
	}
	r.Secrets = append(r.Secrets, s)
	// The credential inside "Bearer x" / "Basic x" too.
	if f := strings.Fields(s); len(f) == 2 {
		r.Secrets = append(r.Secrets, f[1])
		if b, err := base64.StdEncoding.DecodeString(f[1]); err == nil && len(b) >= 4 {
			r.Secrets = append(r.Secrets, string(b)) // basic auth user:pass
		}
	}
}

// variants: every encoding of a value that could show up in output
// (envVault.ts): raw, base64, base64url, URL- and JSON-escaped.
func variants(v string) []string {
	set := map[string]bool{v: true}
	set[base64.StdEncoding.EncodeToString([]byte(v))] = true
	set[base64.RawStdEncoding.EncodeToString([]byte(v))] = true
	set[base64.URLEncoding.EncodeToString([]byte(v))] = true
	set[base64.RawURLEncoding.EncodeToString([]byte(v))] = true
	set[url.QueryEscape(v)] = true
	set[url.PathEscape(v)] = true
	if b, err := json.Marshal(v); err == nil {
		set[string(b[1:len(b)-1])] = true
	}
	out := make([]string, 0, len(set))
	for s := range set {
		if len(s) >= 4 {
			out = append(out, s)
		}
	}
	sort.Slice(out, func(i, j int) bool { return len(out[i]) > len(out[j]) })
	return out
}

// Mask replaces every secret value (and its encodings) in text with ***.
func Mask(text string, secrets []string) string {
	for _, v := range secrets {
		if len(v) < 4 {
			continue
		}
		for _, form := range variants(v) {
			text = strings.ReplaceAll(text, form, "***")
		}
	}
	return text
}

// Display shows a stored value without its secret: a reference as it is
// (it is not a secret), a literal secret as "•••• (set)".
func Display(v string, secret bool) string {
	switch {
	case !secret:
		return v
	case v == "":
		return "(not set)"
	case HasRef(v):
		return v
	}
	if f := strings.Fields(v); len(f) == 2 && (f[0] == "Bearer" || f[0] == "Basic" || f[0] == "Token") {
		return f[0] + " •••• (set)"
	}
	return "•••• (set)"
}
