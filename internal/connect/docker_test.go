package connect

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"scranton-branch-herdr/internal/office"
)

// ---- a fake Docker daemon (no real daemon is ever used) ----

type fakeObj struct {
	ID, Name string
	Labels   map[string]string
	Host     map[string]any
}

type fakeDocker struct {
	mu         sync.Mutex
	calls      []string // "METHOD /path?query"
	raw        []string // the paths as the daemon got them (version prefix included)
	bodies     map[string][]byte
	containers map[string]*fakeObj
	images     map[string]*fakeObj
	volumes    map[string]*fakeObj
	networks   map[string]*fakeObj
	execs      map[string]string // exec id → container id
	n          int
	hold       chan struct{} // set: /wait sends its headers, and its body once closed
}

func newFakeDocker() *fakeDocker {
	return &fakeDocker{bodies: map[string][]byte{}, containers: map[string]*fakeObj{}, images: map[string]*fakeObj{},
		volumes: map[string]*fakeObj{}, networks: map[string]*fakeObj{}, execs: map[string]string{}}
}

func (f *fakeDocker) id() string { f.n++; return fmt.Sprintf("%064d", f.n) }

func (f *fakeDocker) find(m map[string]*fakeObj, ref string) *fakeObj {
	if o, ok := m[ref]; ok {
		return o
	}
	for _, o := range m {
		if o.Name == ref || o.Name == ref+":latest" || strings.TrimPrefix(o.Name, "/") == ref || (len(ref) >= 4 && strings.HasPrefix(o.ID, ref)) {
			return o
		}
	}
	return nil
}

func labelsAny(l map[string]string) map[string]any {
	m := map[string]any{}
	for k, v := range l {
		m[k] = v
	}
	return m
}

func (f *fakeDocker) saw(prefix string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, c := range f.calls {
		if strings.HasPrefix(c, prefix) {
			out = append(out, c)
		}
	}
	return out
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func (f *fakeDocker) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	_, p := splitVersion(r.URL.Path)
	body, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	key := r.Method + " " + p
	f.calls = append(f.calls, key+"?"+r.URL.RawQuery)
	f.raw = append(f.raw, r.Method+" "+r.URL.Path)
	f.bodies[key] = body
	f.mu.Unlock()
	if f.hold != nil && strings.HasSuffix(p, "/wait") {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(200)
		w.(http.Flusher).Flush()
		<-f.hold
		_, _ = w.Write([]byte(`{"StatusCode":0}`))
		return
	}
	seg := strings.Split(strings.Trim(p, "/"), "/")
	notFound := func() { writeJSON(w, 404, map[string]string{"message": "not found"}) }
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case p == "/_ping":
		_, _ = w.Write([]byte("OK"))
	case p == "/containers/json" && r.Method == "GET":
		var out []map[string]any
		for _, c := range f.containers {
			out = append(out, map[string]any{"Id": c.ID, "Names": []string{c.Name}, "Labels": c.Labels})
		}
		writeJSON(w, 200, out)
	case p == "/containers/create":
		var m map[string]any
		_ = json.Unmarshal(body, &m)
		o := &fakeObj{ID: f.id(), Name: "/" + r.URL.Query().Get("name"), Labels: map[string]string{}}
		if l, ok := m["Labels"].(map[string]any); ok {
			for k, v := range l {
				o.Labels[k], _ = v.(string)
			}
		}
		o.Host, _ = m["HostConfig"].(map[string]any)
		f.containers[o.ID] = o
		writeJSON(w, 201, map[string]any{"Id": o.ID})
	case seg[0] == "containers" && len(seg) >= 2:
		c := f.find(f.containers, seg[1])
		if c == nil {
			notFound()
			return
		}
		switch {
		case len(seg) == 3 && seg[2] == "json":
			writeJSON(w, 200, map[string]any{"Id": c.ID, "Name": c.Name, "Config": map[string]any{"Labels": c.Labels}, "HostConfig": c.Host})
		case len(seg) == 3 && seg[2] == "exec":
			e := f.id()
			f.execs[e] = c.ID
			writeJSON(w, 201, map[string]any{"Id": e})
		case len(seg) == 2 && r.Method == "DELETE":
			delete(f.containers, c.ID)
			w.WriteHeader(204)
		default:
			w.WriteHeader(204)
		}
	case seg[0] == "exec" && len(seg) == 3:
		ctr, ok := f.execs[seg[1]]
		if !ok {
			notFound()
			return
		}
		if seg[2] == "json" {
			writeJSON(w, 200, map[string]any{"ID": seg[1], "ContainerID": ctr})
			return
		}
		// start: take the connection over and echo stdin in capitals until
		// it ends, then say done (the output goes on after stdin closed).
		f.mu.Unlock()
		defer f.mu.Lock()
		conn, rw, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = conn.Write([]byte("HTTP/1.1 101 UPGRADED\r\nContent-Type: application/vnd.docker.raw-stream\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n"))
		in, _ := io.ReadAll(rw.Reader)
		_, _ = conn.Write(bytes.ToUpper(in))
		_, _ = conn.Write([]byte("done\n"))
	case p == "/images/json":
		var out []map[string]any
		for _, i := range f.images {
			out = append(out, map[string]any{"Id": i.ID, "RepoTags": []string{i.Name}, "Labels": i.Labels})
		}
		writeJSON(w, 200, out)
	case p == "/images/create" || p == "/build":
		writeJSON(w, 200, map[string]any{"status": "ok"})
	case seg[0] == "images" && len(seg) >= 2:
		name := strings.Join(seg[1:], "/")
		if r.Method == "GET" {
			name = strings.Join(seg[1:len(seg)-1], "/")
		}
		i := f.find(f.images, name)
		if i == nil {
			notFound()
			return
		}
		if r.Method == "DELETE" {
			delete(f.images, i.ID)
			writeJSON(w, 200, []any{})
			return
		}
		writeJSON(w, 200, map[string]any{"Id": i.ID, "RepoTags": []string{i.Name}, "Config": map[string]any{"Labels": i.Labels}})
	case p == "/volumes" && r.Method == "GET":
		var out []map[string]any
		for _, v := range f.volumes {
			out = append(out, map[string]any{"Name": v.Name, "Labels": v.Labels})
		}
		writeJSON(w, 200, map[string]any{"Volumes": out})
	case p == "/volumes/create":
		var m struct {
			Name   string
			Labels map[string]string
		}
		_ = json.Unmarshal(body, &m)
		f.volumes[m.Name] = &fakeObj{ID: m.Name, Name: m.Name, Labels: m.Labels}
		writeJSON(w, 201, map[string]any{"Name": m.Name})
	case seg[0] == "volumes" && len(seg) == 2:
		v := f.volumes[seg[1]]
		if v == nil {
			notFound()
			return
		}
		if r.Method == "DELETE" {
			delete(f.volumes, seg[1])
			w.WriteHeader(204)
			return
		}
		writeJSON(w, 200, map[string]any{"Name": v.Name, "Labels": labelsAny(v.Labels)})
	case p == "/networks" && r.Method == "GET":
		var out []map[string]any
		for _, n := range f.networks {
			out = append(out, map[string]any{"Id": n.ID, "Name": n.Name, "Labels": n.Labels})
		}
		writeJSON(w, 200, out)
	case p == "/networks/create":
		var m struct {
			Name   string
			Labels map[string]string
		}
		_ = json.Unmarshal(body, &m)
		o := &fakeObj{ID: f.id(), Name: m.Name, Labels: m.Labels}
		f.networks[o.ID] = o
		writeJSON(w, 201, map[string]any{"Id": o.ID})
	case seg[0] == "networks" && len(seg) >= 2:
		n := f.find(f.networks, seg[1])
		if n == nil {
			notFound()
			return
		}
		if r.Method == "DELETE" {
			delete(f.networks, n.ID)
			w.WriteHeader(204)
			return
		}
		writeJSON(w, 200, map[string]any{"Id": n.ID, "Name": n.Name, "Labels": labelsAny(n.Labels)})
	default:
		notFound()
	}
}

