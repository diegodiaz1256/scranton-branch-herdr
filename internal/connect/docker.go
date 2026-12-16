package connect

// Docker through the office (office/dockeraccess.go): the agent's
// supervisor, outside its sandbox, serves it a unix socket it gets as
// DOCKER_HOST. Behind it, a filtering proxy of the Docker Engine API that
// forwards to the human's daemon only:
//
//   - in read mode: ping, version, info, events (its own objects), the
//     image list and image inspect, and list, inspect, logs, stats and top
//     of its own containers, volumes and networks;
//   - in manage mode also: create (checked, labelled, limited), start,
//     stop, restart, kill, pause, rm, attach, wait, exec, cp, build and
//     pull, and volumes and networks it creates.
//
// Every object it makes carries sb.office=<office> and sb.agent=<agent>;
// lists are filtered to those labels and every call on an object first
// inspects it and refuses one without them (then goes on by its id, so a
// name cannot be swapped in between). A container may not be privileged,
// add capabilities or devices, share the host's namespaces, unmask /proc,
// or mount anything of the host but the agent's own folders (symlinks
// resolved; the office's control files stay read-only in there). Any
// endpoint not named here is refused. Every call is logged, allowed or not.

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

// DockerAskWait is how long a run or build waits for the human's answer.
var DockerAskWait = 90 * time.Second

const maxDockerJSON = 8 << 20 // request and list bodies read whole

// DockerProxy serves one agent's Docker socket.
type DockerProxy struct {
	Agent, Office string
	// Mode is the agent's mode now (office.DockerOff, DockerRead, DockerManage).
	Mode func() string
	// Upstream dials the human's daemon.
	Upstream func() (net.Conn, error)
	// Scope is what its containers may mount.
	Scope func() office.DockerScope
	// Settings are the office's Docker settings.
	Settings func() office.DockerSettings
	// Approve asks for a run (object: the image) or a build (object
	// "build") as the approval mode says: allowed, or why not.
	Approve func(op, object, detail string) (bool, string)
	// Log records one event.
	Log func(map[string]any)
	// Peer refuses a connection that is not from the agent (nil: any).
	Peer func(net.Conn) error

	srvOnce sync.Once
	srv     *http.Server
}

// NewDockerProxy wires a proxy to the office: the agent's mode and scope,
// the office's settings, approvals (the Secrets view) and log; upstream is
// the human's daemon (unix:///path or tcp://host:port), asked again at each
// connection: a daemon started after the agent is found.
func NewDockerProxy(h *hive.Hive, agent string, upstream func() string) *DockerProxy {
	p := &DockerProxy{
		Agent:    agent,
		Office:   h.Name(),
		Mode:     func() string { return office.DockerMode(h, agent) },
		Upstream: DockerDialerFrom(upstream),
		Scope:    func() office.DockerScope { return office.DockerScopeOf(h, agent) },
		Settings: func() office.DockerSettings { return office.LoadAccess(h).Docker },
		Log:      func(rec map[string]any) { h.Log(rec) },
	}
	p.Approve = func(op, obj, detail string) (bool, string) {
		mode := p.Settings().ApprovalMode()
		if mode == office.DockerApproveNone {
			return true, ""
		}
		every := mode == office.DockerApproveEvery
		if office.DockerAllowed(h, agent, obj, every) {
			return true, ""
		}
		a, err := office.FileDockerAsk(h, agent, op, obj, detail, every)
		if err != nil {
			return false, "could not ask the human: " + err.Error()
		}
		h.Log(map[string]any{"kind": "docker-asked", "agent": agent, "op": op, "object": obj, "id": a.ID})
		notifyHuman(h, "sb: "+agent+" wants to docker "+op+" "+obj, "Approve or decline in the dashboard's Secrets view (V), or sb runner approve "+a.ID)
		ans, ok := office.WaitRunnerAnswer(h, a.ID, DockerAskWait)
		switch {
		case !ok:
			return false, "waiting for the human's approval (Secrets view): run the same docker command again after they approve"
		case !ans.Allow:
			return false, "the human declined"
		}
		// A yes left a grant: spend it (a one-time one is for this run).
		if office.DockerAllowed(h, agent, obj, every) {
			return true, ""
		}
		return false, "the approval was spent already"
	}
	return p
}

// DockerDialer dials a DOCKER_HOST value (unix:// or tcp:// without TLS).
func DockerDialer(host string) func() (net.Conn, error) {
	return DockerDialerFrom(func() string { return host })
}

// DockerDialerFrom dials the DOCKER_HOST value host gives at each call:
// the daemon may start (or move) while the agent runs.
func DockerDialerFrom(hostOf func() string) func() (net.Conn, error) {
	return func() (net.Conn, error) {
		host := hostOf()
		switch {
		case host == "":
			return nil, errors.New("no Docker daemon where the office runs (start it, then try again)")
		case strings.HasPrefix(host, "unix://"):
			return net.DialTimeout("unix", strings.TrimPrefix(host, "unix://"), 3*time.Second)
		case strings.HasPrefix(host, "tcp://"):
			if os.Getenv("DOCKER_TLS_VERIFY") != "" {
				return nil, errors.New("a Docker daemon over TLS is not supported: use its unix socket")
			}
			return net.DialTimeout("tcp", strings.TrimPrefix(host, "tcp://"), 3*time.Second)
		}
		return nil, fmt.Errorf("DOCKER_HOST %q: unix:// or tcp:// only", hive.Clean(host, 60))
	}
}

// peerListener refuses connections that fail the peer check.
type peerListener struct {
	net.Listener
	p *DockerProxy
}

func (l peerListener) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		if l.p.Peer != nil {
			if err := l.p.Peer(c); err != nil {
				l.p.log(map[string]any{"kind": "docker", "allowed": false, "why": "peer: " + err.Error()})
				c.Close()
				continue
			}
		}
		return c, nil
	}
}

// Serve accepts until ln closes.
func (p *DockerProxy) Serve(ln net.Listener) error {
	p.srvOnce.Do(func() { p.srv = &http.Server{Handler: p, ReadHeaderTimeout: 30 * time.Second} })
	err := p.srv.Serve(peerListener{ln, p})
	if errors.Is(err, http.ErrServerClosed) || errors.Is(err, net.ErrClosed) {
		return nil
	}
	return err
}

func (p *DockerProxy) log(rec map[string]any) {
	if p.Log != nil {
		rec["agent"] = p.Agent
		p.Log(rec)
	}
}

// ---- requests ----

var versionRe = regexp.MustCompile(`^(/v[0-9]+\.[0-9]+)(/.*)$`)

// splitVersion: /v1.43/containers/json → /v1.43, /containers/json.
func splitVersion(p string) (string, string) {
	if m := versionRe.FindStringSubmatch(p); m != nil {
		return m[1], m[2]
	}
	return "", p
}

// refusal is a call the proxy does not forward.
type refusal struct {
	code int
	msg  string
}

func (r *refusal) Error() string { return r.msg }

func refuse(format string, a ...any) *refusal {
	return &refusal{http.StatusForbidden, fmt.Sprintf(format, a...)}
}

// fwd is a call to forward, as the proxy rewrote it.
type fwd struct {
	path   string // without the version prefix
	query  url.Values
	body   []byte    // a rewritten body (nil: body or none)
	stream io.Reader // the client's body, streamed (build, archive upload)
	filter func([]byte) ([]byte, error)
	object string
	hijack bool // attach, exec start: the connection is taken over
}

