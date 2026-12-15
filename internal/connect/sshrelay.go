package connect

// SSH through the office (the app's main/sshRelay.ts, as an ssh-agent
// relay): an agent's supervisor, outside its sandbox, serves it a unix
// socket it gets as SSH_AUTH_SOCK. The relay speaks the ssh-agent protocol
// (draft-miller-ssh-agent) to the agent's ssh and to the human's real
// ssh-agent, and passes on only:
//
//   - the list of public keys (REQUEST_IDENTITIES);
//   - a signature for a user sign-in (SIGN_REQUEST) to a host the office
//     allows (github.com by default), for an agent the human switched it on
//     for and approved for that host (once or always), every one logged
//     (agent, host, key fingerprint, allowed or why not).
//
// Which host: OpenSSH (8.9+) tells its agent with session-bind@openssh.com
// the server's host key, the session id and the server's signature over it.
// The relay checks that signature, finds the host whose known key it is
// (the human's ~/.ssh/known_hosts, plus GitHub's published keys), and signs
// only sign-in data of that same session. An ssh that sends no binding, or
// a binding made for forwarding, gets nothing. Adding, removing or locking
// keys, smartcards and every other extension are refused. Private keys and
// the real socket never enter the sandbox.

import (
	"bufio"
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"hash"
	"io"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

// ssh-agent message numbers.
const (
	agentFailure          = 5
	agentSuccess          = 6
	agentcRequestIDs      = 11
	agentIdentitiesAnswer = 12
	agentcSignRequest     = 13
	agentSignResponse     = 14
	agentcExtension       = 27
	agentExtensionFailure = 28

	msgUserauthRequest = 50
	maxAgentMsg        = 256 << 10
)

// SSHAskWait is how long a sign request waits for the human's answer.
var SSHAskWait = 90 * time.Second

// SSHRelay serves one agent's ssh-agent socket.
type SSHRelay struct {
	Agent string
	// Upstream dials the human's ssh-agent.
	Upstream func() (net.Conn, error)
	// Hosts are the hosts the office signs for (normalized names).
	Hosts func() []string
	// HostKeys are the known host keys (wire blobs) of a host.
	HostKeys func(host string) [][]byte
	// Enabled: the switch is on for this agent now.
	Enabled func() bool
	// Allowed: an approval for host (spends a one-time one).
	Allowed func(host string) bool
	// Ask asks the human and waits: allow, and whether they answered.
	Ask func(host, fp string) (allow, answered bool)
	// Log records one event.
	Log func(map[string]any)
	// Peer refuses a connection that is not from the agent (nil: any).
	Peer func(net.Conn) error
}

// NewSSHRelay wires a relay to the office: its settings, grants, questions
// (the Secrets view) and log; upstream is the human's ssh-agent socket.
func NewSSHRelay(h *hive.Hive, agent, upstream string) *SSHRelay {
	return &SSHRelay{
		Agent: agent,
		Upstream: func() (net.Conn, error) {
			if upstream == "" {
				return nil, errors.New("no ssh-agent where the office runs (SSH_AUTH_SOCK is not set)")
			}
			return net.DialTimeout("unix", upstream, 3*time.Second)
		},
		Hosts:    func() []string { return office.LoadAccess(h).Hosts() },
		HostKeys: KnownHostKeys(knownHostsFiles()),
		Enabled:  func() bool { return office.SSHEnabled(h, agent) },
		Allowed:  func(host string) bool { return office.SSHAllowed(h, agent, host) },
		Ask: func(host, fp string) (bool, bool) {
			a, err := office.FileSSHAsk(h, agent, host, fp)
			if err != nil {
				return false, false
			}
			h.Log(map[string]any{"kind": "ssh-asked", "agent": agent, "host": host, "key": fp, "id": a.ID})
			notifyHuman(h, "sb: "+agent+" wants to sign in to "+host+" over SSH", "Approve or decline in the dashboard's Secrets view (V), or sb runner approve "+a.ID)
			ans, ok := office.WaitRunnerAnswer(h, a.ID, SSHAskWait)
			if !ok {
				return false, false
			}
			// A yes left a grant: spend it (a one-time one is for this signature).
			return ans.Allow && office.SSHAllowed(h, agent, host), true
		},
		Log: func(rec map[string]any) { h.Log(rec) },
	}
}

// Serve accepts until ln closes.
func (r *SSHRelay) Serve(ln net.Listener) error {
	for {
		c, err := ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		go r.ServeConn(c)
	}
}

func (r *SSHRelay) log(rec map[string]any) {
	if r.Log != nil {
		rec["agent"] = r.Agent
		r.Log(rec)
	}
}

// relayConn is one client connection's state.
type relayConn struct {
	host    string // the verified host of the last session-bind ("" unknown)
	session []byte // its session id
	bound   bool   // a binding was seen (verified or not)
}

// ServeConn speaks the agent protocol with one client.
func (r *SSHRelay) ServeConn(c net.Conn) {
	defer c.Close()
	if r.Peer != nil {
		if err := r.Peer(c); err != nil {
			r.log(map[string]any{"kind": "ssh-refused", "why": "peer: " + err.Error()})
			return
		}
	}
	var up net.Conn
	defer func() {
		if up != nil {
			up.Close()
		}
	}()
	upstream := func(msg []byte) ([]byte, error) {
		if up == nil {
			u, err := r.Upstream()
			if err != nil {
				return nil, err
			}
			up = u
		}
		_ = up.SetDeadline(time.Now().Add(2 * time.Minute)) // a hardware key may wait for a touch
		if err := writeAgentMsg(up, msg); err != nil {
			return nil, err
		}
		return readAgentMsg(up)
	}
	st := &relayConn{}
	br := bufio.NewReader(c)
	for {
		msg, err := readAgentMsg(br)
		if err != nil {
			return
		}
		if err := writeAgentMsg(c, r.handle(st, msg, upstream)); err != nil {
			return
		}
	}
}

var failureMsg = []byte{agentFailure}

func (r *SSHRelay) handle(st *relayConn, msg []byte, upstream func([]byte) ([]byte, error)) []byte {
	switch msg[0] {
	case agentcRequestIDs:
		rep, err := upstream(msg)
		if err != nil || len(rep) == 0 || rep[0] != agentIdentitiesAnswer {
			if err != nil {
				r.log(map[string]any{"kind": "ssh-upstream", "error": err.Error()})
			}
			return failureMsg
		}
		return rep
	case agentcExtension:
		return r.extension(st, msg[1:])
	case agentcSignRequest:
		return r.sign(st, msg, upstream)
	}
	r.log(map[string]any{"kind": "ssh-refused", "why": fmt.Sprintf("message %d is not relayed", msg[0])})
	return failureMsg
}

// extension takes session-bind@openssh.com and refuses every other one.
func (r *SSHRelay) extension(st *relayConn, p []byte) []byte {
	name, rest, ok := sshString(p)
	if !ok || string(name) != "session-bind@openssh.com" {
		return []byte{agentExtensionFailure}
	}
	hostKey, rest, ok1 := sshString(rest)
	sid, rest, ok2 := sshString(rest)
	sig, rest, ok3 := sshString(rest)
	if !ok1 || !ok2 || !ok3 || len(rest) != 1 {
		return failureMsg
	}
	st.bound, st.host, st.session = true, "", nil
	if rest[0] != 0 {
		r.log(map[string]any{"kind": "ssh-refused", "why": "agent forwarding is not relayed"})
		return failureMsg
	}
	if err := verifySSHSig(hostKey, sid, sig); err != nil {
		r.log(map[string]any{"kind": "ssh-refused", "why": "session binding: " + err.Error()})
		return failureMsg
	}
	st.session = append([]byte{}, sid...)
	for _, host := range r.Hosts() {
		for _, k := range r.HostKeys(host) {
			if bytes.Equal(k, hostKey) {
				st.host = host
				return []byte{agentSuccess}
			}
		}
	}
	// An unknown host: the binding stands (sign requests for it are refused
	// with a reason in the log).
	st.host = ""
	r.log(map[string]any{"kind": "ssh-refused", "why": "the server's host key is not one of an allowed host (" + strings.Join(r.Hosts(), ", ") + ")", "hostkey": keyFingerprint(hostKey)})
	return []byte{agentSuccess}
}

// sign checks one sign request and passes it on, or refuses it.
func (r *SSHRelay) sign(st *relayConn, msg []byte, upstream func([]byte) ([]byte, error)) []byte {
	key, rest, ok1 := sshString(msg[1:])
	data, rest, ok2 := sshString(rest)
	if !ok1 || !ok2 || len(rest) != 4 {
		return failureMsg
	}
	fp := keyFingerprint(key)
	rec := map[string]any{"kind": "ssh-sign", "key": fp, "allowed": false}
	no := func(why string) []byte {
		rec["why"] = why
		r.log(rec)
		return failureMsg
	}
	if st.host != "" {
		rec["host"] = st.host
	}
	if !r.Enabled() {
		return no("SSH through the office is off for this agent")
	}
	switch {
	case !st.bound:
		return no("no session binding: ssh too old (OpenSSH 8.9+ needed), so the host is unknown")
	case st.session == nil:
		return no("the session binding did not verify")
	case st.host == "":
		return no("not an allowed host")
	}
	sid, after, ok := sshString(data)
	if !ok || !bytes.Equal(sid, st.session) || len(after) == 0 || after[0] != msgUserauthRequest {
		return no("not a sign-in to the bound session")
	}
	if !r.Allowed(st.host) {
		allow, answered := r.Ask(st.host, fp)
		switch {
		case !answered:
			return no("the human has not answered yet: run the git command again after they approve")
		case !allow:
			return no("the human declined")
		}
	}
	rep, err := upstream(msg)
	if err != nil {
		return no("the human's ssh-agent: " + err.Error())
	}
	if len(rep) == 0 || rep[0] != agentSignResponse {
		return no("the human's ssh-agent refused")
	}
	rec["allowed"] = true
	r.log(rec)
	return rep
}

// ---- wire format ----

func readAgentMsg(rd io.Reader) ([]byte, error) {
	var n [4]byte
	if _, err := io.ReadFull(rd, n[:]); err != nil {
		return nil, err
	}
	l := binary.BigEndian.Uint32(n[:])
	if l == 0 || l > maxAgentMsg {
		return nil, fmt.Errorf("agent message of %d bytes", l)
	}
	b := make([]byte, l)
	_, err := io.ReadFull(rd, b)
	return b, err
}

func writeAgentMsg(w io.Writer, msg []byte) error {
	b := make([]byte, 4+len(msg))
	binary.BigEndian.PutUint32(b, uint32(len(msg)))
	copy(b[4:], msg)
	_, err := w.Write(b)
	return err
}

// sshString reads one SSH string.
func sshString(b []byte) (s, rest []byte, ok bool) {
	if len(b) < 4 {
		return nil, nil, false
	}
	n := binary.BigEndian.Uint32(b)
	if uint64(n) > uint64(len(b)-4) {
		return nil, nil, false
	}
	return b[4 : 4+n], b[4+n:], true
}

// SSHWireString encodes an SSH string.
func SSHWireString(s []byte) []byte {
	b := make([]byte, 4+len(s))
	binary.BigEndian.PutUint32(b, uint32(len(s)))
	copy(b[4:], s)
	return b
}

// keyFingerprint is SHA256:… of a key blob, as ssh-keygen -l prints it.
func keyFingerprint(blob []byte) string {
	sum := sha256.Sum256(blob)
	return "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:])
}

// verifySSHSig checks an SSH signature blob by a public key blob over data
// (ssh-ed25519, ecdsa-sha2-nistp256/384/521, rsa-sha2-256/512).
func verifySSHSig(keyBlob, data, sigBlob []byte) error {
	kt, kr, ok := sshString(keyBlob)
	if !ok {
		return errors.New("bad host key")
	}
	st, sr, ok := sshString(sigBlob)
	if !ok {
		return errors.New("bad signature")
	}
	sig, _, ok := sshString(sr)
	if !ok {
		return errors.New("bad signature")
	}
	switch string(kt) {
	case "ssh-ed25519":
		pk, _, ok := sshString(kr)
		if !ok || len(pk) != ed25519.PublicKeySize || string(st) != "ssh-ed25519" {
			return errors.New("bad ed25519 key or signature")
		}
		if !ed25519.Verify(pk, data, sig) {
			return errors.New("signature does not verify")
		}
		return nil
	case "ecdsa-sha2-nistp256", "ecdsa-sha2-nistp384", "ecdsa-sha2-nistp521":
		if string(st) != string(kt) {
			return errors.New("signature type differs from the key")
		}
		_, kr, _ = sshString(kr) // curve name
		pt, _, ok := sshString(kr)
		if !ok {
			return errors.New("bad ecdsa key")
		}
		var curve elliptic.Curve
		var hf hash.Hash
		switch string(kt) {
		case "ecdsa-sha2-nistp256":
			curve, hf = elliptic.P256(), sha256.New()
		case "ecdsa-sha2-nistp384":
			curve, hf = elliptic.P384(), sha512.New384()
		default:
			curve, hf = elliptic.P521(), sha512.New()
		}
		x, y := elliptic.Unmarshal(curve, pt) //nolint:staticcheck // the raw point is what SSH sends
		if x == nil {
			return errors.New("bad ecdsa point")
		}
		rb, rest, ok1 := sshString(sig)
		sb, _, ok2 := sshString(rest)
		if !ok1 || !ok2 {
			return errors.New("bad ecdsa signature")
		}
		hf.Write(data)
		if !ecdsa.Verify(&ecdsa.PublicKey{Curve: curve, X: x, Y: y}, hf.Sum(nil), new(big.Int).SetBytes(rb), new(big.Int).SetBytes(sb)) {
			return errors.New("signature does not verify")
		}
		return nil
	case "ssh-rsa":
		e, rest, ok1 := sshString(kr)
		n, _, ok2 := sshString(rest)
		if !ok1 || !ok2 || len(e) > 4 {
			return errors.New("bad rsa key")
		}
		pub := &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}
		if pub.N.BitLen() < 2048 {
			return errors.New("rsa host key shorter than 2048 bits")
		}
		var h crypto.Hash
		var sum []byte
		switch string(st) {
		case "rsa-sha2-256":
			s := sha256.Sum256(data)
			h, sum = crypto.SHA256, s[:]
		case "rsa-sha2-512":
			s := sha512.Sum512(data)
			h, sum = crypto.SHA512, s[:]
		default:
			return errors.New("rsa signature without sha2")
		}
		if rsa.VerifyPKCS1v15(pub, h, sum, sig) != nil {
			return errors.New("signature does not verify")
		}
		return nil
	}
	return fmt.Errorf("host key type %q not supported", hive.Clean(string(kt), 40))
}

