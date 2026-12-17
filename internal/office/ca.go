package office

// The CA bundle: one setting, for the office or for every office, that
// makes a private or corporate CA trusted everywhere sb starts something
// that talks TLS: connector servers (the gateway's stdio servers), the REST
// broker and remote MCP calls (sb's own Go clients), triggers (gh, glab)
// and the agents' own processes.
//
// Every runtime reads its own variable, and most of them replace the
// system's roots instead of adding to them (SSL_CERT_FILE, REQUESTS_CA_BUNDLE,
// CURL_CA_BUNDLE, GIT_SSL_CAINFO): they get a merged file, the system's
// roots followed by the office's PEM, so public hosts keep working. Node's
// NODE_EXTRA_CA_CERTS adds: it gets the office's PEM alone.
//
// The PEM is copied when it is set (StateBase()/ca/<sha>/), so no file an
// agent might be able to write decides what the office trusts; setting it
// again picks up a changed file. The setting itself lives in the secrets
// folder, which no agent can read or write.

import (
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"scranton-branch-herdr/internal/hive"
)

// CAConfig is ca.json: where the PEM came from and its copy's digest.
type CAConfig struct {
	Source string    `json:"source"`
	SHA256 string    `json:"sha256"`
	Set    time.Time `json:"set"`
}

// CAInfo is the bundle in force for an office.
type CAInfo struct {
	Scope  string // "office" or "global"
	Source string // the file it was copied from
	PEM    string // the office's certificates (the copy)
	Merged string // the system's roots and the office's certificates
	System string // the system's roots it was merged with ("" if none was found)
	Certs  []*x509.Certificate
}

// CAEnvVars are the variables CAEnv sets: who reads which.
var CAEnvVars = []string{
	"NODE_EXTRA_CA_CERTS", // Node (adds to its roots)
	"NODE_USE_SYSTEM_CA",  // Node ≥ 23.8 / 22.15: the system's store too
	"SSL_CERT_FILE",       // OpenSSL, Go (Linux), Python's ssl, uv, Ruby
	"REQUESTS_CA_BUNDLE",  // Python requests, pip
	"CURL_CA_BUNDLE",      // curl, pip
	"GIT_SSL_CAINFO",      // git over https
}

const maxCAFile = 1 << 20

func caConfigPath(h *hive.Hive) string {
	if h == nil {
		return filepath.Join(hive.StateBase(), "secrets", "ca-global.json")
	}
	return filepath.Join(SecretsDir(h), "ca.json")
}

func caDir(sum string) string { return filepath.Join(hive.StateBase(), "ca", sum) }

// systemRoots: the system's CA file, where the usual distributions keep it.
var systemRoots = func() string {
	for _, p := range []string{
		"/etc/ssl/certs/ca-certificates.crt", // Debian, Ubuntu, Arch, Gentoo
		"/etc/pki/tls/certs/ca-bundle.crt",   // Fedora, RHEL
		"/etc/ssl/ca-bundle.pem",             // openSUSE
		"/etc/pki/tls/cacert.pem",            // OpenELEC
		"/etc/pki/ca-trust/extracted/pem/tls-ca-bundle.pem",
		"/etc/ssl/cert.pem", // macOS, Alpine, BSDs
	} {
		if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() && st.Size() > 0 {
			return p
		}
	}
	return ""
}

// ParseCAFile reads a PEM file of CA certificates: at least one, nothing
// but certificates (a private key is refused), at most 1 MiB.
func ParseCAFile(path string) ([]byte, []*x509.Certificate, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, nil, fmt.Errorf("%s is not a file", path)
	}
	if st.Size() > maxCAFile {
		return nil, nil, fmt.Errorf("%s is over 1 MiB: not a CA bundle", path)
	}
	b, err := io.ReadAll(io.LimitReader(f, maxCAFile))
	if err != nil {
		return nil, nil, err
	}
	var certs []*x509.Certificate
	var out []byte
	rest := b
	for {
		var blk *pem.Block
		blk, rest = pem.Decode(rest)
		if blk == nil {
			break
		}
		if strings.Contains(blk.Type, "PRIVATE KEY") {
			return nil, nil, errors.New("the file has a private key: give only the CA's certificate(s)")
		}
		if blk.Type != "CERTIFICATE" {
			continue
		}
		c, err := x509.ParseCertificate(blk.Bytes)
		if err != nil {
			return nil, nil, fmt.Errorf("a certificate does not parse: %v", err)
		}
		certs = append(certs, c)
		out = append(out, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: blk.Bytes})...)
	}
	if len(certs) == 0 {
		return nil, nil, errors.New("no PEM certificate in it (-----BEGIN CERTIFICATE-----); convert a .der/.cer with: openssl x509 -inform der -in ca.cer -out ca.pem")
	}
	return out, certs, nil
}