type call struct {
	r    *http.Request
	path string
	seg  []string
	body []byte
}

func (p *DockerProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ver, pth := splitVersion(r.URL.Path)
	c := &call{r: r, path: pth, seg: strings.Split(strings.Trim(pth, "/"), "/")}
	rec := map[string]any{"kind": "docker", "method": r.Method, "path": hive.Clean(pth, 200)}
	f, ref := p.decide(c)
	if ref != nil {
		rec["allowed"], rec["why"] = false, ref.msg
		if f != nil && f.object != "" {
			rec["object"] = f.object
		}
		p.log(rec)
		dockerError(w, ref.code, "sb: "+ref.msg)
		return
	}
	rec["allowed"] = true
	if f.object != "" {
		rec["object"] = hive.Clean(f.object, 200)
	}
	p.log(rec)
	p.forward(w, r, ver, f)
}

func dockerError(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"message": msg})
}

// readBody reads a JSON request body whole.
func (c *call) readBody() error {
	if c.body != nil || c.r.Body == nil {
		return nil
	}
	b, err := io.ReadAll(io.LimitReader(c.r.Body, maxDockerJSON+1))
	if err != nil {
		return err
	}
	if len(b) > maxDockerJSON {
		return errors.New("request body too large")
	}
	c.body = b
	return nil
}

func (c *call) jsonBody() (map[string]any, *refusal) {
	if err := c.readBody(); err != nil {
		return nil, refuse("%v", err)
	}
	m := map[string]any{}
	if len(bytes.TrimSpace(c.body)) == 0 {
		return m, nil
	}
	d := json.NewDecoder(bytes.NewReader(c.body))
	d.UseNumber()
	if err := d.Decode(&m); err != nil {
		return nil, &refusal{http.StatusBadRequest, "bad JSON body: " + err.Error()}
	}
	return m, nil
}

// decide routes one call: what to forward, or why not.
func (p *DockerProxy) decide(c *call) (*fwd, *refusal) {
	for _, s := range c.seg {
		if s == "." || s == ".." || (s == "" && len(c.seg) > 1) {
			return nil, refuse("path %s: no empty, . or .. parts", hive.Clean(c.path, 120))
		}
	}
	mode := ""
	if p.Mode != nil {
		mode = p.Mode()
	}
	if mode != office.DockerRead && mode != office.DockerManage {
		return nil, refuse("Docker through the office is off for %s (the human turns it on: sb access docker read|manage %s)", p.Agent, p.Agent)
	}
	read := func() *refusal { return nil }
	manage := func() *refusal {
		if mode != office.DockerManage {
			return refuse("%s may only look (Docker read mode): %s %s needs manage (sb access docker manage %s)", p.Agent, c.r.Method, c.path, p.Agent)
		}
		return nil
	}
	m, s, q := c.r.Method, c.seg, c.r.URL.Query()
	plain := func(need func() *refusal) (*fwd, *refusal) {
		if r := need(); r != nil {
			return nil, r
		}
		return &fwd{path: c.path, query: q}, nil
	}
	n := len(s)
	switch {
	case n == 1 && s[0] == "_ping" && (m == "GET" || m == "HEAD"),
		n == 1 && (s[0] == "version" || s[0] == "info") && m == "GET":
		return plain(read)
	case n == 1 && s[0] == "events" && m == "GET":
		return p.labelled(c, q, read, nil)
	case n == 1 && s[0] == "auth" && m == "POST":
		return plain(manage)

	// containers
	case n == 2 && s[0] == "containers" && s[1] == "json" && m == "GET":
		return p.labelled(c, q, read, p.ownList(""))
	case n == 2 && s[0] == "containers" && s[1] == "create" && m == "POST":
		if r := manage(); r != nil {
			return nil, r
		}
		return p.createContainer(c, q)
	case n == 2 && s[0] == "containers" && s[1] == "prune" && m == "POST":
		return p.labelled(c, q, manage, nil)
	case n >= 2 && s[0] == "containers":
		return p.containerOp(c, q, read, manage)

	// exec
	case n == 3 && s[0] == "exec" && (s[2] == "start" || s[2] == "resize") && m == "POST",
		n == 3 && s[0] == "exec" && s[2] == "json" && m == "GET":
		need := manage
		if s[2] == "json" {
			need = read
		}
		if r := need(); r != nil {
			return nil, r
		}
		id, ref := p.ownExec(s[1])
		if ref != nil {
			return &fwd{object: "exec " + s[1]}, ref
		}
		return &fwd{path: "/exec/" + id + "/" + s[2], query: q, object: "exec " + id, hijack: s[2] == "start"}, nil

	// images
	case n == 2 && s[0] == "images" && s[1] == "json" && m == "GET",
		n == 2 && s[0] == "images" && s[1] == "search" && m == "GET":
		return plain(read)
	case n == 2 && s[0] == "images" && s[1] == "create" && m == "POST":
		if r := manage(); r != nil {
			return nil, r
		}
		return p.pull(c, q)
	case n == 2 && s[0] == "images" && s[1] == "prune" && m == "POST":
		return p.labelled(c, q, manage, nil)
	case n == 1 && s[0] == "build" && m == "POST":
		if r := manage(); r != nil {
			return nil, r
		}
		return p.build(c, q)
	case n >= 2 && s[0] == "images":
		return p.imageOp(c, q, read, manage)
	case n >= 3 && s[0] == "distribution" && s[n-1] == "json" && m == "GET":
		return plain(read)

	// volumes
	case n == 1 && s[0] == "volumes" && m == "GET":
		return p.labelled(c, q, read, p.ownList("Volumes"))
	case n == 2 && s[0] == "volumes" && s[1] == "create" && m == "POST":
		if r := manage(); r != nil {
			return nil, r
		}
		return p.createVolume(c, q)
	case n == 2 && s[0] == "volumes" && s[1] == "prune" && m == "POST":
		return p.labelled(c, q, manage, nil)
	case n == 2 && s[0] == "volumes" && (m == "GET" || m == "DELETE"):
		need := read
		if m == "DELETE" {
			need = manage
		}
		if r := need(); r != nil {
			return nil, r
		}
		name, ref := p.ownObject("volume", s[1])
		if ref != nil {
			return &fwd{object: "volume " + s[1]}, ref
		}
		return &fwd{path: "/volumes/" + url.PathEscape(name), query: q, object: "volume " + name}, nil

	// networks
	case n == 1 && s[0] == "networks" && m == "GET":
		return p.labelled(c, q, read, p.ownList(""))
	case n == 2 && s[0] == "networks" && s[1] == "create" && m == "POST":
		if r := manage(); r != nil {
			return nil, r
		}
		return p.createNetwork(c, q)
	case n == 2 && s[0] == "networks" && s[1] == "prune" && m == "POST":
		return p.labelled(c, q, manage, nil)
	case n == 2 && s[0] == "networks" && (m == "GET" || m == "DELETE"):
		need := read
		if m == "DELETE" {
			need = manage
		}
		if r := need(); r != nil {
			return nil, r
		}
		id, ref := p.ownObject("network", s[1])
		if ref != nil {
			return &fwd{object: "network " + s[1]}, ref
		}
		return &fwd{path: "/networks/" + id, query: q, object: "network " + id}, nil
	case n == 3 && s[0] == "networks" && (s[2] == "connect" || s[2] == "disconnect") && m == "POST":
		if r := manage(); r != nil {
			return nil, r
		}
		id, ref := p.ownObject("network", s[1])
		if ref != nil {
			return &fwd{object: "network " + s[1]}, ref
		}
		body, r := c.jsonBody()
		if r != nil {
			return nil, r
		}
		ctr, _ := body["Container"].(string)
		cid, ref := p.ownObject("container", ctr)
		if ref != nil {
			return &fwd{object: "container " + ctr}, ref
		}
		body["Container"] = cid
		b, _ := json.Marshal(body)
		return &fwd{path: "/networks/" + id + "/" + s[2], query: q, body: b, object: "network " + id + " container " + cid}, nil
	}
	return nil, refuse("%s %s is not allowed through the office's Docker proxy", m, hive.Clean(c.path, 120))
}