// ---- known host keys ----

// GitHubHostKeys are github.com's published SSH host keys
// (https://docs.github.com/en/authentication/keeping-your-account-and-data-secure/githubs-ssh-key-fingerprints).
var GitHubHostKeys = []string{
	"ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl",
	"ecdsa-sha2-nistp256 AAAAE2VjZHNhLXNoYTItbmlzdHAyNTYAAAAIbmlzdHAyNTYAAABBBEmKSENjQEezOmxkZMy7opKgwFB9nkt5YRrYMjNuG5N87uRgg6CLrbo5wAdT/y6v0mKV0U2w0WZ2YB/++Tpockg=",
	"ssh-rsa AAAAB3NzaC1yc2EAAAADAQABAAABgQCj7ndNxQowgcQnjshcLrqPEiiphnt+VTTvDP6mHBL9j1aNUkY4Ue1gvwnGLVlOhGeYrnZaMgRK6+PKCUXaDbC7qtbW8gIkhL7aGCsOr/C56SJMy/BCZfxd1nWzAOxSDPgVsmerOBYfNqltV9/hWCqBywINIR+5dIg6JTJ72pcEpEjcYgXkE2YEFXV1JHnsKgbLWNlhScqb2UmyRkQyytRLtL+38TGxkxCflmO+5Z8CSSNY7GidjMIZ7Q4zMjA2n1nGrlTDkzwDCsw+wqFPGQA179cnfGWOWRVruj16z6XyvxvjJwbz0wQZ75XK5tKSb7FNyeIEs4TT4jk+S4dhPeAUC5y+bDYirYgM4GC7uEnztnZyaVWQ7B381AK4Qdrwt51ZqExKbQpTUNn+EjqoTwvqNj4kqx5QUCI0ThS/YkOxJCXmPUWZbhjpCg56i+2aB6CmK2JGhn57K5mj0MNdBXA4/WnwH6XoPWJzK5Nyu2zB3nAZp+S5hpQs+p1vN1/wsjk=",
}