// SetCABundle makes path the CA bundle of h's office (h nil: of every
// office without its own). It is checked and copied.
func SetCABundle(h *hive.Hive, path string) (CAInfo, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return CAInfo{}, err
	}
	pemb, _, err := ParseCAFile(abs)
	if err != nil {
		return CAInfo{}, err
	}
	sum := sha256.Sum256(pemb)
	cfg := CAConfig{Source: abs, SHA256: hex.EncodeToString(sum[:]), Set: time.Now().UTC()}
	if err := writeCACopy(cfg.SHA256, pemb); err != nil {
		return CAInfo{}, err
	}
	if err := writeSecret(caConfigPath(h), cfg); err != nil {
		return CAInfo{}, err
	}
	caCache.forget()
	info, ok := loadCA(h, cfg, scopeOf(h))
	if !ok {
		return CAInfo{}, errors.New("the copy of the bundle cannot be read back")
	}
	return info, nil
}

// ClearCABundle removes the office's (h nil: the global) setting.
func ClearCABundle(h *hive.Hive) error {
	caCache.forget()
	err := os.Remove(caConfigPath(h))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func scopeOf(h *hive.Hive) string {
	if h == nil {
		return "global"
	}
	return "office"
}

func writeCACopy(sum string, pemb []byte) error {
	d := caDir(sum)
	if err := os.MkdirAll(d, 0o755); err != nil {
		return err
	}
	p := filepath.Join(d, "extra.pem")
	if b, err := os.ReadFile(p); err == nil && string(b) == string(pemb) {
		return nil
	}
	return writePublic(p, pemb)
}

// writePublic writes a 0644 file atomically, never through a link.
func writePublic(p string, b []byte) error {
	tmp := fmt.Sprintf("%s.tmp-%d", p, os.Getpid())
	_ = os.Remove(tmp)
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	f.Close()
	return os.Rename(tmp, p)
}

func readCAConfig(h *hive.Hive) (CAConfig, bool) {
	var cfg CAConfig
	f, err := os.OpenFile(caConfigPath(h), os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return cfg, false
	}
	defer f.Close()
	if json.NewDecoder(f).Decode(&cfg) != nil || len(cfg.SHA256) != 64 {
		return cfg, false
	}
	return cfg, true
}

// CABundleSetting: the office's own setting, then the global one.
func CABundleSetting(h *hive.Hive) (CAConfig, string, bool) {
	if h != nil {
		if cfg, ok := readCAConfig(h); ok {
			return cfg, "office", true
		}
	}
	if cfg, ok := readCAConfig(nil); ok {
		return cfg, "global", true
	}
	return CAConfig{}, "", false
}

// loadCA reads the copy (checking its digest) and makes the merged file.
func loadCA(h *hive.Hive, cfg CAConfig, scope string) (CAInfo, bool) {
	d := caDir(cfg.SHA256)
	extra := filepath.Join(d, "extra.pem")
	b, err := os.ReadFile(extra)
	if err != nil {
		return CAInfo{}, false
	}
	if sum := sha256.Sum256(b); hex.EncodeToString(sum[:]) != cfg.SHA256 {
		return CAInfo{}, false // changed behind sb's back: not trusted
	}
	_, certs, err := ParseCAFile(extra)
	if err != nil {
		return CAInfo{}, false
	}
	info := CAInfo{Scope: scope, Source: cfg.Source, PEM: extra, Certs: certs, System: systemRoots()}
	var sys []byte
	if info.System != "" {
		sys, _ = os.ReadFile(info.System)
	}
	ssum := sha256.Sum256(sys)
	merged := filepath.Join(d, "merged-"+hex.EncodeToString(ssum[:6])+".pem")
	if _, err := os.Stat(merged); err != nil {
		body := append(append([]byte{}, sys...), '\n')
		body = append(body, b...)
		if writePublic(merged, body) != nil {
			return CAInfo{}, false
		}
	}
	info.Merged = merged
	return info, true
}

// caCache: the bundle of each office, read again when its setting changes.
var caCache = &caMemo{m: map[string]caEntry{}}

type caEntry struct {
	at   time.Time
	key  string
	info CAInfo
	ok   bool
}

type caMemo struct {
	mu sync.Mutex
	m  map[string]caEntry
}

func (c *caMemo) forget() { c.mu.Lock(); c.m = map[string]caEntry{}; c.mu.Unlock() }

// CurrentCA is the bundle in force for h's office (h nil: the global one).
// It is read again at most every 2 seconds.
func CurrentCA(h *hive.Hive) (CAInfo, bool) {
	k := ""
	if h != nil {
		k = h.Root
	}
	c := caCache
	c.mu.Lock()
	e, hit := c.m[k]
	c.mu.Unlock()
	if hit && time.Since(e.at) < 2*time.Second {
		return e.info, e.ok
	}
	cfg, scope, ok := CABundleSetting(h)
	key := scope + "|" + cfg.SHA256
	if hit && e.key == key {
		e.at = time.Now()
	} else {
		e = caEntry{at: time.Now(), key: key}
		if ok {
			e.info, e.ok = loadCA(h, cfg, scope)
		}
	}
	c.mu.Lock()
	c.m[k] = e
	c.mu.Unlock()
	return e.info, e.ok
}

// CAFingerprint changes when the office's bundle does ("" without one).
func CAFingerprint(h *hive.Hive) string {
	if info, ok := CurrentCA(h); ok {
		return info.Scope + ":" + info.PEM
	}
	return ""
}

// CAEnv: the variables that make the office's bundle trusted, for a
// process sb starts (nil without a bundle).
func CAEnv(h *hive.Hive) []string {
	info, ok := CurrentCA(h)
	if !ok {
		return nil
	}
	return []string{
		"NODE_EXTRA_CA_CERTS=" + info.PEM,
		"NODE_USE_SYSTEM_CA=1",
		"SSL_CERT_FILE=" + info.Merged,
		"REQUESTS_CA_BUNDLE=" + info.Merged,
		"CURL_CA_BUNDLE=" + info.Merged,
		"GIT_SSL_CAINFO=" + info.Merged,
	}
}

// ConnectorTLSEnv: what every connector server gets before its own env:
// Node and uv trust the system's store (where a corporate CA is usually
// installed: neither does by default), then the office's bundle.
func ConnectorTLSEnv(h *hive.Hive) []string {
	return append([]string{"NODE_USE_SYSTEM_CA=1", "UV_NATIVE_TLS=1"}, CAEnv(h)...)
}

// CAPool: the system's roots and the office's bundle, for sb's own TLS.
func CAPool(h *hive.Hive) *x509.CertPool {
	info, ok := CurrentCA(h)
	if !ok {
		return nil // the system's
	}
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	for _, c := range info.Certs {
		pool.AddCert(c)
	}
	return pool
}

// InstallCA makes sb's own HTTP clients (those on http.DefaultTransport:
// the REST broker, remote MCP servers, Linear, Slack, the AI gateway)
// trust h's bundle, following it when it changes.
func InstallCA(h *hive.Hive) {
	caRT.mu.Lock()
	defer caRT.mu.Unlock()
	if caRT.base == nil {
		if t, ok := http.DefaultTransport.(*http.Transport); ok {
			caRT.base = t
			http.DefaultTransport = caRT
		} else {
			return
		}
	}
	caRT.h = h
}

var caRT = &caTransport{}

type caTransport struct {
	mu   sync.Mutex
	h    *hive.Hive
	base *http.Transport
	key  string
	tr   *http.Transport
}

func (c *caTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return c.current().RoundTrip(r)
}

// CloseIdleConnections: http.Client's CloseIdleConnections reaches here.
func (c *caTransport) CloseIdleConnections() { c.current().CloseIdleConnections() }

func (c *caTransport) current() *http.Transport {
	c.mu.Lock()
	h := c.h
	c.mu.Unlock()
	key := CAFingerprint(h)
	c.mu.Lock()
	defer c.mu.Unlock()
	if key == "" {
		return c.base
	}
	if key != c.key || c.tr == nil {
		tr := c.base.Clone()
		tr.TLSClientConfig = &tls.Config{RootCAs: CAPool(h)}
		if c.tr != nil {
			c.tr.CloseIdleConnections()
		}
		c.key, c.tr = key, tr
	}
	return c.tr
}

// TLSHint: a hint when err text is a certificate failure, for messages
// (Go, Node, Python, curl and git phrase it differently).
func TLSHint(msg string) string {
	l := strings.ToLower(msg)
	for _, s := range []string{"x509:", "certificate signed by unknown authority", "unable to get local issuer certificate",
		"unable_to_get_issuer_cert", "self_signed_cert_in_chain", "self-signed certificate", "self signed certificate",
		"unable to verify the first certificate", "unable_to_verify_leaf_signature", "certificate_verify_failed",
		"certificate verify failed", "ssl certificate problem", "depth_zero_self_signed_cert", "invalidcertificate", "unknownissuer"} {
		if strings.Contains(l, s) {
			return "untrusted CA: set the office's CA bundle (sb config set ca_bundle /path/ca.pem; --global for every office)"
		}
	}
	return ""
}

// WithTLSHint appends TLSHint's hint to msg when it applies.
func WithTLSHint(msg string) string {
	if hint := TLSHint(msg); hint != "" && !strings.Contains(msg, hint) {
		return msg + " — " + hint
	}
	return msg
}