// ---- the test rig ----

type dockerRig struct {
	t        *testing.T
	fake     *fakeDocker
	proxy    *DockerProxy
	client   *http.Client
	sock     string
	dir      string // a short temp folder
	work     string // the agent's folder (cwd)
	hiveDir  string
	outside  string
	mode     string
	settings office.DockerSettings
	approve  func(op, obj string) (bool, string)
	logMu    sync.Mutex
	logs     []map[string]any
}

func shortTemp(t *testing.T) string {
	d, err := os.MkdirTemp("/tmp", "sbd")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	r, _ := filepath.EvalSymlinks(d)
	return r
}

func newDockerRig(t *testing.T) *dockerRig {
	d := shortTemp(t)
	rg := &dockerRig{t: t, fake: newFakeDocker(), dir: d, mode: office.DockerManage,
		work: filepath.Join(d, "work"), hiveDir: filepath.Join(d, "hive"), outside: filepath.Join(d, "outside")}
	for _, p := range []string{rg.work, filepath.Join(rg.hiveDir, "agents", "jim"), rg.outside} {
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// the daemon
	dsock := filepath.Join(d, "daemon.sock")
	ln, err := net.Listen("unix", dsock)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(rg.fake)
	srv.Listener.Close()
	srv.Listener = ln
	srv.Start()
	t.Cleanup(srv.Close)
	// the proxy
	rg.proxy = &DockerProxy{Agent: "jim", Office: "acme",
		Mode:     func() string { return rg.mode },
		Upstream: DockerDialer("unix://" + dsock),
		Scope: func() office.DockerScope {
			return office.DockerScope{
				Roots:    []string{rg.work, filepath.Join(rg.hiveDir, "agents", "jim")},
				ReadOnly: []string{rg.hiveDir},
				Protect:  []string{filepath.Join(rg.work, ".claude")},
				Deny:     []string{filepath.Join(rg.outside, "secrets"), "/proc", "/sys", "/dev", "/etc", "/var/run", "/run"},
				NoParent: []string{"/", d},
			}
		},
		Settings: func() office.DockerSettings { return rg.settings },
		Approve: func(op, obj, _ string) (bool, string) {
			if rg.approve == nil {
				return true, ""
			}
			return rg.approve(op, obj)
		},
		Log: func(m map[string]any) { rg.logMu.Lock(); rg.logs = append(rg.logs, m); rg.logMu.Unlock() },
	}
	rg.sock = filepath.Join(d, "proxy.sock")
	pl, err := net.Listen("unix", rg.sock)
	if err != nil {
		t.Fatal(err)
	}
	go rg.proxy.Serve(pl)
	t.Cleanup(func() { pl.Close() })
	rg.client = &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", rg.sock)
	}}}
	return rg
}