// knownHostsFiles: the human's (outside the sandbox).
func knownHostsFiles() []string {
	home, _ := os.UserHomeDir()
	return []string{filepath.Join(home, ".ssh", "known_hosts"), "/etc/ssh/ssh_known_hosts"}
}

// KnownHostKeys finds a host's keys (port 22) in known_hosts files, plus
// GitHub's published ones for github.com. Revoked (@revoked) and CA
// (@cert-authority) lines are skipped.
func KnownHostKeys(files []string) func(host string) [][]byte {
	var mu sync.Mutex
	cache := map[string][][]byte{}
	return func(host string) [][]byte {
		mu.Lock()
		defer mu.Unlock()
		if k, ok := cache[host]; ok {
			return k
		}
		var out [][]byte
		add := func(line string) {
			f := strings.Fields(line)
			if len(f) >= 2 {
				if b, err := base64.StdEncoding.DecodeString(f[1]); err == nil {
					out = append(out, b)
				}
			}
		}
		if host == "github.com" {
			for _, l := range GitHubHostKeys {
				add(l)
			}
		}
		for _, p := range files {
			b, err := os.ReadFile(p)
			if err != nil {
				continue
			}
			for _, line := range strings.Split(string(b), "\n") {
				f := strings.Fields(line)
				if len(f) < 3 || strings.HasPrefix(f[0], "#") || strings.HasPrefix(f[0], "@") {
					continue
				}
				if knownHostMatch(f[0], host) {
					add(strings.Join(f[1:], " "))
				}
			}
		}
		cache[host] = out
		return out
	}
}

// knownHostMatch: a known_hosts host field names host on port 22 (plain
// names, comma lists, [host]:22, hashed |1|salt|hash entries; a negated
// or wildcard pattern never matches here).
func knownHostMatch(field, host string) bool {
	if strings.HasPrefix(field, "|1|") {
		parts := strings.Split(field, "|")
		if len(parts) != 4 {
			return false
		}
		salt, err1 := base64.StdEncoding.DecodeString(parts[2])
		want, err2 := base64.StdEncoding.DecodeString(parts[3])
		if err1 != nil || err2 != nil {
			return false
		}
		m := hmac.New(sha1.New, salt)
		m.Write([]byte(host))
		return hmac.Equal(m.Sum(nil), want)
	}
	for _, p := range strings.Split(field, ",") {
		p = strings.ToLower(p)
		if p == host || p == "["+host+"]:22" {
			return true
		}
	}
	return false
}
