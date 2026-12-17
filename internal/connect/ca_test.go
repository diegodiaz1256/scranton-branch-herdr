package connect

import (
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"scranton-branch-herdr/internal/office"
)

func tlsServer(t *testing.T, h http.HandlerFunc) (*httptest.Server, string) {
	t.Helper()
	srv := httptest.NewTLSServer(h)
	t.Cleanup(srv.Close)
	p := filepath.Join(t.TempDir(), "corp-ca.pem")
	_ = os.WriteFile(p, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0o644)
	return srv, p
}

// A connector server gets Node's and uv's system-store switches and the
// office's bundle, under its own env: the connector's values win.
func TestServerEnvTLS(t *testing.T) {
	h := testHive(t)
	_, p := tlsServer(t, nil)
	c := office.Connector{Command: "x"}
	get := func(env []string, k string) string {
		v := ""
		for _, kv := range env {
			if a, b, _ := strings.Cut(kv, "="); a == k {
				v = b // the last one wins, as for exec
			}
		}
		return v
	}
	t.Setenv("NODE_EXTRA_CA_CERTS", "/inherited/from/the/shell.pem")
	env := ServerEnv(h, c, &Resolved{})
	if get(env, "NODE_USE_SYSTEM_CA") != "1" || get(env, "UV_NATIVE_TLS") != "1" || get(env, "NODE_EXTRA_CA_CERTS") != "/inherited/from/the/shell.pem" {
		t.Fatalf("without a bundle: %v", env)
	}
	info, err := office.SetCABundle(h, p)
	if err != nil {
		t.Fatal(err)
	}
	env = ServerEnv(h, c, &Resolved{Env: map[string]string{"NODE_USE_SYSTEM_CA": "0"}})
	if get(env, "NODE_EXTRA_CA_CERTS") != info.PEM || get(env, "SSL_CERT_FILE") != info.Merged || get(env, "NODE_USE_SYSTEM_CA") != "0" {
		t.Fatalf("with a bundle: %v", env)
	}
	_ = office.ClearCABundle(h)
}

