package connect

import (
	"bufio"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"scranton-branch-herdr/internal/office"
)

func cat(parts ...[]byte) []byte {
	var b []byte
	for _, p := range parts {
		b = append(b, p...)
	}
	return b
}

func s(b []byte) []byte                   { return SSHWireString(b) }
func ss(v string) []byte                  { return SSHWireString([]byte(v)) }
func edBlob(pub ed25519.PublicKey) []byte { return cat(ss("ssh-ed25519"), s(pub)) }

// fakeAgent is the human's ssh-agent: one ed25519 key; it signs anything.
type fakeAgent struct {
	priv  ed25519.PrivateKey
	mu    sync.Mutex
	signs int
}

func newFakeAgent(t *testing.T) *fakeAgent {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return &fakeAgent{priv: priv}
}

func (f *fakeAgent) blob() []byte { return edBlob(f.priv.Public().(ed25519.PublicKey)) }

func (f *fakeAgent) dial() (net.Conn, error) {
	a, b := net.Pipe()
	go func() {
		defer b.Close()
		r := bufio.NewReader(b)
		for {
			msg, err := readAgentMsg(r)
			if err != nil {
				return
			}
			var rep []byte
			switch msg[0] {
			case agentcRequestIDs:
				rep = cat([]byte{agentIdentitiesAnswer}, []byte{0, 0, 0, 1}, s(f.blob()), ss("me@laptop"))
			case agentcSignRequest:
				_, rest, _ := sshString(msg[1:])
				data, _, _ := sshString(rest)
				f.mu.Lock()
				f.signs++
				f.mu.Unlock()
				rep = cat([]byte{agentSignResponse}, s(cat(ss("ssh-ed25519"), s(ed25519.Sign(f.priv, data)))))
			default:
				rep = []byte{agentSuccess} // a real agent would add keys: the relay must never pass these
			}
			if writeAgentMsg(b, rep) != nil {
				return
			}
		}
	}()
	return a, nil
}

func (f *fakeAgent) count() int { f.mu.Lock(); defer f.mu.Unlock(); return f.signs }

// relayRig: a relay for jim with github.com allowed (its key: hostPub).
type relayRig struct {
	r       *SSHRelay
	up      *fakeAgent
	host    ed25519.PrivateKey
	other   ed25519.PrivateKey
	logs    []map[string]any
	mu      sync.Mutex
	enabled bool
	granted bool
	asked   int
	answer  [2]bool // allow, answered
}

func newRig(t *testing.T) *relayRig {
	g := &relayRig{up: newFakeAgent(t), enabled: true}
	_, g.host, _ = ed25519.GenerateKey(rand.Reader)
	_, g.other, _ = ed25519.GenerateKey(rand.Reader)
	g.r = &SSHRelay{
		Agent:    "jim",
		Upstream: g.up.dial,
		Hosts:    func() []string { return []string{"github.com"} },
		HostKeys: func(h string) [][]byte {
			if h == "github.com" {
				return [][]byte{edBlob(g.host.Public().(ed25519.PublicKey))}
			}
			return nil
		},
		Enabled: func() bool { return g.enabled },
		Allowed: func(string) bool { return g.granted },
		Ask: func(host, fp string) (bool, bool) {
			g.mu.Lock()
			g.asked++
			g.mu.Unlock()
			return g.answer[0], g.answer[1]
		},
		Log: func(m map[string]any) { g.mu.Lock(); g.logs = append(g.logs, m); g.mu.Unlock() },
	}
	return g
}

func (g *relayRig) lastLog() map[string]any {
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.logs) == 0 {
		return nil
	}
	return g.logs[len(g.logs)-1]
}

// client opens a connection to the relay.
type agentClient struct {
	c net.Conn
	r *bufio.Reader
	t *testing.T
}

func (g *relayRig) client(t *testing.T) *agentClient {
	a, b := net.Pipe()
	go g.r.ServeConn(b)
	t.Cleanup(func() { a.Close() })
	_ = a.SetDeadline(time.Now().Add(5 * time.Second))
	return &agentClient{c: a, r: bufio.NewReader(a), t: t}
}

func (c *agentClient) call(msg []byte) []byte {
	c.t.Helper()
	if err := writeAgentMsg(c.c, msg); err != nil {
		c.t.Fatal(err)
	}
	rep, err := readAgentMsg(c.r)
	if err != nil {
		c.t.Fatal(err)
	}
	return rep
}

func bindMsg(hostKey ed25519.PrivateKey, sid []byte, forwarding byte) []byte {
	sig := cat(ss("ssh-ed25519"), s(ed25519.Sign(hostKey, sid)))
	return cat([]byte{agentcExtension}, ss("session-bind@openssh.com"), s(edBlob(hostKey.Public().(ed25519.PublicKey))), s(sid), s(sig), []byte{forwarding})
}

func signMsg(key, sid []byte) []byte {
	data := cat(s(sid), []byte{msgUserauthRequest}, ss("git"), ss("ssh-connection"), ss("publickey"))
	return cat([]byte{agentcSignRequest}, s(key), s(data), []byte{0, 0, 0, 0})
}