// seed: own and foreign objects in the daemon.
func (rg *dockerRig) seed() {
	f := rg.fake
	own := map[string]string{office.DockerLabelOffice: "acme", office.DockerLabelAgent: "jim"}
	other := map[string]string{office.DockerLabelOffice: "acme", office.DockerLabelAgent: "pam"}
	f.containers["c1"+strings.Repeat("0", 62)] = &fakeObj{ID: "c1" + strings.Repeat("0", 62), Name: "/mine", Labels: own}
	f.containers["c2"+strings.Repeat("0", 62)] = &fakeObj{ID: "c2" + strings.Repeat("0", 62), Name: "/theirs", Labels: other}
	f.containers["c3"+strings.Repeat("0", 62)] = &fakeObj{ID: "c3" + strings.Repeat("0", 62), Name: "/human", Labels: map[string]string{}}
	f.images["i1"] = &fakeObj{ID: "sha256:i1", Name: "alpine:latest", Labels: nil}
	f.images["i2"] = &fakeObj{ID: "sha256:i2", Name: "jim/app:1", Labels: own}
	f.images["i3"] = &fakeObj{ID: "sha256:i3", Name: "postgres:16", Labels: nil}
	f.volumes["myvol"] = &fakeObj{ID: "myvol", Name: "myvol", Labels: own}
	f.volumes["humanvol"] = &fakeObj{ID: "humanvol", Name: "humanvol", Labels: map[string]string{}}
	f.networks["n1"] = &fakeObj{ID: "n1" + strings.Repeat("0", 62), Name: "mynet", Labels: own}
	f.networks["n2"] = &fakeObj{ID: "n2" + strings.Repeat("0", 62), Name: "humannet", Labels: map[string]string{}}
	f.execs["e1"] = "c1" + strings.Repeat("0", 62)
	f.execs["e2"] = "c3" + strings.Repeat("0", 62)
}

func (rg *dockerRig) do(method, path string, body any) (int, []byte) {
	rg.t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, "http://docker"+path, rd)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := rg.client.Do(req)
	if err != nil {
		rg.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, b
}

func (rg *dockerRig) lastCreate() map[string]any {
	rg.fake.mu.Lock()
	defer rg.fake.mu.Unlock()
	var m map[string]any
	_ = json.Unmarshal(rg.fake.bodies["POST /containers/create"], &m)
	return m
}

// ---- tests ----