// ---- labels and ownership ----

func (p *DockerProxy) labels() map[string]string {
	return map[string]string{office.DockerLabelOffice: p.Office, office.DockerLabelAgent: p.Agent}
}

func (p *DockerProxy) owns(labels any) bool {
	l, _ := labels.(map[string]any)
	return l != nil && l[office.DockerLabelOffice] == p.Office && l[office.DockerLabelAgent] == p.Agent
}

// withLabelFilters adds the agent's labels to a filters query value
// (either Docker format in, the current one out).
func (p *DockerProxy) withLabelFilters(raw string) (string, error) {
	out := map[string]map[string]bool{}
	if strings.TrimSpace(raw) != "" {
		var in map[string]any
		if err := json.Unmarshal([]byte(raw), &in); err != nil {
			return "", fmt.Errorf("bad filters: %v", err)
		}
		for k, v := range in {
			set := map[string]bool{}
			switch x := v.(type) {
			case []any:
				for _, e := range x {
					if s, ok := e.(string); ok {
						set[s] = true
					}
				}
			case map[string]any:
				for s, on := range x {
					if b, ok := on.(bool); !ok || b {
						set[s] = true
					}
				}
			default:
				return "", fmt.Errorf("bad filter %q", k)
			}
			out[k] = set
		}
	}
	if out["label"] == nil {
		out["label"] = map[string]bool{}
	}
	for k, v := range p.labels() {
		out["label"][k+"="+v] = true
	}
	b, err := json.Marshal(out)
	return string(b), err
}

// labelled forwards with the agent's labels added to the filters (lists,
// events, prunes), and filters a list's answer again (key: where the list
// is in the answer, "" the answer itself).
func (p *DockerProxy) labelled(c *call, q url.Values, need func() *refusal, filter func([]byte) ([]byte, error)) (*fwd, *refusal) {
	if r := need(); r != nil {
		return nil, r
	}
	f, err := p.withLabelFilters(q.Get("filters"))
	if err != nil {
		return nil, &refusal{http.StatusBadRequest, err.Error()}
	}
	q.Set("filters", f)
	return &fwd{path: c.path, query: q, filter: filter}, nil
}

// ownList keeps the agent's objects of a list answer.
func (p *DockerProxy) ownList(key string) func([]byte) ([]byte, error) {
	keep := func(xs []any) []any {
		out := []any{}
		for _, x := range xs {
			if m, ok := x.(map[string]any); ok && p.owns(m["Labels"]) {
				out = append(out, x)
			}
		}
		return out
	}
	return func(b []byte) ([]byte, error) {
		d := json.NewDecoder(bytes.NewReader(b))
		d.UseNumber()
		if key == "" {
			var xs []any
			if err := d.Decode(&xs); err != nil {
				return nil, err
			}
			return json.Marshal(keep(xs))
		}
		var m map[string]any
		if err := d.Decode(&m); err != nil {
			return nil, err
		}
		xs, _ := m[key].([]any)
		m[key] = keep(xs)
		return json.Marshal(m)
	}
}

// inspect asks the daemon about an object (status, JSON).
func (p *DockerProxy) inspect(pth string) (int, map[string]any, error) {
	st, b, err := p.api("GET", pth, nil, nil)
	if err != nil {
		return 0, nil, err
	}
	var m map[string]any
	if st == http.StatusOK {
		d := json.NewDecoder(bytes.NewReader(b))
		d.UseNumber()
		if err := d.Decode(&m); err != nil {
			return st, nil, err
		}
	}
	return st, m, nil
}

// ownObject resolves a container, network, volume or image by id or name
// and says its id (a volume: its name; an image: the reference as given),
// or refuses one that is not the agent's.
func (p *DockerProxy) ownObject(kind, ref string) (string, *refusal) {
	if ref == "" || strings.ContainsAny(ref, "\x00\n") {
		return "", refuse("no %s named", kind)
	}
	var pth, idKey string
	switch kind {
	case "container":
		pth, idKey = "/containers/"+url.PathEscape(ref)+"/json", "Id"
	case "network":
		pth, idKey = "/networks/"+url.PathEscape(ref), "Id"
	case "volume":
		pth, idKey = "/volumes/"+url.PathEscape(ref), "Name"
	case "image":
		pth, idKey = "/images/"+ref+"/json", "Id"
	}
	st, m, err := p.inspect(pth)
	switch {
	case err != nil:
		return "", &refusal{http.StatusBadGateway, "the Docker daemon: " + err.Error()}
	case st == http.StatusNotFound:
		return "", &refusal{http.StatusNotFound, fmt.Sprintf("no such %s: %s", kind, hive.Clean(ref, 80))}
	case st != http.StatusOK:
		return "", &refusal{http.StatusBadGateway, fmt.Sprintf("the Docker daemon answered %d for %s %s", st, kind, hive.Clean(ref, 80))}
	}
	labels := m["Labels"]
	if kind == "container" || kind == "image" {
		cfg, _ := m["Config"].(map[string]any)
		labels = cfg["Labels"]
	}
	if !p.owns(labels) {
		return "", refuse("%s %s is not %s's (only what it made through the office)", kind, hive.Clean(ref, 80), p.Agent)
	}
	id, _ := m[idKey].(string)
	if id == "" {
		return "", &refusal{http.StatusBadGateway, "the Docker daemon gave no id for " + kind}
	}
	if kind == "image" {
		return ref, nil
	}
	return id, nil
}

// ownExec resolves an exec instance to its id, if it runs in an own container.
func (p *DockerProxy) ownExec(id string) (string, *refusal) {
	st, m, err := p.inspect("/exec/" + url.PathEscape(id) + "/json")
	switch {
	case err != nil:
		return "", &refusal{http.StatusBadGateway, "the Docker daemon: " + err.Error()}
	case st == http.StatusNotFound:
		return "", &refusal{http.StatusNotFound, "no such exec instance"}
	case st != http.StatusOK:
		return "", &refusal{http.StatusBadGateway, fmt.Sprintf("the Docker daemon answered %d", st)}
	}
	ctr, _ := m["ContainerID"].(string)
	if _, ref := p.ownObject("container", ctr); ref != nil {
		return "", refuse("that exec runs in a container that is not %s's", p.Agent)
	}
	eid, _ := m["ID"].(string)
	if eid == "" {
		eid = id
	}
	return eid, nil
}

// ---- containers ----