// A running agent's server restarts with the new settings (a changed env,
// a CA bundle set) on its next call, through the same bridge, without an
// error and without the agent restarting; grants alone change nothing.
func TestGatewayReloadsChangedSettings(t *testing.T) {
	h := testHive(t)
	t.Setenv("NODE_EXTRA_CA_CERTS", "") // what the gateway inherited
	saveFake(t, h)
	old := SettingsCheck
	SettingsCheck = 50 * time.Millisecond
	t.Cleanup(func() { SettingsCheck = old })
	startGateway(t, h)
	s := dial(t, h, "jim", "fake")
	s.call(t, 1, "initialize", map[string]any{"protocolVersion": "2025-06-18"})
	fmt.Fprintln(s.in, `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	who := func(id int) string {
		t.Helper()
		m := s.call(t, id, "tools/call", map[string]any{"name": "whoami", "arguments": map[string]any{}})
		if m["result"] == nil {
			t.Fatalf("call %d: %s", id, text(m))
		}
		return text(m)
	}
	pid := regexp.MustCompile(`pid=\d+`)
	first := who(2)
	if !strings.Contains(first, "sys=1") || !strings.Contains(first, "ca= ") {
		t.Fatalf("first: %s", first)
	}
	edit := func(fn func(*office.Connector)) {
		t.Helper()
		all, _ := office.LoadConnectors(h)
		c := all["fake"]
		fn(&c)
		all["fake"] = c
		if err := office.SaveConnectors(h, all); err != nil {
			t.Fatal(err)
		}
		time.Sleep(300 * time.Millisecond)
	}
	// A grant changes nothing: the same server.
	edit(func(c *office.Connector) { c.Agents = append(c.Agents, "pam") })
	if got := who(3); pid.FindString(got) != pid.FindString(first) {
		t.Fatalf("restarted on a grant: %s", got)
	}
	// An env change: a new server, with it.
	edit(func(c *office.Connector) { c.Env["FAKE_MODE"] = "two" })
	second := who(4)
	if !strings.Contains(second, "mode=two") || pid.FindString(second) == pid.FindString(first) {
		t.Fatalf("after the edit: %s", second)
	}
	// The office's CA bundle: a new server, with it.
	_, p := tlsServer(t, nil)
	info, err := office.SetCABundle(h, p)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(2500 * time.Millisecond) // the bundle is read again every 2s
	if got := who(5); !strings.Contains(got, "ca="+info.PEM) {
		t.Fatalf("after the bundle: %s", got)
	}
	if b, _ := os.ReadFile(LogPath(h)); strings.Count(string(b), `"event":"reload"`) != 2 {
		t.Fatalf("log: %s", b)
	}
}

// connectors test of a stdio server with a probe: the API is called too,
// with the server's runtime and environment; a CA it does not trust fails
// with the hint, the bundle fixes it, a refused token says so.
func TestAPIProbe(t *testing.T) {
	h := testHive(t)
	srv, p := tlsServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v4/user" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("PRIVATE-TOKEN") != "glpat-good" {
			w.WriteHeader(401)
			return
		}
		w.Write([]byte(`{"username":"pam"}`))
	})
	res := func(tok string) *Resolved {
		return &Resolved{Env: map[string]string{"GITLAB_API_URL": srv.URL + "/api/v4", "GITLAB_PERSONAL_ACCESS_TOKEN": tok}, Secrets: []string{tok}}
	}
	ok := Status{OK: true, Msg: "3 tool(s): a, b, c"}
	runtimes := []string{"uvx"}
	if _, err := exec.LookPath("node"); err == nil {
		runtimes = append(runtimes, "npx")
	}
	for _, cmd := range runtimes {
		via := map[string]string{"uvx": "via sb", "npx": "via node"}[cmd]
		c := office.Connector{Preset: "gitlab", Command: cmd}
		_ = office.ClearCABundle(h)
		time.Sleep(2100 * time.Millisecond)
		st := withAPIProbe(h, c, res("glpat-good"), ok, 10*time.Second)
		if st.OK || !strings.Contains(st.Msg, "not reachable") || !strings.Contains(office.WithTLSHint(st.Msg), "ca_bundle") || !strings.Contains(st.Msg, via) {
			t.Fatalf("%s untrusted: %+v", cmd, st)
		}
		if _, err := office.SetCABundle(h, p); err != nil {
			t.Fatal(err)
		}
		st = withAPIProbe(h, c, res("glpat-good"), ok, 10*time.Second)
		if !st.OK || !strings.Contains(st.Msg, "API ok (HTTP 200") || !strings.Contains(st.Msg, via) {
			t.Fatalf("%s with the bundle: %+v", cmd, st)
		}
		if st := withAPIProbe(h, c, res("glpat-bad"), ok, 10*time.Second); st.OK || !strings.Contains(st.Msg, "refused the credential: HTTP 401") {
			t.Fatalf("%s bad token: %+v", cmd, st)
		}
	}
	// Templates: a default from the template, a missing value skips it.
	u, hdr, _ := presetProbe(office.Connector{Preset: "sentry"}, &Resolved{Env: map[string]string{"SENTRY_ACCESS_TOKEN": "x"}})
	if u != "https://sentry.io/api/0/organizations/" || hdr["Authorization"] != "Bearer x" {
		t.Fatalf("sentry: %q %v", u, hdr)
	}
	if u, _, _ := presetProbe(office.Connector{Preset: "gitlab"}, &Resolved{Env: map[string]string{}}); u != "" {
		t.Fatalf("no token, yet a probe: %q", u)
	}
	if u, _, f := presetProbe(office.Connector{Preset: "slack"}, &Resolved{Env: map[string]string{"SLACK_BOT_TOKEN": "xoxb"}}); u != "https://slack.com/api/auth.test" || f != "ok" {
		t.Fatalf("slack: %q", u)
	}
	if u, _, _ := presetProbe(office.Connector{Preset: "time"}, &Resolved{}); u != "" {
		t.Fatal("a probe for a preset with none")
	}
}
