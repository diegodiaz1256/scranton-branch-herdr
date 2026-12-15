package main

import (
	"testing"
	"time"

	"scranton-branch-herdr/internal/hive"
)

// --graceful, --now and --timeout, before or after the office's name; the
// office's graceful_close is the default.
func TestParseCloseFlags(t *testing.T) {
	h, err := hive.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m, rest, err := parseClose("office close", []string{"acme", "--timeout", "90s"})
	if err != nil || len(rest) != 1 || rest[0] != "acme" || m.timeout != 90*time.Second || !m.gracefulFor(h) {
		t.Fatalf("%+v %v %v", m, rest, err)
	}
	if m, _, _ := parseClose("x", nil); m.gracefulFor(h) {
		t.Fatal("graceful without asking")
	}
	_ = h.UpdateOffice(func(o *hive.Office) { o.GracefulClose = true })
	if m, _, _ := parseClose("x", nil); !m.gracefulFor(h) {
		t.Fatal("office default ignored")
	}
	if m, _, _ := parseClose("x", []string{"--now"}); m.gracefulFor(h) {
		t.Fatal("--now ignored")
	}
	for _, bad := range [][]string{{"--graceful", "--now"}, {"--timeout"}, {"--timeout", "soon"}, {"--force"}} {
		if _, _, err := parseClose("x", bad); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
}