func newSID() []byte { b := make([]byte, 32); _, _ = rand.Read(b); return b }

func TestSSHRelayListsKeys(t *testing.T) {
	g := newRig(t)
	rep := g.newClient(t).call([]byte{agentcRequestIDs})
	if rep[0] != agentIdentitiesAnswer || !strings.Contains(string(rep), "me@laptop") {
		t.Fatalf("identities: %v", rep)
	}
}

func (g *relayRig) newClient(t *testing.T) *agentClient { return g.client(t) }

func TestSSHRelayApprovedSign(t *testing.T) {
	g := newRig(t)
	g.answer = [2]bool{true, true}
	c := g.client(t)
	sid := newSID()
	if rep := c.call(bindMsg(g.host, sid, 0)); rep[0] != agentSuccess {
		t.Fatalf("bind: %v", rep)
	}
	rep := c.call(signMsg(g.up.blob(), sid))
	if rep[0] != agentSignResponse || g.up.count() != 1 || g.asked != 1 {
		t.Fatalf("sign: %v signs %d asked %d", rep[0], g.up.count(), g.asked)
	}
	l := g.lastLog()
	if l["kind"] != "ssh-sign" || l["allowed"] != true || l["host"] != "github.com" || l["agent"] != "jim" || l["key"] != keyFingerprint(g.up.blob()) {
		t.Fatalf("log: %v", l)
	}
	// Granted always: no question.
	g.granted = true
	if rep := c.call(signMsg(g.up.blob(), sid)); rep[0] != agentSignResponse || g.asked != 1 {
		t.Fatalf("granted sign: %v asked %d", rep[0], g.asked)
	}
}

func TestSSHRelayRefusals(t *testing.T) {
	cases := []struct {
		name  string
		setup func(g *relayRig, c *agentClient) []byte // the sign request
		why   string
	}{
		{"no binding", func(g *relayRig, c *agentClient) []byte { return signMsg(g.up.blob(), newSID()) }, "no session binding"},
		{"host not allowed", func(g *relayRig, c *agentClient) []byte {
			sid := newSID()
			c.call(bindMsg(g.other, sid, 0))
			return signMsg(g.up.blob(), sid)
		}, "not an allowed host"},
		{"forged binding", func(g *relayRig, c *agentClient) []byte {
			sid := newSID()
			m := bindMsg(g.host, sid, 0)
			m[len(m)-2] ^= 1 // the signature's last byte
			c.call(m)
			return signMsg(g.up.blob(), sid)
		}, "did not verify"},
		{"forwarding", func(g *relayRig, c *agentClient) []byte {
			sid := newSID()
			c.call(bindMsg(g.host, sid, 1))
			return signMsg(g.up.blob(), sid)
		}, "did not verify"},
		{"other session", func(g *relayRig, c *agentClient) []byte {
			c.call(bindMsg(g.host, newSID(), 0))
			return signMsg(g.up.blob(), newSID())
		}, "not a sign-in"},
		{"git object, not a sign-in", func(g *relayRig, c *agentClient) []byte {
			sid := newSID()
			c.call(bindMsg(g.host, sid, 0))
			return cat([]byte{agentcSignRequest}, s(g.up.blob()), s(cat(ss("SSHSIG"), ss("git"))), []byte{0, 0, 0, 0})
		}, "not a sign-in"},
		{"switched off", func(g *relayRig, c *agentClient) []byte {
			g.enabled = false
			sid := newSID()
			c.call(bindMsg(g.host, sid, 0))
			return signMsg(g.up.blob(), sid)
		}, "is off"},
		{"declined", func(g *relayRig, c *agentClient) []byte {
			g.answer = [2]bool{false, true}
			sid := newSID()
			c.call(bindMsg(g.host, sid, 0))
			return signMsg(g.up.blob(), sid)
		}, "declined"},
		{"not answered", func(g *relayRig, c *agentClient) []byte {
			sid := newSID()
			c.call(bindMsg(g.host, sid, 0))
			return signMsg(g.up.blob(), sid)
		}, "not answered"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			g := newRig(t)
			c := g.client(t)
			rep := c.call(tc.setup(g, c))
			if rep[0] != agentFailure || g.up.count() != 0 {
				t.Fatalf("got %v, %d signatures", rep, g.up.count())
			}
			l := g.lastLog()
			if l["kind"] != "ssh-sign" || l["allowed"] != false || !strings.Contains(l["why"].(string), tc.why) {
				t.Fatalf("log: %v", l)
			}
		})
	}
}

// Key management and other extensions never reach the human's agent.
func TestSSHRelayRefusesKeyManagement(t *testing.T) {
	g := newRig(t)
	c := g.client(t)
	for _, m := range [][]byte{{17, 0, 0, 0, 0}, {18}, {19}, {22}, {25}} {
		if rep := c.call(m); rep[0] != agentFailure {
			t.Fatalf("message %d: %v", m[0], rep)
		}
	}
	if rep := c.call(cat([]byte{agentcExtension}, ss("query"))); rep[0] != agentExtensionFailure {
		t.Fatalf("query: %v", rep)
	}
}