func (p *DockerProxy) containerOp(c *call, q url.Values, read, manage func() *refusal) (*fwd, *refusal) {
	s, m := c.seg, c.r.Method
	op := ""
	if len(s) == 3 {
		op = s[2]
	}
	var need func() *refusal
	switch {
	case len(s) == 2 && m == "DELETE":
		need = manage
	case len(s) == 3 && m == "GET" && (op == "json" || op == "logs" || op == "stats" || op == "top" || op == "changes"):
		need = read
	case len(s) == 3 && m == "POST" && (op == "start" || op == "stop" || op == "restart" || op == "kill" || op == "pause" ||
		op == "unpause" || op == "wait" || op == "resize" || op == "rename" || op == "attach" || op == "exec"):
		need = manage
	case len(s) == 3 && op == "archive" && (m == "GET" || m == "HEAD" || m == "PUT"),
		len(s) == 3 && op == "export" && m == "GET":
		need = manage
	default:
		return nil, refuse("%s %s is not allowed through the office's Docker proxy", m, hive.Clean(c.path, 120))
	}
	if r := need(); r != nil {
		return nil, r
	}
	id, ref := p.ownObject("container", s[1])
	if ref != nil {
		return &fwd{object: "container " + s[1]}, ref
	}
	f := &fwd{path: "/containers/" + id, query: q, object: "container " + id}
	if op != "" {
		f.path += "/" + op
	}
	switch op {
	case "exec":
		body, r := c.jsonBody()
		if r != nil {
			return f, r
		}
		if truthy(body["Privileged"]) {
			return f, refuse("a privileged exec is not allowed")
		}
		f.body = c.body
	case "start":
		// Mounts are made at start: what was checked at create is checked
		// again (a folder may have become a link since).
		if r := p.recheckMounts(id); r != nil {
			return f, r
		}
	case "attach":
		f.hijack = true
	case "archive":
		if m == "PUT" {
			f.stream = c.r.Body
		}
	}
	return f, nil
}

// truthy: a JSON true.
func truthy(v any) bool { b, _ := v.(bool); return b }

