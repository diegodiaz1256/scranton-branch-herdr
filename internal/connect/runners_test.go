package connect

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

// The secret in every encoding a command could print is masked.
func TestMaskEveryEncoding(t *testing.T) {
	v := `p@ss/w0rd+"x"&y=z`
	j, _ := json.Marshal(v)
	forms := []string{v, base64.StdEncoding.EncodeToString([]byte(v)), base64.RawURLEncoding.EncodeToString([]byte(v)),
		url.QueryEscape(v), url.PathEscape(v), string(j[1 : len(j)-1])}
	out := Mask("a "+strings.Join(forms, " | ")+" b", []string{v})
	for _, f := range forms {
		if strings.Contains(out, f) {
			t.Fatalf("%q left in %q", f, out)
		}
	}
	if !strings.HasPrefix(out, "a ***") || !strings.HasSuffix(out, "*** b") {
		t.Fatal(out)
	}
}

// runnerHive: an office with agent jim (no OS sandbox, so this runs
// anywhere), a secret and a gateway.
func runnerHive(t *testing.T) (*hive.Hive, string) {
	t.Helper()
	h := testHive(t)
	proj := filepath.Join(t.TempDir(), "proj")
	_ = os.MkdirAll(proj, 0o755)
	if err := h.EnsureAgent(hive.Role{Name: "jim", Kind: "codex", Cwd: proj, Sandbox: "none"}); err != nil {
		t.Fatal(err)
	}
	if _, err := office.AgentToken(h, "jim"); err != nil {
		t.Fatal(err)
	}
	if err := office.SetSecret(h, "TOK", secret, nil, ""); err != nil {
		t.Fatal(err)
	}
	startGateway(t, h)
	return h, proj
}

func TestRunnerThroughGateway(t *testing.T) {
	h, proj := runnerHive(t)
	old := RunnerAskWait
	RunnerAskWait = 500 * time.Millisecond
	t.Cleanup(func() { RunnerAskWait = old })
	_ = office.SetRunner(h, office.Runner{Name: "leak", Command: `echo "raw=$TOK"; printf %s "$TOK" | base64; pwd; env | grep -c '^SB_AGENT=' || true`, Secrets: []string{"TOK"}, Approval: office.ApproveNever})
	out, err := RunnerCall(h, "jim", RunnerRequest{Op: "run", Name: "leak"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, secret) || strings.Contains(out, base64.StdEncoding.EncodeToString([]byte(secret))) || !strings.Contains(out, "raw=***") {
		t.Fatalf("not masked: %s", out)
	}
	// pwd says the real path (macOS: /var is a link to /private/var).
	real, _ := filepath.EvalSymlinks(proj)
	if !strings.Contains(out, real) || !strings.Contains(out, "exit 0") {
		t.Fatalf("runs in jim's folder: %s", out)
	}
	if _, err := RunnerCall(h, "jim", RunnerRequest{Op: "run", Name: "rm -rf /"}); err == nil || !strings.Contains(err.Error(), "no runner named") {
		t.Fatal("an unknown runner:", err)
	}
	if l, _ := RunnerCall(h, "jim", RunnerRequest{Op: "list"}); !strings.Contains(l, "leak") || !strings.Contains(l, "TOK") || strings.Contains(l, secret) {
		t.Fatalf("list: %s", l)
	}
	// on-change: asked first; after a yes it runs; after an edit, asked again.
	_ = office.SetRunner(h, office.Runner{Name: "test", Command: "echo ran", Approval: office.ApproveOnChange})
	out, err = RunnerCall(h, "jim", RunnerRequest{Op: "run", Name: "test"})
	if err != nil || !strings.Contains(out, "was asked") || strings.Contains(out, "\nran") {
		t.Fatalf("asked first: %q %v", out, err)
	}
	asks := office.RunnerAsks(h)
	if len(asks) != 1 || asks[0].Agent != "jim" || asks[0].Kind != "run" {
		t.Fatalf("asks: %+v", asks)
	}
	if err := office.AnswerRun(h, asks[0].ID, true, false); err != nil {
		t.Fatal(err)
	}
	if out, _ = RunnerCall(h, "jim", RunnerRequest{Op: "run", Name: "test"}); !strings.Contains(out, "\nran") {
		t.Fatalf("approved: %q", out)
	}
	_ = os.WriteFile(filepath.Join(proj, "script.sh"), []byte("x"), 0o644)
	// The human answers while the gateway waits: the call runs at once.
	go func() {
		for i := 0; i < 50; i++ {
			if as := office.RunnerAsks(h); len(as) == 1 {
				_ = office.AnswerRun(h, as[0].ID, true, false)
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
	}()
	RunnerAskWait = 5 * time.Second
	if out, _ = RunnerCall(h, "jim", RunnerRequest{Op: "run", Name: "test"}); !strings.Contains(out, "\nran") {
		t.Fatalf("changed folder, approved while waiting: %q", out)
	}
	// Declined.
	_ = os.WriteFile(filepath.Join(proj, "script.sh"), []byte("y"), 0o644)
	go func() {
		for i := 0; i < 50; i++ {
			if as := office.RunnerAsks(h); len(as) == 1 {
				_ = office.AnswerRun(h, as[0].ID, false, false)
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
	}()
	if _, err = RunnerCall(h, "jim", RunnerRequest{Op: "run", Name: "test"}); err == nil || !strings.Contains(err.Error(), "declined") {
		t.Fatal("declined:", err)
	}
	// A proposal waits for the human.
	out, err = RunnerCall(h, "jim", RunnerRequest{Op: "propose", Name: "migrate", Command: "node m.js", Secrets: []string{"DB_URL"}, Why: "schema"})
	if err != nil || !strings.Contains(out, "DB_URL") {
		t.Fatalf("propose: %q %v", out, err)
	}
	// A bad token is refused.
	if c, err := net.Dial("unix", office.GatewaySocket(h)); err == nil {
		writeLine(c, hello{Token: strings.Repeat("0", 64), Connector: office.RunnersID})
		line, _ := bufio.NewReader(c).ReadString('\n')
		c.Close()
		if !strings.Contains(line, "revoked token") {
			t.Fatal("a bad token:", line)
		}
	}
	// The log has every run, never a value.
	b, _ := os.ReadFile(filepath.Join(h.Root, "log.jsonl"))
	if !strings.Contains(string(b), `"kind":"runner"`) || strings.Contains(string(b), secret) {
		t.Fatalf("log: %s", b)
	}
}

func TestRunnerTimeoutAndScope(t *testing.T) {
	h, _ := runnerHive(t)
	_ = office.SetSecret(h, "PAMS", "pam-only-secret-value", []string{"pam"}, "")
	_ = office.SetRunner(h, office.Runner{Name: "pams", Command: "echo $PAMS", Secrets: []string{"PAMS"}, Approval: office.ApproveNever})
	if _, err := RunnerRun(h, "jim", "pams"); err == nil || !strings.Contains(err.Error(), "not for jim") {
		t.Fatal("a secret scoped to pam:", err)
	}
	_ = office.SetRunner(h, office.Runner{Name: "slow", Command: "echo start; sleep 30", Approval: office.ApproveNever, TimeoutSec: 1})
	start := time.Now()
	out, err := RunnerRun(h, "jim", "slow")
	if err != nil || !strings.Contains(out, "stopped after") || time.Since(start) > 10*time.Second {
		t.Fatalf("timeout: %q %v", out, err)
	}
}
