package office

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"scranton-branch-herdr/internal/hive"
)

func caHive(t *testing.T) *hive.Hive {
	t.Helper()
	t.Setenv("SB_HOME", t.TempDir())
	h, err := hive.Open(filepath.Join(t.TempDir(), "hive"))
	if err != nil {
		t.Fatal(err)
	}
	caCache.forget()
	t.Cleanup(caCache.forget)
	return h
}

// serverPEM: a TLS test server and its certificate as a PEM file.
func serverPEM(t *testing.T) (*httptest.Server, string) {
	t.Helper()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("hello")) }))
	t.Cleanup(srv.Close)
	p := filepath.Join(t.TempDir(), "corp-ca.pem")
	if err := os.WriteFile(p, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0o644); err != nil {
		t.Fatal(err)
	}
	return srv, p
}

// genCA: a fresh self-signed CA certificate as a PEM file.
func genCA(t *testing.T) string {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tpl := &x509.Certificate{SerialNumber: big.NewInt(7), Subject: pkix.Name{CommonName: "Corp Test CA"}, NotBefore: time.Now().Add(-time.Hour),
		NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "ca.pem")
	_ = os.WriteFile(p, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644)
	return p
}

func envMap(l []string) map[string]string {
	m := map[string]string{}
	for _, kv := range l {
		k, v, _ := strings.Cut(kv, "=")
		m[k] = v
	}
	return m
}

// The office's bundle wins over the global one; it is copied, merged with
// the system's roots for the variables that replace them, and handed to
// every runtime's variable. Unset falls back to the global one, then none.
func TestCABundle(t *testing.T) {
	h := caHive(t)
	_, p := serverPEM(t)
	p2 := genCA(t)
	if _, ok := CurrentCA(h); ok || CAEnv(h) != nil {
		t.Fatal("a bundle with none set")
	}
	if e := envMap(ConnectorTLSEnv(h)); e["NODE_USE_SYSTEM_CA"] != "1" || e["UV_NATIVE_TLS"] != "1" || e["NODE_EXTRA_CA_CERTS"] != "" {
		t.Fatalf("defaults: %v", e)
	}
	if _, err := SetCABundle(nil, p2); err != nil {
		t.Fatal(err)
	}
	if info, ok := CurrentCA(h); !ok || info.Scope != "global" {
		t.Fatalf("global: %+v %v", info, ok)
	}
	info, err := SetCABundle(h, p)
	if err != nil || len(info.Certs) != 1 || info.Scope != "office" {
		t.Fatalf("set: %+v %v", info, err)
	}
	caCache.forget()
	got, ok := CurrentCA(h)
	if !ok || got.Scope != "office" || got.Source != p {
		t.Fatalf("current: %+v", got)
	}
	e := envMap(CAEnv(h))
	if e["NODE_EXTRA_CA_CERTS"] != got.PEM || e["NODE_USE_SYSTEM_CA"] != "1" {
		t.Fatalf("env: %v", e)
	}
	for _, k := range []string{"SSL_CERT_FILE", "REQUESTS_CA_BUNDLE", "CURL_CA_BUNDLE", "GIT_SSL_CAINFO"} {
		if e[k] != got.Merged {
			t.Fatalf("%s: %v", k, e)
		}
	}
	src, _ := os.ReadFile(p)
	merged, _ := os.ReadFile(got.Merged)
	if !strings.HasSuffix(strings.TrimSpace(string(merged)), strings.TrimSpace(string(src))) {
		t.Fatal("the merged file lacks the bundle")
	}
	if sys := systemRoots(); sys != "" {
		b, _ := os.ReadFile(sys)
		if !strings.HasPrefix(string(merged), string(b)) {
			t.Fatal("the merged file lacks the system's roots")
		}
	}
	// The copy, not the source, decides: a changed source changes nothing
	// until it is set again; a copy changed behind sb's back is not used.
	_ = os.WriteFile(p, []byte("junk"), 0o644)
	caCache.forget()
	if _, ok := CurrentCA(h); !ok {
		t.Fatal("the source's change reached the office")
	}
	_ = os.WriteFile(got.PEM, append(src, src...), 0o644)
	caCache.forget()
	if _, ok := CurrentCA(h); ok {
		t.Fatal("a tampered copy is trusted")
	}
	// Unset: the global one, then none.
	if err := ClearCABundle(h); err != nil {
		t.Fatal(err)
	}
	if info, ok := CurrentCA(h); !ok || info.Scope != "global" {
		t.Fatalf("after unset: %+v %v", info, ok)
	}
	_ = ClearCABundle(nil)
	if _, ok := CurrentCA(h); ok {
		t.Fatal("still a bundle")
	}
}

// What is not a CA bundle is refused: a private key, no certificate, junk.
func TestParseCAFile(t *testing.T) {
	dir := t.TempDir()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	kb, _ := x509.MarshalECPrivateKey(key)
	_, good := serverPEM(t)
	gb, _ := os.ReadFile(good)
	for name, body := range map[string][]byte{
		"key":   append(append([]byte{}, gb...), pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kb})...),
		"empty": nil,
		"junk":  []byte("not a certificate"),
		"bad":   pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: []byte("nope")}),
	} {
		p := filepath.Join(dir, name)
		_ = os.WriteFile(p, body, 0o644)
		if _, _, err := ParseCAFile(p); err == nil {
			t.Fatalf("%s accepted", name)
		}
	}
	if _, _, err := ParseCAFile(dir); err == nil {
		t.Fatal("a folder accepted")
	}
	if _, certs, err := ParseCAFile(good); err != nil || len(certs) != 1 {
		t.Fatal(err)
	}
}

// sb's own HTTPS clients (on http.DefaultTransport) trust the office's
// bundle as soon as it is set, and a TLS failure gets the hint.
func TestInstallCA(t *testing.T) {
	h := caHive(t)
	srv, p := serverPEM(t)
	InstallCA(h)
	t.Cleanup(func() {
		caRT.mu.Lock()
		http.DefaultTransport, caRT.base, caRT.h, caRT.tr, caRT.key = caRT.base, nil, nil, nil, ""
		caRT.mu.Unlock()
	})
	_, err := http.Get(srv.URL)
	if err == nil || TLSHint(err.Error()) == "" || !strings.Contains(WithTLSHint(err.Error()), "sb config set ca_bundle") {
		t.Fatalf("untrusted server: %v", err)
	}
	if _, err := SetCABundle(h, p); err != nil {
		t.Fatal(err)
	}
	resp, err := http.Get(srv.URL)
	if err != nil {
		t.Fatalf("with the bundle: %v", err)
	}
	resp.Body.Close()
	if TLSHint("connection refused") != "" {
		t.Fatal("a hint for a non-TLS error")
	}
	for _, s := range []string{"UNABLE_TO_VERIFY_LEAF_SIGNATURE", "SELF_SIGNED_CERT_IN_CHAIN", "[SSL: CERTIFICATE_VERIFY_FAILED]", "SSL certificate problem: unable to get local issuer certificate"} {
		if TLSHint(s) == "" {
			t.Fatalf("no hint for %q", s)
		}
	}
}
