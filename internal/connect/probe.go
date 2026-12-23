package connect

import (
	"bufio"
	"bytes"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

// Status is the last test of a connector (no secret in it).
type Status struct {
	OK  bool      `json:"ok"`
	Msg string    `json:"msg"`
	At  time.Time `json:"at"`
}

func statusPath(h *hive.Hive) string { return filepath.Join(office.SecretsDir(h), "status.json") }

// LoadStatus reads the last test results.
func LoadStatus(h *hive.Hive) map[string]Status {
	m := map[string]Status{}
	if b, err := os.ReadFile(statusPath(h)); err == nil {
		_ = json.Unmarshal(b, &m)
	}
	return m
}

func saveStatus(h *hive.Hive, id string, s Status) {
	m := LoadStatus(h)
	m[id] = s
	_ = os.MkdirAll(office.SecretsDir(h), 0o700)
	b, _ := json.MarshalIndent(m, "", "  ")
	_ = os.WriteFile(statusPath(h), b, 0o600)
}

// State is a one-word state and its detail, for lists.
func State(c office.Connector, st Status, tested bool) (string, string) {
	if miss := Missing(c); len(miss) > 0 {
		return "needs secret", strings.Join(miss, "; ")
	}
	switch {
	case !tested:
		return "ready", "not tested yet"
	case st.OK:
		return "reachable", st.Msg
	}
	return "failing", st.Msg
}

// Test checks a connector end to end with its secrets (resolved here, in
// sb's own process): a stdio server is started and asked for its tools, a
// remote one gets initialize and tools/list with its headers, a REST API
// one cheap authenticated read. The result is saved and every message is
// masked.
func Test(h *hive.Hive, id string, timeout time.Duration) Status {
	st := test(h, id, timeout)
	st.At = time.Now()
	saveStatus(h, id, st)
	return st
}

func test(h *hive.Hive, id string, timeout time.Duration) Status {
	all, err := office.LoadConnectors(h)
	if err != nil {
		return Status{Msg: err.Error()}
	}
	c, ok := all[id]
	if !ok {
		return Status{Msg: "no such connector"}
	}
	if miss := Missing(c); len(miss) > 0 {
		return Status{Msg: strings.Join(miss, "; ")}
	}
	res, err := ResolveAll(c)
	if err != nil {
		return Status{Msg: err.Error()}
	}
	var st Status
	switch c.Kind() {
	case "rest":
		st = testRest(c, res)
	case "http":
		st = testRemote(h, id, c, res, timeout)
	default:
		st = testStdio(h, id, c, res, timeout)
		if st.OK {
			st = withAPIProbe(h, c, res, st, timeout)
		}
	}
	st.Msg = Mask(office.WithTLSHint(st.Msg), res.Secrets)
	return st
}

func toolNames(reply []byte) (int, string) {
	var r struct {
		Result struct {
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		} `json:"result"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(reply, &r) != nil {
		return -1, "unreadable answer"
	}
	if r.Error != nil {
		return -1, r.Error.Message
	}
	var names []string
	for _, t := range r.Result.Tools {
		names = append(names, t.Name)
	}
	sort.Strings(names)
	s := strings.Join(names, ", ")
	if len(s) > 120 {
		s = s[:117] + "…"
	}
	return len(names), s
}

const initMsg = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"sb-test","version":"1"}}}`
const initedMsg = `{"jsonrpc":"2.0","method":"notifications/initialized"}`
const listMsg = `{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`

func testStdio(h *hive.Hive, id string, c office.Connector, res *Resolved, timeout time.Duration) Status {
	cwd, _ := os.Getwd()
	cmd := exec.Command(c.Command, SubstCwd(c.Args, cwd)...)
	cmd.Env = ServerEnv(h, c, res)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdin, _ := cmd.StdinPipe()
	stdout, _ := cmd.StdoutPipe()
	var stderr tail
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return Status{Msg: "cannot start: " + err.Error()}
	}
	defer func() { killGroup(cmd); go cmd.Wait() }()
	io.WriteString(stdin, initMsg+"\n"+initedMsg+"\n"+listMsg+"\n")
	got := make(chan []byte, 1)
	go func() {
		sc := bufio.NewScanner(stdout)
		sc.Buffer(make([]byte, 64<<10), 32<<20)
		for sc.Scan() {
			var m struct {
				ID json.RawMessage `json:"id"`
			}
			if json.Unmarshal(sc.Bytes(), &m) == nil && string(m.ID) == "2" {
				got <- append([]byte{}, sc.Bytes()...)
				return
			}
		}
		close(got)
	}()
	select {
	case b, ok := <-got:
		if !ok {
			return Status{Msg: "exited: " + lastLines(stderr.String())}
		}
		n, names := toolNames(b)
		if n < 0 {
			return Status{Msg: names}
		}
		saveSeen(h, id, seenFrom(orStr(c.Preset, id), b))
		return Status{OK: true, Msg: fmt.Sprintf("%d tool(s): %s", n, names)}
	case <-time.After(timeout):
		return Status{Msg: fmt.Sprintf("no answer in %s (first start of npx/uvx downloads it: try again) %s", timeout, lastLines(stderr.String()))}
	}
}

func lastLines(s string) string {
	l := strings.Split(strings.TrimSpace(s), "\n")
	if len(l) > 3 {
		l = l[len(l)-3:]
	}
	return strings.Join(l, " | ")
}

func testRemote(h *hive.Hive, id string, c office.Connector, res *Resolved, timeout time.Duration) Status {
	s := &remote{url: c.URL, headers: res.Headers, client: &http.Client{Timeout: timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	r := s.forward(c.URL, []byte(initMsg), json.RawMessage("1"), true)
	if n, msg := toolNames(r); n < 0 && !bytes.Contains(r, []byte(`"result"`)) {
		return Status{Msg: msg}
	}
	s.forward(c.URL, []byte(initedMsg), nil, false)
	list := s.forward(c.URL, []byte(listMsg), json.RawMessage("2"), true)
	n, names := toolNames(list)
	if n < 0 {
		return Status{Msg: names}
	}
	saveSeen(h, id, seenFrom(orStr(c.Preset, id), list))
	return Status{OK: true, Msg: fmt.Sprintf("%d tool(s): %s", n, names)}
}

// probe: one cheap authenticated read per known service (probeSpecFor).
func probe(base string) (method, path, body string, hdr map[string]string) {
	u, err := url.Parse(base)
	if err != nil {
		return "GET", "", "", nil
	}
	host, p := strings.ToLower(u.Hostname()), strings.TrimRight(u.Path, "/")
	switch {
	case strings.HasSuffix(host, ".atlassian.net") && strings.HasPrefix(p, "/wiki/api"):
		return "GET", "/spaces?limit=1", "", nil
	case strings.HasSuffix(host, ".atlassian.net") && strings.HasPrefix(p, "/rest/api"), strings.HasSuffix(p, "/rest/api/2"), strings.HasSuffix(p, "/rest/api/3"):
		return "GET", "/myself", "", nil
	case host == "api.github.com" || strings.HasSuffix(p, "/api/v3"):
		return "GET", "/user", "", nil
	case host == "gitlab.com" || strings.HasSuffix(p, "/api/v4"):
		return "GET", "/user", "", nil
	case strings.HasSuffix(p, "/rest/api/1.0"), strings.HasSuffix(p, "/rest/api/latest"): // Bitbucket Data Center
		return "GET", "/projects?limit=1", "", nil
	case host == "api.notion.com":
		return "GET", "/users/me", "", map[string]string{"Notion-Version": "2022-06-28"}
	case host == "api.stripe.com":
		return "GET", "/balance", "", nil
	case (host == "sentry.io" || strings.HasSuffix(host, ".sentry.io")) && strings.HasPrefix(p, "/api/"), strings.HasSuffix(p, "/api/0"):
		return "GET", "/organizations/", "", nil
	case host == "api.linear.app" && p == "/graphql":
		return "POST", "", `{"query":"{ viewer { id } }"}`, map[string]string{"Content-Type": "application/json"}
	case host == "api.hubapi.com":
		return "GET", "/account-info/v3/details", "", nil
	}
	return "GET", "", "", nil
}

func testRest(c office.Connector, res *Resolved) Status {
	if HasPlaceholderHost(c.BaseURL) {
		return Status{Msg: "the base URL still has the template's your-domain"}
	}
	m, p, body, hdr := probe(c.BaseURL)
	u := ResolveUpstream(c.BaseURL, p)
	if u == nil {
		return Status{Msg: "bad base URL"}
	}
	status, _, text, err := doUpstream(c, m, u, body, hdr, res.Token)
	if err != nil {
		return Status{Msg: err.Error()}
	}
	if status == 401 || status == 403 {
		return Status{Msg: fmt.Sprintf("HTTP %d: the credential was refused", status)}
	}
	if status >= 400 {
		t := strings.TrimSpace(text)
		if len(t) > 100 {
			t = t[:100] + "…"
		}
		return Status{Msg: fmt.Sprintf("HTTP %d %s", status, t)}
	}
	return Status{OK: true, Msg: fmt.Sprintf("HTTP %d on %s %s", status, m, orStr(p, "/"))}
}

// presetProbe: the probe of the connector's preset, filled from its env
// ("" when it has none, or a value it needs is empty).
func presetProbe(c office.Connector, res *Resolved) (url string, hdr map[string]string, okField string) {
	var def *PresetDef
	for i := range Catalog {
		if Catalog[i].ID == c.Preset {
			def = &Catalog[i]
		}
	}
	if def == nil || def.Probe == nil {
		return "", nil, ""
	}
	val := func(name string) string {
		name, fallback, _ := strings.Cut(name, "|")
		if v := strings.TrimSpace(res.Env[name]); v != "" {
			return v
		}
		for _, f := range def.Fields {
			if f.Key == name && f.Default != "" {
				return f.Default
			}
		}
		return fallback
	}
	missing := false
	fill := func(t string) string {
		return probeVarRe.ReplaceAllStringFunc(t, func(m string) string {
			v := val(m[1 : len(m)-1])
			if v == "" {
				missing = true
			}
			return v
		})
	}
	url = strings.TrimRight(fill(def.Probe.URL), "/")
	if strings.HasSuffix(def.Probe.URL, "/") {
		url += "/"
	}
	hdr = map[string]string{}
	for k, v := range def.Probe.Headers {
		hdr[k] = fill(v)
	}
	if missing || !strings.HasPrefix(url, "https://") {
		return "", nil, ""
	}
	return url, hdr, def.Probe.OKField
}

var probeVarRe = regexp.MustCompile(`\{[A-Z][A-Z0-9_]*(\|[^}]*)?\}`)

// probeAnswer is what one probe got.
type probeAnswer struct {
	Status int    `json:"status"`
	Body   string `json:"body"`
	Error  string `json:"error"`
}

// nodeProbe is run by node with the server's own environment: the same
// runtime, the same CA settings, so a CA Node does not trust fails here too.
const nodeProbe = `const u=process.env.SB_PROBE_URL,h=JSON.parse(process.env.SB_PROBE_HEADERS||"{}");` +
	`const out=o=>process.stdout.write(JSON.stringify(o));` +
	`fetch(u,{headers:h,redirect:"manual",signal:AbortSignal.timeout(20000)})` +
	`.then(async r=>out({status:r.status,body:(await r.text()).slice(0,2000)}))` +
	`.catch(e=>{const c=e&&e.cause;out({error:c?((c.code?c.code+": ":"")+c.message):String(e)})});`

// NodeBin is node (tests point it elsewhere).
var NodeBin = "node"

func nodeRuntime(c office.Connector) bool {
	switch filepath.Base(c.Command) {
	case "npx", "node", "npm", "pnpm", "pnpx", "yarn", "bunx", "bun":
		return true
	}
	return false
}

// runProbe makes the GET: with node in the server's environment for a
// Node server (when node is there), else with sb's own client and the
// office's CA bundle.
func runProbe(h *hive.Hive, c office.Connector, res *Resolved, url string, hdr map[string]string, timeout time.Duration) (probeAnswer, string) {
	if nodeRuntime(c) {
		if bin, err := exec.LookPath(NodeBin); err == nil {
			hb, _ := json.Marshal(hdr)
			cmd := exec.Command(bin, "-e", nodeProbe)
			cmd.Env = append(ServerEnv(h, c, res), "SB_PROBE_URL="+url, "SB_PROBE_HEADERS="+string(hb))
			var a probeAnswer
			out, err := cmd.Output()
			if err == nil && json.Unmarshal(out, &a) == nil {
				return a, "node"
			}
		}
	}
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return probeAnswer{Error: err.Error()}, "sb"
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	req.Header.Set("User-Agent", userAgent)
	tr := &http.Transport{Proxy: http.ProxyFromEnvironment, TLSClientConfig: &tls.Config{RootCAs: office.CAPool(h)}}
	cl := &http.Client{Timeout: timeout, Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := cl.Do(req)
	if err != nil {
		return probeAnswer{Error: err.Error()}, "sb"
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 2000))
	return probeAnswer{Status: resp.StatusCode, Body: string(b)}, "sb"
}

// withAPIProbe: a server that listed its tools also has to reach its API.
func withAPIProbe(h *hive.Hive, c office.Connector, res *Resolved, st Status, timeout time.Duration) Status {
	u, hdr, okField := presetProbe(c, res)
	if u == "" {
		return st
	}
	what := "GET " + u
	if pu, err := url.Parse(u); err == nil {
		what = "GET " + pu.Host + pu.Path
	}
	a, via := runProbe(h, c, res, u, hdr, timeout)
	switch {
	case a.Error != "":
		return Status{Msg: fmt.Sprintf("the server starts (%s), but its API is not reachable: %s (%s, via %s)", st.Msg, a.Error, what, via)}
	case a.Status == 401 || a.Status == 403:
		return Status{Msg: fmt.Sprintf("the server starts, but the API refused the credential: HTTP %d on %s", a.Status, what)}
	case a.Status >= 300:
		return Status{Msg: fmt.Sprintf("the server starts, but the API answered HTTP %d on %s: %s", a.Status, what, clip1(a.Body))}
	}
	if okField != "" {
		var m map[string]any
		if json.Unmarshal([]byte(a.Body), &m) != nil || m[okField] != true {
			return Status{Msg: fmt.Sprintf("the server starts, but the API said no on %s: %s", what, clip1(a.Body))}
		}
	}
	st.Msg += fmt.Sprintf("; API ok (HTTP %d on %s, via %s)", a.Status, what, via)
	return st
}

func clip1(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 120 {
		s = s[:117] + "…"
	}
	return s
}