func TestDockerCreateFilters(t *testing.T) {
	rg := newDockerRig(t)
	rg.seed()
	// a link inside the agent's folder that leads out of it
	if err := os.Symlink(rg.outside, filepath.Join(rg.work, "escape")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(rg.work, "data"), 0o755); err != nil {
		t.Fatal(err)
	}
	// a socket inside the agent's folder (a docker.sock someone put there)
	sl, err := net.Listen("unix", filepath.Join(rg.work, "docker.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer sl.Close()
	hc := func(kv ...any) map[string]any {
		m := map[string]any{}
		for i := 0; i < len(kv); i += 2 {
			m[kv[i].(string)] = kv[i+1]
		}
		return map[string]any{"Image": "alpine", "HostConfig": m}
	}
	cases := []struct {
		name string
		body map[string]any
		want string // "" allowed, else a word of the refusal
	}{
		{"plain", hc(), ""},
		{"privileged", hc("Privileged", true), "privileged"},
		{"cap add", hc("CapAdd", []string{"SYS_ADMIN"}), "capabilities"},
		{"devices", hc("Devices", []map[string]any{{"PathOnHost": "/dev/sda"}}), "devices"},
		{"gpus", hc("DeviceRequests", []map[string]any{{"Count": -1}}), "GPU"},
		{"seccomp unconfined", hc("SecurityOpt", []string{"seccomp=unconfined"}), "security option"},
		{"apparmor unconfined", hc("SecurityOpt", []string{"apparmor:unconfined"}), "security option"},
		{"no new privileges", hc("SecurityOpt", []string{"no-new-privileges"}), ""},
		{"pid host", hc("PidMode", "host"), "PidMode host"},
		{"ipc host", hc("IpcMode", "host"), "IpcMode host"},
		{"uts host", hc("UTSMode", "host"), "UTSMode host"},
		{"userns host", hc("UsernsMode", "host"), "UsernsMode host"},
		{"host network", hc("NetworkMode", "host"), "host network"},
		{"network of a foreign container", hc("NetworkMode", "container:human"), "not jim's"},
		{"network of own container", hc("NetworkMode", "container:mine"), ""},
		{"foreign network", hc("NetworkMode", "humannet"), "not jim's"},
		{"own network", hc("NetworkMode", "mynet"), ""},
		{"pid of a foreign container", hc("PidMode", "container:theirs"), "not jim's"},
		{"sysctls", hc("Sysctls", map[string]string{"net.ipv4.ip_forward": "1"}), "sysctls"},
		{"cgroup parent", hc("CgroupParent", "/system.slice"), "cgroup parent"},
		{"unmasked proc", hc("MaskedPaths", []string{}), "masked"},
		{"runtime", hc("Runtime", "sysbox-runc"), "runtime"},
		{"oom score", hc("OomScoreAdj", -1000), "OOM"},
		{"realtime", hc("CpuRealtimeRuntime", 950000), "real-time"},
		{"bind /etc", hc("Binds", []string{"/etc:/host-etc"}), "/etc"},
		{"bind /", hc("Binds", []string{"/:/host"}), "never mounted"},
		{"bind docker.sock", hc("Binds", []string{"/var/run/docker.sock:/var/run/docker.sock"}), "bind"},
		{"bind socket in its folder", hc("Binds", []string{filepath.Join(rg.work, "docker.sock") + ":/d.sock"}), "sockets"},
		{"bind outside its folders", hc("Binds", []string{rg.outside + ":/o"}), "outside"},
		{"bind through a link out of its folder", hc("Binds", []string{filepath.Join(rg.work, "escape") + ":/o"}), "outside"},
		{"bind a missing folder", hc("Binds", []string{filepath.Join(rg.work, "nope") + ":/o"}), "does not exist"},
		{"bind its folder", hc("Binds", []string{rg.work + ":/app"}), ""},
		{"bind a subfolder read-only", hc("Binds", []string{filepath.Join(rg.work, "data") + ":/data:ro"}), ""},
		{"bind its hive folder read-write", hc("Binds", []string{filepath.Join(rg.hiveDir, "agents", "jim") + ":/h"}), "read-only"},
		{"bind its hive folder read-only", hc("Binds", []string{filepath.Join(rg.hiveDir, "agents", "jim") + ":/h:ro"}), ""},
		{"bind the control folder read-write", hc("Binds", []string{filepath.Join(rg.work, ".claude") + ":/c"}), "control files"},
		{"mount bind outside", hc("Mounts", []map[string]any{{"Type": "bind", "Source": "/etc", "Target": "/e"}}), "/etc"},
		{"mount volume with driver options", hc("Mounts", []map[string]any{{"Type": "volume", "Source": "x", "Target": "/x",
			"VolumeOptions": map[string]any{"DriverConfig": map[string]any{"Name": "local", "Options": map[string]string{"device": "/etc", "o": "bind"}}}}}), "driver options"},
		{"mount npipe", hc("Mounts", []map[string]any{{"Type": "npipe", "Source": "x", "Target": "/x"}}), "mount type"},
		{"tmpfs", hc("Mounts", []map[string]any{{"Type": "tmpfs", "Target": "/t"}}), ""},
		{"foreign named volume", hc("Binds", []string{"humanvol:/v"}), "not jim's"},
		{"own named volume", hc("Binds", []string{"myvol:/v"}), ""},
		{"volumes from a foreign container", hc("VolumesFrom", []string{"human"}), "not jim's"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			before := len(rg.fake.saw("POST /containers/create"))
			code, b := rg.do("POST", "/v1.43/containers/create?name=x", c.body)
			after := len(rg.fake.saw("POST /containers/create"))
			if c.want == "" {
				if code != 201 || after != before+1 {
					t.Fatalf("want it forwarded, got %d %s", code, b)
				}
				return
			}
			if code != 403 || after != before {
				t.Fatalf("want refused (%s), got %d %s (forwarded: %v)", c.want, code, b, after != before)
			}
			if !strings.Contains(string(b), c.want) {
				t.Fatalf("refusal %s does not say %q", b, c.want)
			}
		})
	}
	// GPUs when the office allows them
	rg.settings.GPU = true
	if code, b := rg.do("POST", "/containers/create", hc("DeviceRequests", []map[string]any{{"Count": -1}})); code != 201 {
		t.Fatalf("gpu allowed: %d %s", code, b)
	}
}

func TestDockerCreateRewrites(t *testing.T) {
	rg := newDockerRig(t)
	rg.seed()
	if err := os.Symlink(rg.work, filepath.Join(rg.dir, "worklink")); err != nil {
		t.Fatal(err)
	}
	code, b := rg.do("POST", "/containers/create", map[string]any{"Image": "alpine",
		"Labels":     map[string]string{office.DockerLabelAgent: "pam", "app": "web"},
		"HostConfig": map[string]any{"Binds": []string{filepath.Join(rg.dir, "worklink") + ":/app", "newvol:/data"}}})
	if code != 201 {
		t.Fatalf("%d %s", code, b)
	}
	m := rg.lastCreate()
	l := m["Labels"].(map[string]any)
	if l[office.DockerLabelAgent] != "jim" || l[office.DockerLabelOffice] != "acme" || l["app"] != "web" {
		t.Fatalf("labels: %v", l)
	}
	hc := m["HostConfig"].(map[string]any)
	binds := fmt.Sprint(hc["Binds"])
	// the link resolved, the control folder laid read-only over the bind
	if !strings.Contains(binds, rg.work+":/app") || !strings.Contains(binds, filepath.Join(rg.work, ".claude")+":/app/.claude:ro") {
		t.Fatalf("binds: %v", binds)
	}
	if st, err := os.Stat(filepath.Join(rg.work, ".claude")); err != nil || !st.IsDir() {
		t.Fatal("the control folder was not made before the mount")
	}
	// default limits
	if hc["Memory"].(float64) != 2<<30 || hc["NanoCpus"].(float64) != 2e9 || hc["PidsLimit"].(float64) != 512 {
		t.Fatalf("limits: %v %v %v", hc["Memory"], hc["NanoCpus"], hc["PidsLimit"])
	}
	// a named volume that did not exist was made with its labels
	if v := rg.fake.volumes["newvol"]; v == nil || v.Labels[office.DockerLabelAgent] != "jim" {
		t.Fatalf("newvol: %+v", v)
	}
	// limits the agent set stay
	rg.do("POST", "/containers/create", map[string]any{"Image": "alpine", "HostConfig": map[string]any{"Memory": 1 << 20, "PidsLimit": 50, "NanoCpus": 5e8}})
	hc = rg.lastCreate()["HostConfig"].(map[string]any)
	if hc["Memory"].(float64) != 1<<20 || hc["PidsLimit"].(float64) != 50 || hc["NanoCpus"].(float64) != 5e8 {
		t.Fatalf("own limits: %v", hc)
	}
}

func TestDockerOwnership(t *testing.T) {
	rg := newDockerRig(t)
	rg.seed()
	code, b := rg.do("GET", "/containers/json?all=1", nil)
	if code != 200 || !strings.Contains(string(b), "/mine") || strings.Contains(string(b), "theirs") || strings.Contains(string(b), "human") {
		t.Fatalf("list: %d %s", code, b)
	}
	q := rg.fake.saw("GET /containers/json")
	if len(q) != 1 {
		t.Fatalf("calls: %v", q)
	}
	raw, _ := url.ParseQuery(strings.SplitN(q[0], "?", 2)[1])
	if f := raw.Get("filters"); !strings.Contains(f, `"sb.agent=jim":true`) || !strings.Contains(f, `"sb.office=acme":true`) {
		t.Fatalf("filters: %s", f)
	}
	for _, c := range []struct{ method, path string }{
		{"GET", "/containers/theirs/json"}, {"POST", "/containers/human/stop"}, {"DELETE", "/containers/theirs"},
		{"GET", "/containers/human/logs"}, {"POST", "/containers/human/exec"}, {"POST", "/exec/e2/start"},
		{"DELETE", "/volumes/humanvol"}, {"DELETE", "/networks/humannet"}, {"DELETE", "/images/postgres:16"},
		{"POST", "/images/postgres:16/push"},
	} {
		before := len(rg.fake.calls)
		code, b := rg.do(c.method, c.path, nil)
		if code != 403 {
			t.Fatalf("%s %s: want 403, got %d %s", c.method, c.path, code, b)
		}
		for _, call := range rg.fake.calls[before:] {
			if !strings.HasPrefix(call, "GET ") {
				t.Fatalf("%s %s forwarded %s", c.method, c.path, call)
			}
		}
	}
	// its own: forwarded by id
	if code, b := rg.do("POST", "/containers/mine/stop", nil); code != 204 {
		t.Fatalf("stop own: %d %s", code, b)
	}
	if s := rg.fake.saw("POST /containers/c1"); len(s) != 1 || !strings.HasPrefix(s[0], "POST /containers/c1"+strings.Repeat("0", 62)+"/stop") {
		t.Fatalf("stop forwarded as %v", s)
	}
	if code, b := rg.do("GET", "/volumes", nil); code != 200 || !strings.Contains(string(b), "myvol") || strings.Contains(string(b), "humanvol") {
		t.Fatalf("volumes: %s", b)
	}
	if code, b := rg.do("GET", "/networks", nil); code != 200 || !strings.Contains(string(b), "mynet") || strings.Contains(string(b), "humannet") {
		t.Fatalf("networks: %s", b)
	}
	if code, b := rg.do("DELETE", "/images/jim/app:1", nil); code != 200 {
		t.Fatalf("rmi own: %d %s", code, b)
	}
	// a foreign container joined to an own network
	if code, _ := rg.do("POST", "/networks/mynet/connect", map[string]any{"Container": "human"}); code != 403 {
		t.Fatal("connect of a foreign container allowed")
	}
	if code, b := rg.do("POST", "/networks/mynet/connect", map[string]any{"Container": "mine"}); code != 200 {
		t.Fatalf("connect own: %d %s", code, b)
	}
}

func TestDockerVersionPrefixAndUnknown(t *testing.T) {
	rg := newDockerRig(t)
	rg.seed()
	if code, _ := rg.do("GET", "/v1.43/containers/json", nil); code != 200 {
		t.Fatal(code)
	}
	if s := rg.fake.saw("GET /containers/json"); len(s) != 1 {
		t.Fatalf("%v", s)
	}
	// the prefix is kept on the way to the daemon
	if code, _ := rg.do("POST", "/v1.41/containers/theirs/kill", nil); code != 403 {
		t.Fatal("versioned foreign kill allowed")
	}
	if code, _ := rg.do("POST", "/v1.41/containers/mine/kill", nil); code != 204 {
		t.Fatal("versioned own kill refused")
	}
	want := "POST /v1.41/containers/c1" + strings.Repeat("0", 62) + "/kill"
	if r := rg.fake.raw[len(rg.fake.raw)-1]; r != want {
		t.Fatalf("forwarded as %s, want %s (the prefix kept, the id resolved)", r, want)
	}
	for _, c := range []struct{ method, path string }{
		{"POST", "/swarm/init"}, {"GET", "/plugins"}, {"POST", "/containers/mine/update"}, {"POST", "/commit?container=mine"},
		{"GET", "/system/df"}, {"POST", "/images/load"}, {"POST", "/session"}, {"GET", "/secrets"},
		{"GET", "/images/../containers/theirs/json"}, {"POST", "/v1.43/containers/mine/../theirs/kill"},
	} {
		before := len(rg.fake.calls)
		if code, b := rg.do(c.method, c.path, nil); code != 403 {
			t.Fatalf("%s %s: want 403, got %d %s", c.method, c.path, code, b)
		}
		if len(rg.fake.calls) != before {
			t.Fatalf("%s %s reached the daemon", c.method, c.path)
		}
	}
}

func TestDockerModes(t *testing.T) {
	rg := newDockerRig(t)
	rg.seed()
	rg.mode = office.DockerRead
	if code, _ := rg.do("GET", "/_ping", nil); code != 200 {
		t.Fatal("read: ping refused")
	}
	if code, _ := rg.do("GET", "/containers/mine/logs", nil); code != 204 && code != 200 {
		t.Fatalf("read: logs of own refused %d", code)
	}
	if code, b := rg.do("POST", "/containers/create", map[string]any{"Image": "alpine"}); code != 403 || !strings.Contains(string(b), "manage") {
		t.Fatalf("read: create %d %s", code, b)
	}
	if code, _ := rg.do("POST", "/containers/mine/stop", nil); code != 403 {
		t.Fatal("read: stop allowed")
	}
	rg.mode = office.DockerOff
	before := len(rg.fake.calls)
	if code, b := rg.do("GET", "/_ping", nil); code != 403 || !strings.Contains(string(b), "off") {
		t.Fatalf("off: %d %s", code, b)
	}
	if len(rg.fake.calls) != before {
		t.Fatal("off: reached the daemon")
	}
}

func TestDockerHijackedExecStart(t *testing.T) {
	rg := newDockerRig(t)
	rg.seed()
	// exec create in a foreign container: refused
	if code, _ := rg.do("POST", "/containers/human/exec", map[string]any{"Cmd": []string{"sh"}}); code != 403 {
		t.Fatal("exec in a foreign container")
	}
	if code, b := rg.do("POST", "/containers/mine/exec", map[string]any{"Cmd": []string{"sh"}, "Privileged": true}); code != 403 || !strings.Contains(string(b), "privileged") {
		t.Fatalf("privileged exec: %d %s", code, b)
	}
	code, b := rg.do("POST", "/containers/mine/exec", map[string]any{"Cmd": []string{"cat"}, "AttachStdin": true})
	if code != 201 {
		t.Fatalf("exec create: %d %s", code, b)
	}
	var ex struct{ Id string }
	_ = json.Unmarshal(b, &ex)
	c, err := net.Dial("unix", rg.sock)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	start := `{"Detach":false,"Tty":false}`
	fmt.Fprintf(c, "POST /v1.43/exec/%s/start HTTP/1.1\r\nHost: docker\r\nContent-Type: application/json\r\nConnection: Upgrade\r\nUpgrade: tcp\r\nContent-Length: %d\r\n\r\n%s", ex.Id, len(start), start)
	br := bufio.NewReader(c)
	resp, err := http.ReadResponse(br, &http.Request{Method: "POST"})
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 101 || resp.Header.Get("Upgrade") != "tcp" {
		t.Fatalf("status %d %v", resp.StatusCode, resp.Header)
	}
	_, _ = c.Write([]byte("hello\n"))
	_ = c.(*net.UnixConn).CloseWrite() // stdin ends; the output goes on
	out, _ := io.ReadAll(br)
	if string(out) != "HELLO\ndone\n" {
		t.Fatalf("stream: %q", out)
	}
}

func TestDockerApprovalGating(t *testing.T) {
	rg := newDockerRig(t)
	rg.seed()
	var asked []string
	rg.approve = func(op, obj string) (bool, string) {
		asked = append(asked, op+" "+obj)
		return false, "the human declined"
	}
	code, b := rg.do("POST", "/containers/create", map[string]any{"Image": "alpine"})
	if code != 403 || !strings.Contains(string(b), "declined") || len(rg.fake.saw("POST /containers/create")) != 0 {
		t.Fatalf("declined run forwarded: %d %s", code, b)
	}
	if len(asked) != 1 || asked[0] != "run docker.io/library/alpine:latest" {
		t.Fatalf("asked %v", asked)
	}
	// an image not here yet: 404 without asking (the CLI pulls, then asks)
	asked = nil
	if code, _ := rg.do("POST", "/containers/create", map[string]any{"Image": "redis"}); code != 404 || len(asked) != 0 {
		t.Fatalf("missing image: %d %v", code, asked)
	}
	req, _ := http.NewRequest("POST", "http://docker/build?t=jim/new:1", strings.NewReader("tar"))
	resp, err := rg.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 403 || len(rg.fake.saw("POST /build")) != 0 || asked[len(asked)-1] != "build build" {
		t.Fatalf("declined build: %d %v", resp.StatusCode, asked)
	}
	rg.approve = func(op, obj string) (bool, string) { return true, "" }
	if code, b := rg.do("POST", "/containers/create", map[string]any{"Image": "alpine"}); code != 201 {
		t.Fatalf("approved run: %d %s", code, b)
	}
}

func TestDockerApproveThroughOffice(t *testing.T) {
	// The office side: grants spent and modes (none / first / every).
	h := testHive(t)
	DockerAskWait = 300 * time.Millisecond
	defer func() { DockerAskWait = 90 * time.Second }()
	p := NewDockerProxy(h, "jim", func() string { return "" })
	save := func(mode string) {
		a := office.LoadAccess(h)
		a.Docker.Approval = mode
		if err := office.SaveAccess(h, a); err != nil {
			t.Fatal(err)
		}
	}
	save(office.DockerApproveNone)
	if ok, _ := p.Approve("run", "docker.io/library/alpine:latest", ""); !ok {
		t.Fatal("none: asked")
	}
	save(office.DockerApproveFirst)
	if ok, why := p.Approve("run", "docker.io/library/alpine:latest", ""); ok || !strings.Contains(why, "waiting") {
		t.Fatalf("first: %v %s", ok, why)
	}
	asks := office.RunnerAsks(h)
	if len(asks) != 1 || asks[0].Kind != "docker" || asks[0].Host != "docker.io/library/alpine:latest" {
		t.Fatalf("asks: %+v", asks)
	}
	if err := office.AnswerRun(h, asks[0].ID, true, true); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if ok, why := p.Approve("run", "docker.io/library/alpine:latest", ""); !ok {
			t.Fatalf("always: %s", why)
		}
	}
	// every: an always approval does not count, a one-time one once
	save(office.DockerApproveEvery)
	if ok, _ := p.Approve("run", "docker.io/library/alpine:latest", ""); ok {
		t.Fatal("every: ran on an always approval")
	}
	asks = office.RunnerAsks(h)
	if len(asks) != 1 || asks[0].Why != office.DockerApproveEvery {
		t.Fatalf("every asks: %+v", asks)
	}
	if err := office.AnswerRun(h, asks[0].ID, true, true); err != nil { // "always" is taken as once
		t.Fatal(err)
	}
	if ok, _ := p.Approve("run", "docker.io/library/alpine:latest", ""); !ok {
		t.Fatal("every: one-time approval not used")
	}
	if office.DockerAllowed(h, "jim", "docker.io/library/alpine:latest", true) {
		t.Fatal("every: the approval was not spent")
	}
	if gs := office.DockerGrants(h); len(gs) != 1 || !gs[0].Always {
		t.Fatalf("grants: %+v", gs)
	}
	if n, _ := office.RevokeDocker(h, "jim", ""); n != 1 {
		t.Fatal("revoke")
	}
}

