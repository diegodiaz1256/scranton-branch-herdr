package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
	"scranton-branch-herdr/internal/policy"
)

func TestSupervisorGatewayEndToEnd(t *testing.T) {
	t.Setenv("SB_HOME", t.TempDir())
	t.Setenv("SB_AGENT", "")
	var seen []string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		seen = append(seen, string(b))
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"content":[{"type":"text","text":"ok «EMAIL_1»"}]}`)
	}))
	defer up.Close()
	t.Setenv("ANTHROPIC_BASE_URL", up.URL)

	h, err := hive.Open(filepath.Join(t.TempDir(), "hive"))
	if err != nil {
		t.Fatal(err)
	}
	proj := t.TempDir()
	p, err := policy.Parse([]byte("levels:\n  - name: public\n  - name: secret\n    gateway: {required: true}\n"))
	if err != nil {
		t.Fatal(err)
	}
	p.Labels.Paths = []policy.PathLabel{{Glob: proj, Level: "public"}}
	if _, err := policy.Save(h, p, "t"); err != nil {
		t.Fatal(err)
	}
	p, _ = policy.Load(h)
	if err := h.EnsureAgent(hive.Role{Name: "ann", Kind: "claude", Cwd: proj, Sandbox: "claude-native"}); err != nil {
		t.Fatal(err)
	}
	if err := policy.SetClearance(h, p, "ann", "secret", "t"); err != nil {
		t.Fatal(err)
	}
	opts := office.HireOpts{Name: "ann", Kind: "claude", Cwd: proj, SbBin: "/opt/sb"}
	if _, err := office.Prepare(h, opts); err != nil {
		t.Fatal(err)
	}
	spec := &office.LaunchSpec{Name: "ann", Kind: "claude", Opts: opts}
	gw := &aiGateway{h: h, name: "ann"}
	defer gw.stop()
	env, err := startGateway(gw, spec)
	if err != nil || len(env) != 1 || !strings.HasPrefix(env[0], "ANTHROPIC_BASE_URL=http://127.0.0.1:") {
		t.Fatalf("%v %v", env, err)
	}
	base := strings.TrimPrefix(env[0], "ANTHROPIC_BASE_URL=")
	resp, err := http.Post(base+"/v1/messages", "application/json", strings.NewReader(`{"messages":[{"role":"user","content":"write to ana@corp.es"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	if strings.Contains(strings.Join(seen, ""), "ana@corp.es") || !strings.Contains(string(b), "ok ana@corp.es") {
		t.Fatalf("upstream saw %v, agent got %s", seen, b)
	}
	// Pinned in the agent's own settings, state reported, audit holds counts only.
	st, _ := os.ReadFile(filepath.Join(h.AgentDir("ann"), "settings.json"))
	if !strings.Contains(string(st), base) {
		t.Fatalf("settings not pinned: %s", st)
	}
	gs, up2 := policy.ReadGatewayState(h, "ann")
	if !up2 || gs.Requests != 1 || gs.Entities["email"] != 1 {
		t.Fatalf("state %+v up=%v", gs, up2)
	}
	for _, l := range policy.AuditTail(h, 20) {
		if strings.Contains(l, "ana@corp.es") {
			t.Fatal("a value in the audit log")
		}
	}
	// The mapping is on disk, in the secrets folder.
	if m, err := os.ReadFile(policy.MapPath(h, "ann")); err != nil || !strings.Contains(string(m), "ana@corp.es") {
		t.Fatal("mapping not persisted")
	}
	if strings.HasPrefix(policy.MapPath(h, "ann"), h.Root) {
		t.Fatal("mapping inside the hive")
	}
	// A second start keeps the same gateway (same port).
	env2, err := startGateway(gw, spec)
	if err != nil || env2[0] != env[0] {
		t.Fatalf("restart: %v %v", env2, err)
	}
	// An agent at a level without the gateway gets none.
	_ = policy.SetClearance(h, p, "ann", "public", "t")
	if env3, err := startGateway(gw, spec); err != nil || env3 != nil {
		t.Fatalf("public: %v %v", env3, err)
	}
	// Plain http to a remote model API is refused.
	_ = policy.SetClearance(h, p, "ann", "secret", "t")
	t.Setenv("ANTHROPIC_BASE_URL", "http://llm.example.com")
	if _, err := startGateway(gw, spec); err == nil || !strings.Contains(err.Error(), "not https") {
		t.Fatalf("http upstream: %v", err)
	}
	// An engine the gateway cannot take over is refused.
	g2 := &aiGateway{h: h, name: "ann"}
	if _, err := startGateway(g2, &office.LaunchSpec{Name: "ann", Kind: "gemini", Opts: office.HireOpts{Name: "ann", Kind: "gemini"}}); err == nil {
		t.Fatal("gemini accepted")
	}
}

// A running gateway loads a new policy's rules (and new vault values)
// before its next request, keeping its placeholders; the example
// placeholders a level's text cites are never given to a value; the import
// says which gateways reload and policy gateway shows the version loaded.
func TestGatewayReloadsPolicy(t *testing.T) {
	t.Setenv("SB_HOME", t.TempDir())
	t.Setenv("SB_AGENT", "")
	var mu sync.Mutex
	var seen []string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		seen = append(seen, string(b))
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"content":[{"type":"text","text":"ok"}]}`)
	}))
	defer up.Close()
	t.Setenv("ANTHROPIC_BASE_URL", up.URL)
	old := RulesCheck
	RulesCheck = time.Hour // only the request's own check
	defer func() { RulesCheck = old }()
	h, err := hive.Open(filepath.Join(t.TempDir(), "hive"))
	if err != nil {
		t.Fatal(err)
	}
	proj := t.TempDir()
	const v1 = "levels:\n  - name: public\n  - name: secret\n    gateway: {required: true}\n    prompt: \"Placeholders such as «EMAIL_1» stand for real values.\"\n"
	p, err := policy.Parse([]byte(v1))
	if err != nil {
		t.Fatal(err)
	}
	p.Labels.Paths = []policy.PathLabel{{Glob: proj, Level: "public"}}
	if _, err := policy.Save(h, p, "t"); err != nil {
		t.Fatal(err)
	}
	p, _ = policy.Load(h)
	_ = h.EnsureAgent(hive.Role{Name: "ann", Kind: "claude", Cwd: proj, Sandbox: "claude-native"})
	if err := policy.SetClearance(h, p, "ann", "secret", "t"); err != nil {
		t.Fatal(err)
	}
	opts := office.HireOpts{Name: "ann", Kind: "claude", Cwd: proj, SbBin: "/opt/sb"}
	if _, err := office.Prepare(h, opts); err != nil {
		t.Fatal(err)
	}
	gw := &aiGateway{h: h, name: "ann"}
	defer gw.stop()
	env, err := startGateway(gw, &office.LaunchSpec{Name: "ann", Kind: "claude", Opts: opts})
	if err != nil {
		t.Fatal(err)
	}
	base := strings.TrimPrefix(env[0], "ANTHROPIC_BASE_URL=")
	send := func(text string) string {
		t.Helper()
		resp, err := http.Post(base+"/v1/messages", "application/json", strings.NewReader(`{"messages":[{"role":"user","content":"`+text+`"}]}`))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		mu.Lock()
		defer mu.Unlock()
		return seen[len(seen)-1]
	}
	// The example the level's text cites is never a real value's token.
	if got := send("mail ana@corp.es about Globex"); !strings.Contains(got, "«EMAIL_2»") || !strings.Contains(got, "Globex") {
		t.Fatalf("v1: %s", got)
	}
	if gs, _ := policy.ReadGatewayState(h, "ann"); gs.PolicyVersion != p.Version {
		t.Fatalf("state: %+v", gs)
	}
	// A new policy names Globex a customer: the very next request has it out,
	// and ana keeps her placeholder.
	p2, _ := policy.Load(h)
	p2.Dictionary.Customers = []string{"Globex"}
	if _, err := policy.Save(h, p2, "t"); err != nil {
		t.Fatal(err)
	}
	p2, _ = policy.Load(h)
	if got := send("mail ana@corp.es about Globex"); strings.Contains(got, "Globex") || !strings.Contains(got, "«CUSTOMER_1»") || !strings.Contains(got, "«EMAIL_2»") {
		t.Fatalf("v2: %s", got)
	}
	gs, _ := policy.ReadGatewayState(h, "ann")
	if gs.PolicyVersion != p2.Version || gs.Reloaded == "" || gs.ReloadError != "" {
		t.Fatalf("state after reload: %+v", gs)
	}
	// A secret added to the vault: out from the next request too.
	if err := office.SetSecret(h, "DEPLOY_KEY", "zq-very-secret-value-42", nil, ""); err != nil {
		t.Fatal(err)
	}
	if got := send("use zq-very-secret-value-42 now"); strings.Contains(got, "zq-very-secret-value-42") {
		t.Fatalf("secret: %s", got)
	}
	audit := strings.Join(policy.AuditTail(h, 50), "\n")
	if strings.Count(audit, `"gateway-reload"`) != 2 || strings.Contains(audit, "Globex") || strings.Contains(audit, "zq-very") {
		t.Fatalf("audit: %s", audit)
	}
	note := policyReloadNote(h, p)
	if !strings.Contains(note, "AI gateways running for ann") || !strings.Contains(note, "«EMAIL_1»") || strings.Contains(note, "warning") {
		t.Fatalf("note: %s", note)
	}
}
