package main

import (
	"bytes"
	"encoding/pem"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"scranton-branch-herdr/internal/hive"
)

// sb config set|get|unset ca_bundle, for the office and globally.
func TestConfigCABundle(t *testing.T) {
	t.Setenv("SB_HOME", t.TempDir())
	h, err := hive.Open(filepath.Join(t.TempDir(), "hive"))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewTLSServer(nil)
	defer srv.Close()
	p := filepath.Join(t.TempDir(), "ca.pem")
	_ = os.WriteFile(p, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0o644)
	run := func(hh *hive.Hive, sub string, words ...string) (string, error) {
		var b bytes.Buffer
		err := configCA(&b, hh, sub, words)
		return b.String(), err
	}
	if out, _ := run(h, "get"); !strings.Contains(out, "no CA bundle") {
		t.Fatal(out)
	}
	if _, err := run(h, "set", filepath.Join(t.TempDir(), "missing.pem")); err == nil {
		t.Fatal("a missing file accepted")
	}
	out, err := run(nil, "set", p)
	if err != nil || !strings.Contains(out, "every office without its own: 1 certificate(s)") || !strings.Contains(out, "NODE_EXTRA_CA_CERTS") {
		t.Fatalf("%s %v", out, err)
	}
	if out, _ := run(h, "get"); !strings.Contains(out, "(global setting)") {
		t.Fatal(out)
	}
	if out, err := run(h, "set", p); err != nil || !strings.Contains(out, "this office") {
		t.Fatalf("%s %v", out, err)
	}
	if out, _ := run(h, "unset"); !strings.Contains(out, "the global one is in force") {
		t.Fatal(out)
	}
}