func strList(v any) []string {
	xs, _ := v.([]any)
	var out []string
	for _, x := range xs {
		if s, ok := x.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func nonEmpty(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case []any:
		return len(x) > 0
	case map[string]any:
		return len(x) > 0
	case string:
		return x != ""
	case bool:
		return x
	}
	return true
}

func num(v any) int64 {
	if n, ok := v.(json.Number); ok {
		if i, err := n.Int64(); err == nil {
			return i
		}
		if f, err := n.Float64(); err == nil {
			return int64(f)
		}
	}
	return 0
}

// createContainer checks, labels and limits a container's create body.
func (p *DockerProxy) createContainer(c *call, q url.Values) (*fwd, *refusal) {
	body, r := c.jsonBody()
	if r != nil {
		return nil, r
	}
	image, _ := body["Image"].(string)
	f := &fwd{path: c.path, query: q, object: "image " + image}
	if image == "" {
		return f, &refusal{http.StatusBadRequest, "no image"}
	}
	if r := p.imageAllowed(image, true); r != nil {
		return f, r
	}
	hc, _ := body["HostConfig"].(map[string]any)
	if hc == nil {
		hc = map[string]any{}
		body["HostConfig"] = hc
	}
	if r := p.checkHostConfig(hc); r != nil {
		return f, r
	}
	if nc, ok := body["NetworkingConfig"].(map[string]any); ok {
		eps, _ := nc["EndpointsConfig"].(map[string]any)
		for name := range eps {
			if r := p.networkAllowed(name); r != nil {
				return f, r
			}
		}
	}
	// Labels: its own, whatever the body said about sb's.
	labels, _ := body["Labels"].(map[string]any)
	if labels == nil {
		labels = map[string]any{}
	}
	for k, v := range p.labels() {
		labels[k] = v
	}
	body["Labels"] = labels
	p.limit(hc)
	// An image not here yet: 404, as the daemon says it; the CLI pulls it
	// and creates again, and the approval is asked then, once.
	if st, _, err := p.inspect("/images/" + image + "/json"); err == nil && st == http.StatusNotFound {
		return f, &refusal{http.StatusNotFound, "No such image: " + hive.Clean(image, 120)}
	}
	if ok, why := p.approve("run", NormalizeImage(image), "("+hive.Clean(q.Get("name"), 60)+")"); !ok {
		return f, refuse("docker run %s: %s", image, why)
	}
	b, err := json.Marshal(body)
	if err != nil {
		return f, &refusal{http.StatusBadRequest, err.Error()}
	}
	f.body = b
	return f, nil
}

func (p *DockerProxy) approve(op, obj, detail string) (bool, string) {
	if p.Approve == nil {
		return true, ""
	}
	return p.Approve(op, obj, detail)
}

// limit puts the office's default limits on a container that sets none.
func (p *DockerProxy) limit(hc map[string]any) {
	st := office.DockerSettings{}
	if p.Settings != nil {
		st = p.Settings()
	}
	if num(hc["Memory"]) <= 0 {
		mem := st.MemoryBytes()
		if sw := num(hc["MemorySwap"]); sw > 0 && sw < mem {
			mem = sw
		}
		hc["Memory"] = mem
	}
	if num(hc["NanoCpus"]) <= 0 && num(hc["CpuQuota"]) <= 0 {
		hc["NanoCpus"] = st.NanoCPUs()
	}
	if num(hc["PidsLimit"]) <= 0 {
		hc["PidsLimit"] = st.PidsLimit()
	}
}

var safeRuntimes = map[string]bool{"": true, "runc": true, "io.containerd.runc.v2": true, "runsc": true, "crun": true}

// checkHostConfig refuses what reaches the host, and checks and rewrites
// binds and mounts (in place).
func (p *DockerProxy) checkHostConfig(hc map[string]any) *refusal {
	st := office.DockerSettings{}
	if p.Settings != nil {
		st = p.Settings()
	}
	switch {
	case truthy(hc["Privileged"]):
		return refuse("privileged containers are not allowed (--privileged)")
	case nonEmpty(hc["CapAdd"]):
		return refuse("adding capabilities is not allowed (--cap-add %s)", strings.Join(strList(hc["CapAdd"]), ","))
	case nonEmpty(hc["Devices"]):
		return refuse("host devices are not allowed (--device)")
	case nonEmpty(hc["DeviceCgroupRules"]):
		return refuse("device cgroup rules are not allowed (--device-cgroup-rule)")
	case nonEmpty(hc["DeviceRequests"]) && !st.GPU:
		return refuse("GPUs and other device requests are off for this office (--gpus; the human allows them with sb access docker gpu on)")
	case nonEmpty(hc["Sysctls"]):
		return refuse("sysctls are not allowed (--sysctl)")
	case nonEmpty(hc["CgroupParent"]):
		return refuse("a cgroup parent is not allowed (--cgroup-parent)")
	case nonEmpty(hc["MaskedPaths"]) || nonEmpty(hc["ReadonlyPaths"]) || hc["MaskedPaths"] != nil || hc["ReadonlyPaths"] != nil:
		return refuse("changing the masked or read-only /proc paths is not allowed")
	case nonEmpty(hc["Annotations"]):
		return refuse("runtime annotations are not allowed")
	case num(hc["OomScoreAdj"]) < 0:
		return refuse("a negative OOM score (--oom-score-adj) is not allowed: the host's processes would be killed first")
	case num(hc["CpuRealtimePeriod"]) != 0 || num(hc["CpuRealtimeRuntime"]) != 0:
		return refuse("real-time CPU scheduling is not allowed")
	}
	rt, _ := hc["Runtime"].(string)
	if !safeRuntimes[rt] && !(st.GPU && rt == "nvidia") {
		return refuse("runtime %q is not allowed", hive.Clean(rt, 40))
	}
	for _, o := range strList(hc["SecurityOpt"]) {
		l := strings.ToLower(strings.ReplaceAll(o, ":", "="))
		if l != "no-new-privileges" && l != "no-new-privileges=true" {
			return refuse("security option %q is not allowed (only no-new-privileges)", hive.Clean(o, 60))
		}
	}
	for _, k := range []string{"UTSMode", "UsernsMode", "CgroupnsMode"} {
		if v, _ := hc[k].(string); v == "host" {
			return refuse("%s host is not allowed", k)
		}
	}
	for _, k := range []string{"PidMode", "IpcMode"} {
		v, _ := hc[k].(string)
		switch {
		case v == "host":
			return refuse("%s host is not allowed (--%s host)", k, strings.ToLower(strings.TrimSuffix(k, "Mode")))
		case strings.HasPrefix(v, "container:"):
			if _, r := p.ownObject("container", strings.TrimPrefix(v, "container:")); r != nil {
				return refuse("%s %s: %s", k, hive.Clean(v, 60), r.msg)
			}
		}
	}
	if nm, _ := hc["NetworkMode"].(string); nm != "" {
		if r := p.networkAllowed(nm); r != nil {
			return r
		}
	}
	for _, v := range strList(hc["VolumesFrom"]) {
		name, _, _ := strings.Cut(v, ":")
		if _, r := p.ownObject("container", name); r != nil {
			return refuse("--volumes-from %s: %s", hive.Clean(name, 60), r.msg)
		}
	}
	for _, l := range strList(hc["Links"]) {
		name, _, _ := strings.Cut(l, ":")
		if _, r := p.ownObject("container", strings.TrimPrefix(name, "/")); r != nil {
			return refuse("--link %s: %s", hive.Clean(name, 60), r.msg)
		}
	}
	return p.checkMounts(hc)
}

// networkAllowed: the default networks, none, or one of its own (no host,
// no other container's).
func (p *DockerProxy) networkAllowed(nm string) *refusal {
	switch {
	case nm == "" || nm == "default" || nm == "bridge" || nm == "none":
		return nil
	case nm == "host":
		return refuse("the host network is not allowed (--network host)")
	case strings.HasPrefix(nm, "container:"):
		if _, r := p.ownObject("container", strings.TrimPrefix(nm, "container:")); r != nil {
			return refuse("--network %s: %s", hive.Clean(nm, 60), r.msg)
		}
		return nil
	}
	if _, r := p.ownObject("network", nm); r != nil {
		return refuse("--network %s: %s", hive.Clean(nm, 60), r.msg)
	}
	return nil
}

// ---- mounts ----

func under(p, dir string) bool {
	if dir == "/" {
		return strings.HasPrefix(p, "/")
	}
	return p == dir || strings.HasPrefix(p, dir+"/")
}

// hostPath checks one bind's host path: it exists, is no socket or
// device, lies in one of the agent's folders (symlinks resolved) and
// near nothing denied. The real path is what gets mounted.
func (p *DockerProxy) hostPath(src string, readOnly bool) (string, *refusal) {
	if !strings.HasPrefix(src, "/") || strings.ContainsRune(src, 0) {
		return "", refuse("bind %q: a host path must be absolute", hive.Clean(src, 120))
	}
	real, err := filepath.EvalSymlinks(filepath.Clean(src))
	if err != nil {
		return "", refuse("bind %s: it does not exist on the host (Docker would create it as root)", hive.Clean(src, 120))
	}
	st, err := os.Stat(real)
	if err != nil {
		return "", refuse("bind %s: %v", hive.Clean(src, 120), err)
	}
	if st.Mode()&(os.ModeSocket|os.ModeDevice|os.ModeCharDevice|os.ModeNamedPipe) != 0 {
		return "", refuse("bind %s: sockets, devices and pipes of the host are not mounted", hive.Clean(src, 120))
	}
	sc := office.DockerScope{}
	if p.Scope != nil {
		sc = p.Scope()
	}
	for _, d := range sc.Deny {
		if under(real, d) || under(d, real) {
			return "", refuse("bind %s: %s is never mounted (nor a folder holding it)", hive.Clean(src, 120), d)
		}
	}
	for _, d := range sc.NoParent {
		if under(d, real) {
			return "", refuse("bind %s: %s is never mounted, nor a folder above it", hive.Clean(src, 120), d)
		}
	}
	in := false
	for _, root := range sc.Roots {
		if under(real, root) {
			in = true
			break
		}
	}
	if !in {
		return "", refuse("bind %s: outside %s's folders (%s); only those are mounted", hive.Clean(src, 120), p.Agent, strings.Join(sc.Roots, ", "))
	}
	if !readOnly {
		for _, d := range sc.ReadOnly {
			if under(real, d) {
				return "", refuse("bind %s: the office's folders are mounted read-only only (add :ro)", hive.Clean(src, 120))
			}
		}
		for _, d := range sc.Protect {
			if under(real, d) {
				return "", refuse("bind %s: %s holds the office's control files; mount it read-only (:ro)", hive.Clean(src, 120), d)
			}
		}
	}
	return real, nil
}

// protectedIn: the protected folders inside a read-write bind of real
// (created when missing, so a container cannot make them), each to mount
// read-only over it at the same place.
func (p *DockerProxy) protectedIn(real string) []string {
	if p.Scope == nil {
		return nil
	}
	var out []string
	for _, d := range p.Scope().Protect {
		if under(d, real) && d != real {
			if _, err := os.Lstat(d); err != nil {
				_ = os.MkdirAll(d, 0o755)
			}
			if r, err := filepath.EvalSymlinks(d); err == nil && r == d {
				out = append(out, d)
			}
		}
	}
	return out
}

// checkMounts checks Binds and Mounts, rewrites each host path to its real
// one, makes named volumes the agent's, and lays the protected folders
// read-only over read-write binds.
func (p *DockerProxy) checkMounts(hc map[string]any) *refusal {
	var extra []string
	var binds []any
	for _, b := range strList(hc["Binds"]) {
		parts := strings.Split(b, ":")
		if len(parts) < 2 || len(parts) > 3 {
			return refuse("bind %q: source:target[:options]", hive.Clean(b, 120))
		}
		src, dst, opts := parts[0], parts[1], ""
		if len(parts) == 3 {
			opts = parts[2]
		}
		ro := false
		for _, o := range strings.Split(opts, ",") {
			ro = ro || o == "ro" || o == "readonly"
		}
		if !strings.HasPrefix(src, "/") {
			if r := p.ownVolume(src); r != nil {
				return r
			}
			binds = append(binds, b)
			continue
		}
		real, r := p.hostPath(src, ro)
		if r != nil {
			return r
		}
		parts[0] = real
		binds = append(binds, strings.Join(parts, ":"))
		if !ro {
			for _, d := range p.protectedIn(real) {
				extra = append(extra, d+":"+path.Join(dst, strings.TrimPrefix(d, real))+":ro")
			}
		}
	}
	mounts, _ := hc["Mounts"].([]any)
	for _, x := range mounts {
		m, ok := x.(map[string]any)
		if !ok {
			return refuse("bad mount")
		}
		typ, _ := m["Type"].(string)
		src, _ := m["Source"].(string)
		dst, _ := m["Target"].(string)
		ro := truthy(m["ReadOnly"])
		switch typ {
		case "bind":
			real, r := p.hostPath(src, ro)
			if r != nil {
				return r
			}
			m["Source"] = real
			if !ro {
				for _, d := range p.protectedIn(real) {
					extra = append(extra, d+":"+path.Join(dst, strings.TrimPrefix(d, real))+":ro")
				}
			}
		case "volume":
			if vo, ok := m["VolumeOptions"].(map[string]any); ok && nonEmpty(vo["DriverConfig"]) {
				return refuse("mount %s: volume driver options are not allowed", hive.Clean(dst, 80))
			}
			if src != "" {
				if r := p.ownVolume(src); r != nil {
					return r
				}
			}
		case "tmpfs":
		default:
			return refuse("mount type %q is not allowed (bind, volume or tmpfs)", hive.Clean(typ, 30))
		}
	}
	for _, e := range extra {
		binds = append(binds, e)
	}
	if binds != nil {
		hc["Binds"] = binds
	}
	return nil
}

// ownVolume: a named volume is the agent's; one that does not exist yet
// is made now, with its labels (Docker would make it without).
func (p *DockerProxy) ownVolume(name string) *refusal {
	st, m, err := p.inspect("/volumes/" + url.PathEscape(name))
	switch {
	case err != nil:
		return &refusal{http.StatusBadGateway, "the Docker daemon: " + err.Error()}
	case st == http.StatusNotFound:
		b, _ := json.Marshal(map[string]any{"Name": name, "Labels": p.labels()})
		cst, out, err := p.api("POST", "/volumes/create", nil, b)
		if err != nil || cst/100 != 2 {
			return &refusal{http.StatusBadGateway, fmt.Sprintf("creating volume %s: %v %s", hive.Clean(name, 60), err, hive.Clean(string(out), 200))}
		}
		p.log(map[string]any{"kind": "docker", "method": "POST", "path": "/volumes/create", "object": "volume " + name, "allowed": true, "why": "made for a mount, with its labels"})
		return nil
	case st != http.StatusOK:
		return &refusal{http.StatusBadGateway, fmt.Sprintf("the Docker daemon answered %d for volume %s", st, hive.Clean(name, 60))}
	}
	if !p.owns(m["Labels"]) {
		return refuse("volume %s is not %s's", hive.Clean(name, 60), p.Agent)
	}
	return nil
}

// recheckMounts: before a start, every bind of the container must still
// be a real path (no link swapped in since its create) the agent may mount.
func (p *DockerProxy) recheckMounts(id string) *refusal {
	st, m, err := p.inspect("/containers/" + id + "/json")
	if err != nil || st != http.StatusOK {
		return &refusal{http.StatusBadGateway, "the Docker daemon: cannot inspect the container"}
	}
	hc, _ := m["HostConfig"].(map[string]any)
	var srcs []struct {
		src string
		ro  bool
	}
	for _, b := range strList(hc["Binds"]) {
		parts := strings.Split(b, ":")
		if len(parts) >= 2 && strings.HasPrefix(parts[0], "/") {
			ro := len(parts) == 3 && (strings.Contains(","+parts[2]+",", ",ro,") || strings.Contains(","+parts[2]+",", ",readonly,"))
			srcs = append(srcs, struct {
				src string
				ro  bool
			}{parts[0], ro})
		}
	}
	mounts, _ := hc["Mounts"].([]any)
	for _, x := range mounts {
		if mm, ok := x.(map[string]any); ok && mm["Type"] == "bind" {
			s, _ := mm["Source"].(string)
			srcs = append(srcs, struct {
				src string
				ro  bool
			}{s, truthy(mm["ReadOnly"])})
		}
	}
	for _, s := range srcs {
		real, r := p.hostPath(s.src, s.ro)
		if r != nil {
			return r
		}
		if real != filepath.Clean(s.src) {
			return refuse("bind %s: it changed since the container was made (a link now): not started", hive.Clean(s.src, 120))
		}
	}
	return nil
}

// ---- images ----

// NormalizeImage is a reference in full: alpine → docker.io/library/alpine:latest.
func NormalizeImage(ref string) string {
	ref = strings.TrimSpace(ref)
	if strings.HasPrefix(ref, "sha256:") {
		return ref
	}
	name, digest, hasDigest := strings.Cut(ref, "@")
	tag := ""
	if i := strings.LastIndex(name, ":"); i > strings.LastIndex(name, "/") {
		name, tag = name[:i], name[i+1:]
	}
	first, _, slash := strings.Cut(name, "/")
	if !slash || (!strings.ContainsAny(first, ".:") && first != "localhost") {
		if !slash {
			name = "library/" + name
		}
		name = "docker.io/" + name
	}
	if hasDigest {
		return name + "@" + digest
	}
	if tag == "" {
		tag = "latest"
	}
	return name + ":" + tag
}

// familiar: docker.io/library/alpine:latest → alpine:latest.
func familiar(full string) string {
	s := strings.TrimPrefix(full, "docker.io/")
	return strings.TrimPrefix(s, "library/")
}

// ImageMatches: a ref matches a glob as given, in full or in short form.
func ImageMatches(globs []string, ref string) bool {
	full := NormalizeImage(ref)
	for _, g := range globs {
		for _, c := range []string{ref, full, familiar(full)} {
			if ok, _ := path.Match(g, c); ok {
				return true
			}
		}
	}
	return false
}

// imageAllowed checks the office's image allow-list (inspect: an image id
// or digest is matched by the names the local image has).
func (p *DockerProxy) imageAllowed(ref string, inspect bool) *refusal {
	var globs []string
	if p.Settings != nil {
		globs = p.Settings().Images
	}
	if len(globs) == 0 || ImageMatches(globs, ref) {
		return nil
	}
	if inspect {
		if st, m, err := p.inspect("/images/" + ref + "/json"); err == nil && st == http.StatusOK {
			for _, n := range append(strList(m["RepoTags"]), strList(m["RepoDigests"])...) {
				if ImageMatches(globs, n) {
					return nil
				}
			}
		}
	}
	return refuse("image %s is not on the office's allow-list (%s)", hive.Clean(ref, 120), strings.Join(globs, ", "))
}

// notForeign: a tag the agent writes must not move a name another image
// (the human's, another agent's) has.
func (p *DockerProxy) notForeign(tag string) *refusal {
	st, m, err := p.inspect("/images/" + tag + "/json")
	if err != nil {
		return &refusal{http.StatusBadGateway, "the Docker daemon: " + err.Error()}
	}
	if st == http.StatusOK {
		cfg, _ := m["Config"].(map[string]any)
		if !p.owns(cfg["Labels"]) {
			return refuse("tag %s names an image that is not %s's: pick another name", hive.Clean(tag, 120), p.Agent)
		}
	}
	return nil
}

func (p *DockerProxy) pull(c *call, q url.Values) (*fwd, *refusal) {
	f := &fwd{path: c.path, query: q}
	if q.Get("fromSrc") != "" || q.Get("repo") != "" {
		return f, refuse("importing an image (docker import) is not allowed")
	}
	img := q.Get("fromImage")
	if t := q.Get("tag"); t != "" && img != "" {
		if strings.HasPrefix(t, "sha256:") {
			img += "@" + t
		} else {
			img += ":" + t
		}
	}
	f.object = "image " + img
	if img == "" {
		return f, &refusal{http.StatusBadRequest, "no image to pull"}
	}
	if r := p.imageAllowed(img, false); r != nil {
		return f, r
	}
	return f, nil
}

func (p *DockerProxy) imageOp(c *call, q url.Values, read, manage func() *refusal) (*fwd, *refusal) {
	s, m := c.seg, c.r.Method
	last := s[len(s)-1]
	name := strings.Join(s[1:len(s)-1], "/")
	switch {
	case m == "GET" && (last == "json" || last == "history") && len(s) >= 3:
		if r := read(); r != nil {
			return nil, r
		}
		return &fwd{path: c.path, query: q, object: "image " + name}, nil
	case m == "DELETE" && len(s) >= 2:
		if r := manage(); r != nil {
			return nil, r
		}
		name = strings.Join(s[1:], "/")
		if _, r := p.ownObject("image", name); r != nil {
			return &fwd{object: "image " + name}, r
		}
		return &fwd{path: c.path, query: q, object: "image " + name}, nil
	case m == "POST" && (last == "tag" || last == "push") && len(s) >= 3:
		if r := manage(); r != nil {
			return nil, r
		}
		if _, r := p.ownObject("image", name); r != nil {
			return &fwd{object: "image " + name}, r
		}
		if last == "tag" {
			to := q.Get("repo")
			if t := q.Get("tag"); t != "" {
				to += ":" + t
			}
			if r := p.notForeign(to); r != nil {
				return &fwd{object: "image " + name}, r
			}
		}
		return &fwd{path: c.path, query: q, object: "image " + name}, nil
	}
	return nil, refuse("%s %s is not allowed through the office's Docker proxy", m, hive.Clean(c.path, 120))
}

func (p *DockerProxy) build(c *call, q url.Values) (*fwd, *refusal) {
	f := &fwd{path: c.path, query: q, stream: c.r.Body, object: "build " + strings.Join(q["t"], ",")}
	switch {
	case q.Get("remote") != "":
		return f, refuse("a remote build context is not allowed: build from a folder of yours")
	case q.Get("version") == "2":
		return f, refuse("BuildKit builds are not proxied: set DOCKER_BUILDKIT=0 (the office sets it)")
	case q.Get("networkmode") == "host":
		return f, refuse("a build on the host network is not allowed")
	case strings.HasPrefix(q.Get("networkmode"), "container:"):
		return f, refuse("a build in another container's network is not allowed")
	}
	for _, t := range q["t"] {
		if r := p.notForeign(t); r != nil {
			return f, r
		}
	}
	labels := map[string]string{}
	if l := q.Get("labels"); l != "" {
		if err := json.Unmarshal([]byte(l), &labels); err != nil {
			return f, &refusal{http.StatusBadRequest, "bad labels: " + err.Error()}
		}
	}
	for k, v := range p.labels() {
		labels[k] = v
	}
	b, _ := json.Marshal(labels)
	q.Set("labels", string(b))
	if q.Get("memory") == "" && p.Settings != nil {
		q.Set("memory", fmt.Sprint(p.Settings().MemoryBytes()))
	}
	if ok, why := p.approve("build", office.DockerBuildObject, strings.Join(q["t"], ",")); !ok {
		return f, refuse("docker build: %s", why)
	}
	return f, nil
}

// ---- volumes and networks ----

func (p *DockerProxy) createVolume(c *call, q url.Values) (*fwd, *refusal) {
	body, r := c.jsonBody()
	if r != nil {
		return nil, r
	}
	name, _ := body["Name"].(string)
	f := &fwd{path: c.path, query: q, object: "volume " + name}
	if d, _ := body["Driver"].(string); d != "" && d != "local" {
		return f, refuse("volume driver %q is not allowed (local only)", hive.Clean(d, 40))
	}
	if nonEmpty(body["DriverOpts"]) {
		return f, refuse("volume driver options are not allowed (a local volume with options can mount any host path)")
	}
	if nonEmpty(body["ClusterVolumeSpec"]) {
		return f, refuse("cluster volumes are not allowed")
	}
	labels, _ := body["Labels"].(map[string]any)
	if labels == nil {
		labels = map[string]any{}
	}
	for k, v := range p.labels() {
		labels[k] = v
	}
	body["Labels"] = labels
	f.body, _ = json.Marshal(body)
	return f, nil
}

var safeNetOpts = map[string]bool{"com.docker.network.bridge.enable_icc": true, "com.docker.network.bridge.enable_ip_masquerade": true,
	"com.docker.network.driver.mtu": true}

func (p *DockerProxy) createNetwork(c *call, q url.Values) (*fwd, *refusal) {
	body, r := c.jsonBody()
	if r != nil {
		return nil, r
	}
	name, _ := body["Name"].(string)
	f := &fwd{path: c.path, query: q, object: "network " + name}
	if d, _ := body["Driver"].(string); d != "" && d != "bridge" {
		return f, refuse("network driver %q is not allowed (bridge only)", hive.Clean(d, 40))
	}
	if opts, ok := body["Options"].(map[string]any); ok {
		var bad []string
		for k := range opts {
			if !safeNetOpts[k] {
				bad = append(bad, k)
			}
		}
		if len(bad) > 0 {
			sort.Strings(bad)
			return f, refuse("network options %s are not allowed", strings.Join(bad, ", "))
		}
	}
	for _, k := range []string{"ConfigFrom", "ConfigOnly", "Ingress", "Scope"} {
		if nonEmpty(body[k]) && !(k == "Scope" && body[k] == "local") {
			return f, refuse("network %s is not allowed", k)
		}
	}
	labels, _ := body["Labels"].(map[string]any)
	if labels == nil {
		labels = map[string]any{}
	}
	for k, v := range p.labels() {
		labels[k] = v
	}
	body["Labels"] = labels
	f.body, _ = json.Marshal(body)
	return f, nil
}

// ---- forwarding ----

var hopHeaders = []string{"Connection", "Keep-Alive", "Proxy-Connection", "Proxy-Authenticate", "Proxy-Authorization", "Te", "Trailer", "Transfer-Encoding", "Upgrade"}

// api is one call of the proxy's own to the daemon (status, body).
func (p *DockerProxy) api(method, pth string, q url.Values, body []byte) (int, []byte, error) {
	conn, err := p.Upstream()
	if err != nil {
		return 0, nil, err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
	u := &url.URL{Path: pth}
	if q != nil {
		u.RawQuery = q.Encode()
	}
	req := &http.Request{Method: method, URL: u, Host: "docker", Header: http.Header{"Connection": {"close"}}, ProtoMajor: 1, ProtoMinor: 1}
	if body != nil {
		req.Body, req.ContentLength = io.NopCloser(bytes.NewReader(body)), int64(len(body))
		req.Header.Set("Content-Type", "application/json")
	}
	if err := req.Write(conn); err != nil {
		return 0, nil, err
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxDockerJSON))
	return resp.StatusCode, b, err
}

// forward sends a call on to the daemon and its answer back: whole when
// filtered, streamed otherwise (logs, events, stats, pulls), and taken
// over both ways when the daemon switches protocols (attach, exec).
func (p *DockerProxy) forward(w http.ResponseWriter, r *http.Request, ver string, f *fwd) {
	conn, err := p.Upstream()
	if err != nil {
		dockerError(w, http.StatusBadGateway, "sb: the Docker daemon: "+err.Error())
		return
	}
	defer conn.Close()
	u := &url.URL{Path: ver + f.path}
	if f.query != nil {
		u.RawQuery = f.query.Encode()
	}
	out := &http.Request{Method: r.Method, URL: u, Host: "docker", Header: r.Header.Clone(), ProtoMajor: 1, ProtoMinor: 1}
	upgrade := r.Header.Get("Upgrade")
	for _, hh := range hopHeaders {
		out.Header.Del(hh)
	}
	if f.hijack && upgrade != "" {
		out.Header.Set("Connection", "Upgrade")
		out.Header.Set("Upgrade", upgrade)
	} else {
		out.Header.Set("Connection", "close")
	}
	switch {
	case f.body != nil:
		out.Body, out.ContentLength = io.NopCloser(bytes.NewReader(f.body)), int64(len(f.body))
	case f.stream != nil:
		out.Body, out.ContentLength = io.NopCloser(f.stream), r.ContentLength
		if out.ContentLength == 0 {
			out.ContentLength = -1
		}
	default:
		// A JSON body read for a check is passed on as it was.
		var b []byte
		if r.Body != nil {
			b, _ = io.ReadAll(io.LimitReader(r.Body, maxDockerJSON))
		}
		if len(b) > 0 {
			out.Body, out.ContentLength = io.NopCloser(bytes.NewReader(b)), int64(len(b))
		}
	}
	if err := out.Write(conn); err != nil {
		dockerError(w, http.StatusBadGateway, "sb: the Docker daemon: "+err.Error())
		return
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, out)
	if err != nil {
		dockerError(w, http.StatusBadGateway, "sb: the Docker daemon: "+err.Error())
		return
	}
	defer resp.Body.Close()
	rawStream := f.hijack && resp.StatusCode == http.StatusOK && resp.ContentLength < 0 && len(resp.TransferEncoding) == 0
	if resp.StatusCode == http.StatusSwitchingProtocols || rawStream {
		p.splice(w, resp, conn, br)
		return
	}
	for _, hh := range hopHeaders {
		resp.Header.Del(hh)
	}
	if f.filter != nil && resp.StatusCode == http.StatusOK {
		b, err := io.ReadAll(io.LimitReader(resp.Body, maxDockerJSON))
		if err == nil {
			b, err = f.filter(b)
		}
		if err != nil {
			dockerError(w, http.StatusBadGateway, "sb: filtering the answer: "+err.Error())
			return
		}
		copyHeader(w.Header(), resp.Header)
		w.Header().Set("Content-Length", fmt.Sprint(len(b)))
		w.WriteHeader(resp.StatusCode)
		_, _ = w.Write(b)
		return
	}
	copyHeader(w.Header(), resp.Header)
	if resp.ContentLength >= 0 {
		w.Header().Set("Content-Length", fmt.Sprint(resp.ContentLength))
	} else {
		w.Header().Del("Content-Length")
	}
	w.WriteHeader(resp.StatusCode)
	// The headers go out now, not with the first byte of the body: a long
	// poll (/containers/{id}/wait, /events, logs --follow) sends its body
	// late, and the docker CLI waits for /wait's headers before /start.
	fl, _ := w.(http.Flusher)
	if fl != nil {
		fl.Flush()
	}
	buf := make([]byte, 32<<10)
	for {
		n, err := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return
			}
			if fl != nil {
				fl.Flush()
			}
		}
		if err != nil {
			return
		}
	}
}