func TestVerifyECDSABinding(t *testing.T) {
	k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	pt := elliptic.Marshal(elliptic.P256(), k.X, k.Y) //nolint:staticcheck
	blob := cat(ss("ecdsa-sha2-nistp256"), ss("nistp256"), s(pt))
	data := newSID()
	sum := sha256.Sum256(data)
	r, sg, _ := ecdsa.Sign(rand.Reader, k, sum[:])
	mp := func(i *big.Int) []byte {
		b := i.Bytes()
		if len(b) > 0 && b[0]&0x80 != 0 {
			b = append([]byte{0}, b...)
		}
		return s(b)
	}
	sig := cat(ss("ecdsa-sha2-nistp256"), s(cat(mp(r), mp(sg))))
	if err := verifySSHSig(blob, data, sig); err != nil {
		t.Fatal(err)
	}
	if verifySSHSig(blob, newSID(), sig) == nil {
		t.Fatal("verified other data")
	}
}

// GitHub's built-in keys are the published ones (by fingerprint).
func TestGitHubHostKeys(t *testing.T) {
	want := map[string]bool{"SHA256:+DiY3wvvV6TuJJhbpZisF/zLDA0zPMSvHdkr4UvCOqU": true, "SHA256:p2QAMXNIC1TJYWeIOttrVc98/R1BUFWu3/LiyKgUfQM": true,
		"SHA256:uNiVztksCsDhcc0u9e8BujQXVUpKZIDTMczCvj3tD2s": true}
	keys := KnownHostKeys(nil)("github.com")
	if len(keys) != len(GitHubHostKeys) {
		t.Fatalf("%d keys", len(keys))
	}
	for _, k := range keys {
		if !want[keyFingerprint(k)] {
			t.Errorf("unexpected github key %s", keyFingerprint(k))
		}
	}
}

func TestKnownHostsMatch(t *testing.T) {
	_, hk, _ := ed25519.GenerateKey(rand.Reader)
	line := "ssh-ed25519 " + base64.StdEncoding.EncodeToString(edBlob(hk.Public().(ed25519.PublicKey)))
	salt := []byte("0123456789abcdef0123")
	m := hmac.New(sha1.New, salt)
	m.Write([]byte("git.example.org"))
	hashed := "|1|" + base64.StdEncoding.EncodeToString(salt) + "|" + base64.StdEncoding.EncodeToString(m.Sum(nil))
	f := filepath.Join(t.TempDir(), "known_hosts")
	_ = os.WriteFile(f, []byte(strings.Join([]string{
		"gitlab.com,1.2.3.4 " + line,
		hashed + " " + line,
		"[ssh.example.net]:2222 " + line,
		"@revoked evil.example " + line,
		"*.example.com " + line,
	}, "\n")), 0o600)
	keys := KnownHostKeys([]string{f})
	for host, n := range map[string]int{"gitlab.com": 1, "git.example.org": 1, "ssh.example.net": 0, "evil.example": 0, "a.example.com": 0} {
		if got := len(keys(host)); got != n {
			t.Errorf("%s: %d keys, want %d", host, got, n)
		}
	}
}

// The office side: a question in the Secrets view, once spends, always stays.
func TestSSHGrantsAndAsks(t *testing.T) {
	h := testHive(t)
	if office.SSHAllowed(h, "jim", "github.com") {
		t.Fatal("allowed before any answer")
	}
	a, err := office.FileSSHAsk(h, "jim", "github.com", "SHA256:x")
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := office.FileSSHAsk(h, "jim", "github.com", "SHA256:x"); b.ID != a.ID {
		t.Fatal("the same question twice")
	}
	if err := office.AnswerRun(h, a.ID, true, false); err != nil {
		t.Fatal(err)
	}
	if !office.SSHAllowed(h, "jim", "github.com") || office.SSHAllowed(h, "jim", "github.com") {
		t.Fatal("once must allow exactly one signature")
	}
	if office.SSHAllowed(h, "pam", "github.com") {
		t.Fatal("another agent")
	}
	a, _ = office.FileSSHAsk(h, "jim", "github.com", "SHA256:x")
	_ = office.AnswerRun(h, a.ID, true, true)
	if !office.SSHAllowed(h, "jim", "github.com") || !office.SSHAllowed(h, "jim", "github.com") || office.SSHAllowed(h, "jim", "gitlab.com") {
		t.Fatal("always is per agent and host")
	}
	if n, _ := office.RevokeSSH(h, "jim", ""); n != 1 || office.SSHAllowed(h, "jim", "github.com") {
		t.Fatal("revoke")
	}
	if err := office.SaveAccess(h, office.AccessSettings{SSHHosts: []string{"git@github.com:22"}}); err == nil {
		t.Fatal("a host with a user and port is refused")
	}
	if got := office.LoadAccess(h).Hosts(); len(got) != 1 || got[0] != "github.com" {
		t.Fatalf("default hosts %v", got)
	}
}
