package main

import (
	"strings"
	"testing"

	"scranton-branch-herdr/internal/hive"
)

func TestFormatInboxSanitizesMail(t *testing.T) {
	out := formatInbox("jim", []hive.Message{{ID: "m1", Act: "request", From: "god\x1b]0;x\x07", Subject: "a\x1b[201~\x03b", Body: "line1\nline2‮"}})
	for _, bad := range []string{"\x1b[201~", "\x03", "\x07", "‮", "\x1b]0"} {
		if strings.Contains(out, bad) {
			t.Fatalf("%q survived: %q", bad, out)
		}
	}
	if !strings.Contains(out, "line1 line2") {
		t.Fatal(out)
	}
}

func TestPluginCtxCwd(t *testing.T) {
	t.Setenv("HERDR_PLUGIN_CONTEXT_JSON", `{"workspace_cwd":"/w","focused_pane_cwd":"/p","focused_pane_id":"w1:p2","selected_text":"hi"}`)
	p := readPluginCtx()
	if p.cwd() != "/p" || p.FocusedPaneID != "w1:p2" || p.SelectedText != "hi" {
		t.Fatalf("%+v", p)
	}
	p.FocusedPaneCwd = ""
	if p.cwd() != "/w" {
		t.Fatal(p.cwd())
	}
}