func TestDockerPullBuildAndTags(t *testing.T) {
	rg := newDockerRig(t)
	rg.seed()
	rg.settings.Images = []string{"alpine:*", "docker.io/library/python:*"}
	if code, _ := rg.do("POST", "/images/create?fromImage=alpine&tag=3.20", nil); code != 200 {
		t.Fatal("allowed pull refused")
	}
	if code, b := rg.do("POST", "/images/create?fromImage=python&tag=3.12", nil); code != 200 {
		t.Fatalf("allowed pull refused: %s", b)
	}
	if code, b := rg.do("POST", "/images/create?fromImage=evil/miner&tag=latest", nil); code != 403 || !strings.Contains(string(b), "allow-list") {
		t.Fatalf("pull off the list: %d %s", code, b)
	}
	if code, _ := rg.do("POST", "/images/create?fromSrc=http://169.254.169.254/x", nil); code != 403 {
		t.Fatal("import allowed")
	}
	if code, _ := rg.do("POST", "/containers/create", map[string]any{"Image": "postgres:16"}); code != 403 {
		t.Fatal("run off the list allowed")
	}
	rg.settings.Images = nil
	build := func(q string) (int, string) {
		req, _ := http.NewRequest("POST", "http://docker/build?"+q, strings.NewReader("a tar stream"))
		req.Header.Set("Content-Type", "application/x-tar")
		resp, err := rg.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	if code, _ := build("remote=https://example.com/repo.git"); code != 403 {
		t.Fatal("remote build allowed")
	}
	if code, _ := build("version=2&t=jim/x"); code != 403 {
		t.Fatal("buildkit allowed")
	}
	if code, b := build("t=postgres:16"); code != 403 || !strings.Contains(b, "not jim's") {
		t.Fatalf("build over a foreign tag: %d %s", code, b)
	}
	if code, b := build("t=jim/app:2&labels=%7B%22x%22%3A%22y%22%7D"); code != 200 {
		t.Fatalf("build: %d %s", code, b)
	}
	s := rg.fake.saw("POST /build")
	raw, _ := url.ParseQuery(strings.SplitN(s[len(s)-1], "?", 2)[1])
	var labels map[string]string
	_ = json.Unmarshal([]byte(raw.Get("labels")), &labels)
	if labels["x"] != "y" || labels[office.DockerLabelAgent] != "jim" || labels[office.DockerLabelOffice] != "acme" {
		t.Fatalf("build labels: %v", labels)
	}
	rg.fake.mu.Lock()
	body := string(rg.fake.bodies["POST /build"])
	rg.fake.mu.Unlock()
	if body != "a tar stream" {
		t.Fatalf("build context: %q", body)
	}
	// tags: only its own images, never onto a foreign name
	if code, _ := rg.do("POST", "/images/postgres:16/tag?repo=jim/pg&tag=1", nil); code != 403 {
		t.Fatal("tag of a foreign image")
	}
	if code, _ := rg.do("POST", "/images/jim/app:1/tag?repo=postgres&tag=16", nil); code != 403 {
		t.Fatal("tag onto a foreign name")
	}
	// volumes and networks it makes are its own; no host paths through them
	if code, _ := rg.do("POST", "/volumes/create", map[string]any{"Name": "v2", "DriverOpts": map[string]string{"type": "none", "o": "bind", "device": "/etc"}}); code != 403 {
		t.Fatal("bind volume allowed")
	}
	if code, _ := rg.do("POST", "/volumes/create", map[string]any{"Name": "v2"}); code != 201 || rg.fake.volumes["v2"].Labels[office.DockerLabelAgent] != "jim" {
		t.Fatal("volume not labelled")
	}
	if code, _ := rg.do("POST", "/networks/create", map[string]any{"Name": "lan", "Driver": "macvlan"}); code != 403 {
		t.Fatal("macvlan allowed")
	}
	if code, b := rg.do("POST", "/networks/create", map[string]any{"Name": "app"}); code != 201 {
		t.Fatalf("network: %d %s", code, b)
	}
}

func TestDockerStartRechecksMounts(t *testing.T) {
	rg := newDockerRig(t)
	rg.seed()
	data := filepath.Join(rg.work, "data")
	if err := os.MkdirAll(data, 0o755); err != nil {
		t.Fatal(err)
	}
	code, b := rg.do("POST", "/containers/create?name=swap", map[string]any{"Image": "alpine", "HostConfig": map[string]any{"Binds": []string{data + ":/d:ro"}}})
	if code != 201 {
		t.Fatalf("%d %s", code, b)
	}
	// the folder becomes a link out of the agent's folders after the create
	if err := os.Remove(data); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(rg.outside, data); err != nil {
		t.Fatal(err)
	}
	if code, b := rg.do("POST", "/containers/swap/start", nil); code != 403 {
		t.Fatalf("start after a swap: %d %s", code, b)
	}
	if len(rg.fake.saw("POST /containers/")) != 1 { // only the create
		t.Fatalf("start forwarded: %v", rg.fake.saw("POST /containers/"))
	}
}

func TestDockerPeerAndLog(t *testing.T) {
	rg := newDockerRig(t)
	rg.seed()
	rg.do("GET", "/_ping", nil)
	rg.do("POST", "/containers/theirs/kill", nil)
	rg.logMu.Lock()
	var allowed, refused int
	for _, l := range rg.logs {
		if l["kind"] == "docker" && l["agent"] == "jim" {
			if l["allowed"] == true {
				allowed++
			} else if l["why"] != nil && l["method"] == "POST" {
				refused++
			}
		}
	}
	rg.logMu.Unlock()
	if allowed < 1 || refused != 1 {
		t.Fatalf("log: %v", rg.logs)
	}
	rg.proxy.Peer = func(net.Conn) error { return errors.New("process 42 is not the agent's") }
	req, _ := http.NewRequest("GET", "http://docker/_ping", nil)
	rg.client.Transport.(*http.Transport).CloseIdleConnections()
	if _, err := rg.client.Do(req); err == nil {
		t.Fatal("a foreign peer was served")
	}
}

func TestDockerPrune(t *testing.T) {
	rg := newDockerRig(t)
	rg.seed()
	done, err := DockerPrune(rg.proxy.Upstream, "acme", "jim")
	if err != nil {
		t.Fatal(err)
	}
	if done["containers"] != 1 || done["volumes"] != 1 || done["networks"] != 1 || done["images"] != 1 {
		t.Fatalf("pruned %v", done)
	}
	if rg.fake.find(rg.fake.containers, "theirs") == nil || rg.fake.find(rg.fake.containers, "human") == nil ||
		rg.fake.volumes["humanvol"] == nil || rg.fake.find(rg.fake.images, "postgres:16") == nil {
		t.Fatal("pruned someone else's")
	}
	if rg.fake.find(rg.fake.containers, "mine") != nil {
		t.Fatal("own container left")
	}
}

func TestNormalizeImage(t *testing.T) {
	for in, want := range map[string]string{
		"alpine": "docker.io/library/alpine:latest", "alpine:3.20": "docker.io/library/alpine:3.20",
		"jim/app": "docker.io/jim/app:latest", "ghcr.io/o/x:1": "ghcr.io/o/x:1", "localhost:5000/x": "localhost:5000/x:latest",
		"alpine@sha256:abc": "docker.io/library/alpine@sha256:abc",
	} {
		if got := NormalizeImage(in); got != want {
			t.Fatalf("%s: %s, want %s", in, got, want)
		}
	}
	if !ImageMatches([]string{"python:*"}, "docker.io/library/python:3.12") || ImageMatches([]string{"python:*"}, "evil/python:1") {
		t.Fatal("glob")
	}
}

// The daemon is asked for at each connection: one started after the agent
// (Docker Desktop still starting) is reached without restarting it.
func TestDockerDialerLateDaemon(t *testing.T) {
	host := ""
	dial := DockerDialerFrom(func() string { return host })
	if _, err := dial(); err == nil {
		t.Fatal("dialed with no daemon")
	}
	sd, err := os.MkdirTemp("/tmp", "sbdd")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(sd)
	sock := filepath.Join(sd, "d.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	host = "unix://" + sock
	c, err := dial()
	if err != nil {
		t.Fatal("the late daemon is not reached:", err)
	}
	c.Close()
}

// /wait is a long poll: its headers come at once, its body when the
// container exits. The proxy passes the headers on at once: the docker CLI
// waits for them before it starts the container.
func TestDockerWaitHeadersAtOnce(t *testing.T) {
	rg := newDockerRig(t)
	rg.seed()
	rg.fake.hold = make(chan struct{})
	defer close(rg.fake.hold)
	got := make(chan int, 1)
	go func() {
		req, _ := http.NewRequest("POST", "http://docker/v1.43/containers/mine/wait?condition=next-exit", nil)
		resp, err := rg.client.Do(req)
		if err != nil {
			got <- -1
			return
		}
		got <- resp.StatusCode
		resp.Body.Close()
	}()
	select {
	case code := <-got:
		if code != 200 {
			t.Fatal("wait:", code)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the proxy holds /wait's headers until its body")
	}
}