func copyHeader(dst, src http.Header) {
	for k, vs := range src {
		for _, v := range vs {
			dst.Add(k, v)
		}
	}
}

type closeWriter interface{ CloseWrite() error }

// splice takes over the client's connection after the daemon's answer
// (101, or a raw 200 stream) and copies both ways; a side that finishes
// sending half-closes the other (stdin ends, output goes on).
func (p *DockerProxy) splice(w http.ResponseWriter, resp *http.Response, up net.Conn, upr *bufio.Reader) {
	hj, ok := w.(http.Hijacker)
	if !ok {
		dockerError(w, http.StatusInternalServerError, "sb: cannot take over the connection")
		return
	}
	cc, cbuf, err := hj.Hijack()
	if err != nil {
		return
	}
	defer cc.Close()
	_ = cc.SetDeadline(time.Time{})
	_ = up.SetDeadline(time.Time{})
	var head bytes.Buffer
	fmt.Fprintf(&head, "HTTP/1.1 %s\r\n", resp.Status)
	_ = resp.Header.Write(&head)
	head.WriteString("\r\n")
	if _, err := cc.Write(head.Bytes()); err != nil {
		return
	}
	go func() {
		_, _ = io.Copy(up, cbuf.Reader)
		if cw, ok := up.(closeWriter); ok {
			_ = cw.CloseWrite()
		}
	}()
	_, _ = io.Copy(cc, upr)
	if cw, ok := cc.(closeWriter); ok {
		_ = cw.CloseWrite()
	}
}

