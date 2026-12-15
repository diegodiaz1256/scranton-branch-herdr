package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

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