// ---- clean-up ----

// DockerPrune removes what agent made in office through the proxy:
// containers (forced, with their anonymous volumes), then networks,
// volumes and images with its labels. What it removed, by kind.
func DockerPrune(dial func() (net.Conn, error), officeName, agent string) (map[string]int, error) {
	p := &DockerProxy{Agent: agent, Office: officeName, Upstream: dial}
	filters, _ := p.withLabelFilters("")
	q := url.Values{"filters": {filters}, "all": {"1"}}
	done := map[string]int{}
	var errs []string
	list := func(pth, key string) []map[string]any {
		st, b, err := p.api("GET", pth, q, nil)
		if err != nil || st != http.StatusOK {
			errs = append(errs, fmt.Sprintf("listing %s: %v %d", pth, err, st))
			return nil
		}
		b, err = p.ownList(key)(b)
		if err != nil {
			errs = append(errs, err.Error())
			return nil
		}
		var xs []map[string]any
		_ = json.Unmarshal(b, &xs)
		return xs
	}
	listVolumes := func() []map[string]any {
		st, b, err := p.api("GET", "/volumes", q, nil)
		if err != nil || st != http.StatusOK {
			errs = append(errs, fmt.Sprintf("listing volumes: %v %d", err, st))
			return nil
		}
		var m struct{ Volumes []map[string]any }
		_ = json.Unmarshal(b, &m)
		var out []map[string]any
		for _, v := range m.Volumes {
			if p.owns(v["Labels"]) {
				out = append(out, v)
			}
		}
		return out
	}
	rm := func(kind, pth string, q url.Values) {
		st, b, err := p.api("DELETE", pth, q, nil)
		if err != nil || st/100 != 2 {
			errs = append(errs, fmt.Sprintf("removing %s: %v %d %s", pth, err, st, hive.Clean(string(b), 200)))
			return
		}
		done[kind]++
	}
	for _, c := range list("/containers/json", "") {
		id, _ := c["Id"].(string)
		rm("containers", "/containers/"+id, url.Values{"force": {"1"}, "v": {"1"}})
	}
	for _, n := range list("/networks", "") {
		id, _ := n["Id"].(string)
		rm("networks", "/networks/"+id, nil)
	}
	for _, v := range listVolumes() {
		name, _ := v["Name"].(string)
		rm("volumes", "/volumes/"+url.PathEscape(name), nil)
	}
	for _, i := range list("/images/json", "") {
		id, _ := i["Id"].(string)
		rm("images", "/images/"+id, url.Values{"force": {"1"}})
	}
	if len(errs) > 0 {
		return done, errors.New(strings.Join(errs, "; "))
	}
	return done, nil
}
